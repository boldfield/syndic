package tui

import (
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/wire"
)

// Tests of v6 addendum 5, sections 1, 2 and 4: the rule rows between the body
// rows of a tall table, and the two facts the renderer reports for each row.

const (
	rowsLong26  = "xxxxxxxxxxxxxxxxxxxxxxxxxx"
	rowsLong100 = "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
)

// styledSeg is a run of text in one style: "" none, "1" bold, "2" dim.
type styledSeg struct{ style, text string }

// styledRow writes segments the way the renderer does: adjacent segments in the
// same style share one span, and every span is closed.
func styledRow(segs ...styledSeg) string {
	var b strings.Builder
	cur := ""
	var text strings.Builder
	flush := func() {
		if text.Len() == 0 {
			return
		}
		if cur != "" {
			b.WriteString("\x1b[" + cur + "m")
		}
		b.WriteString(text.String())
		if cur != "" {
			b.WriteString("\x1b[0m")
		}
		text.Reset()
	}
	for _, s := range segs {
		if s.text == "" {
			continue
		}
		if s.style != cur {
			flush()
			cur = s.style
		}
		text.WriteString(s.text)
	}
	flush()
	return b.String()
}

// tableRowSegs is the rows of one table row of left-aligned cells, each a run of
// x, wrapped to widths, after prefix.
func tableRowSegs(prefix []styledSeg, widths []int, bold bool, cells ...string) []string {
	height := 1
	for c, cell := range cells {
		height = max(height, (len(cell)+widths[c]-1)/widths[c])
	}
	var rows []string
	for h := 0; h < height; h++ {
		segs := append([]styledSeg(nil), prefix...)
		for c, cell := range cells {
			if c > 0 {
				segs = append(segs, styledSeg{"2", " │ "})
			}
			text := ""
			if h*widths[c] < len(cell) {
				text = cell[h*widths[c] : min(len(cell), (h+1)*widths[c])]
			}
			style := ""
			if bold {
				style = "1"
			}
			segs = append(segs, styledSeg{style, text})
			if c < len(cells)-1 {
				segs = append(segs, styledSeg{"", strings.Repeat(" ", widths[c]-len(text))})
			}
		}
		rows = append(rows, "  "+styledRow(segs...))
	}
	return rows
}

func tableRuleRow(prefix []styledSeg, widths []int) string {
	runs := make([]string, len(widths))
	for c, w := range widths {
		runs[c] = strings.Repeat("─", w)
	}
	return "  " + styledRow(append(append([]styledSeg(nil), prefix...), styledSeg{"2", strings.Join(runs, "─┼─")})...)
}

// expectedTable is what addendum 5 draws for a table of xxxx cells whose second
// column holds the given cells; tall tables are ruled between the body rows.
func expectedTable(prefix []styledSeg, widths []int, second []string) []string {
	rows := tableRowSegs(prefix, widths, true, "xxxx", "xxxx", "xxxx")
	rows = append(rows, tableRuleRow(prefix, widths))
	tall := false
	var body [][]string
	for _, c := range second {
		r := tableRowSegs(prefix, widths, false, "xxxx", c, "xxxx")
		tall = tall || len(r) > 1
		body = append(body, r)
	}
	for i, r := range body {
		if tall && i > 0 {
			rows = append(rows, tableRuleRow(prefix, widths))
		}
		rows = append(rows, r...)
	}
	return rows
}

// rowsTable is a table of three columns whose header cells are xxxx and whose
// body lines hold xxxx but for the second column, which holds second.
func rowsTable(second ...string) string {
	var b strings.Builder
	b.WriteString("| xxxx | xxxx | xxxx |\n| --- | --- | --- |")
	for _, c := range second {
		b.WriteString("\n| xxxx | " + c + " | xxxx |")
	}
	return b.String()
}

var (
	rowsFourShort = []string{"xxxx", "xxxx", "xxxx", "xxxx"}
	rowsF         = []string{"xxxx", rowsLong100, "xxxx", "xxxx"}
	rowsFLast     = []string{"xxxx", "xxxx", "xxxx", rowsLong100}
)

func ruleCount(rows []MarkdownRow) int {
	n := 0
	for _, r := range rows {
		if r.Rule {
			n++
		}
	}
	return n
}

func texts(rows []MarkdownRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Text
	}
	return out
}

func requireRows(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

func TestTableRowsAllFourLettersEqualsAddendum2(t *testing.T) {
	src := rowsTable(rowsFourShort...)
	want := expectedTable(nil, []int{4, 4, 4}, rowsFourShort)
	if len(want) != 6 {
		t.Fatalf("fixture draws %d rows", len(want))
	}
	requireRows(t, "renderer at A = 40", renderRows(src, 42), want)
	v := mdFrame(t, src, 80, 200)
	if !rowsAt(strings.Split(v, "\n"), want) {
		t.Errorf("the chat tab does not hold the rows %q:\n%s", want, v)
	}
	if n := ruleCount(RenderMarkdownRows(src, 42, false)); n != 0 {
		t.Errorf("%d rule rows between body rows in a table that is not tall", n)
	}
}

func TestTableRowsFAt40IsTall(t *testing.T) {
	want := expectedTable(nil, []int{4, 26, 4}, rowsF)
	if len(want) != 12 {
		t.Fatalf("fixture draws %d rows", len(want))
	}
	rows := RenderMarkdownRows(rowsTable(rowsF...), 42, false)
	requireRows(t, "F at A = 40", texts(rows), want)
	if n := ruleCount(rows); n != 3 {
		t.Errorf("%d rule rows between body rows, want 3", n)
	}
}

func TestTableRowsFThroughTheChatTab(t *testing.T) {
	want := expectedTable(nil, []int{4, 64, 4}, rowsF)
	if len(want) != 10 {
		t.Fatalf("fixture draws %d rows", len(want))
	}
	v := mdFrame(t, rowsTable(rowsF...), 80, 200)
	if !rowsAt(strings.Split(v, "\n"), want) {
		t.Errorf("the chat tab does not hold the rows %q:\n%s", want, v)
	}
}

func TestTableRowsFLastHasNoRuleAfterTheLastRow(t *testing.T) {
	want := expectedTable(nil, []int{4, 26, 4}, rowsFLast)
	if len(want) != 12 {
		t.Fatalf("fixture draws %d rows", len(want))
	}
	rows := RenderMarkdownRows(rowsTable(rowsFLast...), 42, false)
	requireRows(t, "F-last at A = 40", texts(rows), want)
	if last := rows[len(rows)-1]; last.Rule || strings.Contains(last.Text, "┼") {
		t.Errorf("a rule row follows the last body row: %q", last.Text)
	}
}

func TestTableRowsWrappedHeaderAloneIsNotTall(t *testing.T) {
	src := "| xxxx | " + rowsLong100 + " | xxxx |\n| --- | --- | --- |\n| xxxx | xxxx | xxxx |\n| xxxx | xxxx | xxxx |"
	widths := []int{4, 26, 4}
	want := tableRowSegs(nil, widths, true, "xxxx", rowsLong100, "xxxx")
	want = append(want, tableRuleRow(nil, widths))
	want = append(want, tableRowSegs(nil, widths, false, "xxxx", "xxxx", "xxxx")...)
	want = append(want, tableRowSegs(nil, widths, false, "xxxx", "xxxx", "xxxx")...)
	rows := RenderMarkdownRows(src, 42, false)
	requireRows(t, "wrapped header", texts(rows), want)
	if n := ruleCount(rows); n != 0 {
		t.Errorf("%d rule rows between body rows", n)
	}
}

func TestTableRowsOneBodyLineAndNoBodyLines(t *testing.T) {
	widths := []int{4, 26, 4}
	one := append(tableRowSegs(nil, widths, true, "xxxx", "xxxx", "xxxx"), tableRuleRow(nil, widths))
	one = append(one, tableRowSegs(nil, widths, false, "xxxx", rowsLong100, "xxxx")...)
	rows := RenderMarkdownRows(rowsTable(rowsLong100), 42, false)
	requireRows(t, "one body line", texts(rows), one)
	if n := ruleCount(rows); n != 0 {
		t.Errorf("%d rule rows between body rows of a one-line table", n)
	}
	none := append(tableRowSegs(nil, []int{4, 4, 4}, true, "xxxx", "xxxx", "xxxx"), tableRuleRow(nil, []int{4, 4, 4}))
	requireRows(t, "no body lines", renderRows(rowsTable(), 42), none)
}

func TestTableRowsOneColumnRuleHasNoCross(t *testing.T) {
	src := "| h |\n| --- |\n| x |\n| " + rowsLong100 + " |\n| x |"
	rule := "  \x1b[2m" + strings.Repeat("─", 40) + "\x1b[0m"
	want := []string{
		"  \x1b[1mh\x1b[0m", rule,
		"  x", rule,
		"  " + rowsLong100[:40], "  " + rowsLong100[40:80], "  " + rowsLong100[80:], rule,
		"  x",
	}
	rows := RenderMarkdownRows(src, 42, false)
	requireRows(t, "one column", texts(rows), want)
	for _, r := range rows {
		if strings.Contains(r.Text, "┼") {
			t.Errorf("a cross in a one-column table: %q", r.Text)
		}
	}
	if n := ruleCount(rows); n != 2 {
		t.Errorf("%d rule rows between body rows, want 2", n)
	}
}

func TestTableRowsRuleRowForm(t *testing.T) {
	rows := RenderMarkdownRows(rowsTable(rowsF...), 42, false)
	body := rows[0].Text
	for _, r := range rows {
		if !r.Rule {
			continue
		}
		if r.Text != rows[1].Text {
			t.Errorf("rule row %q differs from the one under the header %q", r.Text, rows[1].Text)
		}
		if !strings.HasPrefix(r.Text, "  \x1b[2m") || !strings.HasSuffix(r.Text, "─\x1b[0m") {
			t.Errorf("rule row is not dim runs without a trailing space: %q", r.Text)
		}
		if strings.Count(r.Text, "┼") != 2 {
			t.Errorf("rule row %q does not cross at both separators", r.Text)
		}
		if w, hw := visibleWidth(r.Text), visibleWidth(body); w != hw {
			t.Errorf("rule row is %d wide, the header row %d", w, hw)
		}
	}
}

func visibleWidth(s string) int {
	n, in := 0, false
	for _, r := range s {
		switch {
		case r == '\x1b':
			in = true
		case in && r == 'm':
			in = false
		case !in:
			n++
		}
	}
	return n
}

func TestTableRowsQAlone(t *testing.T) {
	q := []string{rowsLong26, "xxxx", "xxxx", "xxxx"}
	want := expectedTable(nil, []int{4, 26, 4}, q)
	if len(want) != 6 {
		t.Fatalf("Q draws %d rows", len(want))
	}
	rows := RenderMarkdownRows(rowsTable(q...), 42, false)
	requireRows(t, "Q at A = 40", texts(rows), want)
	if n := ruleCount(rows); n != 0 {
		t.Errorf("Q is not tall: %d rule rows between body rows", n)
	}
}

func TestTableRowsQInsideABlockQuote(t *testing.T) {
	q := []string{rowsLong26, "xxxx", "xxxx", "xxxx"}
	var src []string
	for _, l := range strings.Split(rowsTable(q...), "\n") {
		src = append(src, "> "+l)
	}
	bar := []styledSeg{{"2", "│ "}}
	want := expectedTable(bar, []int{4, 24, 4}, q)
	if len(want) != 10 {
		t.Fatalf("Q in a quote draws %d rows", len(want))
	}
	rows := RenderMarkdownRows(strings.Join(src, "\n"), 42, false)
	requireRows(t, "Q in a block quote at A = 40", texts(rows), want)
	if n := ruleCount(rows); n != 3 {
		t.Errorf("%d rule rows between body rows, want 3", n)
	}
	for _, r := range rows {
		if !strings.HasPrefix(r.Text, "  \x1b[2m│ ") {
			t.Errorf("row without the quote's bar: %q", r.Text)
		}
	}
}

func rowsStackedTable() string {
	return "| a | b | c | d | e | f | g | h | i | j | k | l |\n|-|-|-|-|-|-|-|-|-|-|-|-|\n|1|2|3|4|5|6|7|8|9|10|11|12|\n|x|y|z|1|2|3|4|5|6|7|8|9|"
}

func TestTableRowsStackedDrawsNoRuleRow(t *testing.T) {
	rows := RenderMarkdownRows(rowsStackedTable(), 42, false)
	if len(rows) != 25 {
		t.Fatalf("stacked table draws %d rows, want 25", len(rows))
	}
	for _, r := range rows {
		if r.Rule || strings.Contains(r.Text, "┼") || strings.Contains(r.Text, "─") {
			t.Errorf("a rule row in a stacked table: %q", r.Text)
		}
	}
}

func TestTableRowsFacts(t *testing.T) {
	facts := func(rows []MarkdownRow) [][2]int {
		out := make([][2]int, len(rows))
		for i, r := range rows {
			out[i][1] = r.Line
			if r.Rule {
				out[i][0] = 1
			}
		}
		return out
	}
	check := func(what string, rows []MarkdownRow, want [][2]int) {
		t.Helper()
		if got := facts(rows); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: facts (rule, line)\n got %v\nwant %v", what, got, want)
		}
	}
	// F in rows: the header is line 1, the delimiter line 2 draws nothing, and the
	// four body lines are lines 3 to 6; the long cell's second to fourth rows are
	// not the first row of any line.
	check("F in rows", RenderMarkdownRows(rowsTable(rowsF...), 42, false), [][2]int{
		{0, 1}, {0, 0},
		{0, 3}, {1, 0},
		{0, 4}, {0, 0}, {0, 0}, {0, 0}, {1, 0},
		{0, 5}, {1, 0},
		{0, 6},
	})
	// F followed by a paragraph: the paragraph's lines follow the table's
	para := RenderMarkdownRows(rowsTable(rowsF...)+"\n\nfirst\nsecond", 42, false)
	check("F and a paragraph", para[12:], [][2]int{{0, 7}, {0, 8}, {0, 9}})
	// a stacked table: each group's first row is its body line; the blank row and
	// the repeated headers draw no first row
	stacked := RenderMarkdownRows(rowsStackedTable(), 42, false)
	var want [][2]int
	for i := 0; i < 12; i++ {
		want = append(want, [2]int{0, []int{3, 0}[min(i, 1)]})
	}
	want = append(want, [2]int{0, 0})
	for i := 0; i < 12; i++ {
		want = append(want, [2]int{0, []int{4, 0}[min(i, 1)]})
	}
	check("stacked", stacked, want)
	// a paragraph: a line that wraps draws its first row from itself
	long := strings.Repeat("word ", 20)
	check("paragraph", RenderMarkdownRows("short\n"+long+"\nlast", 42, false),
		[][2]int{{0, 1}, {0, 2}, {0, 0}, {0, 0}, {0, 3}})
	// the answer drawn as written: every source line draws its first row from itself
	src := "a\n\n" + strings.Repeat("y", 100) + "\nz"
	check("as written", RenderMarkdownRows(src, 42, true), [][2]int{{0, 1}, {0, 2}, {0, 3}, {0, 0}, {0, 0}, {0, 4}})
	asWritten := RenderMarkdownRows(rowsTable(rowsF...), 42, true)
	if ruleCount(asWritten) != 0 {
		t.Errorf("rule rows in an answer drawn as written")
	}
}

func TestTableRowsRendererKeepsTheStringResult(t *testing.T) {
	src := rowsTable(rowsF...)
	for _, raw := range []bool{false, true} {
		for _, w := range []int{42, 80} {
			if got, want := strings.Join(texts(RenderMarkdownRows(src, w, raw)), "\n"), RenderMarkdown(src, w, raw); got != want {
				t.Errorf("raw=%v width %d: rows join to %q, RenderMarkdown gives %q", raw, w, got, want)
			}
		}
	}
}

// With colour off, under TERM=dumb, in a terminal smaller than 80x24 and with
// /raw on, F is drawn as written and no rule row appears.
func TestTableRowsFAsWrittenInPlainModes(t *testing.T) {
	src := rowsTable(rowsF...)
	// check asserts the answer's rows in sequence: each source line of F drawn
	// as written after the answer's indent, the long line wrapped onto as many
	// rows as the width needs, and nothing else between the approval line and
	// the blank row after the answer.
	check := func(what, v string, w int) {
		t.Helper()
		// The frame's own fallback rules are full-width rows; none is the answer's.
		var kept []string
		for _, r := range strings.Split(v, "\n") {
			if r != strings.Repeat("─", w) {
				kept = append(kept, r)
			}
		}
		if body := strings.Join(kept, "\n"); strings.Contains(body, "─") || strings.Contains(body, "┼") {
			t.Errorf("%s: a rule row in the frame:\n%s", what, v)
		}
		var want []string
		for _, line := range strings.Split(src, "\n") {
			for len(line) > w-2 {
				want = append(want, "  "+line[:w-2])
				line = line[w-2:]
			}
			want = append(want, "  "+line)
		}
		var got []string
		in := false
		for _, r := range strings.Split(v, "\n") {
			r = strings.TrimRight(r, " ")
			if !in {
				in = strings.HasPrefix(r, "✓ approved")
				continue
			}
			if r == "" {
				break
			}
			got = append(got, r)
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s: F is not drawn as written; rows:\n%s\nwant:\n%s\nframe:\n%s",
				what, strings.Join(got, "\n"), strings.Join(want, "\n"), v)
		}
	}
	frame := func(a *App, w, h int) string {
		a.Update(tea.WindowSizeMsg{Width: w, Height: h})
		addTurn(a, "t1", 1, "approved", "q", src)
		approveBy(a, "t1", "alpha")
		return a.View()
	}
	asciiProfile(t)
	off := chatApp(t)
	off.terminalCapabilities = TerminalCapabilities{}
	check("colour off", frame(off, 80, 24), 80)

	t.Setenv("TERM", "dumb")
	dumb := chatApp(t)
	dumb.terminalCapabilities = DetectTerminalCapabilities()
	check("dumb", frame(dumb, 80, 24), 80)
	t.Setenv("TERM", "xterm")

	check("narrow", frame(chatApp(t), 79, 24), 79)
	check("short", frame(chatApp(t), 80, 23), 80)

	raw := chatApp(t)
	raw.input.SetValue("/raw on")
	press(raw, tea.KeyMsg{Type: tea.KeyEnter})
	if !raw.rawMode {
		t.Fatal("/raw on did not turn raw mode on")
	}
	check("raw on", frame(raw, 80, 24), 80)
}

// The reference frames of F: the whole frame at 80x24 and the renderer's output
// at A = 40.
func TestTableRowsFReferenceFrames(t *testing.T) {
	src := rowsTable(rowsF...)
	v := mdFrame(t, src, 80, 24)
	assertFits(t, "F", v, 80, 24)
	assertGolden(t, "md-table-tall-80x24", v)
	assertGolden(t, "md-table-tall-width40", strings.Join(renderRows(src, 42), "\n"))
}

// Tables of 10,000 and of 20,000 body lines, each with a cell that wraps at
// A = 40, render in time proportional to their length (addendum 2 section 5,
// by doubling).
func TestTableRowsTallTableBounds(t *testing.T) {
	line := "| x | " + rowsLong100 + " | zzz |\n"
	src := func(lines int) string {
		return "| a | b | c |\n|---|---|---|\n" + strings.Repeat(line, lines)
	}
	for _, lines := range []int{10000, 20000} {
		rows := RenderMarkdownRows(src(lines), 42, false)
		if want := 2 + 4*lines + lines - 1; len(rows) != want {
			t.Errorf("%d body lines drew %d rows, want %d", lines, len(rows), want)
		}
	}
	checkLinearTimeAt(t, "tall table", true, func(n int) (string, int) {
		return src(n / len(line)), 42
	})
}

// The transcript tab shows a message as the engine sent it: an answer holding F
// is not drawn as a table there, so its rows have no rule row.
func TestTableRowsTranscriptRowsUnchanged(t *testing.T) {
	src := rowsTable(rowsF...)
	s := NewState()
	in := transcriptInput{content: NewContentCache(), items: []wire.TranscriptItem{
		{ID: "m1", Ref: "msg:m1", ByteLen: int64(len(src))},
	}}
	in.content.Store("msg:m1", src, nil)
	lines := transcriptLines(s, "t1", in, 80)
	for _, l := range lines {
		if strings.Contains(l, "┼") || strings.Contains(l, "─") {
			t.Errorf("a drawn rule in the transcript: %q", l)
		}
	}
	long := "| xxxx | " + rowsLong100 + " | xxxx |"
	want := []string{
		"transcript of turn t1", "", "message m1",
		"  | xxxx | xxxx | xxxx |",
		"  | --- | --- | --- |",
		"  | xxxx | xxxx | xxxx |",
		"  " + long[:78],
		"  " + long[78:],
		"  | xxxx | xxxx | xxxx |",
		"  | xxxx | xxxx | xxxx |",
		"",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("transcript rows:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}
