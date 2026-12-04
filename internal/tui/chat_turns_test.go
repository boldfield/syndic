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
		// The first turn's first row is blank; every later turn's is the rule between turns.
		above := ""
		if i > 0 {
			above = strings.Repeat("─", a.width)
		}
		if ansi.Strip(lines[p-1]) != above || starts[i] != p-1 || rows[p-1].Item != "t"+string('1'+rune(i))+"/blank" {
			t.Errorf("%s: row above is %q, turn starts at %d, want the turn's first row %q at %d", q, lines[p-1], starts[i], above, p-1)
		}
		if i > 0 && (lines[p-2] == "" || ansi.Strip(lines[p-2]) == above) {
			t.Errorf("%s: more than one row between the turns", q)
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

// promptViewRows returns the rows of the App's rendered view that belong to the
// prompt whose first row begins with first, from its mark row until the outcome
// line, which sits directly under a prompt.
func promptViewRows(t *testing.T, a *App, first string) []string {
	t.Helper()
	lines := strings.Split(a.View(), "\n")
	i := lineIndex(t, lines, first)
	var rows []string
	for _, l := range lines[i:] {
		if s := ansi.Strip(l); s == "" || strings.HasPrefix(s, "✓") {
			break
		}
		rows = append(rows, l)
	}
	return rows
}

func TestChatPromptStyleInRenderedView(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
	const bold, mark = "\x1b[1m", "›"
	a := chatApp(t)
	a.width, a.height = 80, 60
	addTurn(a, "t1", 1, "approved", "dimmed", "x")
	addTurn(a, "t2", 2, "approved", "short", "y")
	three := strings.Repeat("word ", 40)
	addTurn(a, "t3", 3, "approved", three, "z")
	ti := a.state.Turns["t2"]
	ti.ContextFrom = "t2"
	a.state.Turns["t2"] = ti
	a.state.ContextFrom = "t2"

	// One row: the accent mark, then the text in bold.
	one := promptViewRows(t, a, "› short")
	if len(one) != 1 || !strings.Contains(one[0], bold) || !strings.Contains(one[0], "\x1b[38;") {
		t.Errorf("one-row prompt is %q, want an accent mark and bold text", one)
	}
	if got := ansi.Strip(one[0]); !strings.HasPrefix(got, "› short") {
		t.Errorf("one-row prompt reads %q", got)
	}

	// Three rows: bold on every row, the mark on the first only.
	rows := promptViewRows(t, a, "› word")
	if len(rows) != 3 {
		t.Fatalf("prompt drew %d rows, want 3: %q", len(rows), rows)
	}
	for i, r := range rows {
		if !strings.Contains(r, bold) {
			t.Errorf("row %d is not bold: %q", i, r)
		}
		if has := strings.Contains(ansi.Strip(r), mark); has != (i == 0) {
			t.Errorf("row %d: mark present %t, want %t: %q", i, has, i == 0, r)
		}
		if i > 0 && !strings.HasPrefix(r, contentPrefix+bold) {
			t.Errorf("row %d should begin with two plain spaces then bold text: %q", i, r)
		}
	}

	// A dim turn's prompt is not bold.
	for _, r := range promptViewRows(t, a, "› dimmed") {
		if strings.Contains(r, bold) {
			t.Errorf("a dim turn's prompt is bold: %q", r)
		}
	}

	// A selected prompt keeps the selection style, not the unselected one.
	a.openDrawer(1)
	for i := 0; i < 10; i++ {
		a.update(drawerFrameMsg{})
	}
	if sel := a.reviewsDrawer.selectedTurnID(); sel != "t2" {
		t.Fatalf("selected %q, want t2", sel)
	}
	found := false
	for _, l := range strings.Split(a.View(), "\n") {
		if strings.Contains(ansi.Strip(l), "short") {
			found = true
			if strings.Contains(l, promptMark.Render(mark)) || strings.Contains(l, promptText.Render("short")) {
				t.Errorf("selected prompt drawn with the unselected style: %q", l)
			}
			break
		}
	}
	if !found {
		t.Error("the selected prompt is not in the view")
	}
}

func TestChatPromptInRenderedPlainViewHoldsNoStyle(t *testing.T) {
	a := chatApp(t)
	a.terminalCapabilities.Color = false
	a.width, a.height = 80, 60
	addTurn(a, "t1", 1, "approved", strings.Repeat("word ", 40), "x")
	rows := promptViewRows(t, a, "› word")
	if len(rows) != 3 {
		t.Fatalf("prompt drew %d rows, want 3", len(rows))
	}
	for _, r := range rows {
		if strings.Contains(r, "\x1b") {
			t.Errorf("plain mode wrote an escape sequence: %q", r)
		}
	}
}
