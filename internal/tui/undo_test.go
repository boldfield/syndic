package tui

import (
	"io"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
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

// submittedBy presses Enter on the main input and returns the requests the
// submission sends to a fake engine.
func submittedBy(t *testing.T, a *App) []wire.SubmitRequest {
	t.Helper()
	var reqs []wire.SubmitRequest
	a.onSubmitRequest = func(r wire.SubmitRequest) { reqs = append(reqs, r) }
	a.cl = dialApplyEngine(t, &applyEngine{})
	cmd := press(a, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("Enter sent nothing; refusal %q", a.refusal)
	}
	cmd()
	return reqs
}

func TestUndoCtrlCClear(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "see ")
	a.insertAttachment("main.go", 10)
	typeRunes(a, " draft")
	press(a, tea.KeyMsg{Type: tea.KeyLeft})
	press(a, tea.KeyMsg{Type: tea.KeyLeft})
	text, col := a.input.Value(), a.input.LineInfo().ColumnOffset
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
	wantInput(t, a, text)
	if got := a.input.LineInfo().ColumnOffset; got != col {
		t.Fatalf("cursor column = %d, want %d", got, col)
	}
	if len(a.attached.tokens) != 1 || len(a.attached.paths()) != 1 {
		t.Fatalf("attachments not restored: %v", a.attached.tokens)
	}
	if a.killBuf != "" {
		t.Fatalf("cleared text went to the kill buffer: %q", a.killBuf)
	}
	press(a, ctrl(tea.KeyCtrlY))
	wantInput(t, a, text)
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
	press(b, tea.KeyMsg{Type: tea.KeyEnter}) // a refused attempt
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
			case "switch":
				a.onSwitch(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: "c1"}})
			case "chooser":
				a.cl = &client.Client{}
				a.conv = &convChooser{loaded: true, items: []wire.ConversationSummary{{ID: "c1"}}, sel: 0}
				cmd := press(a, tea.KeyMsg{Type: tea.KeyEnter})
				if a.conv != nil || cmd == nil {
					t.Fatal("the selection did not close the chooser and start the switch")
				}
				a.onSwitch(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: "c1"}})
				if a.conversationID != "c1" {
					t.Fatalf("conversation = %q, want c1", a.conversationID)
				}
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
	a := offlineApp(t)
	a.terminalCapabilities.Color = false
	a.cl = &client.Client{}
	addTurn(a, "t1", 1, "incomplete", "q", "")
	typeRunes(a, "earlier")
	press(a, altEnter)
	typeRunes(a, "/override")
	a.clearInput()
	typeRunes(a, "/override")
	press(a, tea.KeyMsg{Type: tea.KeyEnter})
	if a.confirm == nil || a.reasonForm != nil {
		t.Fatal("expected the plain prompt")
	}
	undo(a)
	wantInput(t, a, "") // the text before the prompt is out of reach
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
	wantInput(t, a, "") // the answer is out of reach
}

func TestUndoPlainReasonPromptKeepsNothingFromMainInput(t *testing.T) {
	a := offlineApp(t)
	a.terminalCapabilities.Color = false
	a.cl = &client.Client{}
	addTurn(a, "t1", 1, "incomplete", "q", "")
	typeRunes(a, "/override")
	press(a, tea.KeyMsg{Type: tea.KeyEnter})
	typeRunes(a, "why")
	a.cancelConfirm("")
	typeRunes(a, "later")
	undo(a)
	wantInput(t, a, "")
}

func TestUndoClipboardDeliveryIsAStepOfItsOwn(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "x")
	a.disarmOnInputChange(func() tea.Cmd { a.input.InsertString("CLIP"); return nil })
	typeRunes(a, "y")
	undo(a)
	wantInput(t, a, "xCLIP")
	undo(a)
	wantInput(t, a, "x")
	undo(a)
	wantInput(t, a, "")

	b := undoApp(t)
	typeRunes(b, "x")
	b.disarmOnInputChange(func() tea.Cmd { return nil })
	if n := len(b.undo.steps); n != 1 {
		t.Fatalf("a delivery that changed nothing left %d steps, want 1", n)
	}
	typeRunes(b, "y")
	undo(b)
	wantInput(t, b, "") // a delivery that changed nothing does not end the run
}

func TestUndoUnmarkedMultiRuneMessageJoinsTheRun(t *testing.T) {
	a := undoApp(t)
	press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("bcd")})
	press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	undo(a)
	wantInput(t, a, "")
}

func TestUndoCommandCompletion(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "/re")
	if !a.commandListOpen() {
		t.Fatal("command list not open")
	}
	tapKey(a, keyOf(tea.KeyTab))
	if a.input.Value() == "/re" {
		t.Fatal("tab did not complete")
	}
	undo(a)
	wantInput(t, a, "/re")
	undo(a)
	wantInput(t, a, "")
}

func TestUndoFileCompletionRemovesTokenAndAttachment(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "review @ma")
	answer(a, "ma", entries("main.go"), false, nil)
	tapKey(a, keyOf(tea.KeyTab))
	wantInput(t, a, "review @main.go")
	if v := a.View(); !strings.Contains(v, "attached: main.go") {
		t.Fatalf("attached line missing:\n%s", v)
	}
	undo(a)
	wantInput(t, a, "review @ma")
	if len(a.attached.tokens) != 0 || len(a.attached.paths()) != 0 {
		t.Fatalf("attachment survived: %v", a.attached.tokens)
	}
	if v := a.View(); strings.Contains(v, "attached:") {
		t.Fatalf("attached line survived:\n%s", v)
	}
	typeRunes(a, " now")
	if got := submittedBy(t, a); len(got) != 1 || len(got[0].Attachments) != 0 {
		t.Fatalf("submitted requests %+v, want one with no attachments", got)
	}
}

func TestUndoTwoTokensForOnePath(t *testing.T) {
	a := undoApp(t)
	typeRunes(a, "a ")
	a.insertAttachment("main.go", 10)
	typeRunes(a, " b ")
	a.insertAttachment("main.go", 10)
	before := a.input.Value()
	if len(a.attached.tokens) != 2 {
		t.Fatalf("tokens = %d", len(a.attached.tokens))
	}
	press(a, tea.KeyMsg{Type: tea.KeyBackspace})
	if len(a.attached.tokens) != 1 || len(a.attached.paths()) != 1 {
		t.Fatalf("after delete: %d tokens, %v", len(a.attached.tokens), a.attached.paths())
	}
	undo(a)
	wantInput(t, a, before)
	if len(a.attached.tokens) != 2 || len(a.attached.paths()) != 1 {
		t.Fatalf("after undo: %d tokens, %v", len(a.attached.tokens), a.attached.paths())
	}
	if v := a.View(); !strings.Contains(v, "attached: main.go") {
		t.Fatalf("attached line missing:\n%s", v)
	}
	if got := submittedBy(t, a); len(got) != 1 || len(got[0].Attachments) != 1 || got[0].Attachments[0] != "main.go" {
		t.Fatalf("submitted requests %+v, want one with main.go once", got)
	}
}

func TestUndoRestoredInputIsShown(t *testing.T) {
	a := undoApp(t)
	a.Update(resizeMsg(80, 24))
	typeRunes(a, "first ")
	typeRunes(a, "second")
	press(a, ctrl(tea.KeyCtrlU))
	if got := strings.Join(inputRegion(t, a), "\n"); strings.Contains(got, "first") {
		t.Fatalf("killed text still shown:\n%s", got)
	}
	undo(a)
	if got := strings.Join(inputRegion(t, a), "\n"); !strings.Contains(got, "first second") {
		t.Fatalf("restored input not shown:\n%s", got)
	}
}

func TestUndoNothingWhileDrawerOrReasonFormHasTheKeyboard(t *testing.T) {
	t.Run("drawer", func(t *testing.T) {
		a := chatApp(t)
		addTurn(a, "t1", 1, "complete", "q", "answer")
		typeRunes(a, "text")
		a.openDrawer(0)
		if !a.reviewsDrawer.IsOpen() {
			t.Fatal("drawer not open")
		}
		undo(a)
		wantInput(t, a, "text")
		if len(a.undo.steps) != 1 {
			t.Fatalf("steps changed: %d", len(a.undo.steps))
		}
	})
	t.Run("reason form", func(t *testing.T) {
		a := offlineApp(t)
		a.terminalCapabilities.Color = true
		a.Update(resizeMsg(80, 24))
		typeRunes(a, "text")
		openReasonForm(a, []string{"panel"}, &overridePrompt{turn: "t1"})
		if a.reasonForm == nil || a.reasonForm.huhForm == nil {
			t.Fatal("no reason form")
		}
		before := a.reasonForm.reasonValue
		undo(a)
		wantInput(t, a, "text")
		if a.reasonForm.reasonValue != before || len(a.undo.steps) != 1 {
			t.Fatalf("form or steps changed: %q, %d", a.reasonForm.reasonValue, len(a.undo.steps))
		}
	})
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

// plainOverride is an app in plain mode with the reason prompt for an
// override open, reached by running /override.
func plainOverride(t *testing.T) *App {
	t.Helper()
	a := offlineApp(t)
	a.terminalCapabilities.Color = false
	a.cl = &client.Client{}
	addTurn(a, "t1", 1, "incomplete", "q", "")
	runOverride(t, a)
	return a
}

func runOverride(t *testing.T, a *App) {
	t.Helper()
	typeRunes(a, "/override")
	press(a, tea.KeyMsg{Type: tea.KeyEnter})
	if a.confirm == nil || a.reasonForm != nil {
		t.Fatal("expected the plain prompt")
	}
}

// undoAll presses Ctrl+_ more times than there are steps and checks that the
// input stays as want at every press.
func undoAll(t *testing.T, a *App, want string) {
	t.Helper()
	for i := 0; i < 5; i++ {
		undo(a)
		wantInput(t, a, want)
	}
}

func TestUndoPlainReasonPromptEndedReachesNoAnswer(t *testing.T) {
	ends := map[string]func(a *App){
		"esc": func(a *App) { press(a, tea.KeyMsg{Type: tea.KeyEsc}) },
		"enter": func(a *App) {
			typeRunes(a, "why")
			press(a, tea.KeyMsg{Type: tea.KeyEnter})
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			a := plainOverride(t)
			typeRunes(a, "reason")
			press(a, ctrl(tea.KeyCtrlC)) // a step that holds the reason
			end(a)
			if a.confirm != nil {
				t.Fatal("the prompt did not end")
			}
			wantInput(t, a, "")
			undoAll(t, a, "")
		})
	}
}

func TestUndoPlainReasonPromptReopenedReachesNoEarlierAnswer(t *testing.T) {
	a := plainOverride(t)
	typeRunes(a, "first")
	press(a, ctrl(tea.KeyCtrlC))
	press(a, tea.KeyMsg{Type: tea.KeyEsc})
	runOverride(t, a)
	undoAll(t, a, "")
	typeRunes(a, "second")
	undo(a)
	wantInput(t, a, "")
	undoAll(t, a, "")
}

func TestUndoPlainReasonRequiredReachesNoAnswer(t *testing.T) {
	a := plainOverride(t)
	typeRunes(a, "reason")
	press(a, ctrl(tea.KeyCtrlC))
	typeRunes(a, " ")
	press(a, tea.KeyMsg{Type: tea.KeyEnter})
	if a.refusal != "reason required" || a.confirm == nil {
		t.Fatalf("refusal = %q, prompt open = %v", a.refusal, a.confirm != nil)
	}
	undoAll(t, a, "")
}
