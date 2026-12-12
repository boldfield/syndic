package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// pinGoldenApp is pinApp with n tool calls whose names fit on one row.
func pinGoldenApp(t *testing.T, n int) *App {
	t.Helper()
	a := pinApp(t, 0)
	addTurn(a, "t0", 1, "approved", "first", numbered("ans line", 30)) // an earlier turn that fills the chat
	for i := 0; i < n; i++ {
		a.state = authorCall(a.state, int64(1+2*i), fmt.Sprintf("p%02d", i), fmt.Sprintf("tool%02d", i))
	}
	// a later turn, so that more than the area's rows follow the progress row
	addTurn(a, "t2", 3, "approved", "third", numbered("later line", 12))
	a.chatLaidOut, a.chatKeptValid = false, false
	return a
}

// scrollToProgressRow scrolls up one row at a time until the progress row is the first row
// of the content shown.
func scrollToProgressRow(t *testing.T, a *App) {
	t.Helper()
	pi := progressIdx(t, a.layoutChat())
	for i := 0; i < 200; i++ {
		if a.layoutChat().first <= pi {
			break
		}
		press(a, tea.KeyMsg{Type: tea.KeyUp})
	}
	if l := a.layoutChat(); l.first != pi {
		t.Fatalf("first row shown is %d, want the progress row %d", l.first, pi)
	}
}

func TestPinnedProgressRowGoldenAtTheBottom(t *testing.T) {
	a := pinGoldenApp(t, 30)
	wantPinned(t, a, "bottom")
	v := a.View()
	assertFits(t, "pinned at the bottom", v, 80, 24)
	assertGolden(t, "pinned-progress-bottom-80x24", ansi.Strip(v))
}

func TestPinnedProgressRowGoldenScrolledToTheProgressRow(t *testing.T) {
	a := pinGoldenApp(t, 30)
	scrollToProgressRow(t, a)
	w := window(a)
	if count(w, progressText(t, a)) != 1 || w[0] != progressText(t, a) || w[1] != "  22 earlier tool calls not shown" {
		t.Fatalf("window:\n%s", strings.Join(w, "\n"))
	}
	v := a.View()
	assertFits(t, "progress row first", v, 80, 24)
	assertGolden(t, "pinned-progress-scrolled-80x24", ansi.Strip(v))
}

func TestPinnedProgressRowGoldenPlain(t *testing.T) {
	asciiProfile(t)
	a := pinGoldenApp(t, 30)
	a.terminalCapabilities = TerminalCapabilities{}
	a.chatLaidOut, a.chatKeptValid = false, false
	if !a.plainMode() || a.layout().Rules == 0 {
		t.Fatalf("setup: plain %t, rules %d", a.plainMode(), a.layout().Rules)
	}
	wantPinned(t, a, "plain")
	v := a.View()
	if ansi.Strip(v) != v {
		t.Errorf("plain frame holds escape sequences")
	}
	rows := strings.Split(v, "\n")
	pinned := -1
	for i, r := range rows {
		if strings.Contains(r, "turn in progress") {
			pinned = i
			break
		}
	}
	if pinned < 1 || strings.Trim(rows[pinned-1], "─ ") != "" || !strings.Contains(rows[pinned-1], "─") {
		t.Fatalf("the row above the pinned row (%d) is not the fallback rule:\n%s", pinned, v)
	}
	assertFits(t, "plain pinned", v, 80, 24)
	assertGolden(t, "pinned-progress-plain-80x24", v)
}
