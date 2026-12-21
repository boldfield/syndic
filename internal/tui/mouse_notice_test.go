package tui

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

// noticeCountLine is a refusal line that holds the text of a review count.
const noticeCountLine = `duplicate participant ID: "author · 2 reviews"`

// clickIn clicks the cells of sub on the first screen row that holds in.
func clickIn(t *testing.T, a *App, in, sub string) {
	t.Helper()
	for y, r := range screen(a) {
		if !strings.Contains(r, in) {
			continue
		}
		x := cellOf(r, sub)
		if x < 0 {
			t.Fatalf("%q is not on the row %q", sub, r)
		}
		click(a, x+1, y)
		return
	}
	t.Fatalf("no screen row holds %q:\n%s", in, strings.Join(screen(a), "\n"))
}

// noticeRig is the reload rig at 100x40 with colour and the mouse on, whose
// engine refuses /reload with noticeCountLine.
func noticeRig(t *testing.T) *reloadRig {
	t.Helper()
	r := newReloadRig(t)
	r.app.terminalCapabilities = TerminalCapabilities{Color: true}
	r.app.mouseEnabled = true
	r.eng.set(func(e *reloadEngine) {
		e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: []string{noticeCountLine}}
	})
	r.connect()
	return r
}

func addCountedTurn(a *App, id string, seq int64, count int) {
	addTurn(a, id, seq, "approved", "question "+id, "answer "+id)
	approveBy(a, id, "rev")
	a.reviewCounts[id] = &count
}

// assertNoticeIsNoButton clicks the notice's count text, then the real count of
// the turn whose outcome line holds realLine, and checks only the second opens
// the drawer, on the turn numbered turn.
func assertNoticeIsNoButton(t *testing.T, a *App, realLine, realLabel string, turn int) {
	t.Helper()
	if !strings.Contains(strings.Join(screen(a), "\n"), noticeCountLine) {
		t.Fatalf("the refusal line is not shown:\n%s", a.View())
	}
	clickIn(t, a, noticeCountLine, "2 reviews")
	if a.reviewsDrawer.IsOpen() || a.reviewsDrawer.Visible() {
		t.Fatalf("a click on the notice's count text opened the drawer:\n%s", a.View())
	}
	clickIn(t, a, realLine, realLabel)
	settle(t, a)
	if !a.reviewsDrawer.IsOpen() || !hasHeader(a, turn) {
		t.Fatalf("a click on the outcome line's count did not open turn %d:\n%s", turn, a.View())
	}
	a.reviewsDrawer.ForceClose()
	a.syncDrawerWant()
}

func TestMouseNoticeInsideATurnIsNotTheTurnsReviewCount(t *testing.T) {
	r := noticeRig(t)
	a := r.app
	addCountedTurn(a, "t1", 1, 2)
	delete(a.content.data, "candidate:cand-t1") // the candidate's content is still loading
	a.chatLaidOut, a.chatKeptValid = false, false
	r.dispatch("/reload")
	a.Update(contentMsg{ref: "candidate:cand-t1", data: "loaded answer"})
	wantBodyOrder(t, chatBody(a), "question t1", "approved by", reloadRefusedHeadline, noticeCountLine, "loaded answer")
	l := a.layoutChat()
	inside := false
	for i, row := range l.rows {
		if strings.HasPrefix(row.Item, noticeItemPrefix) && l.starts[0] <= i && i < l.ends[0] {
			inside = true
		}
	}
	if !inside {
		t.Fatal("the notice does not stand inside the turn's extent")
	}
	assertNoticeIsNoButton(t, a, "approved by", "2 reviews", 1)
}

func TestMouseNoticeBetweenTurnsIsNotAReviewCount(t *testing.T) {
	r := noticeRig(t)
	a := r.app
	addCountedTurn(a, "t1", 1, 2)
	r.dispatch("/reload")
	addCountedTurn(a, "t2", 2, 3)
	wantBodyOrder(t, chatBody(a), "question t1", noticeCountLine, "question t2")
	assertNoticeIsNoButton(t, a, "approved by", "2 reviews", 1)
	clickIn(t, a, "· 3 reviews", "3 reviews")
	settle(t, a)
	if !hasHeader(a, 2) {
		t.Fatalf("turn 2's count did not open turn 2:\n%s", a.View())
	}
}

func TestMouseNoticeAfterTheLastTurnIsNotAReviewCount(t *testing.T) {
	r := noticeRig(t)
	a := r.app
	addCountedTurn(a, "t1", 1, 2)
	r.dispatch("/reload")
	assertNoticeIsNoButton(t, a, "approved by", "2 reviews", 1)
}

func TestMouseNoticeIsNotAReviewCountAfterResize(t *testing.T) {
	r := noticeRig(t)
	a := r.app
	addCountedTurn(a, "t1", 1, 2)
	delete(a.content.data, "candidate:cand-t1")
	a.chatLaidOut, a.chatKeptValid = false, false
	r.dispatch("/reload")
	a.Update(contentMsg{ref: "candidate:cand-t1", data: "loaded answer"})
	for _, size := range [][2]int{{80, 40}, {100, 40}} {
		a.Update(resizeMsg(size[0], size[1]))
		assertNoticeIsNoButton(t, a, "approved by", "2 reviews", 1)
	}
}

// An answer's own text holding the count's words is not a button either.
func TestMouseAnswerTextHoldingTheCountIsNotAButton(t *testing.T) {
	a := mouseApp(t)
	addTurn(a, "t4", 4, "approved", "question t4", "see author · 2 reviews here")
	approveBy(a, "t4", "rev")
	two := 2
	a.reviewCounts["t4"] = &two
	clickIn(t, a, "see author", "2 reviews")
	if a.reviewsDrawer.IsOpen() {
		t.Fatalf("a click on answer text opened the drawer:\n%s", a.View())
	}
}
