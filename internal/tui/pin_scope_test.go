package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/boldfield/syndic/internal/wire"
)

// The pin's scope (v6 addendum 9, section 4, cases 8 to 12, 14 and 15): where it is never
// drawn, the band, plain mode, small areas, a resize, a switch and the first load.

// runningTurn puts the running turn id with n tool calls whose names wrap onto several rows
// into a's state, as pinApp does.
func runningTurn(a *App, id string, seq int64, n, nameLen int) {
	addTurn(a, id, seq, "author_dispatched", "question "+id, "")
	a.state.CurrentTurn = id
	att := "a" + id
	a.state.Attempts[att] = AttemptInfo{ID: att, TurnID: id, Participant: "alice", Phase: "author"}
	for i := 0; i < n; i++ {
		cid, name, seqn := fmt.Sprintf("%s-p%02d", id, i), fmt.Sprintf("tool%02d_%s", i, strings.Repeat("x", nameLen)), int64(1+2*i)
		a.state = applyEvidence(a.state, id, seqn, wire.EventKindToolCallAccepted, evBody(map[string]any{
			"call_id": cid, "attempt_id": att, "participant": "alice", "name": name, "class": "none"}))
		a.state = applyEvidence(a.state, id, seqn+1, wire.EventKindToolResult, evBody(map[string]any{
			"call_id": cid, "result_id": "r" + cid, "status": "executed", "byte_len": 9, "sha256": sum("out " + cid)}))
	}
	a.chatLaidOut, a.chatKeptValid = false, false
}

func stripTrim(s string) string { return strings.TrimRight(ansi.Strip(s), " ") }

// progressText is the progress row of the running turn as the content draws it.
func progressText(t *testing.T, a *App) string {
	t.Helper()
	l := a.layoutChat()
	return stripTrim(l.lines[progressIdx(t, l)])
}

// wantPinned fails unless the first row of the chat's area is the progress row and the
// progress row is above the area.
func wantPinned(t *testing.T, a *App, what string) {
	t.Helper()
	l := a.layoutChat()
	if i, ok := pinnedProgressRow(l.rows, l.first, a.answerHeight(), true); !ok {
		t.Fatalf("%s: not pinned (first %d, height %d)", what, l.first, a.answerHeight())
	} else if got := window(a)[0]; got != stripTrim(l.lines[i]) {
		t.Fatalf("%s: first row %q, want the progress row %q", what, got, stripTrim(l.lines[i]))
	}
}

// wantNoProgressOnScreen fails when the frame holds the progress row.
func wantNoProgressOnScreen(t *testing.T, frame, what string) {
	t.Helper()
	if v := ansi.Strip(frame); strings.Contains(v, "turn in progress") {
		t.Fatalf("%s: the frame holds the progress row:\n%s", what, v)
	}
}

func TestNoPinOffTheChatsOwnTab(t *testing.T) { // case 10
	base := func() *App {
		a := pinApp(t, 20)
		wantPinned(t, a, "setup")
		return a
	}
	a := base()
	a.conv = &convChooser{sel: -1}
	wantNoProgressOnScreen(t, a.View(), "conversation list")

	a = base()
	a.panel = []string{"help line"}
	wantNoProgressOnScreen(t, a.View(), "panel")

	for name, tb := range map[string]tab{"transcript": tabTranscript, "participants": tabParticipants, "changes": tabChanges} {
		a = base()
		a.tab = tb
		wantNoProgressOnScreen(t, a.View(), name+" tab")
	}
}

func TestPinnedRowIsAChatRowOnTheBand(t *testing.T) { // case 11, band on
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(prev)
	a := pinApp(t, 0)
	runningTurn(a, "t1", 2, 20, 300)
	if !a.bandOn() || a.layout().Rules != 0 {
		t.Fatalf("setup: band %t, rules %d", a.bandOn(), a.layout().Rules)
	}
	wantPinned(t, a, "band")
	rows := strings.Split(a.View(), "\n")
	bg := chromeBackground()
	if bg == "" || !strings.Contains(rows[1], bg) {
		t.Fatalf("the conversation line has no chrome background: %q", rows[1])
	}
	if strings.Contains(rows[2], bg) {
		t.Errorf("the pinned row carries the chrome background: %q", rows[2])
	}
	l := a.layoutChat()
	if want := ansi.Truncate(l.lines[progressIdx(t, l)], a.width, ""); rows[2] != want {
		t.Errorf("pinned row %q is not the content's string %q", rows[2], want)
	}
	if strings.HasPrefix(ansi.Strip(rows[2]), " ") {
		t.Errorf("the pinned row does not begin in column 0: %q", ansi.Strip(rows[2]))
	}
}

func TestPinnedRowIsBelowTheFallbackRule(t *testing.T) { // case 11, 16 colours
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI)
	defer lipgloss.SetColorProfile(prev)
	a := pinApp(t, 20)
	if a.bandOn() || a.layout().Rules == 0 {
		t.Fatalf("setup: band %t, rules %d", a.bandOn(), a.layout().Rules)
	}
	wantPinned(t, a, "16 colours")
	rows := strings.Split(a.View(), "\n")
	if !strings.Contains(rows[2], "─") || strings.Contains(ansi.Strip(rows[2]), "progress") {
		t.Fatalf("row 2 is not the fallback rule: %q", rows[2])
	}
	if got, want := stripTrim(rows[3]), progressText(t, a); got != want {
		t.Errorf("row below the rule %q, want the progress row %q", got, want)
	}
	if strings.HasPrefix(ansi.Strip(rows[3]), " ") {
		t.Errorf("the pinned row does not begin in column 0")
	}
}

func TestPinnedRowInPlainModeAndTermDumb(t *testing.T) { // case 12
	for _, dumb := range []bool{false, true} {
		asciiProfile(t)
		a := pinApp(t, 20)
		a.terminalCapabilities = TerminalCapabilities{Dumb: dumb}
		a.chatLaidOut, a.chatKeptValid = false, false
		if !a.plainMode() {
			t.Fatal("setup: not plain")
		}
		wantPinned(t, a, fmt.Sprintf("dumb %t", dumb))
		want := progressLine(a.state, "t1", a.now(), true)
		f := a.View()
		if got := window(a)[0]; got != want {
			t.Errorf("dumb %t: pinned row %q, want the plain form %q", dumb, got, want)
		}
		if dumb && strings.Contains(f, "\x1b") {
			t.Errorf("the frame holds an escape sequence: %q", f)
		}
	}
}

func TestPinnedRowAcrossAreaSizes(t *testing.T) { // case 14
	// The layout keeps at least four rows for the chat at 80 columns, so the one- and
	// two-row areas of a very small terminal are made with chatHeight, which the view and
	// the layout both read.
	heightFor := func(a *App, rows int) {
		t.Helper()
		a.chatHeight = rows
		a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		if a.answerHeight() != rows {
			t.Fatalf("answer height %d, want %d", a.answerHeight(), rows)
		}
	}
	a := pinApp(t, 20)
	heightFor(a, 5)
	l := a.layoutChat()
	if !l.bottom || len(l.lines)-progressIdx(t, l) < 11 {
		t.Fatalf("setup: bottom %t, %d rows after the progress row", l.bottom, len(l.lines)-progressIdx(t, l)-1)
	}
	wantPinned(t, a, "five rows")
	w := window(a)
	for i := 1; i < 5; i++ {
		if want := stripTrim(l.lines[len(l.lines)-5+i]); w[i] != want {
			t.Errorf("row %d %q, want the content's %q", i, w[i], want)
		}
	}

	// two rows: the pinned row and the content's last row, also after End from above
	heightFor(a, 2)
	for _, scrollFirst := range []bool{false, true} {
		if scrollFirst {
			press(a, tea.KeyMsg{Type: tea.KeyHome})
			press(a, tea.KeyMsg{Type: tea.KeyEnd})
		}
		l = a.layoutChat()
		wantPinned(t, a, "two rows")
		w = window(a)
		if want := stripTrim(l.lines[len(l.lines)-1]); !l.bottom || w[1] != want {
			t.Errorf("scrollFirst %t: second row %q (bottom %t), want the last row %q", scrollFirst, w[1], l.bottom, want)
		}
	}

	// a resize from two rows to one takes the pin away, and back gives it again
	heightFor(a, 1)
	l = a.layoutChat()
	if _, ok := pinnedProgressRow(l.rows, l.first, a.answerHeight(), true); ok {
		t.Fatal("pinned in a one-row area")
	}
	if got := window(a)[0]; got != stripTrim(l.lines[len(l.lines)-1]) {
		t.Errorf("one row shows %q, want the content's last row", got)
	}
	heightFor(a, 2)
	wantPinned(t, a, "back to two rows")

	// one row: every row of the content can be shown, at every scroll position
	heightFor(a, 1)
	press(a, tea.KeyMsg{Type: tea.KeyHome})
	shown := map[int]bool{}
	for step := 0; step < len(a.layoutChat().lines)+5; step++ {
		l = a.layoutChat()
		if _, ok := pinnedProgressRow(l.rows, l.first, a.answerHeight(), true); ok {
			t.Fatalf("pinned in a one-row area at row %d", l.first)
		}
		if got := window(a)[0]; got != stripTrim(l.lines[l.first]) {
			t.Fatalf("row %d: shows %q, want the content's %q", l.first, got, stripTrim(l.lines[l.first]))
		}
		shown[l.first] = true
		press(a, tea.KeyMsg{Type: tea.KeyDown})
	}
	for i := range a.layoutChat().lines {
		if !shown[i] {
			t.Errorf("row %d of the content was never shown", i)
		}
	}
	press(a, tea.KeyMsg{Type: tea.KeyEnd})
	wantLastRow(t, a, "End in a one-row area")
}

type anchorMark struct {
	item string
	char int
}

func TestPinnedAnchorRowAcrossAResize(t *testing.T) { // case 15
	a := pinApp(t, 0)
	// longer names, so that the content is tall at both widths
	runningTurn(a, "t1", 2, 20, 300)
	pressN(a, tea.KeyUp, 8)
	var first anchorMark
	check := func(what string) {
		t.Helper()
		l := a.layoutChat()
		pi := progressIdx(t, l)
		if l.bottom || l.first <= pi || l.first+a.answerHeight() >= len(l.lines) {
			t.Fatalf("%s: the anchor is at the bottom or not below the progress row (first %d, progress %d, rows %d)", what, l.first, pi, len(l.lines))
		}
		f := a.chatFollow
		if r := l.rows[l.first]; r.Item != f.anchor.item || f.anchor.char < r.Char || f.anchor.char >= max(r.End, r.Char+1) {
			t.Fatalf("%s: the first row of the layout %+v does not hold the anchor %+v", what, r, f.anchor)
		}
		w := window(a)
		if w[0] != stripTrim(l.lines[pi]) || w[1] != stripTrim(l.lines[l.first+1]) {
			t.Fatalf("%s: first %q, second %q; want the pinned row then the row after the anchor's %q", what, w[0], w[1], stripTrim(l.lines[l.first+1]))
		}
		if first == (anchorMark{}) {
			first = anchorMark{f.anchor.item, f.anchor.char}
		} else if got := (anchorMark{f.anchor.item, f.anchor.char}); got != first {
			t.Fatalf("%s: the anchor moved to %+v from %+v", what, got, first)
		}
	}
	check("80 columns")
	for _, width := range []int{100, 80} {
		a.Update(tea.WindowSizeMsg{Width: width, Height: 24})
		check(fmt.Sprintf("%d columns", width))
	}
	l := a.layoutChat()
	anchorRow := stripTrim(l.lines[l.first])
	press(a, tea.KeyMsg{Type: tea.KeyUp})
	if w := window(a); w[1] != anchorRow {
		t.Errorf("scrolling up one row shows %q second, want the anchor's row %q", w[1], anchorRow)
	}
}

func TestSwitchEndsThePinAndSwitchingBackPinsAgain(t *testing.T) { // case 8
	for _, tools := range []int{20, 1} {
		a := chatRig(t, 80, 24)
		a.workDir = "/ws"
		addTurn(a, "t0", 1, "approved", "first", "short")
		runningTurn(a, "t1", 2, tools, 300)
		a.Update(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: "convA", Turns: []wire.ConversationTurnSummary{{ID: "t0", State: "approved"}, {ID: "t1", State: "author_dispatched"}}}})
		endFirstLoad(a)
		wantAbove := tools == 20
		if l := a.layoutChat(); wantAbove {
			wantPinned(t, a, "before the switch")
		} else if _, ok := pinnedProgressRow(l.rows, l.first, a.answerHeight(), true); ok {
			t.Fatal("pinned with the progress row shown")
		}
		a.Update(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: "convB"}})
		wantNoProgressOnScreen(t, a.View(), "after the switch")
		if l := a.layoutChat(); func() bool { _, ok := pinnedProgressRow(l.rows, l.first, a.answerHeight(), true); return ok }() {
			t.Fatal("pinned in the other conversation")
		}
		a.Update(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: "convA", Turns: []wire.ConversationTurnSummary{{ID: "t0", State: "approved"}, {ID: "t1", State: "author_dispatched"}}}})
		wantNoProgressOnScreen(t, a.View(), "switching back, during the first load")
		endFirstLoad(a)
		l := a.layoutChat()
		_, ok := pinnedProgressRow(l.rows, l.first, a.answerHeight(), true)
		if ok != wantAbove {
			t.Fatalf("tools %d: after switching back pinned %t, want %t", tools, ok, wantAbove)
		}
		if ok {
			wantPinned(t, a, "after switching back")
		}
	}
}

func TestNoPinDuringTheFirstLoadOfAnOpenedRunningTurn(t *testing.T) { // case 9
	a := chatRig(t, 80, 24)
	a.workDir = "/ws"
	runningTurn(a, "t1", 2, 20, 120)
	seq := openHeld(a, "convA", "t1")
	wantLoading(t, a, 0, 1)
	wantNoProgressOnScreen(t, a.View(), "first frame")
	a.Update(tickMsg{})
	wantNoProgressOnScreen(t, a.View(), "after a tick")
	if l := a.layoutChat(); func() bool { _, ok := pinnedProgressRow(l.rows, l.first, a.answerHeight(), true); return ok }() {
		t.Fatal("pinned during the first load")
	}
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	wantNoLoading(t, a)
}

func TestTurnSubmittedDuringTheFirstLoadIsPinned(t *testing.T) { // case 9, second fixture
	a := chatRig(t, 80, 24)
	a.workDir = "/ws"
	openHeld(a, "convB", "t1", "t2")
	a.input.SetValue("next question")
	if _, cmd := a.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil {
		t.Fatal("submit sent nothing")
	}
	var sub submission
	for id := range a.submitsOut {
		sub = submission{id: id, input: "next question", opening: a.opening, openingSet: true}
	}
	conv := "convB"
	sub.conversationID = &conv
	a.Update(submitMsg{sub: sub, turnID: "tnew", conversationID: "convB"})
	runningTurn(a, "tnew", 5, 20, 300)
	if f := a.View(); !a.firstLoadInProgress() || loadingRows(f) != 1 {
		t.Fatalf("setup: the first load is not in progress:\n%s", f)
	}
	l := a.layoutChat()
	if progressIdx(t, l) >= l.first {
		t.Fatalf("setup: the progress row is not above the area (first %d)\n%s", l.first, a.View())
	}
	if _, ok := pinnedProgressRow(l.rows, l.first, a.answerHeight(), true); !ok {
		t.Fatalf("not pinned (first %d, height %d)", l.first, a.answerHeight())
	}
	rows := strings.Split(ansi.Strip(a.View()), "\n")
	if !strings.Contains(rows[2], "loading conversation") || stripTrim(rows[3]) != progressText(t, a) {
		t.Errorf("the pinned row is not directly below the loading row:\n%s", strings.Join(rows[:5], "\n"))
	}
}
