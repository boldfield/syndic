package tui

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/boldfield/syndic/internal/wire"
)

const turnDrawn = "›"

func ansiStrip(s string) string { return ansi.Strip(s) }

// chatRig is an App on the chat tab with an engine behind it.
func chatRig(t *testing.T, w, h int) *App {
	t.Helper()
	a := syncRig(t, &applyEngine{}, w, h)
	goTab(t, a, tabChat)
	return a
}

func frameOf(a *App) string { return a.View() }

// endFirstLoad lets the reads of the opened turns settle, for a test that is
// not about the first load and draws the turns it put in the state.
func endFirstLoad(a *App) {
	for _, id := range a.openedTurns() {
		a.settleFirstLoad(id, a.readSeq+1, false)
	}
}

func loadingRows(frame string) int { return strings.Count(frame, "loading conversation:") }

func wantLoading(t *testing.T, a *App, k, n int) {
	t.Helper()
	f := frameOf(a)
	lines := strings.Split(f, "\n")
	want := fmt.Sprintf("loading conversation: %d of %d turns", k, n)
	row := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "loading conversation:") {
			row = i
		}
	}
	if row < 1 || strings.TrimSpace(lines[row]) != want || loadingRows(f) != 1 {
		t.Fatalf("want one row %q:\n%s", want, f)
	}
	// Directly below the conversation line.
	above := row - 1
	if strings.HasPrefix(strings.TrimSpace(ansiStrip(lines[above])), "─") {
		above-- // the rule the chrome draws under the header row
	}
	if !strings.Contains(lines[above], "conversation ") {
		t.Fatalf("the row is not below the conversation line:\n%s", f)
	}
	if strings.Contains(f, turnDrawn) || strings.Contains(f, "record not read") {
		t.Fatalf("a turn is drawn during the first load:\n%s", f)
	}
}

// wantLoadingRow is wantLoading for a frame that also draws a turn submitted since the opening.
func wantLoadingRow(t *testing.T, a *App, k, n int) {
	t.Helper()
	want := fmt.Sprintf("loading conversation: %d of %d turns", k, n)
	f := frameOf(a)
	if strings.Count(f, want) != 1 || loadingRows(f) != 1 || strings.Contains(f, "record not read") {
		t.Fatalf("want one row %q:\n%s", want, f)
	}
}

func wantNoLoading(t *testing.T, a *App) string {
	t.Helper()
	f := frameOf(a)
	if loadingRows(f) != 0 {
		t.Fatalf("a loading row is drawn:\n%s", f)
	}
	return f
}

func drawnTurns(f string) int { return strings.Count(f, turnDrawn) }

// Cases 1 to 3: the row, the count, and the reveal in one frame.
func TestLoadingRowHoldsTurnsBackThenRevealsThem(t *testing.T) {
	a := chatRig(t, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2", "t3")
	for _, id := range []string{"t1", "t2", "t3"} {
		a.inputs[id] = "question-" + id
	}
	wantLoading(t, a, 0, 3)
	landRead(a, "t3", seq["t3"], recordOf(a, "appliable"))
	wantLoading(t, a, 1, 3)
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	wantLoading(t, a, 2, 3)
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	f := wantNoLoading(t, a)
	if drawnTurns(f) != 3 {
		t.Fatalf("want three turns:\n%s", f)
	}
	i1, i2, i3 := strings.Index(f, "question-t1"), strings.Index(f, "question-t2"), strings.Index(f, "question-t3")
	if i1 < 0 || i1 > i2 || i2 > i3 {
		t.Fatalf("the turns are not oldest first:\n%s", f)
	}
	if !a.chatFollow.AtBottom() {
		t.Fatal("the chat is not at its bottom after the reveal")
	}
}

// Case 4: a submit during the load is drawn below the row; the opened turns
// are drawn above it at the end. The request names the conversation.
func TestLoadingRowSubmitDuringLoad(t *testing.T) {
	a := chatRig(t, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2", "t3")
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	a.input.SetValue("next question")
	if _, cmd := a.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil {
		t.Fatal("submit sent nothing")
	}
	var sub submission
	for id, s := range a.submitsOut {
		if s.conv != "convB" {
			t.Fatalf("the request names conversation %q", s.conv)
		}
		sub = submission{id: id, input: "next question", opening: a.opening, openingSet: true}
	}
	conv := "convB"
	sub.conversationID = &conv
	a.Update(submitMsg{sub: sub, turnID: "tnew", conversationID: "convB"})
	f := frameOf(a)
	wantLoadingRow(t, a, 2, 3)
	if strings.Index(f, "loading conversation") > strings.Index(f, "next question") || !strings.Contains(f, "next question") {
		t.Fatalf("the submitted turn is not drawn:\n%s", f)
	}
	landRead(a, "t3", seq["t3"], recordOf(a, "appliable"))
	f = wantNoLoading(t, a)
	if drawnTurns(f) != 4 || strings.Index(f, "next question") < strings.LastIndex(f, "(input not loaded)") {
		t.Fatalf("the opened turns are not above the submitted one:\n%s", f)
	}
}

// A long turn submitted during the load, scrolled before the load ends: the
// reveal leaves the chat at its bottom; the row stays under the conversation
// line while it scrolls.
func TestLoadingRowLongSubmittedTurnScrolled(t *testing.T) {
	a := chatRig(t, 100, 20)
	seq := openHeld(a, "convB", "t1")
	var long []string
	for i := 0; i < 60; i++ {
		long = append(long, fmt.Sprintf("line %d", i))
	}
	text := strings.Join(long, "\n")
	a.inputs = map[string]string{"tnew": text}
	a.Update(submitMsg{sub: submission{id: "s1", input: text, opening: a.opening, openingSet: true}, turnID: "tnew", conversationID: "convB"})
	a.View()
	press(a, tea.KeyMsg{Type: tea.KeyPgUp})
	press(a, tea.KeyMsg{Type: tea.KeyPgUp})
	f := frameOf(a)
	wantLoading(t, a, 0, 1)
	if strings.Contains(f, "line 59") {
		t.Fatalf("the scroll did not move:\n%s", f)
	}
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	f = wantNoLoading(t, a)
	if !strings.Contains(f, "line 59") || !a.chatFollow.AtBottom() {
		t.Fatalf("not at the bottom after the reveal:\n%s", f)
	}
}

// Case 5: a failed read ends the first load with a row for the turn, whether
// no record is cached or one is held from an earlier opening; a later read replaces it.
func TestLoadingRowRecordNotRead(t *testing.T) {
	a := chatRig(t, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2", "t3")
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	failRead(a, "t2", seq["t2"])
	wantLoading(t, a, 2, 3)
	landRead(a, "t3", seq["t3"], recordOf(a, "appliable"))
	f := wantNoLoading(t, a)
	if drawnTurns(f) != 2 || !strings.Contains(f, "turn t2: record not read") {
		t.Fatalf("want two turns and the row:\n%s", f)
	}
	lines := strings.Split(f, "\n")
	idx := -1
	for i, l := range lines {
		if strings.Contains(l, "record not read") {
			idx = i
		}
	}
	if !strings.Contains(strings.Join(lines[:idx], "\n"), turnDrawn) || !strings.Contains(strings.Join(lines[idx:], "\n"), turnDrawn) {
		t.Fatalf("the row is not between the turns:\n%s", f)
	}
	landRead(a, "t2", a.beginReadSeq("t2"), recordOf(a, "appliable"))
	f = wantNoLoading(t, a)
	if drawnTurns(f) != 3 || strings.Contains(f, "record not read") {
		t.Fatalf("the row was not replaced:\n%s", f)
	}
}

func TestLoadingRowCachedRecordDrawnAtReveal(t *testing.T) {
	a := chatRig(t, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	// Reopen: the records are held from the earlier opening.
	seq = openHeld(a, "convB", "t1", "t2")
	wantLoading(t, a, 0, 2)
	failRead(a, "t1", seq["t1"])
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	f := wantNoLoading(t, a)
	if drawnTurns(f) != 2 || strings.Contains(f, "record not read") {
		t.Fatalf("the cached record is not drawn:\n%s", f)
	}
}

// A turn with no entry at all is drawn from the opened-turn order, with a long id shortened.
func TestLoadingRowUnreadIdShortened(t *testing.T) {
	a := chatRig(t, 100, 30)
	long := "0123456789abcdef"
	seq := openHeld(a, "convB", long)
	failRead(a, long, seq[long])
	f := wantNoLoading(t, a)
	if !strings.Contains(f, "turn 01234567: record not read") || strings.Contains(f, long) {
		t.Fatalf("id not shortened:\n%s", f)
	}
}

// Case 6: connection down.
func TestLoadingRowConnectionDown(t *testing.T) {
	a := chatRig(t, 100, 30)
	cl := a.cl
	a.cl = nil
	a.openConversation("convB", []string{"t1", "t2"})
	wantLoading(t, a, 0, 2)
	a.Update(connectedMsg{gen: a.gen, cl: cl, status: wire.StatusReply{}})
	wantLoading(t, a, 0, 2)
	landRead(a, "t1", a.recSync["t1"].began, recordOf(a, "appliable"))
	landRead(a, "t2", a.recSync["t2"].began, recordOf(a, "appliable"))
	if f := wantNoLoading(t, a); drawnTurns(f) != 2 {
		t.Fatalf("want two turns:\n%s", f)
	}
}

// Case 7: after the load, a lost and regained connection hides nothing.
func TestLoadingRowNotAgainAfterReconnect(t *testing.T) {
	a := chatRig(t, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	a.reconnect()
	if f := wantNoLoading(t, a); drawnTurns(f) != 2 {
		t.Fatalf("turns hidden while disconnected:\n%s", f)
	}
	a.Update(connectedMsg{gen: a.gen, cl: dialApplyEngine(t, &applyEngine{}), status: wire.StatusReply{}})
	if f := wantNoLoading(t, a); drawnTurns(f) != 2 {
		t.Fatalf("turns hidden after reconnecting:\n%s", f)
	}
	landRead(a, "t1", a.beginReadSeq("t1"), recordOf(a, "appliable"))
	if f := wantNoLoading(t, a); drawnTurns(f) != 2 {
		t.Fatalf("a later read hid a turn:\n%s", f)
	}
}

// Case 8: /switch during a first load; a late reply for the first conversation changes nothing.
func TestLoadingRowSecondOpening(t *testing.T) {
	a := chatRig(t, 100, 30)
	first := openHeld(a, "convB", "t1", "t2")
	second := openHeld(a, "convC", "u1", "u2", "u3")
	wantLoading(t, a, 0, 3)
	landRead(a, "t1", first["t1"], recordOf(a, "appliable"))
	failRead(a, "t2", first["t2"])
	wantLoading(t, a, 0, 3)
	landRead(a, "u1", second["u1"], recordOf(a, "appliable"))
	wantLoading(t, a, 1, 3)
}

// Case 9: no loading row for a new conversation or an empty one, up or down.
func TestLoadingRowNoneForNewOrEmpty(t *testing.T) {
	for _, down := range []bool{false, true} {
		a := chatRig(t, 100, 30)
		cl := a.cl
		if down {
			a.cl = nil
		}
		a.openConversation("", nil)
		wantNoLoading(t, a)
		a.openConversation("convE", nil)
		wantNoLoading(t, a)
		a.Update(connectedMsg{gen: a.gen, cl: cl, status: wire.StatusReply{}})
		wantNoLoading(t, a)
	}
}

// Case 10: records held from an earlier opening do not end the load.
func TestLoadingRowRecordsAlreadyHeld(t *testing.T) {
	a := chatRig(t, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	seq = openHeld(a, "convB", "t1", "t2")
	wantLoading(t, a, 0, 2)
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	wantNoLoading(t, a)
}

// Case 11: at the narrowest width the chat has (40) the row of a real opening
// is cut at the right and stays one row. It outgrows 40 cells only with a count
// past a million turns, so the opening is given no connection (no read
// is sent); the cut is the View clip every row of chrome has.
func TestLoadingRowOneRowAtNarrowWidth(t *testing.T) {
	// The row is cut by its width alone: a thousand of ten thousand turns
	// read is as long as none of ten million (both are 41 cells), without
	// holding ten million turns in the sets an opening keeps.
	a := chatRig(t, 40, 24)
	a.cl = nil
	ids := make([]string, 10000)
	for i := range ids {
		ids[i] = strconv.Itoa(i)
	}
	a.openConversation("convB", ids)
	for _, id := range ids[:1000] {
		a.settleFirstLoad(id, a.readSeq+1, false)
	}
	f := frameOf(a)
	// The whole row is 41 cells; at 40 the last cell is cut and nothing wraps.
	if strings.Count(f, "loading conv") != 1 || !strings.Contains(f, "\nloading conversation: 1000 of 10000 turn\n") {
		t.Fatalf("the row is not one row cut at the right:\n%s", f)
	}
	for _, l := range strings.Split(f, "\n") {
		if ansi.StringWidth(l) > 40 {
			t.Fatalf("a row is wider than the terminal: %q", l)
		}
	}
}

// Case 12: /new during a first load, the held reply and a reconnect: the late
// replies draw nothing and move nothing.
func TestLoadingRowNewConversationDuringLoad(t *testing.T) {
	for _, reconnect := range []bool{false, true} {
		a := chatRig(t, 100, 30)
		seq := openHeld(a, "convB", "t1", "t2")
		wantLoading(t, a, 0, 2)
		typeRunes(a, "/new")
		press(a, tea.KeyMsg{Type: tea.KeyEnter})
		before := wantNoLoading(t, a)
		first, atBottom := a.layoutChat().first, a.chatFollow.AtBottom()
		if reconnect {
			reconnectApp(t, a)
		}
		landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
		failRead(a, "t2", seq["t2"])
		got := wantNoLoading(t, a)
		if drawnTurns(got) != 0 || strings.Contains(got, "record not read") {
			t.Fatalf("a late reply drew something:\n%s\nbefore:\n%s", got, before)
		}
		if a.layoutChat().first != first || a.chatFollow.AtBottom() != atBottom {
			t.Fatalf("a late reply moved the chat (reconnect %v)", reconnect)
		}
	}
}

// Case 13: /budget typed and answered settles nothing and draws no opened turn.
func TestLoadingRowBudgetReply(t *testing.T) {
	a := chatRig(t, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	a.state.CurrentTurn = "t2"
	typeRunes(a, "/budget")
	cmd := press(a, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("/budget sent nothing")
	}
	runCmd(t, a, cmd)
	// The command reports as today: its budget line is on the message line.
	report := "budget of turn " + shortID("t2") + ": reserved "
	if !strings.HasPrefix(a.refusal, report) {
		t.Fatalf("/budget reported %q, want a line beginning %q", a.refusal, report)
	}
	if f := frameOf(a); !strings.Contains(f, report) {
		t.Fatalf("the budget line is not drawn:\n%s", f)
	}
	wantLoading(t, a, 1, 2)
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	wantNoLoading(t, a)
}

// Deliverable 7: the first submit of a new conversation, which gives it its id, is not an opening.
func TestLoadingRowNotDrawnWhenASubmitGivesTheId(t *testing.T) {
	a := chatRig(t, 100, 30)
	a.openConversation("", nil)
	a.input.SetValue("first")
	a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	var sub submission
	for id := range a.submitsOut {
		sub = submission{id: id, input: "first", opening: a.opening, openingSet: true}
	}
	a.Update(submitMsg{sub: sub, turnID: "t1", conversationID: "convNew"})
	if a.conversationID != "convNew" {
		t.Fatalf("conversation id %q", a.conversationID)
	}
	f := wantNoLoading(t, a)
	if !strings.Contains(f, "first") {
		t.Fatalf("the turn is not drawn:\n%s", f)
	}
}

func TestLoadingRowFrame80x24(t *testing.T) {
	a := chatRig(t, 80, 24)
	asciiProfile(t)
	a.terminalCapabilities.Color = false
	a.workDir = "/work"
	seq := openHeld(a, "convB", "t1", "t2", "t3")
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	assertGolden(t, "loading-row-80x24", frameOf(a))
}

// A click on a review count below the loading row opens the turn drawn there,
// not the turn the unfiltered list has at that index.
func TestLoadingRowReviewCountClickTargetsSubmittedTurn(t *testing.T) {
	a := chatRig(t, 100, 30)
	a.mouseEnabled = true
	openHeld(a, "convB", "t1", "t2")
	addTurn(a, "tnew", 9, "approved", "later question", "later answer")
	a.state.Scope.Turns["tnew"] = true
	a.state.Scope.Order = append(a.state.Scope.Order, "tnew")
	approveBy(a, "tnew", "rev")
	three := 3
	a.reviewCounts["tnew"] = &three
	wantLoadingRow(t, a, 0, 2)
	x, y := where(t, a, "3 reviews")
	click(a, x+1, y)
	if !a.reviewsDrawer.IsOpen() || a.reviewsDrawer.selectedTurnID() != "tnew" {
		t.Fatalf("drawer open %v on %q, want tnew", a.reviewsDrawer.IsOpen(), a.reviewsDrawer.selectedTurnID())
	}
}

// After the reveal, a row for an unread opened turn is a place of its own: the
// review count of the turn below it is still the one clicked.
func TestLoadingRowReviewCountClickAfterUnreadRow(t *testing.T) {
	a := chatRig(t, 100, 30)
	a.mouseEnabled = true
	seq := openHeld(a, "convB", "t1", "t2")
	addTurn(a, "tnew", 9, "approved", "later question", "later answer")
	a.state.Scope.Turns["tnew"] = true
	a.state.Scope.Order = append(a.state.Scope.Order, "tnew")
	approveBy(a, "tnew", "rev")
	three := 3
	a.reviewCounts["tnew"] = &three
	delete(a.state.Turns, "t1")
	failRead(a, "t1", seq["t1"])
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	if f := wantNoLoading(t, a); !strings.Contains(f, "turn t1: record not read") {
		t.Fatalf("no unread row:\n%s", f)
	}
	x, y := where(t, a, "3 reviews")
	click(a, x+1, y)
	if !a.reviewsDrawer.IsOpen() || a.reviewsDrawer.selectedTurnID() != "tnew" {
		t.Fatalf("drawer open %v on %q, want tnew", a.reviewsDrawer.IsOpen(), a.reviewsDrawer.selectedTurnID())
	}
}
