package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// pinApp is a chat at 80x24 (17 rows for the chat) whose turn t1 runs, with n tool calls whose
// names are long enough to wrap onto several rows, after an ended turn.
func pinApp(t *testing.T, n int) *App {
	t.Helper()
	a := chatApp(t)
	a.workDir, a.conversationID, a.convTurns = "/ws", "0123456789abcdef", 2
	if a.answerHeight() != 17 {
		t.Fatalf("answer height = %d, want 17", a.answerHeight())
	}
	addTurn(a, "t0", 1, "approved", "first", "short")
	addTurn(a, "t1", 2, "author_dispatched", "second", "")
	a.state.CurrentTurn = "t1"
	a.state.Attempts["at1"] = AttemptInfo{ID: "at1", TurnID: "t1", Participant: "alice", Phase: "author"}
	for i := 0; i < n; i++ {
		a.state = authorCall(a.state, int64(1+2*i), fmt.Sprintf("p%02d", i), fmt.Sprintf("tool%02d_%s", i, strings.Repeat("x", 120)))
	}
	a.chatLaidOut, a.chatKeptValid = false, false
	return a
}

// progressIdx is the index of the progress row in the content.
func progressIdx(t *testing.T, l chatLayout) int {
	t.Helper()
	for i, r := range l.rows {
		if strings.HasSuffix(r.Item, "/progress") {
			return i
		}
	}
	t.Fatal("no progress row")
	return -1
}

func count(lines []string, s string) int {
	n := 0
	for _, l := range lines {
		if l == s {
			n++
		}
	}
	return n
}

// withoutPin is the window the content gives with nothing pinned, as rendered text.
func withoutPin(a *App) ([]string, string) {
	a.pinOff = true
	defer func() { a.pinOff = false }()
	return window(a), conversationLine(a)
}

func TestNothingPinnedWhenEverythingFits(t *testing.T) { // case 1
	a := pinApp(t, 3)
	a.height = 24
	l := a.layoutChat()
	if l.first != 0 {
		t.Fatalf("content does not fit: first %d", l.first)
	}
	w := window(a)
	p := strings.TrimRight(ansi.Strip(l.lines[progressIdx(t, l)]), " ")
	if count(w, p) != 1 {
		t.Fatalf("progress row drawn %d times:\n%s", count(w, p), strings.Join(w, "\n"))
	}
	off, _ := withoutPin(a)
	if strings.Join(w, "\n") != strings.Join(off, "\n") {
		t.Errorf("window differs from the unpinned one")
	}
}

func TestProgressRowPinnedAtTheBottom(t *testing.T) { // cases 2 and 3
	a := pinApp(t, 20)
	l := a.layoutChat()
	pi := progressIdx(t, l)
	if !l.bottom || pi >= l.first {
		t.Fatalf("setup: bottom %t progress %d first %d", l.bottom, pi, l.first)
	}
	got := window(a)
	off, offInfo := withoutPin(a)
	wantFirst := strings.TrimRight(ansi.Strip(l.lines[pi]), " ")
	if got[0] != wantFirst {
		t.Errorf("first row %q, want the progress row %q", got[0], wantFirst)
	}
	if strings.Join(got[1:], "\n") != strings.Join(off[1:], "\n") {
		t.Errorf("rows after the first differ from the unpinned content:\n%v\n%v", got, off)
	}
	if got[len(got)-1] != strings.TrimRight(ansi.Strip(l.lines[len(l.lines)-1]), " ") {
		t.Errorf("last row %q", got[len(got)-1])
	}
	if conversationLine(a) != offInfo {
		t.Errorf("conversation line %q, unpinned %q", conversationLine(a), offInfo)
	}
	// the pinned row is the content's string, styles included
	if a.View() == "" || !strings.Contains(a.View(), l.lines[pi]) {
		t.Errorf("pinned row is not the content's string")
	}
}

func TestPinnedRowFollowsScrollingUp(t *testing.T) { // cases 4 and 5 (below the window)
	a := pinApp(t, 20)
	l := a.layoutChat()
	pi := progressIdx(t, l)
	a.View()
	prevCovered, _ := withoutPin(a)
	for step := 1; ; step++ {
		press(a, tea.KeyMsg{Type: tea.KeyUp})
		l = a.layoutChat()
		got := window(a)
		off, _ := withoutPin(a)
		strip := func(i int) string { return strings.TrimRight(ansi.Strip(l.lines[i]), " ") }
		switch {
		case l.first > pi:
			if got[0] != strip(pi) || got[1] != off[1] {
				t.Fatalf("step %d: first %q second %q", step, got[0], got[1])
			}
			// the row covered at the step before is now the second row
			if got[1] != prevCovered[0] {
				t.Fatalf("step %d: second row %q, the row covered before was %q", step, got[1], prevCovered[0])
			}
		case l.first == pi:
			// the boundary: the progress row is the window's first row, drawn once
			if count(got, strip(pi)) != 1 || got[0] != strip(pi) || strings.Join(got, "\n") != strings.Join(off, "\n") {
				t.Fatalf("boundary: progress row drawn %d times", count(got, strip(pi)))
			}
		}
		prevCovered = off
		if l.first == pi {
			break
		}
		if step > 100 {
			t.Fatal("never reached the progress row")
		}
	}
	// one row before the boundary the window began one row below the progress row
	press(a, tea.KeyMsg{Type: tea.KeyDown})
	l = a.layoutChat()
	if l.first != pi+1 {
		t.Fatalf("first %d, want %d", l.first, pi+1)
	}
	got := window(a)
	if got[0] != strings.TrimRight(ansi.Strip(l.lines[pi]), " ") || got[1] != strings.TrimRight(ansi.Strip(l.lines[pi+2]), " ") {
		t.Errorf("window one below the progress row: %v", got)
	}
	// the covered row (pi+1) is the row after the progress row
	if off, _ := withoutPin(a); off[0] != strings.TrimRight(ansi.Strip(l.lines[pi+1]), " ") {
		t.Errorf("covered row %q", off[0])
	}
}

func TestNothingPinnedWhenProgressRowIsBelowTheWindow(t *testing.T) { // case 5
	a := pinApp(t, 20)
	addTurn(a, "t0", 1, "approved", "first", numbered("old", 30))
	l := a.layoutChat()
	pi := progressIdx(t, l)
	press(a, tea.KeyMsg{Type: tea.KeyHome})
	l = a.layoutChat()
	if l.first != 0 || pi < a.answerHeight() {
		t.Fatalf("setup: first %d progress %d", l.first, pi)
	}
	got := window(a)
	off, _ := withoutPin(a)
	if strings.Join(got, "\n") != strings.Join(off, "\n") {
		t.Errorf("a row is pinned:\n%v", got)
	}
}

func TestNothingPinnedAfterTheTurnEnds(t *testing.T) { // case 7
	a := pinApp(t, 20)
	l := a.layoutChat()
	pi := progressIdx(t, l)
	if _, ok := pinnedProgressRow(l.rows, l.first, a.answerHeight(), true, false); !ok {
		t.Fatal("setup: the running turn is not pinned")
	}
	progress := strings.TrimRight(ansi.Strip(l.lines[pi]), " ")
	if window(a)[0] != progress {
		t.Fatalf("setup: first row %q, want the progress row %q", window(a)[0], progress)
	}
	addTurn(a, "t1", 2, "approved", "second", "the answer")
	a.state.CurrentTurn = ""
	l = a.layoutChat()
	if i, ok := pinnedProgressRow(l.rows, l.first, a.answerHeight(), true, false); ok {
		t.Fatalf("pinned row %d after the turn ended", i)
	}
	got := window(a)
	if got[0] != strings.TrimRight(ansi.Strip(l.lines[l.first]), " ") {
		t.Errorf("first row %q is not the content's own %q", got[0], ansi.Strip(l.lines[l.first]))
	}
	v := ansi.Strip(a.View())
	for _, bad := range []string{progress, "turn in progress", "tool0", "earlier tool call"} {
		if strings.Contains(v, bad) {
			t.Errorf("%q after the turn ended:\n%s", bad, v)
		}
	}
	if !strings.Contains(v, "the answer") {
		t.Errorf("outcome missing:\n%s", v)
	}
}

func TestDraftTallerThanTheAreaIsNotPinned(t *testing.T) { // case 13
	a := pinApp(t, 0)
	a.SetDraftsEnabled(true)
	a.state.Attempts["at1"] = AttemptInfo{ID: "at1", TurnID: "t1", Participant: "alice", Phase: "author", Status: "complete"}
	a.content.Store("text:at1", numbered("draft line", 40), nil)
	a.chatLaidOut, a.chatKeptValid = false, false
	l := a.layoutChat()
	pi := progressIdx(t, l)
	if len(l.lines) <= a.answerHeight() || pi < len(l.lines)-4 {
		t.Fatalf("setup: %d rows, progress at %d: no draft taller than the area", len(l.lines), pi)
	}
	if !l.bottom || pi < l.first {
		t.Fatalf("setup: bottom %t, progress %d, first %d", l.bottom, pi, l.first)
	}
	if _, ok := pinnedProgressRow(l.rows, l.first, a.answerHeight(), true, false); ok {
		t.Errorf("pinned with the progress row shown (progress %d first %d)", pi, l.first)
	}
	got := window(a)
	text := strings.Join(got, "\n")
	d, p := strings.LastIndex(text, "draft line 39"), strings.LastIndex(text, "turn in progress")
	if d < 0 || p < d {
		t.Errorf("the progress row is not shown after the draft:\n%s", text)
	}
	off, _ := withoutPin(a)
	if text != strings.Join(off, "\n") {
		t.Errorf("window differs from the unpinned one:\n%s", text)
	}
}

func TestPinnedRowConditions(t *testing.T) { // the function's inputs
	rows := []FollowRow{{Item: "t0/blank"}, {Item: "t1/progress"}, {Item: "t1/progress"}, {Item: "t1/x"}}
	for _, c := range []struct {
		first, height   int
		onChat, loading bool
		want            bool
	}{
		{2, 5, true, false, true}, {1, 5, true, false, false}, {0, 5, true, false, false},
		{2, 1, true, false, false}, {2, 2, true, false, true}, {2, 5, false, false, false}, {2, 5, true, true, false},
	} {
		if i, ok := pinnedProgressRow(rows, c.first, c.height, c.onChat, c.loading); ok != c.want || (ok && i != 1) {
			t.Errorf("%+v: got %d %t", c, i, ok)
		}
	}
	if _, ok := pinnedProgressRow(rows[:1], 1, 5, true, false); ok {
		t.Error("pinned without a progress row")
	}
}

func TestPinnedRowTakesTheFramesClock(t *testing.T) { // case 6
	for _, scroll := range []bool{false, true} {
		a := pinApp(t, 20)
		clock := chatNow
		a.now = func() time.Time { return clock }
		first := window(a)[0]
		for i := 0; i < 3; i++ {
			clock = clock.Add(time.Second)
			a.Update(tickMsg{})
			if scroll {
				press(a, tea.KeyMsg{Type: tea.KeyUp})
				press(a, tea.KeyMsg{Type: tea.KeyDown})
			}
			l := a.layoutChat()
			want := strings.TrimRight(ansi.Strip(l.lines[progressIdx(t, l)]), " ")
			got := window(a)[0]
			if got != want {
				t.Fatalf("scroll %t tick %d: pinned %q, content %q", scroll, i, got, want)
			}
			if got == first {
				t.Fatalf("scroll %t tick %d: pinned row did not change: %q", scroll, i, got)
			}
			first = got
		}
	}
}
