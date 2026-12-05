package tui

import (
	"io"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

var ctrlUnderscore = tea.KeyMsg{Type: tea.KeyCtrlUnderscore}

func pasteKey(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s), Paste: true}
}

func undoApp(t *testing.T) *App {
	t.Helper()
	return offlineApp(t)
}

func undo(a *App) { press(a, ctrlUnderscore) }

func wantInput(t *testing.T, a *App, want string) {
	t.Helper()
	if got := a.input.Value(); got != want {
		t.Fatalf("input = %q, want %q", got, want)
	}
}

func TestUndoTypedWordAndCursor(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "keep ")
	press(a, ctrl(tea.KeyCtrlA))
	press(a, ctrl(tea.KeyCtrlE))
	typeRunes(a, "word")
	undo(a)
	wantInput(t, a, "keep ")
	if got := inputOffset(a.input); got != 5 {
		t.Fatalf("cursor = %d, want 5", got)
	}
	undo(a)
	wantInput(t, a, "")
}

func TestUndoRunIncludesSpaces(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "a")
	press(a, tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	typeRunes(a, "b")
	undo(a)
	wantInput(t, a, "")
}

func TestUndoPasteIsItsOwnStep(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "abc")
	press(a, pasteKey("def\nghi\njkl"))
	typeRunes(a, "x")
	undo(a)
	wantInput(t, a, "abcdef\nghi\njkl")
	undo(a)
	wantInput(t, a, "abc")
	undo(a)
	wantInput(t, a, "")
}

func TestUndoKillAndYankEachOneStep(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "hello world")
	press(a, ctrl(tea.KeyCtrlW))
	press(a, ctrl(tea.KeyCtrlY))
	press(a, ctrl(tea.KeyCtrlY))
	undo(a)
	wantInput(t, a, "hello world")
	undo(a)
	wantInput(t, a, "hello ")
	undo(a)
	wantInput(t, a, "hello world")
	if a.killBuf != "world" {
		t.Fatalf("kill buffer = %q after undo", a.killBuf)
	}
	press(a, ctrl(tea.KeyCtrlY))
	wantInput(t, a, "hello worldworld")
}

func TestUndoTransposeCaseAndNewline(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "ab")
	press(a, ctrl(tea.KeyCtrlT))
	wantInput(t, a, "ba")
	press(a, altEnter)
	wantInput(t, a, "ba\n")
	press(a, ctrl(tea.KeyCtrlP))
	press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("u"), Alt: true})
	undo(a)
	wantInput(t, a, "ba\n")
	undo(a)
	wantInput(t, a, "ba")
	undo(a)
	wantInput(t, a, "ab")
}

func TestUndoDeletionRun(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "abcdef")
	press(a, tea.KeyMsg{Type: tea.KeyBackspace})
	press(a, ctrl(tea.KeyCtrlH))
	press(a, tea.KeyMsg{Type: tea.KeyLeft})
	press(a, tea.KeyMsg{Type: tea.KeyDelete})
	press(a, ctrl(tea.KeyCtrlD))
	wantInput(t, a, "abc")
	undo(a)
	wantInput(t, a, "abcd")
	undo(a)
	wantInput(t, a, "abcdef")
	undo(a)
	wantInput(t, a, "")
}

func TestUndoNoStepWhenNothingChanges(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "ab")
	press(a, ctrl(tea.KeyCtrlA))
	press(a, tea.KeyMsg{Type: tea.KeyBackspace})
	press(a, ctrl(tea.KeyCtrlY))
	if n := len(a.undo.steps); n != 1 {
		t.Fatalf("steps = %d, want 1", n)
	}
}

func TestUndoTokenDeletionRestoresToken(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "see ")
	a.insertAttachment("main.go", 10)
	before := a.input.Value()
	press(a, tea.KeyMsg{Type: tea.KeyBackspace})
	if len(a.attached.tokens) != 0 {
		t.Fatalf("token survived: %v", a.attached.tokens)
	}
	undo(a)
	wantInput(t, a, before)
	if got := a.attached.paths(); len(got) != 1 || got[0] != "main.go" {
		t.Fatalf("paths = %v", got)
	}
}

func TestUndoHundredAndOneSteps(t *testing.T) {
	a := undoApp(t)
	for i := 0; i < 101; i++ {
		press(a, pasteKey("x"))
	}
	for i := 0; i < 150; i++ {
		undo(a)
	}
	wantInput(t, a, "x")
}

// scaledBound lowers the byte bound for a test that drives the text area.
func scaledBound(t *testing.T, n int) {
	t.Helper()
	prev := maxUndoBytes
	maxUndoBytes = n
	t.Cleanup(func() { maxUndoBytes = prev })
}

func TestUndoListBoundsAtEightMiB(t *testing.T) {
	var u undoList
	chunk := inputState{text: strings.Repeat("a", 3<<20)}
	u.push(chunk)
	u.push(chunk)
	if len(u.steps) != 2 {
		t.Fatalf("steps = %d, want 2", len(u.steps))
	}
	u.push(chunk) // 9 MiB: the oldest goes
	if len(u.steps) != 2 || u.total != 6<<20 {
		t.Fatalf("steps = %d, total = %d", len(u.steps), u.total)
	}
	u.push(inputState{text: strings.Repeat("a", 8<<20+1)})
	if len(u.steps) != 0 || u.total != 0 {
		t.Fatalf("a step over the bound left %d steps", len(u.steps))
	}
}

func TestUndoByteBound(t *testing.T) {
	scaledBound(t, 3000)
	a := undoApp(t)
	chunk := strings.Repeat("a", 1000)
	press(a, pasteKey(chunk)) // saves ""
	press(a, pasteKey("b"))   // saves 1000
	press(a, pasteKey("c"))   // saves 1001
	press(a, pasteKey("d"))   // saves 1002: the oldest two go, 3003 > 3000
	if got := len(a.undo.steps); got != 2 {
		t.Fatalf("steps = %d, want 2 (%d bytes)", got, a.undo.total)
	}
	for i := 0; i < 5; i++ {
		undo(a)
	}
	wantInput(t, a, chunk+"b")
}

func TestUndoLargePasteBounds(t *testing.T) {
	scaledBound(t, 5000)
	big := strings.Repeat("a", 5001)
	t.Run("word then paste then undo", func(t *testing.T) {
		a := undoApp(t)
		typeRunes(a, "word")
		press(a, pasteKey(big))
		undo(a)
		wantInput(t, a, "word")
	})
	t.Run("then ctrl+c and undo", func(t *testing.T) {
		a := undoApp(t)
		typeRunes(a, "word")
		press(a, pasteKey(big))
		press(a, ctrl(tea.KeyCtrlC))
		undo(a)
		wantInput(t, a, "")
	})
	t.Run("paste into empty, letter, undo", func(t *testing.T) {
		a := undoApp(t)
		press(a, pasteKey(big))
		typeRunes(a, "z")
		undo(a)
		wantInput(t, a, big+"z")
	})
	t.Run("typed run then letter then undo", func(t *testing.T) {
		a := undoApp(t)
		typeRunes(a, big)
		typeRunes(a, "z")
		undo(a)
		wantInput(t, a, "")
	})
}

func TestUndoCtrlCClear(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "draft")
	a.attached.tokens = nil
	press(a, ctrl(tea.KeyCtrlC))
	wantInput(t, a, "")
	press(a, ctrl(tea.KeyCtrlC))
	if !a.exitArmed {
		t.Fatal("second Ctrl+C did not arm the exit")
	}
	typeRunes(a, "x")
	undo(a)
	wantInput(t, a, "")
	undo(a)
	wantInput(t, a, "draft")
	if a.killBuf != "" {
		t.Fatalf("cleared text went to the kill buffer: %q", a.killBuf)
	}
	press(a, ctrl(tea.KeyCtrlY))
	wantInput(t, a, "draft")
}

func TestUndoDiscardedByRefusedSubmissionAndReply(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "hello")
	press(a, tea.KeyMsg{Type: tea.KeyEnter})
	if a.refusal == "" {
		t.Fatal("expected a refusal")
	}
	undo(a)
	wantInput(t, a, "hello")

	b := undoApp(t)
	typeRunes(b, "hello")
	b.discardUndo()
	typeRunes(b, " more")
	b.onSubmit(submitMsg{turnID: "t1", sub: submission{input: "hello more"}})
	typeRunes(b, "later")
	b.onSubmit(submitMsg{turnID: "t2", sub: submission{input: "later"}})
	undo(b)
	wantInput(t, b, "")
}

func TestUndoDiscardedByConversationChange(t *testing.T) {
	for _, name := range []string{"new", "switch", "chooser"} {
		t.Run(name, func(t *testing.T) {
			a := undoApp(t)
			typeRunes(a, "hello world")
			press(a, ctrl(tea.KeyCtrlW))
			killed := a.killBuf
			switch name {
			case "new":
				cmdNew(a, nil)
			default:
				a.openConversation("c1", nil)
			}
			undo(a)
			wantInput(t, a, "hello ")
			press(a, ctrl(tea.KeyCtrlY))
			wantInput(t, a, "hello "+killed)
		})
	}
}

func TestUndoNothingWhileSomethingElseHasTheKeyboard(t *testing.T) {
	setups := map[string]func(a *App){
		"chooser":  func(a *App) { a.conv = &convChooser{} },
		"question": func(a *App) { a.question = &question{} },
	}
	for name, setup := range setups {
		t.Run(name, func(t *testing.T) {
			a := undoApp(t)
			typeRunes(a, "text")
			setup(a)
			undo(a)
			wantInput(t, a, "text")
			if len(a.undo.steps) != 1 {
				t.Fatalf("steps changed: %d", len(a.undo.steps))
			}
		})
	}
}

func TestUndoApplyFormKeepsSteps(t *testing.T) {
	a := colourApplyRig(t, &applyEngine{})
	a.undo.push(inputState{})
	a.replaceInput("keep", 4)
	a.Update(ctrlUnderscore)
	wantInput(t, a, "keep") // the form has the keyboard
	if len(a.undo.steps) != 1 {
		t.Fatalf("steps = %d", len(a.undo.steps))
	}
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyEnter}))
	a.Update(tickMsg{})
	if a.applyForm != nil {
		t.Fatal("Enter did not answer the form")
	}
	a.Update(ctrlUnderscore)
	wantInput(t, a, "")
}

func TestUndoPlainReasonPrompt(t *testing.T) {
	a := undoApp(t)
	a.terminalCapabilities.Color = false
	typeRunes(a, "earlier")
	openReasonForm(a, []string{"x"}, &overridePrompt{turn: "t1"})
	if a.reasonForm != nil {
		t.Fatal("expected the plain prompt")
	}
	undo(a)
	wantInput(t, a, "earlier") // nothing to undo: the text is not reachable, and is not changed
	a.clearInput()
	typeRunes(a, "reason")
	undo(a)
	wantInput(t, a, "")
	undo(a)
	wantInput(t, a, "")
	typeRunes(a, "reason")
	press(a, ctrl(tea.KeyCtrlC))
	undo(a)
	wantInput(t, a, "reason")
	a.cancelConfirm("")
	undo(a)
	wantInput(t, a, "")
	openReasonForm(a, []string{"x"}, &overridePrompt{turn: "t1"})
	undo(a)
	wantInput(t, a, "")
}

func TestKeyHelpListsUndo(t *testing.T) {
	for _, l := range keyHelp {
		if strings.HasPrefix(l, "Ctrl+_") {
			return
		}
	}
	t.Fatal("keyHelp does not list Ctrl+_")
}

// undoProbe is a program model that feeds every message to the app and quits
// after the second key.
type undoProbe struct {
	app  *App
	keys []string
	done chan<- []string
}

func (m *undoProbe) Init() tea.Cmd { return nil }
func (m *undoProbe) View() string  { return "" }
func (m *undoProbe) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyMsg); ok {
		m.keys = append(m.keys, k.String())
		m.app.update(msg)
		if len(m.keys) == 2 {
			m.done <- append(m.keys, m.app.input.Value())
			return m, tea.Quit
		}
	}
	return m, nil
}

func TestUndoByteThroughTheKeyParser(t *testing.T) {
	a := undoApp(t)
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	done := make(chan []string, 1)
	p := tea.NewProgram(&undoProbe{app: a, done: done}, tea.WithInput(pr), tea.WithOutput(io.Discard), tea.WithoutSignals())
	go func() {
		_, _ = pw.Write([]byte("a"))
		time.Sleep(50 * time.Millisecond)
		_, _ = pw.Write([]byte{0x1f})
	}()
	finished := make(chan struct{})
	go func() { _, _ = p.Run(); close(finished) }()
	select {
	case got := <-done:
		if got[1] != "ctrl+_" || got[2] != "" {
			t.Fatalf("got %v", got)
		}
	case <-time.After(5 * time.Second):
		p.Kill()
		t.Fatal("timed out waiting for the keys")
	}
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		p.Kill()
	}
}
