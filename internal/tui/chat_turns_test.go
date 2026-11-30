package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// lineIndex is the index of the first line of ls whose stripped text begins with prefix.
func lineIndex(t *testing.T, ls []string, prefix string) int {
	t.Helper()
	for i, l := range ls {
		if strings.HasPrefix(ansi.Strip(l), prefix) {
			return i
		}
	}
	t.Fatalf("no line begins %q:\n%s", prefix, ansi.Strip(strings.Join(ls, "\n")))
	return -1
}

func TestChatDrawsOneBlankRowBeforeEveryPrompt(t *testing.T) {
	a := chatApp(t)
	addTurn(a, "t1", 1, "approved", "first", "one")
	approveBy(a, "t1", "rev")
	addTurn(a, "t2", 2, "approved", "second", "two")
	approveBy(a, "t2", "rev")
	addTurn(a, "t3", 3, "approved", "third", "three")
	approveBy(a, "t3", "rev")
	lines, rows, _, starts := chatRows(a.state, a.chatIn())
	for i, q := range []string{"› first", "› second", "› third"} {
		p := lineIndex(t, lines, q)
		if lines[p-1] != "" || starts[i] != p-1 || rows[p-1].Item != "t"+string('1'+rune(i))+"/blank" {
			t.Errorf("%s: row above is %q, turn starts at %d, want the turn's blank row at %d", q, lines[p-1], starts[i], p-1)
		}
		if i > 0 && lines[p-2] == "" {
			t.Errorf("%s: more than one blank row above the prompt", q)
		}
		if !strings.HasPrefix(ansi.Strip(lines[p+1]), "✓ approved by") {
			t.Errorf("%s: row under the prompt is %q, want the outcome line", q, lines[p+1])
		}
	}
}

func TestChatIncompleteTurnDrawsOutcomeFirstWithoutCandidate(t *testing.T) {
	a := chatApp(t)
	addTurn(a, "t1", 1, "incomplete", "q", "")
	reason := "author_failed:truncated"
	ti := a.state.Turns["t1"]
	ti.TerminalReason = &reason
	a.state.Turns["t1"] = ti
	lines := chatView(a)
	o, r, n := lineIndex(t, lines, "! INCOMPLETE, not approved"), lineIndex(t, lines, "  "+reason), lineIndex(t, lines, "no approved answer")
	if lineIndex(t, lines, "› q")+1 != o || o > r || r > n {
		t.Errorf("order is outcome %d, reason %d, missing answer %d", o, r, n)
	}
}

func TestChatPromptStyle(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
	a := chatApp(t)
	addTurn(a, "t1", 1, "approved", "dimmed", "x")
	addTurn(a, "t2", 2, "approved", strings.Repeat("word ", 40), "y")
	a.state.Turns["t2"] = func() TurnInfo { ti := a.state.Turns["t2"]; ti.ContextFrom = "t2"; return ti }()
	a.state.ContextFrom = "t2"
	lines, _, _, _ := chatRows(a.state, a.chatIn())
	first := lineIndex(t, lines, "› word")
	if got, want := lines[first], promptMark.Render("›")+" "+promptText.Render(strings.TrimPrefix(ansi.Strip(lines[first]), userMark)); got != want {
		t.Errorf("first prompt row %q, want %q", got, want)
	}
	next := lines[first+1]
	if !strings.HasPrefix(next, contentPrefix+"\x1b[1m") || strings.Contains(next, "›") {
		t.Errorf("continuation row %q, want two plain spaces then bold text and no mark", next)
	}
	// t1 is before the trim point, so it is dim and its prompt is not bold.
	if d := lines[lineIndex(t, lines, "› dimmed")]; strings.Contains(d, "\x1b[1m") {
		t.Errorf("a dim turn's prompt is bold: %q", d)
	}
}

func TestChatPromptInPlainModeHoldsNoStyle(t *testing.T) {
	a := chatApp(t)
	a.terminalCapabilities.Color = false
	addTurn(a, "t1", 1, "approved", strings.Repeat("word ", 40), "x")
	for _, l := range chatView(a) {
		if strings.Contains(l, "\x1b") {
			t.Errorf("plain mode wrote an escape sequence: %q", l)
		}
	}
}
