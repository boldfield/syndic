package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"

	"github.com/charmbracelet/lipgloss"
)

// wordApp is a chat of one approved turn with the given prompt and answer, on a
// terminal of w by h.
func wordApp(t *testing.T, w, h int, prompt, answer string, opts ...func(*App)) *App {
	t.Helper()
	a := chatApp(t)
	for _, o := range opts {
		o(a)
	}
	a.Update(tea.WindowSizeMsg{Width: w, Height: h})
	addTurn(a, "t1", 1, "approved", prompt, answer)
	approveBy(a, "t1", "alpha")
	return a
}

// wordColour draws with colour on for the rest of the test.
func wordColour(t *testing.T) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
}

// chatLines are the chat's rows as drawn, not padded and not trimmed.
func drawnRows(a *App) []string { return a.layoutChat().lines }

// splitTurn returns the rows of the prompt and the rows after the outcome line.
func splitTurn(t *testing.T, lines []string) (prompt, answer []string) {
	t.Helper()
	for i, l := range lines {
		if strings.Contains(ansi.Strip(l), "approved by") {
			return lines[:i], lines[i+1:]
		}
	}
	t.Fatalf("no outcome line in %q", lines)
	return nil, nil
}

func stripAll(rows []string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = ansi.Strip(r)
	}
	return out
}

// answerOf draws md as the answer of a turn at w by h and returns its rows, styles stripped.
func answerOf(t *testing.T, w, h int, md string, opts ...func(*App)) []string {
	t.Helper()
	asciiProfile(t)
	_, ans := splitTurn(t, drawnRows(wordApp(t, w, h, "q", md, opts...)))
	return stripAll(ans)
}

func cells(s string) int { return runewidth.StringWidth(s) }

// onlyWords fails unless every row, minus the prefix, is made of the given whole words.
func onlyWords(t *testing.T, rows []string, prefix string, words ...string) {
	t.Helper()
	set := map[string]bool{}
	for _, w := range words {
		set[w] = true
	}
	for _, r := range rows {
		for _, f := range strings.Fields(strings.TrimPrefix(r, prefix)) {
			if !set[f] {
				t.Errorf("a word is split: %q in row %q", f, r)
			}
		}
	}
}

func TestWordWrapAppOrdinaryProse(t *testing.T) {
	words := strings.TrimSpace(strings.Repeat("lorem ipsum dolor ", 60))
	for _, w := range []int{80, 100, 190} {
		for _, md := range []string{words, "# " + words} {
			rows := answerOf(t, w, 50, md)
			if len(rows) < 2 {
				t.Fatalf("at %d: not wrapped: %q", w, rows)
			}
			limit := min(w-2, 100)
			onlyWords(t, rows, "  ", "lorem", "ipsum", "dolor")
			for _, r := range rows {
				if c := cells(strings.TrimPrefix(r, "  ")); c > limit {
					t.Errorf("at %d: row of %d cells, limit %d", w, c, limit)
				}
			}
			if c := cells(strings.TrimRight(rows[0], " ")); c < limit-6 {
				t.Errorf("at %d: first row holds only %d cells of %d", w, c, limit)
			}
		}
	}
}

func TestWordWrapAppWordOf300Units(t *testing.T) {
	long := strings.Repeat("x", 300)
	for _, w := range []int{80, 100, 190} {
		rows := answerOf(t, w, 50, "start "+long+" bbb ccc end")
		limit := min(w-2, 100)
		if strings.Contains(rows[0], "x") || strings.TrimSpace(rows[0]) != "start" {
			t.Fatalf("at %d: the word before shares a row with the long word: %q", w, rows)
		}
		n, last := 0, -1
		for i, r := range rows {
			if c := strings.Count(r, "x"); c > 0 {
				n += c
				last = i
				if c > limit {
					t.Errorf("at %d: %d units on a row", w, c)
				}
			}
		}
		if n != 300 {
			t.Fatalf("at %d: %d of 300 units drawn", w, n)
		}
		onlyWords(t, rows, "  ", "start", long[:limit], long[:300%limit], "bbb", "ccc", "end")
		rem := 300 % limit
		if rem != 0 && rem+len(" bbb ccc end") <= limit {
			if got := strings.TrimSpace(rows[last]); got != long[:rem]+" bbb ccc end" {
				t.Errorf("at %d: the words after do not continue the last row: %q", w, got)
			}
		}
		if rem == 0 && strings.TrimSpace(rows[last+1]) != "bbb ccc end" {
			t.Errorf("at %d: after a full last row: %q", w, rows[last+1])
		}
	}
}

func TestWordWrapAppReplacementIsNeverSplit(t *testing.T) {
	for _, w := range []int{80, 100, 190} {
		limit := min(w-2, 100)
		for k := limit - 14; k <= limit; k++ {
			md := strings.Repeat("p", k) + " x\u202ey tail"
			rows := answerOf(t, w, 50, md)
			n := 0
			for _, r := range rows {
				if strings.Contains(r, "\\u") && !strings.Contains(r, "x\\u202ey") {
					t.Fatalf("at %d, pad %d: replacement split in %q", w, k, rows)
				}
				n += strings.Count(r, "x\\u202ey")
			}
			if n != 1 {
				t.Fatalf("at %d, pad %d: %d whole words in %q", w, k, n, rows)
			}
		}
	}
}

func TestWordWrapAppUndrawnSpaces(t *testing.T) {
	for _, w := range []int{80, 100} {
		rows := answerOf(t, w, 40, "a"+strings.Repeat(" ", 200)+"b")
		if len(rows) != 2 {
			t.Fatalf("at %d: %d rows: %q", w, len(rows), rows)
		}
		if want := "  a" + strings.Repeat(" ", w-3); rows[0] != want {
			t.Errorf("at %d: first row %q, want a and the spaces that fit", w, rows[0])
		}
		if rows[1] != "  b" {
			t.Errorf("at %d: second row %q, want b", w, rows[1])
		}
		for _, r := range rows {
			if strings.TrimSpace(r) == "" {
				t.Errorf("at %d: a row of undrawn spaces: %q", w, rows)
			}
		}
	}
	// spaces and nothing else are all drawn
	rows := answerOf(t, 80, 40, "a"+strings.Repeat(" ", 200))
	n := 0
	for _, r := range rows {
		n += cells(strings.TrimPrefix(r, "  "))
	}
	if n != 201 {
		t.Errorf("a and 200 spaces draw %d cells in %q", n, rows)
	}
}

func TestWordWrapAppLeadingSpacesOfASecondLine(t *testing.T) {
	// at 80 columns: the four spaces are drawn once, before the word
	for _, md := range []string{"first\n    word", "> first\n>     word"} {
		rows := answerOf(t, 80, 40, md)
		want := "      word"
		if strings.HasPrefix(md, ">") {
			want = "  │     word"
		}
		if len(rows) != 2 || strings.TrimRight(rows[1], " ") != want {
			t.Errorf("%q: rows %q, want the second %q", md, rows, want)
		}
	}
	// in rows of ten cells, sub-80 widths being plain mode in the App (OQ-13), on
	// the renderer, in a paragraph and in a block quote
	for _, q := range []bool{false, true} {
		pre, bar, w := "", "", 12
		if q {
			pre, bar, w = ">", "│ ", 14
		}
		line := func(s string) string { return "x\n" + s }
		if q {
			line = func(s string) string { return "> x\n" + pre + " " + s }
		}
		got := func(s string) string {
			rows := stripAll(renderRows(line(s), w))
			return strings.Join(rows[1:], "|")
		}
		sp := func(n int) string { return strings.Repeat(" ", n) }
		cases := []struct{ in, want string }{
			{sp(4) + "abcdefgh", "  " + bar + sp(4) + "|  " + bar + "abcdefgh"},
			{sp(4) + "abcdefghijkl", "  " + bar + sp(4) + "abcdef|  " + bar + "ghijkl"},
			{sp(14) + "abcdefgh", "  " + bar + sp(10) + "|  " + bar + sp(4) + "|  " + bar + "abcdefgh"},
			{sp(10) + "word", "  " + bar + sp(10) + "|  " + bar + "word"},
		}
		for _, c := range cases {
			if g := got(c.in); g != c.want {
				t.Errorf("quote %t, %d spaces: got %q want %q", q, len(c.in)-len(strings.TrimLeft(c.in, " ")), g, c.want)
			}
		}
	}
	// twenty spaces between two paragraphs are one blank row
	rows := answerOf(t, 80, 40, "one\n"+strings.Repeat(" ", 20)+"\ntwo")
	if len(rows) != 3 || strings.TrimSpace(rows[1]) != "" {
		t.Errorf("rows %q, want one blank row between the paragraphs", rows)
	}
}

func TestWordWrapAppSpansMoveWhole(t *testing.T) {
	for _, span := range []string{"`a      b`", "$a   b$"} {
		inner := strings.Trim(span, "`$")
		for k := 60; k <= 79; k++ {
			rows := answerOf(t, 80, 40, strings.Repeat("p", k)+" "+span+" tail")
			n := 0
			for _, r := range rows {
				n += strings.Count(r, inner)
			}
			if n != 1 {
				t.Fatalf("%s, pad %d: span not whole in %q", span, k, rows)
			}
		}
		// wider than a row: the unit rule, every space drawn
		rows := answerOf(t, 80, 40, span[:1]+strings.Repeat("a ", 59)+"a"+span[len(span)-1:])
		a, sp := 0, 0
		for _, r := range rows {
			r = strings.TrimPrefix(r, "  ")
			a += strings.Count(r, "a")
			sp += strings.Count(r, " ")
		}
		if a != 60 || sp != 59 {
			t.Errorf("%s: %d a and %d spaces in %q", span, a, sp, rows)
		}
	}
}

func TestWordWrapAppContainers(t *testing.T) {
	words := strings.TrimSpace(strings.Repeat("lorem ipsum dolor ", 14))
	rows := answerOf(t, 80, 50, "- bullet "+words+"\n  1. ordered "+words+"\n\n> quoted "+words)
	var item, ord, quote []string
	for _, r := range rows {
		switch {
		case strings.HasPrefix(r, "  │ "):
			quote = append(quote, r)
		case len(ord) > 0 || strings.HasPrefix(r, "    1. "):
			if strings.TrimSpace(r) != "" {
				ord = append(ord, r)
			}
		case strings.TrimSpace(r) != "":
			item = append(item, r)
		}
	}
	if len(item) < 3 || len(ord) < 3 || len(quote) < 3 {
		t.Fatalf("not wrapped: %d %d %d in %q", len(item), len(ord), len(quote), rows)
	}
	for _, r := range quote {
		onlyWords(t, []string{r}, "  │ ", "quoted", "lorem", "ipsum", "dolor")
	}
	for _, r := range item {
		onlyWords(t, []string{r}, "", "•", "bullet", "lorem", "ipsum", "dolor")
	}
	for _, r := range ord {
		onlyWords(t, []string{r}, "", "1.", "ordered", "lorem", "ipsum", "dolor")
	}
	// later rows begin at the text column: four for the item, seven for the nested item
	if !strings.HasPrefix(item[1], "    ") || strings.HasPrefix(item[1], "     ") {
		t.Errorf("item row %q does not begin at column four", item[1])
	}
	if !strings.HasPrefix(ord[1], "       ") || strings.HasPrefix(ord[1], "        ") {
		t.Errorf("nested item row %q does not begin at column seven", ord[1])
	}
	if !strings.HasPrefix(quote[1], "  │ ") {
		t.Errorf("quote row %q", quote[1])
	}
}

func TestWordWrapAppBoldAndLinkStyles(t *testing.T) {
	wordColour(t)
	words := strings.TrimSpace(strings.Repeat("lorem ipsum dolor ", 10))
	a := wordApp(t, 80, 40, "q", "**"+words+"**\n\n["+words+"](https://example.com/path)")
	_, rows := splitTurn(t, drawnRows(a))
	var bold []string
	for _, r := range rows {
		if strings.TrimSpace(ansi.Strip(r)) == "" {
			break
		}
		bold = append(bold, r)
	}
	if len(bold) < 2 {
		t.Fatalf("bold text did not wrap: %q", rows)
	}
	for _, r := range bold {
		if !strings.Contains(r, "\x1b[1m") {
			t.Errorf("bold row without bold: %q", r)
		}
	}
	for _, r := range rows {
		if strings.Contains(ansi.Strip(r), "example.com") {
			i := strings.Index(r, "example.com")
			// the escape sequence in force at the destination
			sgr := r[strings.LastIndex(r[:i], "\x1b[")+2 : i]
			if !strings.Contains(sgr, "4") {
				t.Errorf("destination not underlined: %q", r)
			}
			return
		}
	}
	t.Errorf("no destination in %q", rows)
}

func TestWordWrapAppUnitRuleBlocks(t *testing.T) {
	asciiProfile(t)
	c := strings.Repeat("c", 150)
	for name, md := range map[string]string{
		"fence":   "```\n" + c + "\n```",
		"refdef":  "[r]: https://e.io/" + c,
		"table":   "| h |\n|-|\n| " + c + " |",
		"indent":  "p\n\n    " + c,
		"display": "$$\n" + c + "\n$$",
	} {
		rows := answerOf(t, 80, 40, md)
		n, wide := 0, 0
		for _, r := range rows {
			if k := strings.Count(r, "c"); k > 0 {
				n += k
				wide++
				if cells(r) > 80 {
					t.Errorf("%s: row of %d cells", name, cells(r))
				}
			}
		}
		if wide < 2 || n < 150 {
			t.Errorf("%s: %d rows with %d units in %q", name, wide, n, rows)
		}
	}
}

func TestWordWrapAppRawAndColourOff(t *testing.T) {
	line150 := strings.TrimSpace(strings.Repeat("abcd ", 30))
	line400 := strings.TrimSpace(strings.Repeat("abcdefgh ", 45))
	spaced := "a" + strings.Repeat(" ", 200) + "b"
	modes := map[string]func(*App){
		"raw on":     func(a *App) { a.rawMode = true },
		"colour off": func(a *App) { a.terminalCapabilities.Color = false },
	}
	for name, opt := range modes {
		rows := answerOf(t, 190, 50, line150, opt)
		if len(rows) != 1 || strings.TrimSpace(rows[0]) != line150 {
			t.Errorf("%s: 150 cells at 190: %q", name, rows)
		}
		rows = answerOf(t, 190, 50, line400, opt)
		if len(rows) < 3 || cells(rows[0]) != 190 {
			t.Errorf("%s: 400 cells at 190 are not cut at the width: %q", name, rows)
		}
		var joined string
		for _, r := range rows {
			joined += strings.TrimPrefix(r, "  ")
		}
		if joined != line400 {
			t.Errorf("%s: units lost: %q", name, joined)
		}
		split := false
		for _, r := range rows[:len(rows)-1] {
			if !strings.HasSuffix(r, " ") && !strings.HasSuffix(r, "h") {
				split = true
			}
		}
		if !split {
			t.Errorf("%s: no word split by the unit rule: %q", name, rows)
		}
		rows = answerOf(t, 190, 50, spaced, opt)
		joined = ""
		for _, r := range rows {
			joined += strings.TrimPrefix(r, "  ")
		}
		if joined != spaced {
			t.Errorf("%s: spaces not all drawn: %q", name, rows)
		}
	}
}

func TestWordWrapAppWidthAt190(t *testing.T) {
	words := strings.TrimSpace(strings.Repeat("lorem ipsum dolor ", 60))
	asciiProfile(t)
	prompt, _ := splitTurn(t, drawnRows(wordApp(t, 190, 50, words, "x")))
	prompt = stripAll(prompt)
	onlyWords(t, prompt, "› ", "lorem", "ipsum", "dolor")
	for _, r := range prompt {
		if strings.TrimSpace(r) == "" {
			continue
		}
		if c := cells(r); c > 102 {
			t.Errorf("prompt row of %d cells: %q", c, r)
		}
	}
	if c := cells(strings.TrimRight(prompt[1], " ")); c < 90 {
		t.Errorf("prompt capped too short: %d", c)
	}

	c150 := strings.Repeat("c", 150)
	for name, md := range map[string]string{
		"fenced":   "```\n" + c150 + "\n```",
		"indented": "p\n\n    " + c150,
		"display":  "$$\n" + c150 + "\n$$",
		"refdef":   "[r]: https://e.io/" + c150,
		"table":    "| " + strings.Repeat("c", 46) + " | " + strings.Repeat("c", 46) + " | " + strings.Repeat("c", 46) + " |\n|-|-|-|\n| 1 | 2 | 3 |",
	} {
		rows := answerOf(t, 190, 50, md)
		n := 0
		for _, r := range rows {
			if strings.Contains(r, "c") {
				n++
				if name != "table" && strings.Count(r, "c") != 150 {
					t.Errorf("%s: row with %d units", name, strings.Count(r, "c"))
				}
				if name == "table" && strings.Count(r, "c") != 138 {
					t.Errorf("%s: row %q is not whole", name, r)
				}
			}
		}
		if n != 1 {
			t.Errorf("%s: %d rows hold the line: %q", name, n, rows)
		}
	}

	rows := answerOf(t, 190, 50, "# "+words+"\n\n"+words+"\n\n---")
	for _, r := range rows {
		switch {
		case strings.Contains(r, "─"):
			if got := strings.Count(r, "─"); got != 100 {
				t.Errorf("thematic break of %d cells", got)
			}
		case strings.TrimSpace(r) != "":
			if c := cells(strings.TrimPrefix(r, "  ")); c > 100 {
				t.Errorf("row of %d cells: %q", c, r)
			}
		}
	}
}

func TestWordWrapAppWidthInContainersAt190(t *testing.T) {
	words := strings.TrimSpace(strings.Repeat("abcd ", 60))
	c150 := strings.Repeat("c", 150)
	rows := answerOf(t, 190, 50, "> "+words)
	if got := cells(rows[0]); got != 104 || !strings.HasPrefix(rows[0], "  │ ") {
		t.Errorf("quote row of %d cells, want 100 after the bar: %q", got, rows[0])
	}
	// an item whose text column is eight: it ends at cell 108 (110 with the two spaces of every row)
	rows = answerOf(t, 190, 50, "- a\n      - "+words)
	if got := cells(rows[1]); got != 110 || !strings.HasPrefix(rows[1], "        • ") {
		t.Errorf("item row of %d cells: %q", got, rows[1])
	}
	rows = answerOf(t, 190, 50, "- a\n      - b\n\n        ---\n\n        ```\n        "+c150+"\n        ```")
	for _, r := range rows {
		if strings.Contains(r, "─") && strings.Count(r, "─") != 100 {
			t.Errorf("thematic break in the item: %d cells", strings.Count(r, "─"))
		}
	}
	var code []string
	for _, r := range rows {
		if strings.Contains(r, "c") {
			code = append(code, r)
		}
	}
	if len(code) != 1 || strings.Count(code[0], "c") != 150 {
		t.Errorf("fenced line in the item wrapped: %q", rows)
	}
	if !strings.Contains(strings.Join(rows, "\n"), strings.Repeat("─", 100)) {
		t.Errorf("no thematic break of 100 cells in the item: %q", rows)
	}
}

func TestWordWrapAppDeepContainersAt190(t *testing.T) {
	// content is 188 wide: an item at column 95 is a container, one with its text at 182 keeps six
	// cells and is one, one at 183 leaves five and is paragraph text
	for _, c := range []struct {
		indent int
		want   string
	}{{95, "• x"}, {180, "• x"}, {181, "- x"}} {
		rows := answerOf(t, 190, 50, "a\n"+strings.Repeat(" ", c.indent)+"- x")
		joined := strings.Join(rows, "\n")
		if c.want == "• x" && (len(rows) != 2 || rows[1] != "  "+strings.Repeat(" ", c.indent)+c.want) {
			t.Errorf("indent %d: not a container: %q", c.indent, rows)
		}
		if c.want == "- x" && (strings.Contains(joined, "•") || !strings.Contains(joined, "- x")) {
			t.Errorf("indent %d: not paragraph text: %q", c.indent, rows)
		}
	}
	rows := answerOf(t, 190, 50, strings.Repeat("> ", 8)+"x\u202ey z")
	whole := false
	for _, r := range rows {
		if strings.Contains(r, "\\u") && !strings.Contains(r, "x\\u202ey") {
			t.Errorf("replacement split: %q", r)
		}
		whole = whole || strings.Contains(r, "x\\u202ey")
	}
	if !whole {
		t.Errorf("no whole replacement in %q", rows)
	}
}

// bRow is the index of the row that is just a `b`.
func bRow(t *testing.T, a *App) int {
	t.Helper()
	for i, l := range drawnRows(a) {
		if strings.TrimRight(ansi.Strip(l), " ") == "  b" {
			return i
		}
	}
	t.Fatalf("no row b in %q", stripAll(drawnRows(a)))
	return 0
}

func TestWordWrapAppFollowKeepsTheBRowAcrossAResize(t *testing.T) {
	setup := func() *App {
		a := chatApp(t)
		a.workDir, a.conversationID, a.convTurns = "/ws", "0123456789abcdef", 2
		asciiProfile(t)
		addTurn(a, "t1", 1, "approved", "question", numbered("above", 20)+"\n\na"+strings.Repeat(" ", 200)+"b\n\n"+numbered("below", 40))
		return a
	}
	resize := func(a *App, w int) {
		a.update(tea.WindowSizeMsg{Width: w, Height: 24})
	}
	// the b row first
	a := setup()
	chatScrollTo(a, bRow(t, a))
	before := a.layoutChat()
	if before.bottom || before.first != bRow(t, a) {
		t.Fatalf("not anchored on the b row: first %d, b at %d", before.first, bRow(t, a))
	}
	for _, w := range []int{100, 80} {
		resize(a, w)
		l := a.layoutChat()
		if l.bottom || l.first != bRow(t, a) {
			t.Errorf("at %d: first row %d, the b row is %d", w, l.first, bRow(t, a))
		}
		if l.count != before.count {
			t.Errorf("at %d: %d new lines, was %d", w, l.count, before.count)
		}
	}
	// the seen mark on the b row: the chat ends with it, the view leaves the bottom,
	// and rows arrive after it
	a = chatApp(t)
	a.workDir, a.conversationID, a.convTurns = "/ws", "0123456789abcdef", 2
	asciiProfile(t)
	addTurn(a, "t1", 1, "approved", "question", numbered("above", 40)+"\n\na"+strings.Repeat(" ", 200)+"b")
	press(a, tea.KeyMsg{Type: tea.KeyPgUp})
	addTurn(a, "t2", 2, "approved", "again", numbered("new", 6))
	before = a.layoutChat()
	if before.bottom || before.count == 0 {
		t.Fatalf("seen mark not set: bottom %t, count %d", before.bottom, before.count)
	}
	firstRow := strings.TrimRight(ansi.Strip(before.lines[before.first]), " ")
	for _, w := range []int{100, 80} {
		resize(a, w)
		l := a.layoutChat()
		if l.count != before.count {
			t.Errorf("at %d: %d new lines, was %d", w, l.count, before.count)
		}
		if got := strings.TrimRight(ansi.Strip(l.lines[l.first]), " "); got != firstRow {
			t.Errorf("at %d: first row %q, was %q", w, got, firstRow)
		}
	}
}
