package tui

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/client"
)

var (
	ctrlP = tea.KeyMsg{Type: tea.KeyCtrlP}
	ctrlN = tea.KeyMsg{Type: tea.KeyCtrlN}
)

func older(a *App) { press(a, ctrlP) }
func newer(a *App) { press(a, ctrlN) }

// historyApp is an offline app whose history holds the given texts, oldest first.
func historyApp(t *testing.T, texts ...string) *App {
	t.Helper()
	a := offlineApp(t)
	for _, s := range texts {
		a.history.add(s)
	}
	return a
}

func wantHistory(t *testing.T, a *App, want ...string) {
	t.Helper()
	if !slices.Equal(a.history.entries, want) {
		t.Fatalf("history = %q, want %q", a.history.entries, want)
	}
}

func enterKey(a *App) tea.Cmd { return press(a, tea.KeyMsg{Type: tea.KeyEnter}) }

func TestHistoryWalkAndDraft(t *testing.T) {
	a := historyApp(t, "one", "two", "three")
	typeRunes(a, "dra")
	press(a, tea.KeyMsg{Type: tea.KeyLeft})
	older(a)
	wantInput(t, a, "three")
	older(a)
	wantInput(t, a, "two")
	older(a)
	wantInput(t, a, "one")
	older(a) // at the oldest: nothing
	wantInput(t, a, "one")
	newer(a)
	wantInput(t, a, "two")
	newer(a)
	wantInput(t, a, "three")
	newer(a)
	wantInput(t, a, "dra")
	if a.walk != nil {
		t.Fatal("the walk did not end at the draft")
	}
	if got := inputOffset(a.input); got != 2 {
		t.Fatalf("draft cursor = %d, want 2", got)
	}
	newer(a) // no walk under way: nothing
	wantInput(t, a, "dra")
	if got := inputOffset(a.input); got != 2 {
		t.Fatalf("cursor moved to %d", got)
	}
}

func TestHistoryEmptyDoesNothing(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "text")
	older(a)
	newer(a)
	wantInput(t, a, "text")
	if a.walk != nil {
		t.Fatal("a walk began on an empty history")
	}
}

func TestHistoryEditChangesTheInputNotTheEntry(t *testing.T) {
	a := historyApp(t, "one", "two")
	older(a)
	typeRunes(a, "!")
	wantInput(t, a, "two!")
	wantHistory(t, a, "one", "two")
	older(a) // the walk continues from the entry that was recalled
	wantInput(t, a, "one")
	newer(a)
	wantInput(t, a, "two")
}

func TestHistoryRowsOnlyAtTheEdges(t *testing.T) {
	a := historyApp(t, "old", "a\nb\nc")
	older(a)
	wantInput(t, a, "a\nb\nc")
	if got := a.input.Line(); got != 2 {
		t.Fatalf("cursor on line %d, want the last", got)
	}
	older(a)
	wantInput(t, a, "a\nb\nc")
	if got := a.input.Line(); got != 1 {
		t.Fatalf("cursor on line %d, want 1", got)
	}
	older(a)
	if got := a.input.Line(); got != 0 {
		t.Fatalf("cursor on line %d, want 0", got)
	}
	wantInput(t, a, "a\nb\nc")
	older(a) // now on the first row
	wantInput(t, a, "old")
	newer(a)
	wantInput(t, a, "a\nb\nc")
	newer(a) // last row of the newest entry: the draft
	wantInput(t, a, "")
}

func TestHistoryWrappedRowsCount(t *testing.T) {
	long := strings.Repeat("word ", 40)
	a := historyApp(t, "old", long)
	older(a)
	wantInput(t, a, long)
	if cursorOnFirstRow(a.input) {
		t.Fatal("the entry should wrap onto several rows")
	}
	older(a) // moves up a row, recalls nothing
	wantInput(t, a, long)
}

func TestHistoryUndoRunOfRecalls(t *testing.T) {
	a := historyApp(t, "one", "two", "three")
	typeRunes(a, "dr")
	older(a)
	older(a)
	older(a)
	wantInput(t, a, "one")
	undo(a)
	wantInput(t, a, "dr")
	if a.walk != nil {
		t.Fatal("undo did not end the walk")
	}
	undo(a)
	wantInput(t, a, "")
}

func TestHistoryUndoRunWithReturn(t *testing.T) {
	a := historyApp(t, "one", "two")
	typeRunes(a, "dr")
	older(a)
	older(a)
	newer(a)
	wantInput(t, a, "two")
	undo(a)
	wantInput(t, a, "dr")
}

func TestHistoryTypedWordWalkAndBack(t *testing.T) {
	a := historyApp(t, "one")
	typeRunes(a, "word")
	older(a)
	newer(a)
	wantInput(t, a, "word")
	if len(a.undo.steps) != 1 {
		t.Fatalf("steps = %d, want the typed word's only", len(a.undo.steps))
	}
	undo(a)
	wantInput(t, a, "")
}

func TestHistoryUndoTwoRowEntry(t *testing.T) {
	a := historyApp(t, "old", "a\nb")
	older(a)
	older(a) // up within the entry
	older(a) // from its first row: the older entry
	wantInput(t, a, "old")
	undo(a)
	wantInput(t, a, "")
}

func TestHistoryUndoEditBreaksTheRun(t *testing.T) {
	a := historyApp(t, "e1", "e2")
	older(a)
	typeRunes(a, "X")
	older(a)
	wantInput(t, a, "e1")
	undo(a)
	wantInput(t, a, "e2X")
	undo(a)
	wantInput(t, a, "e2")
	undo(a)
	wantInput(t, a, "")
}

func TestHistoryUndoEndsWalk(t *testing.T) {
	a := historyApp(t, "e1", "e2")
	older(a)
	typeRunes(a, "X")
	undo(a)
	wantInput(t, a, "e2")
	newer(a) // no walk under way
	wantInput(t, a, "e2")
	older(a) // a new walk from the newest entry
	wantInput(t, a, "e2")
	older(a)
	wantInput(t, a, "e1")
}

func TestHistoryUndoWithNothingLeavesTheWalk(t *testing.T) {
	a := historyApp(t, "e1")
	older(a)
	a.undo.steps, a.undo.total = nil, 0
	undo(a)
	if a.walk == nil {
		t.Fatal("an undo with nothing to undo ended the walk")
	}
	wantInput(t, a, "e1")
}

func TestHistoryWalkWithNoStepKept(t *testing.T) {
	scaledBound(t, 5)
	a := historyApp(t, "e1")
	typeRunes(a, "0123456789")
	older(a)
	wantInput(t, a, "e1")
	if len(a.undo.steps) != 0 {
		t.Fatalf("steps = %d, want none under the bound", len(a.undo.steps))
	}
	newer(a)
	wantInput(t, a, "0123456789")
	undo(a)
	wantInput(t, a, "0123456789")
}

func TestHistoryReturnDiscardsStepsMadeSinceTheWalkBegan(t *testing.T) {
	a := historyApp(t, "e1")
	typeRunes(a, "d")
	older(a)
	for i := 0; i < 3; i++ {
		press(a, pasteKey("x"))
	}
	newer(a)
	wantInput(t, a, "d")
	undo(a)
	wantInput(t, a, "")
	undo(a)
	wantInput(t, a, "")
}

func TestHistoryWalkWithOverAHundredSteps(t *testing.T) {
	a := historyApp(t, "e1")
	typeRunes(a, "d")
	older(a)
	for i := 0; i < 101; i++ {
		press(a, pasteKey("x"))
	}
	if len(a.undo.steps) != maxUndoSteps {
		t.Fatalf("steps = %d, want %d", len(a.undo.steps), maxUndoSteps)
	}
	newer(a)
	wantInput(t, a, "d")
	if len(a.undo.steps) != 0 {
		t.Fatalf("steps = %d after the return; the typed step was already discarded and does not come back", len(a.undo.steps))
	}
	undo(a)
	wantInput(t, a, "d")
}

func TestHistoryCtrlCEndsTheWalk(t *testing.T) {
	a := historyApp(t, "e1")
	typeRunes(a, "d")
	older(a)
	press(a, ctrl(tea.KeyCtrlC))
	wantInput(t, a, "")
	if a.walk != nil {
		t.Fatal("the clear did not end the walk")
	}
	undo(a)
	wantInput(t, a, "e1")
	if a.walk != nil {
		t.Fatal("undoing the clear brought the walk back")
	}
	newer(a)
	wantInput(t, a, "e1")
}

func TestHistoryDraftKeepsAnAttachmentAndEntriesCarryNone(t *testing.T) {
	a := undoApp(t)
	a.history.add("review @main.go")
	typeRunes(a, "review @ma")
	answer(a, "ma", entries("main.go"), false, nil)
	tapKey(a, keyOf(tea.KeyTab))
	older(a)
	wantInput(t, a, "review @main.go")
	if v := a.View(); strings.Contains(v, "attached:") {
		t.Fatalf("a recalled entry shows an attachment:\n%s", v)
	}
	if len(a.attached.paths()) != 0 {
		t.Fatalf("recalled entry carries %v", a.attached.paths())
	}
	newer(a)
	if v := a.View(); !strings.Contains(v, "attached: main.go") {
		t.Fatalf("the draft lost its attachment:\n%s", v)
	}
	if got := submittedBy(t, a); len(got) != 1 || len(got[0].Attachments) != 1 {
		t.Fatalf("submitted %+v, want one attachment", got)
	}

	b := undoApp(t)
	b.history.add("review @main.go")
	older(b)
	if got := submittedBy(t, b); len(got) != 1 || len(got[0].Attachments) != 0 {
		t.Fatalf("submitted %+v, want no attachments", got)
	}
}

func TestHistoryWhatIsKept(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "  hello ")
	enterKey(a) // refused locally: not connected
	if a.refusal == "" {
		t.Fatal("expected a refusal")
	}
	a.clearInput()
	typeRunes(a, "  hello ")
	enterKey(a) // the same text twice running
	a.clearInput()
	typeRunes(a, "/help")
	enterKey(a)
	typeRunes(a, "   ")
	enterKey(a) // no character but white space
	a.clearInput()
	typeRunes(a, "hello")
	enterKey(a)
	wantHistory(t, a, "  hello ", "/help", "hello")
}

func TestHistoryAttemptEndsWalkAndDraft(t *testing.T) {
	a := historyApp(t, "e1")
	typeRunes(a, "draft")
	older(a)
	enterKey(a)
	if a.walk != nil {
		t.Fatal("a submission attempt left the walk")
	}
	wantHistory(t, a, "e1")
	newer(a)
	wantInput(t, a, "e1")
}

func TestHistoryAnswerToReasonPromptIsNotKept(t *testing.T) {
	a := offlineApp(t)
	a.terminalCapabilities.Color = false
	a.cl = &client.Client{}
	addTurn(a, "t1", 1, "incomplete", "q", "")
	typeRunes(a, "/override")
	enterKey(a)
	if a.confirm == nil {
		t.Fatal("expected the plain prompt")
	}
	wantHistory(t, a, "/override")
	a.cl = nil
	typeRunes(a, "because")
	enterKey(a)
	wantHistory(t, a, "/override")
}

func TestHistoryKeysOnlyMoveByRowInAPrompt(t *testing.T) {
	a := historyApp(t, "e1")
	a.terminalCapabilities.Color = false
	a.cl = &client.Client{}
	addTurn(a, "t1", 1, "incomplete", "q", "")
	typeRunes(a, "/override")
	enterKey(a)
	if a.confirm == nil {
		t.Fatal("expected the plain prompt")
	}
	typeRunes(a, "why")
	older(a)
	newer(a)
	wantInput(t, a, "why")
	if a.walk != nil {
		t.Fatal("a walk began in a prompt")
	}
}

func TestHistoryProvisionalResendAddsNone(t *testing.T) {
	a := historyApp(t, "e1")
	a.allowProvisional = true
	a.onProvisional(submission{input: "refused"})
	a.resendProvisional(submission{input: "refused"})
	wantHistory(t, a, "e1")
}

func TestHistoryChooserEnterAddsNoneAndKeysAreTheChoosers(t *testing.T) {
	a := historyApp(t, "e1")
	a.cl = &client.Client{}
	typeRunes(a, "text")
	a.conv = &convChooser{loaded: true}
	enterKey(a)
	older(a)
	newer(a)
	wantHistory(t, a, "e1")
	wantInput(t, a, "text")
	if a.walk != nil {
		t.Fatal("the chooser let a walk begin")
	}
}

func TestHistoryDelayedReply(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "hello")
	enterKey(a)
	typeRunes(a, " more")
	older(a)
	wantInput(t, a, "hello")
	a.onSubmit(submitMsg{turnID: "t1", sub: submission{input: "hello"}})
	wantInput(t, a, "")
	undo(a)
	wantInput(t, a, "")
	newer(a)
	wantInput(t, a, "")
	if a.walk != nil {
		t.Fatal("the reply left the walk")
	}
	wantHistory(t, a, "hello")
}

func TestHistoryBounds(t *testing.T) {
	a := offlineApp(t)
	for i := 0; i < 520; i++ {
		a.history.add(strings.Repeat("x", i%7+1) + string(rune('A'+i%26)) + strings.Repeat("y", i))
	}
	if n := len(a.history.entries); n != maxHistoryEntries {
		t.Fatalf("entries = %d, want %d", n, maxHistoryEntries)
	}
	h := &history{}
	chunk := strings.Repeat("é", 100<<10) // 200 KiB of two-byte runes
	for i := 0; i < 8; i++ {
		h.add(chunk + string(rune('a'+i)))
	}
	if h.bytes > maxHistoryBytes || len(h.entries) != 5 {
		t.Fatalf("bytes %d entries %d, want the newest 5 within 1 MiB", h.bytes, len(h.entries))
	}
	if !strings.HasSuffix(h.entries[4], "h") {
		t.Fatal("the newest is not kept last")
	}
	h.add(strings.Repeat("z", maxHistoryBytes+1))
	if len(h.entries) != 5 {
		t.Fatal("a text over 1 MiB was kept, or evicted others")
	}
}

func TestHistoryBelongsToTheProcess(t *testing.T) {
	a := historyApp(t, "e1")
	typeRunes(a, "d")
	older(a)
	cmdNew(a, nil)
	if a.walk != nil {
		t.Fatal("/new left the walk")
	}
	wantHistory(t, a, "e1")
	older(a)
	wantInput(t, a, "e1")
	a.onSwitch(switchMsg{gen: a.gen})
	if a.walk != nil {
		t.Fatal("a switch left the walk")
	}
	wantHistory(t, a, "e1")
}

func TestHistoryReconnectLeavesTheWalk(t *testing.T) {
	a := historyApp(t, "e1")
	typeRunes(a, "d")
	older(a)
	a.reconnect()
	if a.walk == nil {
		t.Fatal("a reconnection ended the walk")
	}
	wantHistory(t, a, "e1")
	wantInput(t, a, "e1")
}

func TestHistoryWritesNothingToDisk(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", home)
	t.Setenv("XDG_DATA_HOME", home)
	a := offlineApp(t)
	typeRunes(a, "secret")
	enterKey(a)
	older(a)
	if es, err := os.ReadDir(home); err != nil || len(es) != 0 {
		t.Fatalf("home holds %v (%v)", es, err)
	}
}

func TestKeyHelpListsHistoryKeys(t *testing.T) {
	var p, n bool
	for _, l := range keyHelp {
		p = p || strings.HasPrefix(l, "Ctrl+P")
		n = n || strings.HasPrefix(l, "Ctrl+N")
	}
	if !p || !n {
		t.Fatal("keyHelp does not list Ctrl+P and Ctrl+N")
	}
}

func TestHistoryEngineRefusedSubmissionIsKept(t *testing.T) {
	a := undoApp(t)
	a.cl = dialApplyEngine(t, &applyEngine{})
	typeRunes(a, "refuse me")
	cmd := enterKey(a)
	if cmd == nil {
		t.Fatalf("Enter sent nothing; refusal %q", a.refusal)
	}
	cmd()
	a.Update(submitMsg{sub: submission{input: "refuse me"}, err: errors.New("engine refused")})
	wantHistory(t, a, "refuse me")
}

func TestHistoryTrailingWhiteSpaceMakesTwoEntries(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "hello")
	enterKey(a)
	a.clearInput()
	typeRunes(a, "hello ")
	enterKey(a)
	wantHistory(t, a, "hello", "hello ")
}

func TestHistoryApplyFormEnterAddsNoneAndUndoStillWorks(t *testing.T) {
	a := colourApplyRig(t, &applyEngine{})
	before := slices.Clone(a.history.entries)
	a.undo.push(a.saveInput())
	a.setInputText("keep", 4)
	selectChoice(t, a, applyChoiceDiscard)
	wantHistory(t, a, before...)
	wantInput(t, a, "keep")
	undo(a)
	wantInput(t, a, "")
}

func TestHistoryDraftEditedWalkAndBack(t *testing.T) {
	a := historyApp(t, "one")
	typeRunes(a, "abc")
	older(a)
	newer(a)
	typeRunes(a, "d")
	older(a)
	newer(a)
	wantInput(t, a, "abcd")
	if got := inputOffset(a.input); got != 4 {
		t.Fatalf("cursor = %d, want 4", got)
	}

	b := undoApp(t)
	b.history.add("one")
	b.history.add("review @main.go")
	typeRunes(b, "review @ma")
	answer(b, "ma", entries("main.go"), false, nil)
	tapKey(b, keyOf(tea.KeyTab))
	typeRunes(b, "d")
	older(b)
	newer(b)
	wantInput(t, b, "review @main.god")
	if v := b.View(); !strings.Contains(v, "attached: main.go") {
		t.Fatalf("the draft lost its file:\n%s", v)
	}
}

func TestHistoryTwoEntriesOlderRecalledEditedUndone(t *testing.T) {
	a := historyApp(t, "e1", "e2")
	older(a)
	older(a)
	wantInput(t, a, "e1")
	typeRunes(a, "X")
	undo(a)
	wantInput(t, a, "e1")
	if a.walk != nil {
		t.Fatal("undo left the walk")
	}
	newer(a)
	wantInput(t, a, "e1")
	older(a)
	wantInput(t, a, "e2")
	newer(a)
	wantInput(t, a, "e1")
	if a.walk != nil {
		t.Fatal("the walk did not end at the draft")
	}
}

func TestHistoryThreeWrappedRows(t *testing.T) {
	long := strings.Repeat("word ", 40)
	a := historyApp(t, "old")
	a.input.SetValue(long)
	a.input.CursorEnd()
	if got := a.input.LineInfo().RowOffset; got != 2 {
		t.Skipf("the text wrapped onto %d rows, want 3", got+1)
	}
	older(a)
	wantInput(t, a, long)
	if got := a.input.LineInfo().RowOffset; got != 1 {
		t.Fatalf("row = %d, want 1", got)
	}
	older(a)
	wantInput(t, a, long)
	if got := a.input.LineInfo().RowOffset; got != 0 {
		t.Fatalf("row = %d, want 0", got)
	}
	older(a)
	wantInput(t, a, "old")
}

func TestHistoryWalkIsRendered(t *testing.T) {
	a := historyApp(t, "first entry text", "second entry text")
	typeRunes(a, "my draft")
	older(a)
	if v := a.View(); !strings.Contains(v, "second entry text") {
		t.Fatalf("the recalled entry is not drawn:\n%s", v)
	}
	newer(a)
	if v := a.View(); !strings.Contains(v, "my draft") {
		t.Fatalf("the draft is not drawn:\n%s", v)
	}
}

func TestHistoryCtrlCOnARecalledEntryThenOlderShowsTheNewest(t *testing.T) {
	a := historyApp(t, "first", "second")
	older(a)
	older(a)
	wantInput(t, a, "first")
	press(a, ctrl(tea.KeyCtrlC))
	wantInput(t, a, "")
	older(a)
	wantInput(t, a, "second")
}

func TestHistoryUndoOfARecallThenOlderShowsTheNewest(t *testing.T) {
	a := historyApp(t, "first", "second")
	typeRunes(a, "draft")
	older(a)
	older(a)
	wantInput(t, a, "first")
	undo(a)
	wantInput(t, a, "draft")
	older(a)
	wantInput(t, a, "second")
}
