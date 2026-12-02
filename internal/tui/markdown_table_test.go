package tui

import (
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
)

const (
	tableSep  = "\x1b[2m │ \x1b[0m"
	tableBold = "\x1b[1m"
	tableEnd  = "\x1b[0m"
)

func boldCell(s string) string { return tableBold + s + tableEnd }

func TestMarkdownTableInRows(t *testing.T) {
	in := "| Name | Qty | Price |\n|:-----|:---:|------:|\n| a | 1 | 2.5 |\n| bb | 22 | 10 |\n| ccc | 3 | 100 |\n| d | 4 | 1 |"
	for _, w := range []int{80, 40} {
		checkRows(t, in, w,
			"  "+boldCell("Name")+"\x1b[2m │ \x1b[0m"+boldCell("Qty")+"\x1b[2m │ \x1b[0m"+boldCell("Price"),
			"  \x1b[2m─────┼─────┼──────\x1b[0m",
			"  a   "+tableSep+" 1 "+tableSep+"  2.5",
			"  bb  "+tableSep+"22 "+tableSep+"   10",
			"  ccc "+tableSep+" 3 "+tableSep+"  100",
			"  d   "+tableSep+" 4 "+tableSep+"    1")
	}
}

func TestMarkdownTableNarrowsAndWrapsALongCell(t *testing.T) {
	// the first table with one long cell, at 40 columns
	in := "| Name | Qty | Price |\n|:-----|:---:|------:|\n| a | 1 | 2.5 |\n| bb | 22 | 10 |\n| ccc | 3 | 100 |\n| a name long enough to wrap inside its column | 4 | 1 |"
	checkRows(t, in, 40,
		"  "+boldCell("Name")+"                    "+tableSep+boldCell("Qty")+tableSep+boldCell("Price"),
		"  \x1b[2m─────────────────────────┼─────┼──────\x1b[0m",
		"  a                       "+tableSep+" 1 "+tableSep+"  2.5",
		"  \x1b[2m─────────────────────────┼─────┼──────\x1b[0m",
		"  bb                      "+tableSep+"22 "+tableSep+"   10",
		"  \x1b[2m─────────────────────────┼─────┼──────\x1b[0m",
		"  ccc                     "+tableSep+" 3 "+tableSep+"  100",
		"  \x1b[2m─────────────────────────┼─────┼──────\x1b[0m",
		"  a name long enough to wr"+tableSep+" 4 "+tableSep+"    1",
		"  ap inside its column    "+tableSep+"   "+tableSep+"     ")
}

func TestMarkdownTableStackedWhenFloorsDoNotFit(t *testing.T) {
	in := "| a | b | c | d | e | f | g | h | i | j | k | l |\n|-|-|-|-|-|-|-|-|-|-|-|-|\n|1|2|3|4|5|6|7|8|9|10|11|12|\n|x|y|z|1|2|3|4|5|6|7|8|9|"
	var want []string
	for i, h := range strings.Split("abcdefghijkl", "") {
		want = append(want, "  "+boldCell(h)+": "+[]string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12"}[i])
	}
	want = append(want, "  ")
	for i, h := range strings.Split("abcdefghijkl", "") {
		want = append(want, "  "+boldCell(h)+": "+[]string{"x", "y", "z", "1", "2", "3", "4", "5", "6", "7", "8", "9"}[i])
	}
	checkRows(t, in, 40, want...)
}

func TestMarkdownTableStackedWidths(t *testing.T) {
	// natural widths 1, 20, 20, 20, 20, 20 at a content width of 38: the
	// floors (1+6*5) and separators (15) are 46, so it is stacked
	cell := strings.Repeat("x", 20)
	in := "|a|" + strings.Repeat(cell+"|", 5) + "\n" + strings.Repeat("|-", 6) + "|\n|1|" + strings.Repeat("y|", 5)
	want := []string{"  " + boldCell("a") + ": 1"}
	for i := 0; i < 5; i++ {
		want = append(want, "  "+boldCell(cell)+": y")
	}
	checkRows(t, in, 40, want...)
	// the same at a width where the floors fit is drawn in rows
	rows := renderRows(in, 80)
	if len(rows) != 4 || !strings.Contains(rows[2], "┼") {
		t.Errorf("not in rows: %q", rows)
	}
}

func TestMarkdownTableColumnWithReplacementNeverUnderSix(t *testing.T) {
	// U+202E is shown as a six-cell visible replacement; the column that
	// holds it is six wide at every width at which the table is in rows
	in := "| h | \u202e |\n|-|-|\n| 1 | 2 |"
	for _, w := range []int{80, 40, 12} {
		checkRows(t, in, w,
			"  "+boldCell("h")+tableSep+boldCell("\\u202e"),
			"  \x1b[2m──┼───────\x1b[0m",
			"  1"+tableSep+"2")
	}
	// narrower, the table is stacked and the replacement is still whole
	checkRows(t, in, 11,
		"  "+boldCell("h")+": 1",
		"  "+boldCell("\\u202e")+": 2")
	checkRows(t, in, 8,
		"  "+boldCell("h")+": 1",
		"  "+boldCell("\\u202e"),
		"  : 2")
}

func TestMarkdownTableHeaderOnly(t *testing.T) {
	in := "|aaaaa|bbbbb|ccccc|ddddd|eeeee|fffff|\n|-|-|-|-|-|-|"
	var want []string
	for _, h := range []string{"aaaaa", "bbbbb", "ccccc", "ddddd", "eeeee", "fffff"} {
		want = append(want, "  "+boldCell(h))
	}
	checkRows(t, in, 40, want...)
	checkRows(t, strings.Repeat("| ", 12)+"|\n"+strings.Repeat("|-", 12)+"|\n"+strings.Repeat("| ", 12)+"|", 40, "  ")
	checkRows(t, strings.Repeat("| ", 12)+"|\n"+strings.Repeat("|-", 12)+"|", 40, "  ")
	// mixed header: an empty header cell still draws its (blank) line
	mixed := "| a |" + strings.Repeat(" |", 11) + "\n" + strings.Repeat("|-", 12) + "|"
	want = []string{"  " + boldCell("a")}
	for i := 0; i < 11; i++ {
		want = append(want, "  ")
	}
	checkRows(t, mixed, 40, want...)
}

func TestMarkdownTableStackedEmptyCells(t *testing.T) {
	in := "| a | | c | d | e | f | g | h | i |\n|-|-|-|-|-|-|-|-|-|\n| 1 | 2 | | | | | | | |\n| | | | | | | | | |"
	got := renderRows(in, 20)
	want := []string{"  " + boldCell("a") + ": 1", "  2"}
	for _, h := range strings.Split("cdefghi", "") {
		want = append(want, "  "+boldCell(h)+":")
	}
	want = append(want, "  ")
	for _, h := range strings.Split("acdefghi", "") {
		want = append(want, "  "+boldCell(h)+":")
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestMarkdownTableCells(t *testing.T) {
	for _, w := range []int{80, 40} {
		checkRows(t, "| a \\| b | c\\\\|\n|-|-|\n|x|y|", w,
			"  "+boldCell("a | b")+tableSep+boldCell("c\\"),
			"  \x1b[2m──────┼───\x1b[0m",
			"  x    "+tableSep+"y")
		checkRows(t, "| a | b |\n|-|-|\n| 1 | 2 | 3 | 4\n| 5\n\nz", w,
			"  "+boldCell("a")+tableSep+boldCell("b"),
			"  \x1b[2m──┼──────────\x1b[0m",
			"  1"+tableSep+"2 | 3 | 4",
			"  5"+tableSep,
			"  ",
			"  z")
		// a body line with no pipe is a one-cell row
		checkRows(t, "| a | b |\n|-|-|\nplain", w,
			"  "+boldCell("a")+"    "+tableSep+boldCell("b"),
			"  \x1b[2m──────┼──\x1b[0m",
			"  plain"+tableSep)
	}
	// the same body line, stacked
	checkRows(t, "| aaaaaaaaaa | bbbbbbbbbb |\n|-|-|\n| 1 | 2 | 3 | 4", 16,
		"  "+boldCell("aaaaaaaaaa")+": 1",
		"  "+boldCell("bbbbbbbbbb")+": 2 ",
		"  | 3 | 4")
	cols := "| aaaaaaaaaa | bbbbbbbbbb | c | d | e | f | g | h | i |\n|-|-|-|-|-|-|-|-|-|\n| 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9 | 10 | 11"
	checkRows(t, cols, 80,
		"  "+boldCell("aaaaaaaaaa")+tableSep+boldCell("bbbbbbbbbb")+tableSep+boldCell("c")+tableSep+boldCell("d")+tableSep+boldCell("e")+tableSep+boldCell("f")+tableSep+boldCell("g")+tableSep+boldCell("h")+tableSep+boldCell("i"),
		"  \x1b[2m───────────┼────────────┼───┼───┼───┼───┼───┼───┼────────────\x1b[0m",
		"  1         "+tableSep+"2         "+tableSep+"3"+tableSep+"4"+tableSep+"5"+tableSep+"6"+tableSep+"7"+tableSep+"8"+tableSep+"9 | 10 | 11")
	checkRows(t, cols, 40,
		"  "+boldCell("aaaaaaaaaa")+": 1",
		"  "+boldCell("bbbbbbbbbb")+": 2",
		"  "+boldCell("c")+": 3",
		"  "+boldCell("d")+": 4",
		"  "+boldCell("e")+": 5",
		"  "+boldCell("f")+": 6",
		"  "+boldCell("g")+": 7",
		"  "+boldCell("h")+": 8",
		"  "+boldCell("i")+": 9 | 10 | 11")
}

func TestMarkdownTableNeedsExactDelimiterCellCount(t *testing.T) {
	// 65 columns is drawn as written: two paragraph lines, wrapped
	head, rule := strings.Repeat("|a", 65)+"|", strings.Repeat("|-", 65)+"|"
	in := head + "\n" + rule
	checkRows(t, in, 80,
		"  "+head[:78], "  "+head[78:], "  "+rule[:78], "  "+rule[78:])
	checkRows(t, in, 40,
		"  "+head[:38], "  "+head[38:76], "  "+head[76:114], "  "+head[114:],
		"  "+rule[:38], "  "+rule[38:76], "  "+rule[76:114], "  "+rule[114:])
	for _, w := range []int{80, 40} {
		checkRows(t, "| a | b |\n|-|-|-|", w, "  | a | b |", "  |-|-|-|")
	}
}

func TestMarkdownTableVersusOtherBlocks(t *testing.T) {
	for _, w := range []int{80, 40} {
		checkRows(t, "foo\n---", w, "  \x1b[1mfoo\x1b[0m")
		checkRows(t, "- a | b\n|-|-|", w, "  • a | b", "  |-|-|")
		// a header ends a paragraph in progress
		checkRows(t, "text\na | b\n-|-\n1 | 2", w,
			"  text",
			"  "+boldCell("a")+tableSep+boldCell("b"),
			"  \x1b[2m──┼──\x1b[0m",
			"  1"+tableSep+"2")
		// a body ends at a line that starts one of blocks 1 to 6
		checkRows(t, "a|b\n-|-\n1|2\n# h", w,
			"  "+boldCell("a")+tableSep+boldCell("b"),
			"  \x1b[2m──┼──\x1b[0m",
			"  1"+tableSep+"2",
			"  \x1b[1;4mh\x1b[0m")
	}
}

func TestMarkdownTableInQuoteUsesQuoteWidth(t *testing.T) {
	// at 80 the quote leaves 76 cells: a 71-cell note fits an unquoted
	// table's 78 but not the quote's, so it wraps in the quote
	note := strings.Repeat("word ", 14) + "words"
	in := "> | Name | Note |\n> |---|---|\n> | a | " + note + " |"
	checkRows(t, in, 80,
		"  "+dimBar+boldCell("Name")+tableSep+boldCell("Note"),
		"  \x1b[2m│ ─────┼"+strings.Repeat("─", 70)+"\x1b[0m",
		"  "+dimBar+"a   "+tableSep+note[:69],
		"  "+dimBar+"    "+tableSep+note[69:])
	checkRows(t, in, 40,
		"  "+dimBar+boldCell("Name")+tableSep+boldCell("Note"),
		"  \x1b[2m│ ─────┼──────────────────────────────\x1b[0m",
		"  "+dimBar+"a   "+tableSep+"word word word word word word",
		"  "+dimBar+"    "+tableSep+" word word word word word wor",
		"  "+dimBar+"    "+tableSep+"d word word words")
}

func TestMarkdownTableInListItem(t *testing.T) {
	in := "- | a | b |\n  |-|-|\n  | 1 | 2 |"
	for _, w := range []int{80, 40} {
		checkRows(t, in, w,
			"  • "+boldCell("a")+tableSep+boldCell("b"),
			"    \x1b[2m──┼──\x1b[0m",
			"    1"+tableSep+"2")
	}
	// the item's text column is two cells in, so the table is narrowed by two
	long := "| a | " + strings.Repeat("word ", 14) + "words |"
	checkRows(t, "- "+long+"\n  |-|-|\n  | 1 | 2 |", 40,
		"  • "+boldCell("a")+tableSep+boldCell("word word word word word word wo"),
		"     "+tableSep+boldCell("rd word word word word word word"),
		"     "+tableSep+boldCell(" word words"),
		"    \x1b[2m──┼"+strings.Repeat("─", 33)+"\x1b[0m",
		"    1"+tableSep+"2")
}

func TestMarkdownTableRowsFitEveryWidth(t *testing.T) {
	inputs := []string{
		"| Name | Qty | Price |\n|:--|:-:|--:|\n| a | 1 | 2.5 |\n| bb | \u202e | 10 |",
		"| a | b |\n|-|-|\n| 1 | 2 | 3 | 4\n| 5",
		"> | a | b | c |\n> |-|-|-|\n> | \u202e | verylongwordhere | 日本語日本語 |",
		"- | a | b |\n  |-|-|\n  | 1 | 2 |",
	}
	for _, in := range inputs {
		for w := 8; w <= 120; w++ {
			var plain []string
			for _, r := range renderRows(in, w) {
				r = sgrRe.ReplaceAllString(r, "")
				if got := runewidth.StringWidth(r); got > w {
					t.Fatalf("%q at %d: row %q is %d wide", in, w, r, got)
				}
				plain = append(plain, r)
			}
			// a visible replacement is never split across rows
			if got, want := strings.Count(strings.Join(plain, "\n"), `\u202e`), strings.Count(in, "\u202e"); got != want {
				t.Fatalf("%q at %d: %d whole replacements drawn, want %d: %q", in, w, got, want, plain)
			}
		}
	}
}

func TestNarrowColumnsMatchesOneCellAtATime(t *testing.T) {
	for _, nat := range [][]int{{30, 30, 30}, {1, 20, 20, 20, 20, 20}, {5, 40, 7, 40, 3}, {10, 10, 10}, {100, 2}} {
		for avail := 8; avail <= 130; avail++ {
			want, wantOK := narrowOneAtATime(nat, avail)
			got, ok := narrowColumns(nat, avail)
			if ok != wantOK || (ok && !equalInts(got, want)) {
				t.Fatalf("%v at %d: got %v %v, want %v %v", nat, avail, got, ok, want, wantOK)
			}
		}
	}
}

func narrowOneAtATime(nat []int, avail int) ([]int, bool) {
	w := append([]int(nil), nat...)
	total := func() int {
		s := 3 * (len(w) - 1)
		for _, x := range w {
			s += x
		}
		return s
	}
	for total() > avail {
		pick := -1
		for c := range w {
			if w[c] > min(nat[c], 6) && (pick < 0 || w[c] >= w[pick]) {
				pick = c
			}
		}
		if pick < 0 {
			return nil, false
		}
		w[pick]--
	}
	return w, true
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
