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
	in := "| Name | Note |\n|---|---|\n| a | this is a rather long cell that has to wrap inside its column |\n| b | short |"
	checkRows(t, in, 40,
		"  "+boldCell("Name")+"\x1b[2m │ \x1b[0m"+boldCell("Note"),
		"  \x1b[2m─────┼────────────────────────────────\x1b[0m",
		"  a   "+tableSep+"this is a rather long cell that",
		"      "+tableSep+" has to wrap inside its column",
		"  b   "+tableSep+"short")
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
	rows := renderRows(in, 40)
	if len(rows) != 6 || rows[0] != "  "+boldCell("a")+": 1" {
		t.Errorf("not stacked: %q", rows)
	}
	// the same at a width where the floors fit is drawn in rows
	if rows := renderRows(in, 80); !strings.Contains(strings.Join(rows, "\n"), "┼") {
		t.Errorf("not in rows: %q", rows)
	}
}

func TestMarkdownTableColumnWithReplacementNeverUnderSix(t *testing.T) {
	// U+202E is shown as a six-cell visible replacement
	in := "| h | \u202e |\n|-|-|\n| 1 | 2 |"
	for _, w := range []int{16, 14} {
		for _, r := range renderRows(in, w) {
			if got := runewidth.StringWidth(sgrRe.ReplaceAllString(r, "")); got > w {
				t.Errorf("row %q is %d wide at %d", r, got, w)
			}
		}
	}
	rows := renderRows(in, 12)
	if !strings.Contains(strings.Join(rows, "\n"), "─┼──────") {
		t.Errorf("second column narrower than six: %q", rows)
	}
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
	checkRows(t, "| a \\| b | c\\\\|\n|-|-|\n|x|y|", 80,
		"  "+boldCell("a | b")+"\x1b[2m │ \x1b[0m"+boldCell("c\\"),
		"  \x1b[2m──────┼───\x1b[0m",
		"  x    "+tableSep+"y")
	checkRows(t, "| a | b |\n|-|-|\n| 1 | 2 | 3 | 4\n| 5\n\nz", 80,
		"  "+boldCell("a")+"\x1b[2m │ \x1b[0m"+boldCell("b"),
		"  \x1b[2m──┼──────────\x1b[0m",
		"  1"+tableSep+"2 | 3 | 4",
		"  5"+tableSep,
		"  ",
		"  z")
	// the same body line, stacked
	checkRows(t, "| aaaaaaaaaa | bbbbbbbbbb |\n|-|-|\n| 1 | 2 | 3 | 4", 16,
		"  "+boldCell("aaaaaaaaaa")+": 1",
		"  "+boldCell("bbbbbbbbbb")+": 2 ",
		"  | 3 | 4")
}

func TestMarkdownTableNeedsExactDelimiterCellCount(t *testing.T) {
	cols := strings.Repeat("|a", 65) + "|\n" + strings.Repeat("|-", 65) + "|"
	rows := renderRows(cols, 80)
	if !strings.HasPrefix(strings.Join(rows, ""), "  "+strings.Repeat("|a", 65)[:10]) || strings.Contains(strings.Join(rows, ""), "┼") {
		t.Errorf("65 columns is not drawn as written: %q", rows)
	}
	checkRows(t, "| a | b |\n|-|-|-|", 80, "  | a | b |", "  |-|-|-|")
}

func TestMarkdownTableVersusOtherBlocks(t *testing.T) {
	checkRows(t, "foo\n---", 80, "  \x1b[1mfoo\x1b[0m")
	checkRows(t, "- a | b\n|-|-|", 80, "  • a | b", "  |-|-|")
	// a header ends a paragraph in progress
	checkRows(t, "text\na | b\n-|-\n1 | 2", 80,
		"  text",
		"  "+boldCell("a")+"\x1b[2m │ \x1b[0m"+boldCell("b"),
		"  \x1b[2m──┼──\x1b[0m",
		"  1"+tableSep+"2")
	// a body ends at a line that starts one of blocks 1 to 6
	checkRows(t, "a|b\n-|-\n1|2\n# h", 80,
		"  "+boldCell("a")+"\x1b[2m │ \x1b[0m"+boldCell("b"),
		"  \x1b[2m──┼──\x1b[0m",
		"  1"+tableSep+"2",
		"  \x1b[1;4mh\x1b[0m")
}

func TestMarkdownTableInQuoteUsesQuoteWidth(t *testing.T) {
	in := "> | Name | Note |\n> |---|---|\n> | a | this is a long cell for the quote |"
	checkRows(t, in, 30,
		"  "+dimBar+boldCell("Name")+"\x1b[2m │ \x1b[0m"+boldCell("Note"),
		"  \x1b[2m│ ─────┼────────────────────\x1b[0m",
		"  "+dimBar+"a   "+tableSep+"this is a long cell",
		"  "+dimBar+"    "+tableSep+" for the quote")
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
			for _, r := range renderRows(in, w) {
				if got := runewidth.StringWidth(sgrRe.ReplaceAllString(r, "")); got > w {
					t.Fatalf("%q at %d: row %q is %d wide", in, w, r, got)
				}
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
