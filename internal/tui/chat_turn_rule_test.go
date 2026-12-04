package tui

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// The rule between turns of v6 addendum 6, section 3: the row before every turn's prompt
// but the first turn's is a rule across the terminal, and it is the same row the blank
// row was.

// ruleColourCodes are the foreground sequences of the style table's `rule` pair in true
// colour: #4a5160 on a dark background, #b4bac4 on a light one.
var ruleColourCodes = []string{termenv.TrueColor.Color("#4a5160").Sequence(false), termenv.TrueColor.Color("#b4bac4").Sequence(false)}

// threeTurns is a chat of three approved turns, each answer seven rows.
func threeTurns(a *App) {
	for i, q := range []string{"first", "second", "third"} {
		id := "t" + strconv.Itoa(i+1)
		addTurn(a, id, int64(i+1), "approved", q, q+" answer\n"+numbered("more", 6))
		approveBy(a, id, "alpha")
	}
}

// turnFirstRow is the index of the first row of turn id.
func turnFirstRow(t *testing.T, rows []FollowRow, id string) int {
	t.Helper()
	for i, r := range rows {
		if r.Item == id+"/blank" {
			return i
		}
	}
	t.Fatalf("turn %s has no first row", id)
	return -1
}

// wantColouredRule fails unless l is a rule of w cells from column 0 in the rule colour,
// with no background and no other attribute.
func wantColouredRule(t *testing.T, what, l string, w int) {
	t.Helper()
	if got := ansi.Strip(l); got != strings.Repeat("─", w) {
		t.Errorf("%s: row is %q, want %d cells of ─ from column 0", what, got, w)
	}
	coloured := false
	for _, c := range ruleColourCodes {
		coloured = coloured || strings.Contains(l, c)
	}
	if !coloured {
		t.Errorf("%s: rule is not in the rule colour: %q", what, l)
	}
	if strings.Contains(l, "48;") || strings.Contains(l, "\x1b[7m") || strings.Contains(l, "\x1b[2m") || strings.Contains(l, "\x1b[1m") {
		t.Errorf("%s: rule carries a background, reverse, dim or bold: %q", what, l)
	}
}

func TestTurnRuleBeforeEveryTurnAfterTheFirst(t *testing.T) {
	asciiProfile(t)
	a := chatFollowApp(t)
	threeTurns(a)
	rule := strings.Repeat("─", a.width)
	l := a.layoutChat()
	rows := stripAll(l.lines)
	if len(l.starts) != 3 {
		t.Fatalf("%d turns, want 3", len(l.starts))
	}
	for i, q := range []string{"› first", "› second", "› third"} {
		p := rowIndex(t, rows, 0, q)
		want := rule
		if i == 0 {
			want = ""
		}
		if l.starts[i] != p-1 || rows[p-1] != want {
			t.Errorf("%s: row above is %q (turn starts at %d), want %q at %d", q, rows[p-1], l.starts[i], want, p-1)
		}
		if p > 1 && (rows[p-2] == "" || rows[p-2] == rule) {
			t.Errorf("%s: two rows separate it from the turn above: %q", q, rows[p-2:p])
		}
		// Prompt, outcome and answer are adjacent: no blank row and no rule between them.
		answer := "  " + strings.TrimPrefix(q, "› ") + " answer"
		at := wantOrder(t, q, rows[p:], q, "✓ approved by", answer)
		if at[1] != 1 || at[2] != 2 {
			t.Errorf("%s: a row lies between prompt, outcome and answer: %q", q, rows[p:p+4])
		}
	}
	for i, r := range rows {
		if (r == rule || r == "") != (i == l.starts[0] || i == l.starts[1] || i == l.starts[2]) {
			t.Errorf("row %d %q: a blank or rule row that is not a turn's first row, or the reverse", i, r)
		}
	}

	// The second turn first on screen: its first row is still the rule.
	chatScrollTo(a, l.starts[1])
	if got := window(a); got[0] != rule || got[1] != "› second" {
		t.Errorf("scrolled to the second turn, the first rows shown are %q", got[:2])
	}
}

func TestTurnRuleWidthAndStyle(t *testing.T) {
	for _, w := range []int{80, 190} {
		t.Run("colour "+strconv.Itoa(w), func(t *testing.T) {
			forceColourProfile(t, termenv.TrueColor)
			a := chatApp(t)
			a.Update(tea.WindowSizeMsg{Width: w, Height: 50})
			threeTurns(a)
			if a.plainMode() {
				t.Fatal("the frame is plain")
			}
			l := a.layoutChat()
			if got := l.lines[l.starts[0]]; got != "" {
				t.Errorf("the first turn's first row is %q, want empty", got)
			}
			for _, s := range l.starts[1:] {
				wantColouredRule(t, "turn rule", l.lines[s], w)
				if got := ansi.StringWidth(l.lines[s]); got != w {
					t.Errorf("rule is %d cells, want %d", got, w)
				}
			}
			// The frame draws it from column 0, exactly the terminal's width.
			frame := strings.Split(a.View(), "\n")
			i := lineOf(t, frame, strings.Repeat("─", w))
			if !strings.HasPrefix(ansi.Strip(frame[i]), "─") || ansi.StringWidth(frame[i]) != w {
				t.Errorf("frame row %q does not span the terminal from column 0", ansi.Strip(frame[i]))
			}
		})
	}

	plain := map[string]func(t *testing.T) *App{
		"colour off": func(t *testing.T) *App {
			asciiProfile(t)
			a := chatApp(t)
			a.terminalCapabilities = TerminalCapabilities{AltScreen: true}
			return a
		},
		"smaller than 80x24": func(t *testing.T) *App {
			forceColourProfile(t, termenv.TrueColor)
			a := chatApp(t)
			a.Update(tea.WindowSizeMsg{Width: 79, Height: 24})
			return a
		},
	}
	for name, mk := range plain {
		t.Run(name, func(t *testing.T) {
			a := mk(t)
			threeTurns(a)
			if !a.plainMode() {
				t.Fatal("the frame is not plain")
			}
			l := a.layoutChat()
			for _, s := range l.starts[1:] {
				if got := l.lines[s]; got != strings.Repeat("─", a.width) {
					t.Errorf("plain rule is %q, want %d cells of ─ with no escape", got, a.width)
				}
			}
		})
	}

	t.Run("TERM=dumb", func(t *testing.T) {
		forceColourProfile(t, termenv.TrueColor)
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "dumb")
		caps := DetectTerminalCapabilities()
		if !caps.Dumb || caps.Color || caps.AltScreen {
			t.Fatalf("capabilities under TERM=dumb: %+v", caps)
		}
		ApplyTerminalCapabilities(caps)
		a := chatApp(t)
		a.terminalCapabilities = caps
		threeTurns(a)
		l := a.layoutChat()
		for _, s := range l.starts[1:] {
			if got := l.lines[s]; got != strings.Repeat("-", 80) {
				t.Errorf("rule under TERM=dumb is %q, want 80 of -", got)
			}
		}
		v := a.View()
		if strings.Contains(v, "\x1b") || strings.Contains(v, "─") {
			t.Errorf("the frame under TERM=dumb holds an escape or a ─:\n%q", v)
		}
		lineOf(t, strings.Split(v, "\n"), strings.Repeat("-", 80))
	})
}

// hostileAnswers are answers that draw lines of ─: a thematic break, a line of forty ─, a
// fenced code block of ─ lines under a list item narrow enough that addendum 2 removes the
// block's own two-space indent, and a tall table of one column.
func hostileAnswers() []string {
	n := 69 // the item's text is at column 73; the code has 7 cells, under the 8 that indent it
	pad := strings.Repeat(" ", n+2)
	code := "intro\n" + strings.Repeat(" ", n) + "- item\n\n" + pad + "```\n" + pad + strings.Repeat("─", 15) + "\n" + pad + "──\n" + pad + "```"
	var table []string
	table = append(table, "| h |", "|---|")
	for i := 0; i < 30; i++ {
		table = append(table, fmt.Sprintf("| %s |", strings.Repeat("─", 3+i%4)))
	}
	return []string{
		"above\n\n---\n\nbelow",
		strings.Repeat("─", 40),
		code,
		strings.Join(table, "\n"),
	}
}

func TestTurnRuleAnswersNeverDrawATurnBoundary(t *testing.T) {
	for _, sz := range []struct {
		name   string
		w, h   int
		colour bool
	}{{"markdown 80x24", 80, 24, true}, {"plain 40x24", 40, 24, false}} {
		t.Run(sz.name, func(t *testing.T) {
			if sz.colour {
				forceColourProfile(t, termenv.TrueColor)
			} else {
				asciiProfile(t)
			}
			a := chatApp(t)
			a.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			addTurn(a, "t0", 1, "approved", "first", "plain words")
			approveBy(a, "t0", "alpha")
			for i, ans := range hostileAnswers() {
				id := "t" + strconv.Itoa(i+1)
				addTurn(a, id, int64(i+2), "approved", "q"+id, ans)
				approveBy(a, id, "alpha")
			}
			if a.plainMode() == sz.colour {
				t.Fatalf("plain mode %t", a.plainMode())
			}
			lines, rows, _, _ := chatRows(a.state, a.chatIn())
			answerRows := 0
			for i, r := range rows {
				text := ansi.Strip(lines[i])
				if !strings.HasSuffix(r.Item, "/answer") {
					continue
				}
				answerRows++
				// Every row an answer draws begins at column 2 or later, and is never
				// a turn's first row.
				if strings.TrimSpace(text) != "" && !strings.HasPrefix(text, "  ") {
					t.Errorf("%s row %d %q begins before column 2", r.Item, i, text)
				}
				if ansi.StringWidth(text) > sz.w {
					t.Errorf("%s row %d is %d cells wide", r.Item, i, ansi.StringWidth(text))
				}
			}
			if answerRows < 40 {
				t.Fatalf("only %d answer rows: the answers were not drawn", answerRows)
			}
			// The only rows that begin in column 0 with a rule are the turns' first rows.
			for i, l := range lines {
				text := ansi.Strip(l)
				isRule := strings.HasPrefix(text, "─") || strings.HasPrefix(text, "-")
				if isRule != (strings.HasSuffix(rows[i].Item, "/blank") && rows[i].Item != "t0/blank") {
					t.Errorf("row %d %q of %s: a rule in column 0 that is not a turn's first row, or the reverse", i, text, rows[i].Item)
				}
			}
			if sz.colour {
				// The code block lost its own indent: its rows begin at the item's text.
				found := false
				for i, l := range stripAll(lines) {
					if rows[i].Item != "t3/answer" || strings.TrimSpace(l) != strings.Repeat("─", 7) {
						continue
					}
					found = true
					if got := len(l) - len(strings.TrimLeft(l, " ")); got != 73 {
						t.Errorf("code row begins at column %d, want 73, the item's text, with no indent of its own", got)
					}
				}
				if !found {
					t.Error("the code block drew no row of seven ─")
				}
			}
		})
	}
}

func TestTurnRuleFollowing(t *testing.T) {
	asciiProfile(t)
	a := chatFollowApp(t)
	addTurn(a, "t1", 1, "approved", "question", numbered("ans line", 30))
	wantLastRow(t, a, "at the bottom")
	addTurn(a, "t2", 2, "approved", "again", "x")
	wantLastRow(t, a, "an answer arrived")

	pressN(a, tea.KeyPgUp, 1)
	before := a.layoutChat()
	if before.bottom {
		t.Fatal("PgUp left the chat at the bottom")
	}
	addTurn(a, "t3", 3, "approved", "third", "y")
	after := a.layoutChat()
	if after.first != before.first || after.bottom {
		t.Fatalf("first row %d (bottom %t), was %d", after.first, after.bottom, before.first)
	}
	if got := ansi.Strip(after.lines[len(before.lines)]); got != strings.Repeat("─", a.width) {
		t.Fatalf("the new turn's first row is %q, want its rule", got)
	}
	if want := len(after.lines) - len(before.lines); after.count != want || want != 4 {
		t.Errorf("count %d, want %d (the rule row, the prompt, the outcome and the answer)", after.count, want)
	}
	if line := conversationLine(a); !strings.Contains(line, "↓ 4 new lines") {
		t.Errorf("conversation line %q does not count the rule row", line)
	}
}

// ruleResizes are the sizes a view goes through and comes back from: 80 to 100 columns
// and back, then three rows taller and back.
var ruleResizes = []tea.WindowSizeMsg{{Width: 100, Height: 14}, {Width: 80, Height: 14}, {Width: 80, Height: 17}, {Width: 80, Height: 14}}

// longTurns is a chat of turns long enough that a view on the first two is away from the
// bottom at every size of ruleResizes.
func longTurns(a *App, from, n int) {
	for i := from; i < from+n; i++ {
		id := "t" + strconv.Itoa(i)
		addTurn(a, id, int64(i), "approved", "question "+id, numbered("line of "+id, 20))
	}
}

func TestTurnRuleAnchorSurvivesResize(t *testing.T) {
	for _, tc := range []struct{ name, turn, want string }{
		{"the first turn's blank row", "t1", ""},
		{"a later turn's rule row", "t2", "─"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asciiProfile(t)
			a := chatFollowApp(t)
			longTurns(a, 1, 4)
			row := turnFirstRow(t, chatRowsNow(a), tc.turn)
			chatScrollTo(a, row)
			if l := a.layoutChat(); l.first != row || l.bottom {
				t.Fatalf("scrolled to row %d, the first row is %d (bottom %t)", row, l.first, l.bottom)
			}
			for _, sz := range ruleResizes {
				a.update(sz)
				l := a.layoutChat()
				if want := turnFirstRow(t, chatRowsNow(a), tc.turn); l.first != want || l.bottom {
					t.Fatalf("at %dx%d the first row is %d (bottom %t), want %s's first row %d", sz.Width, sz.Height, l.first, l.bottom, tc.turn, want)
				}
				got := window(a)
				if got[0] != strings.Repeat(tc.want, a.width) || got[1] != "› question "+tc.turn {
					t.Fatalf("at %dx%d the first rows shown are %q", sz.Width, sz.Height, got[:2])
				}
			}
		})
	}
}

func TestTurnRuleSeenMarkSurvivesResize(t *testing.T) {
	for _, tc := range []struct{ name, turn string }{
		{"the first turn's blank row", "t1"},
		{"a later turn's rule row", "t2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asciiProfile(t)
			a := chatFollowApp(t)
			if tc.turn == "t1" {
				// Away from the bottom with the first turn's blank row the last row seen. A
				// view only reaches it with no row above it, so the mark is placed there.
				longTurns(a, 1, 4)
				pressN(a, tea.KeyHome, 1)
				a.chatFollow.seen = followPos{"t1/blank", 1}
			} else {
				// Leave the bottom with one turn, let three more arrive, and scroll down until
				// the second turn's rule row is the last row shown: the mark moves onto it.
				longTurns(a, 1, 1)
				pressN(a, tea.KeyPgUp, 1)
				longTurns(a, 2, 3)
				chatScrollTo(a, turnFirstRow(t, chatRowsNow(a), "t2")-a.answerHeight()+1)
			}
			// The rows after the mark are new: every row after the turn's first row.
			wantCount := func() int { rows := chatRowsNow(a); return len(rows) - 1 - turnFirstRow(t, rows, tc.turn) }
			l := a.layoutChat()
			if l.bottom || l.count != wantCount() {
				t.Fatalf("bottom %t, count %d, want %d: the mark is not on %s's first row", l.bottom, l.count, wantCount(), tc.turn)
			}
			before := l.count
			for _, sz := range ruleResizes {
				a.update(sz)
				if l := a.layoutChat(); l.bottom || l.count != wantCount() {
					t.Fatalf("at %dx%d: bottom %t, count %d, want %d", sz.Width, sz.Height, l.bottom, l.count, wantCount())
				}
			}
			if after := a.layoutChat().count; after != before {
				t.Errorf("count %d after the resizes, was %d", after, before)
			}
			if line := conversationLine(a); !strings.Contains(line, "↓ "+strconv.Itoa(before)+" new lines") {
				t.Errorf("conversation line %q, want %d new lines", line, before)
			}
		})
	}
}

func TestTurnRuleKeepsItsPositionAtEveryWidth(t *testing.T) {
	asciiProfile(t)
	a := chatFollowApp(t)
	threeTurns(a)
	for _, w := range []int{80, 100, 190} {
		resizeTo(a, w)
		rows := chatRowsNow(a)
		for _, id := range []string{"t1", "t2", "t3"} {
			r := rows[turnFirstRow(t, rows, id)]
			if r.Char != 0 || r.End != 1 || r.Rule {
				t.Errorf("at %d columns %s's first row is %+v, want one character at 0 like the blank row", w, id, r)
			}
		}
	}
}

func TestTurnRuleUnaffectedByTheTurnsState(t *testing.T) {
	forceColourProfile(t, termenv.TrueColor)
	a := chatApp(t)
	for i := 1; i <= 4; i++ {
		id := "t" + strconv.Itoa(i)
		addTurn(a, id, int64(i), "approved", "question "+id, "answer "+id)
		approveBy(a, id, "alpha")
	}
	addTurn(a, "t5", 5, "author_dispatched", "running question", "")
	a.state.CurrentTurn = "t5"
	// t1 and t2 are before the trim point: not in context, and drawn dim.
	a.state.ContextFrom = "t3"
	// The drawer selects a later turn.
	a.openDrawer(2)
	for i := 0; i < 10; i++ {
		a.update(drawerFrameMsg{})
	}
	sel := a.chatIn().selectedDrawerTurnID
	if sel == "" || sel == "t1" || sel == "t2" {
		t.Fatalf("selected turn %q, want a later turn in context", sel)
	}
	lines, rows, _, _ := chatRows(a.state, a.chatIn())
	if !strings.Contains(ansi.Strip(strings.Join(lines, "\n")), notInContext) {
		t.Fatal("no turn is marked not in context")
	}
	for _, id := range []string{"t2", sel, "t5"} {
		wantColouredRule(t, id, lines[turnFirstRow(t, rows, id)], a.width)
	}
	if got := lines[turnFirstRow(t, rows, "t1")]; got != "" {
		t.Errorf("the first turn, not in context, has %q for its first row, want empty", got)
	}
}
