package tui

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
)

var ctrlP, ctrlN = ctrl(tea.KeyCtrlP), ctrl(tea.KeyCtrlN)

// submitOffline types text into an offline app's input and presses Enter: a
// submission attempt the TUI refuses locally, or a command line.
func submitOffline(a *App, text string) {
	a.clearInput()
	typeRunes(a, text)
	press(a, tea.KeyMsg{Type: tea.KeyEnter})
	a.clearInput()
	a.refusal, a.panel = "", nil
}

func wantHistory(t *testing.T, a *App, want ...string) {
	t.Helper()
	if !slices.Equal(a.history.entries, want) {
		t.Fatalf("history = %q, want %q", a.history.entries, want)
	}
}

func wantCursor(t *testing.T, a *App, want int) {
	t.Helper()
	if got := inputOffset(a.input); got != want {
		t.Fatalf("cursor = %d, want %d", got, want)
	}
}

// shown is the input region as drawn.
func shown(t *testing.T, a *App) string {
	t.Helper()
	return strings.Join(inputRegion(t, a), "\n")
}

// row is the cursor's row in a one-line input as wrapped, and rows the rows
// the line wraps onto.
func row(a *App) int  { return a.input.LineInfo().RowOffset }
func rows(a *App) int { return a.input.LineInfo().Height }

func TestHistoryWalkThreeSubmissions(t *testing.T) {
	a := offlineApp(t)
	for _, s := range []string{"first", "second", "third"} {
		submitOffline(a, s)
	}
	wantHistory(t, a, "first", "second", "third")
	typeRunes(a, "dr ")
	a.insertAttachment("main.go", 10)
	typeRunes(a, " aft")
	press(a, tea.KeyMsg{Type: tea.KeyLeft})
	draft, cursor := a.input.Value(), inputOffset(a.input)
	for _, want := range []string{"third", "second", "first", "first"} {
		press(a, ctrlP)
		wantInput(t, a, want)
		wantCursor(t, a, len(want))
		if got := shown(t, a); !strings.Contains(got, want) {
			t.Fatalf("recalled %q not drawn:\n%s", want, got)
		}
		if len(a.attached.tokens) != 0 {
			t.Fatalf("a recalled entry has attachments: %v", a.attached.tokens)
		}
	}
	for _, want := range []string{"second", "third"} {
		press(a, ctrlN)
		wantInput(t, a, want)
	}
	press(a, ctrlN)
	wantInput(t, a, draft)
	wantCursor(t, a, cursor)
	if len(a.attached.tokens) != 1 || !slices.Equal(a.attached.paths(), []string{"main.go"}) {
		t.Fatalf("draft attachments = %v", a.attached.tokens)
	}
	if got := shown(t, a); !strings.Contains(got, draft) {
		t.Fatalf("draft not drawn:\n%s", got)
	}
	if a.walk != nil {
		t.Fatal("the walk did not end on the draft")
	}
	press(a, ctrlN)
	wantInput(t, a, draft) // no walk under way: nothing
}

func TestHistoryDraftWithFileWalkedAwayAndBack(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	typeRunes(a, "review @ma")
	answer(a, "ma", entries("main.go"), false, nil)
	tapKey(a, keyOf(tea.KeyTab))
	press(a, ctrlP)
	if v := a.View(); strings.Contains(v, "attached:") {
		t.Fatalf("attached line on a recalled entry:\n%s", v)
	}
	press(a, ctrlN)
	wantInput(t, a, "review @main.go")
	if v := a.View(); !strings.Contains(v, "attached: main.go") {
		t.Fatalf("attached line missing on the draft:\n%s", v)
	}
	if got := submittedBy(t, a); len(got) != 1 || !slices.Equal(got[0].Attachments, []string{"main.go"}) {
		t.Fatalf("submitted %+v, want main.go attached", got)
	}
}

func TestHistoryRecalledEntryAttachesNothing(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "see ")
	a.insertAttachment("main.go", 10)
	if !slices.Equal(a.attached.paths(), []string{"main.go"}) {
		t.Fatal("no attachment to begin with")
	}
	press(a, tea.KeyMsg{Type: tea.KeyEnter}) // refused locally: not connected
	wantHistory(t, a, "see @main.go")
	a.clearInput()
	press(a, ctrlP)
	wantInput(t, a, "see @main.go")
	if v := a.View(); strings.Contains(v, "attached:") {
		t.Fatalf("attached line on a recalled entry:\n%s", v)
	}
	if got := submittedBy(t, a); len(got) != 1 || len(got[0].Attachments) != 0 || got[0].Input != "see @main.go" {
		t.Fatalf("submitted %+v, want the text with no attachment", got)
	}
}

func TestHistoryRefusedSubmissionsAndCommandsAreEntries(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "not connected")
	if a.history.entries[0] != "not connected" {
		t.Fatalf("a local refusal is not an entry: %q", a.history.entries)
	}
	submitOffline(a, "/help")
	a.cl = &client.Client{}
	typeRunes(a, "refused by the engine")
	if press(a, tea.KeyMsg{Type: tea.KeyEnter}) == nil {
		t.Fatal("Enter sent nothing")
	}
	a.onSubmit(submitMsg{sub: submission{input: "refused by the engine"}, err: &wire.Error{Code: wire.ErrorCodePolicy}})
	if a.refusal == "" {
		t.Fatal("the engine's refusal was not shown")
	}
	wantInput(t, a, "refused by the engine")
	wantHistory(t, a, "not connected", "/help", "refused by the engine")
	// The same text again, refused again: still one entry.
	press(a, tea.KeyMsg{Type: tea.KeyEnter})
	wantHistory(t, a, "not connected", "/help", "refused by the engine")
}

func TestHistorySameTextTwiceRunningIsOneEntry(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "again")
	submitOffline(a, "again")
	wantHistory(t, a, "again")
	submitOffline(a, "other")
	submitOffline(a, "again")
	wantHistory(t, a, "again", "other", "again")
}

func TestHistoryTrailingWhiteSpaceMakesTwoEntries(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, " same")
	submitOffline(a, " same ")
	submitOffline(a, " same  ")
	wantHistory(t, a, " same", " same ", " same  ")
	press(a, ctrlP)
	wantInput(t, a, " same  ")
}

func TestHistoryReasonPromptAnswerIsNoEntry(t *testing.T) {
	a := offlineApp(t)
	a.terminalCapabilities.Color = false
	a.cl = &client.Client{}
	addTurn(a, "t1", 1, "incomplete", "q", "")
	typeRunes(a, "/override")
	press(a, tea.KeyMsg{Type: tea.KeyEnter})
	if a.confirm == nil || a.reasonForm != nil {
		t.Fatal("expected the plain prompt")
	}
	typeRunes(a, "my reason")
	press(a, tea.KeyMsg{Type: tea.KeyEnter})
	wantHistory(t, a, "/override")
}

func TestHistoryProvisionalResendAddsNoEntry(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		a := offlineApp(t)
		a.cl = dialApplyEngine(t, &applyEngine{})
		a.allowProvisional = accepted
		typeRunes(a, "hello")
		if press(a, tea.KeyMsg{Type: tea.KeyEnter}) == nil {
			t.Fatal("Enter sent nothing")
		}
		submitOffline(a, "/help")
		cmd := a.onSubmit(submitMsg{sub: submission{input: "hello"}, err: &wire.Error{Code: wire.ErrorCodeProvisional}})
		if !accepted {
			if a.question == nil {
				t.Fatal("no provisional question")
			}
			cmd = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
		}
		if cmd == nil {
			t.Fatal("the submission was not sent again")
		}
		wantHistory(t, a, "hello", "/help")
	}
}

func TestHistoryApplyFormEnterAddsNoEntry(t *testing.T) {
	a, _ := applyRig(t, &applyEngine{})
	a.terminalCapabilities.Color = true
	typeRunes(a, "keep")
	typeRunes(a, " ")
	press(a, ctrl(tea.KeyCtrlW))
	typeRunes(a, "text")
	before := slices.Clone(a.history.entries)
	runCmd(t, a, a.openApplyForm())
	a.Update(a.checkBase("t1")())
	if a.applyForm == nil {
		t.Fatalf("no apply form; refusal %q", a.refusal)
	}
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyEnter}))
	a.Update(tickMsg{})
	if a.applyForm != nil {
		t.Fatal("Enter did not answer the form")
	}
	wantHistory(t, a, before...)
	wantInput(t, a, "text")
	a.Update(ctrlUnderscore)
	wantInput(t, a, "") // the step made by Ctrl+W
}

func TestHistoryChooserEnterAddsNoEntry(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	typeRunes(a, "text")
	a.cl = &client.Client{}
	a.conv = &convChooser{loaded: true, items: []wire.ConversationSummary{{ID: "c1"}}, sel: 0}
	press(a, tea.KeyMsg{Type: tea.KeyEnter})
	wantHistory(t, a, "older")
}

func TestHistoryKeysInTheChooser(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	typeRunes(a, "text")
	a.conv = &convChooser{loaded: true, items: []wire.ConversationSummary{{ID: "c1"}, {ID: "c2"}}, sel: 1}
	for _, k := range []tea.KeyMsg{ctrlP, ctrlN, ctrlP} {
		press(a, k)
		wantInput(t, a, "text")
		if a.conv == nil || a.conv.sel != 1 || a.conv.filter != "" || a.walk != nil {
			t.Fatalf("the chooser or the walk changed: %+v, walk %v", a.conv, a.walk)
		}
	}
}

func TestHistoryKeysWhereTheInputLacksTheKeyboard(t *testing.T) {
	setups := map[string]func(a *App){
		"question": func(a *App) { a.question = &question{} },
		"drawer": func(a *App) {
			addTurn(a, "t1", 1, "approved", "q", "answer")
			a.openDrawer(0)
		},
	}
	for name, setup := range setups {
		t.Run(name, func(t *testing.T) {
			a := offlineApp(t)
			submitOffline(a, "older")
			typeRunes(a, "text")
			setup(a)
			press(a, ctrlP)
			wantInput(t, a, "text")
			if a.walk != nil {
				t.Fatal("a walk began")
			}
		})
	}
}

func TestHistoryReasonPromptKeysMoveByRow(t *testing.T) {
	a := offlineApp(t)
	a.terminalCapabilities.Color = false
	a.cl = &client.Client{}
	addTurn(a, "t1", 1, "incomplete", "q", "")
	submitOffline(a, "older")
	typeRunes(a, "/override")
	press(a, tea.KeyMsg{Type: tea.KeyEnter})
	if a.confirm == nil {
		t.Fatal("expected the plain prompt")
	}
	typeRunes(a, "one")
	press(a, altEnter)
	typeRunes(a, "two")
	press(a, ctrlP)
	press(a, ctrlP)
	wantInput(t, a, "one\ntwo")
	if a.input.Line() != 0 || a.walk != nil {
		t.Fatalf("line %d, walk %v", a.input.Line(), a.walk)
	}
	press(a, ctrlN)
	press(a, ctrlN)
	wantInput(t, a, "one\ntwo")
	if a.input.Line() != 1 {
		t.Fatalf("line %d, want 1", a.input.Line())
	}
}

func TestHistoryThreeWrappedRows(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	long := strings.Repeat("word ", 40)
	typeRunes(a, long)
	if got := rows(a); got != 3 {
		t.Fatalf("the line wraps onto %d rows, want 3", got)
	}
	if row(a) != 2 {
		t.Fatalf("cursor on row %d, want 2", row(a))
	}
	press(a, ctrlP)
	wantInput(t, a, long)
	if row(a) != 1 {
		t.Fatalf("cursor on row %d, want 1", row(a))
	}
	press(a, ctrlP)
	wantInput(t, a, long)
	if row(a) != 0 || a.walk != nil {
		t.Fatalf("cursor on row %d, walk %v", row(a), a.walk)
	}
	press(a, ctrlP)
	wantInput(t, a, "older")
}

func TestHistoryRecalledEntryOfTwoRows(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	two := strings.Repeat("word ", 20)
	submitOffline(a, two)
	press(a, ctrlP)
	wantInput(t, a, two)
	wantCursor(t, a, len(two))
	if rows(a) != 2 || row(a) != 1 {
		t.Fatalf("rows %d, cursor on row %d", rows(a), row(a))
	}
	press(a, ctrlP)
	wantInput(t, a, two)
	if row(a) != 0 {
		t.Fatalf("cursor on row %d, want 0", row(a))
	}
	press(a, ctrlP)
	wantInput(t, a, "older")
}

func TestHistoryEditedEntryWalkContinues(t *testing.T) {
	a := offlineApp(t)
	for _, s := range []string{"one", "two", "three"} {
		submitOffline(a, s)
	}
	press(a, ctrlP)
	press(a, ctrlP)
	typeRunes(a, "!")
	wantInput(t, a, "two!")
	wantHistory(t, a, "one", "two", "three")
	press(a, ctrlP)
	wantInput(t, a, "one")
	press(a, ctrlN)
	wantInput(t, a, "two") // the entry, never the edit
}

func TestHistoryDraftWalkedTwice(t *testing.T) {
	for _, file := range []bool{false, true} {
		a := offlineApp(t)
		submitOffline(a, "older")
		typeRunes(a, "abc")
		if file {
			a.insertAttachment("main.go", 10)
		}
		press(a, ctrlP)
		press(a, ctrlN)
		typeRunes(a, "d")
		press(a, ctrlP)
		press(a, ctrlN)
		want := "abcd"
		if file {
			want = "abc@main.god"
		}
		wantInput(t, a, want)
		wantCursor(t, a, len(want))
		if file && !slices.Equal(a.attached.paths(), []string{"main.go"}) {
			t.Fatalf("the file was lost: %v", a.attached.tokens)
		}
	}
}

func TestHistoryDelayedReply(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	a.cl = &client.Client{}
	typeRunes(a, "hello")
	if press(a, tea.KeyMsg{Type: tea.KeyEnter}) == nil {
		t.Fatal("Enter sent nothing")
	}
	typeRunes(a, " more")
	press(a, ctrlP)
	wantInput(t, a, "hello")
	a.onSubmit(submitMsg{turnID: "t1", sub: submission{input: "hello"}})
	wantInput(t, a, "")
	undo(a)
	wantInput(t, a, "")
	press(a, ctrlN)
	wantInput(t, a, "")
	wantHistory(t, a, "older", "hello")
}

func TestHistoryCtrlCEndsTheWalk(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	submitOffline(a, "newest")
	typeRunes(a, "draft")
	press(a, ctrlP)
	press(a, ctrlP)
	wantInput(t, a, "older")
	press(a, ctrl(tea.KeyCtrlC))
	wantInput(t, a, "")
	press(a, ctrlP)
	wantInput(t, a, "newest")
	press(a, ctrlN)
	wantInput(t, a, "") // the cleared input was the new walk's draft

	// Undoing the clear leaves the walk ended.
	press(a, ctrlP)
	press(a, ctrlP)
	press(a, ctrl(tea.KeyCtrlC))
	undo(a)
	wantInput(t, a, "older")
	press(a, ctrlN)
	wantInput(t, a, "older")
	press(a, ctrlP)
	wantInput(t, a, "newest")
}

func TestHistoryUndoOfARecallEndsTheWalk(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	submitOffline(a, "newest")
	typeRunes(a, "earlier")
	press(a, ctrlP)
	press(a, ctrlP)
	wantInput(t, a, "older")
	undo(a)
	wantInput(t, a, "earlier")
	press(a, ctrlP)
	wantInput(t, a, "newest")
}

func TestHistoryLifetimes(t *testing.T) {
	for _, name := range []string{"new", "switch", "chooser"} {
		t.Run(name, func(t *testing.T) {
			a := offlineApp(t)
			submitOffline(a, "older")
			submitOffline(a, "newest")
			typeRunes(a, "draft")
			press(a, ctrlP)
			press(a, ctrlP)
			switch name {
			case "new":
				cmdNew(a, nil)
			case "switch":
				a.onSwitch(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: "c1"}})
			case "chooser":
				a.cl = &client.Client{}
				a.conv = &convChooser{loaded: true, items: []wire.ConversationSummary{{ID: "c1"}}, sel: 0}
				press(a, tea.KeyMsg{Type: tea.KeyEnter})
				a.onSwitch(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: "c1"}})
			}
			if a.walk != nil {
				t.Fatal("the walk survived a change of conversation")
			}
			wantHistory(t, a, "older", "newest")
			undo(a)
			wantInput(t, a, "older") // no step of undo is left
			press(a, ctrlP)
			wantInput(t, a, "newest")
		})
	}
	t.Run("reconnection", func(t *testing.T) {
		a := offlineApp(t)
		submitOffline(a, "older")
		submitOffline(a, "newest")
		typeRunes(a, "draft")
		press(a, ctrlP)
		press(a, ctrlP)
		a.reconnect() // the connection's own command is not run: no engine is dialled
		a.Update(connectedMsg{gen: a.gen, cl: dialApplyEngine(t, &applyEngine{})})
		if a.cl == nil {
			t.Fatal("the connection was not taken")
		}
		wantHistory(t, a, "older", "newest")
		wantInput(t, a, "older")
		press(a, ctrlN)
		wantInput(t, a, "newest")
		press(a, ctrlN)
		wantInput(t, a, "draft")
	})
}

func TestHistoryBounds(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	a := offlineApp(t)
	if len(a.history.entries) != 0 {
		t.Fatalf("the history is not empty at start: %q", a.history.entries)
	}
	for i := range maxHistoryEntries + 1 {
		submitOffline(a, "entry "+strings.Repeat("x", i%7)+string(rune('a'+i%26))+strconv.Itoa(i))
	}
	if n := len(a.history.entries); n != maxHistoryEntries {
		t.Fatalf("history holds %d entries, want %d", n, maxHistoryEntries)
	}
	if !strings.HasSuffix(a.history.entries[0], "1") || !strings.HasSuffix(a.history.entries[maxHistoryEntries-1], strconv.Itoa(maxHistoryEntries)) {
		t.Fatalf("oldest %q, newest %q", a.history.entries[0], a.history.entries[maxHistoryEntries-1])
	}

	// The byte bound: four texts of 300 KiB pass 1 MiB, so the oldest goes;
	// a text over 1 MiB by itself is not kept.
	b := offlineApp(t)
	big := func(c string) string { return strings.Repeat(c, 300<<10) }
	b.history.add("small")
	for _, c := range []string{"a", "b", "c", "d"} {
		b.replaceInput(big(c), 0)
		press(b, tea.KeyMsg{Type: tea.KeyEnter})
	}
	if n := len(b.history.entries); n != 3 || b.history.entries[0] != big("b") {
		t.Fatalf("history holds %d entries, the oldest starting %q", n, b.history.entries[0][:1])
	}
	if b.history.total != 3*(300<<10) {
		t.Fatalf("total = %d", b.history.total)
	}
	b.history.add(strings.Repeat("z", maxHistoryBytes+1))
	if n := len(b.history.entries); n != 3 || b.history.entries[2] != big("d") {
		t.Fatalf("a text over 1 MiB was kept or emptied the history: %d entries", n)
	}
	b.history.add(strings.Repeat("y", maxHistoryBytes))
	if n := len(b.history.entries); n != 1 || b.history.total != maxHistoryBytes {
		t.Fatalf("a text of exactly 1 MiB: %d entries, %d bytes", n, b.history.total)
	}

	files, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("the temporary home holds %d files after the history was used", len(files))
	}
}

func TestKeyHelpListsHistoryKeys(t *testing.T) {
	var p, n bool
	for _, l := range keyHelp {
		p = p || strings.HasPrefix(l, "Ctrl+P ") && strings.Contains(l, "first row")
		n = n || strings.HasPrefix(l, "Ctrl+N ") && strings.Contains(l, "last row")
	}
	if !p || !n {
		t.Fatalf("keyHelp does not list Ctrl+P and Ctrl+N with their rows:\n%s", strings.Join(keyHelp, "\n"))
	}
}

// The lines of section 7 under "Undo" that name a recall or a walk.

func TestHistoryUndoRunOfRecalls(t *testing.T) {
	for name, keys := range map[string][]tea.KeyMsg{
		"three back":          {ctrlP, ctrlP, ctrlP},
		"two back and one on": {ctrlP, ctrlP, ctrlN},
		"with a row move":     {ctrlP, ctrl(tea.KeyCtrlA), ctrlP},
		"past the oldest":     {ctrlP, ctrlP, ctrlP, ctrlP},
		"three back, two on":  {ctrlP, ctrlP, ctrlP, ctrlN, ctrlN},
	} {
		t.Run(name, func(t *testing.T) {
			a := offlineApp(t)
			for _, s := range []string{"one", "two", "three"} {
				submitOffline(a, s)
			}
			typeRunes(a, "dr")
			a.insertAttachment("main.go", 10)
			press(a, tea.KeyMsg{Type: tea.KeyLeft})
			draft, cursor := a.input.Value(), inputOffset(a.input)
			for _, k := range keys {
				press(a, k)
			}
			undo(a)
			wantInput(t, a, draft)
			wantCursor(t, a, cursor)
			if !slices.Equal(a.attached.paths(), []string{"main.go"}) {
				t.Fatalf("attachments = %v", a.attached.tokens)
			}
			if a.walk != nil {
				t.Fatal("the walk is not over")
			}
			press(a, ctrlN)
			wantInput(t, a, draft)
		})
	}
}

// A draft equal to the newest entry: the first recall moves only the cursor
// and makes no step, and undoing the run still restores the draft's cursor.
func TestHistoryUndoRunFromDraftEqualToNewest(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	submitOffline(a, "same")
	typeRunes(a, "same")
	press(a, tea.KeyMsg{Type: tea.KeyLeft})
	press(a, tea.KeyMsg{Type: tea.KeyLeft})
	wantCursor(t, a, 2)
	press(a, ctrlP)
	wantInput(t, a, "same")
	wantCursor(t, a, 4)
	press(a, ctrlP)
	wantInput(t, a, "older")
	undo(a)
	wantInput(t, a, "same")
	wantCursor(t, a, 2)
	undo(a)
	wantInput(t, a, "")
}

func TestHistoryUndoTypedWordThenWalkAndBack(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	typeRunes(a, "word")
	press(a, ctrlP)
	press(a, ctrlN)
	wantInput(t, a, "word")
	undo(a)
	wantInput(t, a, "")
}

func TestHistoryUndoTwoRowEntry(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	two := strings.Repeat("word ", 20)
	submitOffline(a, two)
	typeRunes(a, "draft")
	press(a, ctrlP)
	press(a, ctrlP)
	wantInput(t, a, two)
	press(a, ctrlP)
	wantInput(t, a, "older")
	undo(a)
	wantInput(t, a, "draft")
}

func TestHistoryUndoRecallEditRecall(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	submitOffline(a, "newest")
	typeRunes(a, "draft")
	press(a, ctrlP)
	typeRunes(a, "!")
	press(a, ctrlP)
	wantInput(t, a, "older")
	for _, want := range []string{"newest!", "newest", "draft"} {
		undo(a)
		wantInput(t, a, want)
	}
}

func TestHistoryUndoAfterEditOfOlderEntry(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	submitOffline(a, "newest")
	typeRunes(a, "draft")
	press(a, ctrlP)
	press(a, ctrlP)
	wantInput(t, a, "older")
	typeRunes(a, "!")
	undo(a)
	wantInput(t, a, "older")
	if a.walk != nil {
		t.Fatal("the walk is not over")
	}
	press(a, ctrlN)
	wantInput(t, a, "older")
	press(a, ctrlP)
	wantInput(t, a, "newest")
	press(a, ctrlN)
	wantInput(t, a, "older")
	if a.walk != nil {
		t.Fatal("the walk did not end on its draft")
	}
}

func TestHistoryUndoNothingKeptDuringWalk(t *testing.T) {
	defer func(n int) { maxUndoBytes = n }(maxUndoBytes)
	maxUndoBytes = 1 << 10
	a := offlineApp(t)
	submitOffline(a, "older")
	submitOffline(a, "newest")
	typeRunes(a, "draft")
	press(a, ctrlP)
	press(a, ctrlP)
	press(a, pasteKey(strings.Repeat("p", maxUndoBytes)))
	typeRunes(a, "x") // its saved input is over the bound: the list empties
	if len(a.undo.steps) != 0 {
		t.Fatalf("steps = %d, want none", len(a.undo.steps))
	}
	edited := a.input.Value()
	undo(a)
	wantInput(t, a, edited)
	if a.walk == nil {
		t.Fatal("the walk ended")
	}
	press(a, ctrlN)
	wantInput(t, a, "newest")
	press(a, ctrlN)
	wantInput(t, a, "draft")
}

func TestHistoryUndoHundredStepsDuringWalk(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	typeRunes(a, "word")
	press(a, ctrlP)
	for range maxUndoSteps + 1 {
		typeRunes(a, "x")
		press(a, ctrl(tea.KeyCtrlA)) // ends the typed run, so each letter is a step
		press(a, ctrl(tea.KeyCtrlE))
	}
	if len(a.undo.steps) != maxUndoSteps {
		t.Fatalf("steps = %d", len(a.undo.steps))
	}
	press(a, ctrlN)
	wantInput(t, a, "word")
	undo(a)
	wantInput(t, a, "word")
	if len(a.undo.steps) != 0 {
		t.Fatalf("steps = %d, want none", len(a.undo.steps))
	}
}
