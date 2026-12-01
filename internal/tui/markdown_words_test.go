package tui

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
)

// wordRows lays text out by the word rule on rows of width cells, as strings.
func wordRows(text string, width int) []string {
	var out []string
	for _, r := range wrapWords(plainToks(stText(text), 0), width) {
		var b strings.Builder
		for _, t := range r {
			b.WriteString(t.text)
		}
		out = append(out, b.String())
	}
	return out
}

func checkWordRows(t *testing.T, text string, width int, want ...string) {
	t.Helper()
	if got := wordRows(text, width); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("%q in %d: got %q want %q", text, width, got, want)
	}
}

func TestWrapWordsRule(t *testing.T) {
	spaces := strings.Repeat(" ", 20)
	checkWordRows(t, "", 10, "")
	checkWordRows(t, spaces, 10, spaces[:10], spaces[:10])
	checkWordRows(t, "aaa bbb ccc ddd", 8, "aaa bbb ", "ccc ddd")
	// leading spaces are placed once, before the word
	checkWordRows(t, "    abcdefgh", 10, "    ", "abcdefgh")
	checkWordRows(t, "    abcdefghijkl", 10, "    abcdef", "ghijkl")
	checkWordRows(t, strings.Repeat(" ", 14)+"abcdefgh", 10, spaces[:10], "    ", "abcdefgh")
	checkWordRows(t, strings.Repeat(" ", 10)+"word", 10, spaces[:10], "word")
	// the spaces between words that do not fit are not drawn
	checkWordRows(t, "a"+spaces+"b", 10, "a         ", "b")
	// trailing spaces are all drawn
	checkWordRows(t, "a"+spaces, 10, "a         ", spaces[:10], spaces[:1])
	// a word wider than a row starts a row and goes by the unit rule
	long := strings.Repeat("x", 25)
	checkWordRows(t, "ab "+long+" cd ef", 10, "ab ", "xxxxxxxxxx", "xxxxxxxxxx", "xxxxx cd ", "ef")
}

func TestWrapWordsKeepsSpansWhole(t *testing.T) {
	// a code span is one word: it moves whole and keeps its spaces
	checkRows(t, "abcdefgh `a      b` x", 14, "  abcdefgh ", "  "+codeSGR+"a      b\x1b[0m x")
	checkRows(t, "ab $a   b$ x", 10, "  ab ", "  $a   b$ ", "  x")
	// wider than a row: split by the unit rule, every space drawn
	rows := renderRows("`"+strings.Repeat("a ", 20)+"`", 10)
	if got := strings.Count(strings.Join(rows, ""), " "); got != 20+2*len(rows) {
		t.Errorf("spaces of a long code span: %d in %q", got, rows)
	}
}

func TestWrapWordsReplacementIsPartOfItsWord(t *testing.T) {
	rows := renderRows("ab x\u202e\u202ey cd", 12)
	for _, r := range rows {
		if strings.Contains(r, "\\u20") && !strings.Contains(r, "\\u202e") {
			t.Errorf("replacement split in %q", r)
		}
	}
}

func TestWordWrapProseAt190IsCapped(t *testing.T) {
	words := strings.TrimSpace(strings.Repeat("lorem ipsum dolor ", 40))
	for _, in := range []string{words, "# " + words, "> " + words, "- " + words} {
		for _, row := range renderRows(in, 190) {
			plain := sgrRe.ReplaceAllString(row, "")
			if strings.HasSuffix(strings.TrimRight(plain, " "), "o") || strings.Contains(plain, "dolo ") {
				t.Errorf("%q: a word is split in %q", in, plain)
			}
		}
	}
	rows := renderRows(words, 190)
	for _, r := range rows {
		if w := runewidth.StringWidth(strings.TrimPrefix(r, "  ")); w > 100 {
			t.Errorf("row of %d cells", w)
		}
	}
	if len(rows) < 2 {
		t.Fatal("not wrapped")
	}
	// a quote holds 100 after the bar; an item with text at column eight ends at cell 108
	q := renderRows("> "+words, 190)
	if w := runewidth.StringWidth(sgrRe.ReplaceAllString(q[0], "")) - 4; w < 90 || w > 100 {
		t.Errorf("quote row holds %d cells", w)
	}
	item := renderRows(strings.Repeat(" ", 6)+"- "+words, 190)
	if w := runewidth.StringWidth(item[0]); w > 108 || w < 106 {
		t.Errorf("item row ends at cell %d", w)
	}
	br := renderRows("---", 190)
	if got := utf8.RuneCountInString(strings.TrimPrefix(sgrRe.ReplaceAllString(br[0], ""), "  ")); got != 100 {
		t.Errorf("thematic break is %d cells", got)
	}
	code := strings.Repeat("c", 150)
	if rows := renderRows("```\n"+code+"\n```", 190); len(rows) != 1 {
		t.Errorf("fenced 150 cells wrapped: %d rows", len(rows))
	}
}

// positionTotal is the characters of an item counted as chatRows counts them:
// what each row draws plus the spaces it leaves undrawn.
func positionTotal(rows []string, undrawn []int) int {
	n := 0
	for i, r := range rows {
		n += utf8.RuneCountInString(strings.TrimPrefix(sgrRe.ReplaceAllString(r, ""), contentPrefix))
		if i < len(undrawn) {
			n += undrawn[i]
		}
	}
	return n
}

func TestWordWrapPositionsDoNotDependOnWidth(t *testing.T) {
	text := "a" + strings.Repeat(" ", 200) + "b"
	var totals []int
	for _, w := range []int{80, 100} {
		rows, undrawn := renderAnswerRows(text, w, false, false)
		if len(rows) != 2 || !strings.HasSuffix(rows[1], "b") {
			t.Fatalf("at %d: %q", w, rows)
		}
		totals = append(totals, positionTotal(rows, undrawn))
		prows, pundrawn := promptLines(text, w)
		if got := positionTotal(prows, pundrawn); got != len(text) {
			t.Errorf("prompt at %d counts %d, want %d", w, got, len(text))
		}
	}
	if totals[0] != len(text) || totals[1] != len(text) {
		t.Errorf("answer positions %v, want %d at both widths", totals, len(text))
	}
}

func TestWordWrapThroughTheApp(t *testing.T) {
	v := mdFrame(t, "a"+strings.Repeat(" ", 200)+"b", 80, 40)
	lines := strings.Split(v, "\n")
	found := false
	for i, l := range lines {
		if strings.HasPrefix(l, "  a ") && i+1 < len(lines) && strings.TrimRight(lines[i+1], " ") == "  b" {
			found = true
		}
	}
	if !found {
		t.Errorf("a and b rows not found in\n%s", v)
	}
	// raw: every space drawn, unit rule
	if rows := plainRows("a"+strings.Repeat(" ", 200)+"b", 80); !strings.Contains(strings.Join(rows, ""), strings.Repeat(" ", 200)) {
		t.Error("raw view lost spaces")
	}
}

func TestWordWrapIsLinear(t *testing.T) {
	for _, gap := range []int{10, 0} {
		name := "no space"
		if gap > 0 {
			name = "a space every tenth unit"
		}
		checkLinearTime(t, name, true, func(n int) string {
			var b strings.Builder
			for i := 0; b.Len() < n; i++ {
				if gap > 0 && i%gap == gap-1 {
					b.WriteByte(' ')
				} else {
					b.WriteByte('x')
				}
			}
			return b.String()
		})
	}
}
