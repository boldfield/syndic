package tui

import (
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func ruleOf(width int) string { return strings.Repeat("─", width) }

// ruleApp is a chat of three turns at the given width and a tall height.
func ruleApp(t *testing.T, width int) *App {
	t.Helper()
	a := chatApp(t)
	a.width, a.height = width, 60
	for i, n := range []string{"one", "two", "three"} {
		id := "t" + string(rune('1'+i))
		addTurn(a, id, int64(i+1), "approved", "q "+n, "answer "+n)
		approveBy(a, id, "rev")
	}
	return a
}

func TestChatRuleRowsBeforeEveryTurnAfterTheFirst(t *testing.T) {
	a := ruleApp(t, 80)
	rows := plainChat(a)
	if rows[0] != "" {
		t.Fatalf("first row %q, want blank", rows[0])
	}
	n := 0
	for i, r := range rows {
		if r == ruleOf(80) {
			n++
			if !strings.HasPrefix(rows[i+1], "› q ") {
				t.Errorf("rule row %d is not before a prompt: %q", i, rows[i+1])
			}
		}
	}
	if n != 2 {
		t.Fatalf("%d rule rows, want 2: %q", n, rows)
	}
	for _, q := range []string{"› q one", "› q two", "› q three"} {
		p := rowIndex(t, rows, 0, q)
		at := wantOrder(t, q, rows[p:], q, "✓ approved by")
		if at[1] != 1 {
			t.Errorf("%s: a row lies between prompt and outcome", q)
		}
	}
	// Nothing sits between an outcome and its answer.
	for _, n := range []string{"one", "two", "three"} {
		p := rowIndex(t, rows, 0, "› q "+n)
		at := wantOrder(t, n, rows[p:], "› q "+n, "✓ approved by", "  answer "+n)
		if at[2]-at[1] != 1 {
			t.Errorf("turn %s: %d rows between outcome and answer", n, at[2]-at[1]-1)
		}
	}
	// Scrolled so the second turn is first on screen, its first row is a rule.
	_, frows, _, starts := chatRows(a.state, a.chatIn())
	if !strings.HasSuffix(frows[starts[1]].Item, "/blank") {
		t.Fatalf("second turn's first item is %q", frows[starts[1]].Item)
	}
	a2 := chatFollowApp(t)
	addTurn(a2, "t1", 1, "approved", "first", numbered("ans", 20))
	addTurn(a2, "t2", 2, "approved", "second", numbered("more", 20))
	_, r2, _, st2 := chatRows(a2.state, a2.chatIn())
	chatScrollTo(a2, st2[1])
	if w := window(a2); w[0] != ruleOf(80) || w[1] != "› second" {
		t.Fatalf("first rows shown %q", w[:2])
	}
	_ = r2
}

func TestChatRuleRowWidthColourAndMode(t *testing.T) {
	prev := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	lipgloss.SetColorProfile(termenv.TrueColor)
	for _, w := range []int{80, 190} {
		a := ruleApp(t, w)
		lines, _, _, starts := chatRows(a.state, a.chatIn())
		got := lines[starts[1]]
		if ansi.Strip(got) != ruleOf(w) || lipgloss.Width(got) != w {
			t.Fatalf("width %d: rule row %q", w, got)
		}
		if got != ruleStyle.Render(ruleOf(w)) || !strings.Contains(got, "\x1b[") {
			t.Fatalf("width %d: rule row is not in the rule colour: %q", w, got)
		}
		if lines[starts[0]] != "" {
			t.Fatalf("first turn's row %q", lines[starts[0]])
		}
	}
	// Plain: no escape sequence.
	a := ruleApp(t, 80)
	a.terminalCapabilities = TerminalCapabilities{AltScreen: true}
	lines, _, _, starts := chatRows(a.state, a.chatIn())
	if lines[starts[1]] != ruleOf(80) {
		t.Fatalf("plain rule row %q", lines[starts[1]])
	}
	// TERM=dumb.
	a.terminalCapabilities = TerminalCapabilities{Dumb: true}
	lines, _, _, starts = chatRows(a.state, a.chatIn())
	if lines[starts[1]] != strings.Repeat("-", 80) {
		t.Fatalf("dumb rule row %q", lines[starts[1]])
	}
	ApplyTerminalCapabilities(a.terminalCapabilities)
	if strings.Contains(a.View(), "\x1b") {
		t.Fatal("dumb frame holds an escape sequence")
	}
	if ruleRow(0, false, false) != "" {
		t.Fatal("rule row with no width is not blank")
	}
}

func TestChatRuleRowsBeginAtColumnZeroAnswersDoNot(t *testing.T) {
	table := "| a |\n|---|\n" + strings.Repeat("| x |\n", 12)
	hostile := "text\n\n---\n\n" + strings.Repeat("─", 40) + "\n\n```\n" + strings.Repeat("─", 90) + "\n```\n\n" + table
	// 40 columns is a width where the fenced block's own indentation is removed.
	for _, width := range []int{80, 40} {
		a := chatApp(t)
		a.width, a.height = width, 120
		addTurn(a, "t1", 1, "approved", "first", hostile)
		addTurn(a, "t2", 2, "approved", "second", hostile)
		lines, rows, _, starts := chatRows(a.state, a.chatIn())
		answer := 0
		for i, l := range lines {
			p := ansi.Strip(l)
			if i == starts[0] || i == starts[1] {
				if (i == starts[1]) != (p == ruleOf(width)) || (i == starts[0] && p != "") {
					t.Errorf("width %d: turn's first row %d is %q", width, i, p)
				}
				if !strings.HasSuffix(rows[i].Item, "/blank") {
					t.Errorf("width %d: row %d is %q", width, i, rows[i].Item)
				}
				continue
			}
			if strings.HasPrefix(p, "›") || strings.HasPrefix(p, "✓") || strings.TrimSpace(p) == "" {
				continue
			}
			answer++
			if !strings.HasPrefix(p, "  ") {
				t.Errorf("width %d: answer row %d %q does not begin at column 2 or later", width, i, p)
			}
		}
		if answer < 2*12 {
			t.Fatalf("width %d: only %d answer rows drawn", width, answer)
		}
	}
}

func TestChatRuleRowCountsAsTheNewLinesOfAnArrivingTurn(t *testing.T) {
	a := chatFollowApp(t)
	addTurn(a, "t1", 1, "approved", "question", numbered("ans line", 30))
	addTurn(a, "t2", 2, "approved", "again", numbered("more", 5))
	wantLastRow(t, a, "at the bottom")
	addTurn(a, "t3", 3, "approved", "third", "short")
	wantLastRow(t, a, "answer arriving")
	pressN(a, tea.KeyPgUp, 1)
	before := a.layoutChat()
	firstShown := window(a)[0]
	addTurn(a, "t4", 4, "approved", "fourth", "x")
	after := a.layoutChat()
	if after.first != before.first || window(a)[0] != firstShown {
		t.Fatalf("first row moved from %d to %d", before.first, after.first)
	}
	if n := len(after.lines) - len(before.lines); after.count != n || !strings.Contains(conversationLine(a), "↓ "+strconv.Itoa(n)+" new lines") {
		t.Fatalf("count %d, want %d (rule row included): %q", after.count, n, conversationLine(a))
	}
}

// The view stays on the same row, and counts the same new lines, across resizes.
func TestChatRuleAnchorAndSeenMarkSurviveResize(t *testing.T) {
	for _, turn := range []string{"t1", "t3"} {
		build := func() *App {
			a := chatFollowApp(t)
			for i := 1; i <= 4; i++ {
				addTurn(a, "t"+string(rune('0'+i)), int64(i), "approved", "q"+string(rune('0'+i)), numbered("line", 40))
			}
			return a
		}
		a := build()
		_, rows, _, _ := chatRows(a.state, a.chatIn())
		at := -1
		for i, r := range rows {
			if r.Item == turn+"/blank" {
				at = i
			}
		}
		chatScrollTo(a, at)
		want := window(a)[:2]
		// The seen mark sits on the row: the last row shown is that row.
		markSeen := func(a *App) {
			_, rows, _, _ := chatRows(a.state, a.chatIn())
			a.chatFollow.seen, a.chatFollow.seenNone, a.chatFollow.seenLine = followPos{rows[at].Item, rows[at].End}, false, 0
		}
		count := func(a *App) int {
			addTurn(a, "t9", 9, "approved", "late", "late")
			return a.layoutChat().count
		}
		markSeen(a)
		resized := build()
		chatScrollTo(resized, at)
		markSeen(resized)
		for _, step := range []tea.WindowSizeMsg{{Width: 100, Height: 14}, {Width: 80, Height: 14}, {Width: 80, Height: 17}, {Width: 80, Height: 14}} {
			resized.update(step)
			if l := resized.layoutChat(); l.first != at || l.bottom {
				t.Fatalf("%s: after %+v first row %d (bottom %t), want %d", turn, step, l.first, l.bottom, at)
			}
		}
		if got := window(resized)[:2]; got[0] != want[0] || got[1] != want[1] {
			t.Fatalf("%s: first rows %q, want %q", turn, got, want)
		}
		if l := resized.layoutChat(); l.count != len(l.lines)-1-at {
			t.Fatalf("%s: count %d, want %d", turn, l.count, len(l.lines)-1-at)
		}
		if c1, c2 := count(a), count(resized); c1 != c2 || c1 == 0 {
			t.Fatalf("%s: new-line counts differ: %d vs %d", turn, c1, c2)
		}
	}
}

func TestChatRuleIsTheSameBeforeNotInContextAndSelectedTurns(t *testing.T) {
	prev := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	lipgloss.SetColorProfile(termenv.TrueColor)
	a := ruleApp(t, 80)
	want := ruleStyle.Render(ruleOf(80))
	in := a.chatIn()
	in.selectedDrawerTurnID = "t2"
	lines, _, _, starts := chatRows(a.state, in)
	if lines[starts[1]] != want {
		t.Fatalf("selected turn's rule %q", lines[starts[1]])
	}
	a.state.ContextFrom = "t3"
	if !trimmedTurns(a.state, chatTurns(a.state))["t2"] {
		t.Fatal("t2 is not marked not in context")
	}
	lines, _, _, starts = chatRows(a.state, in)
	if lines[starts[1]] != want {
		t.Fatalf("not-in-context turn's rule %q, want %q", lines[starts[1]], want)
	}
	if strings.Contains(lines[starts[1]], "\x1b[2m") || strings.Contains(lines[starts[1]], ";48;") {
		t.Fatalf("rule has dimming or a background: %q", lines[starts[1]])
	}
}
