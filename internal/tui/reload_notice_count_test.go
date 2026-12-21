package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// Round 8: the "N earlier" count on the conversation line counts a turn as
// earlier when every row of the turn is above the view (v6 section 1, "Scroll
// position"; v6 addendum 1 section 3). The rows of an engine notice drawn after
// a turn, between it and the next or after the last, are no turn's: a view
// wholly inside the notice has the turn above it. The notice's rows stay in the
// total the percentage is taken over. These tests draw the chat through
// App.Update and App.View on the fake engine at 100 by 40, and none sleeps.

// scrollInfo is the scroll position at the right of the conversation line, the
// first line of the chat tab below the tab bar: "N earlier · P%".
func scrollInfo(t *testing.T, a *App) string {
	t.Helper()
	lines := strings.Split(a.View(), "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "[") && i+1 < len(lines) {
			if info := scrollInfoRE.FindString(lines[i+1]); info != "" {
				return strings.TrimSpace(info)
			}
			t.Fatalf("the conversation line %q states no scroll position:\n%s", lines[i+1], a.View())
		}
	}
	t.Fatalf("no conversation line:\n%s", a.View())
	return ""
}

// shortWorkspace names the workspace by a short path, so that the conversation
// line has room for the scroll position at 100 columns (withScrollInfo).
func (r *reloadRig) shortWorkspace() {
	r.t.Helper()
	r.app.workDir = "/ws"
	r.app.chatLaidOut, r.app.chatKeptValid = false, false
}

// wantViewInside checks the premise of a case: every row the view shows is a
// row of the item given, and no row of any other.
func wantViewInside(t *testing.T, a *App, item string) {
	t.Helper()
	l := a.layoutChat()
	h := a.answerHeight()
	if l.first+h > len(l.rows) {
		t.Fatalf("the view at %d of %d rows is not full", l.first, len(l.rows))
	}
	for i := l.first; i < l.first+h; i++ {
		if l.rows[i].Item != item {
			t.Fatalf("row %d of the view is %s, not %s:\n%s", i, l.rows[i].Item, item, a.View())
		}
	}
}

// A completed turn, then /reload refused with 64 lines. The notice is longer
// than the view, so the view at the bottom holds no row of the turn, which is
// wholly above it: the line reads "1 earlier", at 100%.
func TestReloadRefusalAfterATurnCountsTheTurnAsEarlier(t *testing.T) {
	r := newReloadRig(t)
	r.shortWorkspace()
	r.refuseWith(refusalLines(64))
	r.connect()
	addTurn(r.app, "t1", 1, "approved", "the question", "the answer")
	if got := scrollInfo(t, r.app); got != "0 earlier · 100%" {
		t.Fatalf("before the refusal the line reads %q, want %q", got, "0 earlier · 100%")
	}
	r.dispatch("/reload")
	if v := r.app.View(); !strings.Contains(v, "refusal 00:") {
		t.Fatalf("the refusal is not shown:\n%s", v)
	}
	wantViewInside(t, r.app, "notice/1")
	if got := scrollInfo(t, r.app); got != "1 earlier · 100%" {
		t.Fatalf("the line reads %q, want %q:\n%s", got, "1 earlier · 100%", r.app.View())
	}
}

// A completed turn, the 64-line refusal, then another completed turn. Home and
// then Down ten times put the view wholly inside the notice, the first turn
// above it and the second below: the line reads "1 earlier", and the notice's
// rows count in the percentage.
func TestReloadRefusalBetweenTurnsCountsTheTurnAboveAsEarlier(t *testing.T) {
	r := newReloadRig(t)
	r.shortWorkspace()
	r.refuseWith(refusalLines(64))
	r.connect()
	addTurn(r.app, "t1", 1, "approved", "first question", "first answer")
	r.dispatch("/reload")
	addTurn(r.app, "t2", 2, "approved", "second question", "second answer")
	wantBodyOrder(t, chatBody(r.app), "first answer", reloadRefusedHeadline, "refusal 63", "refusal 00", "second answer")

	pressN(r.app, tea.KeyHome, 1)
	if got := scrollInfo(t, r.app); got != "0 earlier · 0%" {
		t.Fatalf("at the top the line reads %q, want %q:\n%s", got, "0 earlier · 0%", r.app.View())
	}
	pressN(r.app, tea.KeyDown, 10)
	wantViewInside(t, r.app, "notice/1")
	if got := scrollInfo(t, r.app); got != "1 earlier · 25%" {
		t.Fatalf("inside the notice the line reads %q, want %q:\n%s", got, "1 earlier · 25%", r.app.View())
	}
	// Once the view reaches the second turn, the line still counts one turn earlier.
	pressN(r.app, tea.KeyEnd, 1)
	if got := scrollInfo(t, r.app); got != "1 earlier · 100%" {
		t.Fatalf("at the bottom the line reads %q, want %q:\n%s", got, "1 earlier · 100%", r.app.View())
	}
}
