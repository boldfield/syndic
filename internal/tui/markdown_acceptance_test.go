package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// mdFrameFixtures are the sources of the reference frames of v6 addendum 2
// section 5, last line. Each is drawn at 80x24 through the App and at width 40 through the renderer (OQ-13).
var mdFrameFixtures = []struct{ name, md string }{
	{"table-fits", "| Name | Qty | Price |\n|:-----|:---:|------:|\n| a | 1 | 2.5 |\n| bb | 22 | 10 |\n| ccc | 3 | 100 |\n| d | 4 | 1 |"},
	{"table-narrowed", "| Name | Qty | Price |\n|:-----|:---:|------:|\n| a | 1 | 2.5 |\n| a name long enough to wrap inside its column at both widths of the terminal, which is why it is so very long | 22 | 10 |\n| ccc | 3 | 100 |"},
	{"table-stacked", "| alpha-one | beta-two | gamma-3 | delta-4 | epsilon5 | zeta-six | eta-seven | theta-8 | iota-nine | kappa-ten | lambda-11 |\n|-|-|-|-|-|-|-|-|-|-|-|\n| 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9 | 10 | 11 |"},
	{"quote-list", "> A quote of two paragraphs, the first long enough to wrap at forty columns.\n>\n> - a bullet in the quote\n> - another bullet that is long enough to wrap inside the quote\n>\n> The second paragraph."},
	{"task-list", "- [ ] open task\n- [x] done task\n- [X] a finished task whose text is long enough to wrap at forty columns\n- plain bullet"},
	{"item-fence", "- an item with code:\n\n  ```go\n  x := 1\n  ```\n\n- the next item"},
}

func mdFrame(t *testing.T, md string, w, h int) string {
	t.Helper()
	asciiProfile(t)
	a := chatApp(t)
	a.workDir = "/ws/alpha"
	a.Update(tea.WindowSizeMsg{Width: w, Height: h})
	addTurn(a, "t1", 1, "approved", "q", md)
	approveBy(a, "t1", "alpha")
	return a.View()
}

// The reference frames of section 5, last line, under OQ-13: the six at 80x24
// are whole chat-tab frames through the App; the six at 40 are the renderer's
// output at an available width of 40, since the App is in plain mode there.
func TestMarkdownReferenceFrames(t *testing.T) {
	for _, f := range mdFrameFixtures {
		t.Run(f.name+"-80x24", func(t *testing.T) {
			v := mdFrame(t, f.md, 80, 24)
			assertFits(t, f.name, v, 80, 24)
			onlyStyleEscapes(t, f.name, v)
			if !strings.Contains(v, "[chat]") || !strings.Contains(v, "tab: switch") {
				t.Errorf("not a whole chat tab frame:\n%s", v)
			}
			if f.name != "task-list" && !strings.Contains(v, "\x1b[") {
				t.Errorf("no Markdown styles in the frame:\n%s", v)
			}
			assertGolden(t, "md-"+f.name+"-80x24", v)
		})
		t.Run(f.name+"-width40", func(t *testing.T) {
			rows := renderRows(f.md, 40)
			for _, row := range rows {
				if ansi.StringWidth(row) > 40 {
					t.Errorf("row wider than 40: %q", row)
				}
			}
			out := strings.Join(rows, "\n")
			onlyStyleEscapes(t, f.name, out)
			if f.name != "task-list" && !strings.Contains(out, "\x1b[") {
				t.Errorf("no Markdown styles in the output:\n%s", out)
			}
			assertGolden(t, "md-"+f.name+"-width40", out)
		})
	}
}

// mdHostile holds an escape sequence, a carriage return and a bidirectional
// override inside a table cell, a block quote, a link destination, an info
// string and a math span.
const mdHostile = "| a\x1b[31m | b\rc \u202e |\n|-|-|\n| \u202e | x\x1b[0m\r |\n\n" +
	"> quote \x1b[31m \r \u202e\n\n" +
	"[l](https://e.io/\x1b[31m\r\u202e)\n\n" +
	"```sh \x1b[2J\r\u202e\ncode\n```\n\n" +
	"$m\x1b[31m\r\u202e$"

// mdHostileRows are the exact rows of mdHostile where its widest row fits: each
// byte is its visible replacement, whole, with the styles of its construct.
var mdHostileRows = []string{
	"  \x1b[1ma\\x1b[31m\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mb\\x0dc \\u202e\x1b[0m",
	"  \x1b[2m──────────┼──────────────\x1b[0m",
	"  \\u202e   \x1b[2m │ \x1b[0mx\\x1b[0m\\x0d",
	"  ",
	"  \x1b[2m│ \x1b[0mquote \\x1b[31m \\x0d \\u202e",
	"  ",
	"  l (\x1b[4mhttps://e.io/\\x1b[31m\\x0d\\u202e\x1b[0m)",
	"  ",
	"  [sh \\x1b[2J\\x0d\\u202e]",
	"    \x1b[36mcode\x1b[0m",
	"  ",
	"  $m\\x1b[31m\\x0d\\u202e$",
}

func TestMarkdownHostileBytesAreWholeReplacements(t *testing.T) {
	want := map[string]int{
		`\x1b`:   strings.Count(mdHostile, "\x1b"),
		`\x0d`:   strings.Count(mdHostile, "\r"),
		`\u202e`: strings.Count(mdHostile, "\u202e"),
	}
	// at 40 the renderer's rows are exact (OQ-13), and at 80 so are the chat tab's
	for _, w := range []int{80, 40} {
		if got := renderRows(mdHostile, w); strings.Join(got, "\n") != strings.Join(mdHostileRows, "\n") {
			t.Errorf("renderer at %d:\n got %q\nwant %q", w, got, mdHostileRows)
		}
	}
	v := mdFrame(t, mdHostile, 80, 60)
	onlyStyleEscapes(t, "hostile frame", v, "\x1b[31m", "\x1b[2J", "\x1b[0m\r")
	lines := strings.Split(v, "\n")
	at := -1
	for i, l := range lines {
		if strings.TrimRight(l, " ") == strings.TrimRight(mdHostileRows[0], " ") {
			at = i
			break
		}
	}
	if at < 0 || at+len(mdHostileRows) > len(lines) {
		t.Fatalf("first hostile row not in the frame:\n%s", v)
	}
	for k, row := range mdHostileRows {
		if got := strings.TrimRight(lines[at+k], " "); got != strings.TrimRight(row, " ") {
			t.Errorf("frame row %d = %q, want %q", k, got, row)
		}
	}
	for width := 8; width <= 120; width++ {
		rows := strings.Join(renderRows(mdHostile, width), "\n")
		for rep, n := range want {
			if got := strings.Count(ansi.Strip(rows), rep); got != n {
				t.Fatalf("width %d: %d whole %q, want %d (a replacement was split):\n%s", width, got, rep, n, rows)
			}
		}
	}
}

// mdLineCases holds, for each line of section 5 that names an example, its
// inputs with the exact rows they draw: through the chat tab at 80 columns
// and through the renderer at an available width of 40 (OQ-13).
var mdLineCases = []struct {
	line       int
	in         string
	at80, at40 []string
}{
	{line: 1, in: "| Name | Qty | Price |\n|:-----|:---:|------:|\n| a | 1 | 2.5 |\n| bb | 22 | 10 |\n| ccc | 3 | 100 |\n| d | 4 | 1 |",
		at80: []string{
			"  \x1b[1mName\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mQty\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mPrice\x1b[0m",
			"  \x1b[2m─────┼─────┼──────\x1b[0m",
			"  a   \x1b[2m │ \x1b[0m 1 \x1b[2m │ \x1b[0m  2.5",
			"  bb  \x1b[2m │ \x1b[0m22 \x1b[2m │ \x1b[0m   10",
			"  ccc \x1b[2m │ \x1b[0m 3 \x1b[2m │ \x1b[0m  100",
			"  d   \x1b[2m │ \x1b[0m 4 \x1b[2m │ \x1b[0m    1",
		},
		at40: []string{
			"  \x1b[1mName\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mQty\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mPrice\x1b[0m",
			"  \x1b[2m─────┼─────┼──────\x1b[0m",
			"  a   \x1b[2m │ \x1b[0m 1 \x1b[2m │ \x1b[0m  2.5",
			"  bb  \x1b[2m │ \x1b[0m22 \x1b[2m │ \x1b[0m   10",
			"  ccc \x1b[2m │ \x1b[0m 3 \x1b[2m │ \x1b[0m  100",
			"  d   \x1b[2m │ \x1b[0m 4 \x1b[2m │ \x1b[0m    1",
		}},
	{line: 2, in: "| Name | Qty | Price |\n|:-----|:---:|------:|\n| a | 1 | 2.5 |\n| a name long enough to wrap inside its column | 4 | 1 |",
		at80: []string{
			"  \x1b[1mName\x1b[0m                                        \x1b[2m │ \x1b[0m\x1b[1mQty\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mPrice\x1b[0m",
			"  \x1b[2m─────────────────────────────────────────────┼─────┼──────\x1b[0m",
			"  a                                           \x1b[2m │ \x1b[0m 1 \x1b[2m │ \x1b[0m  2.5",
			"  a name long enough to wrap inside its column\x1b[2m │ \x1b[0m 4 \x1b[2m │ \x1b[0m    1",
		},
		at40: []string{
			"  \x1b[1mName\x1b[0m                    \x1b[2m │ \x1b[0m\x1b[1mQty\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mPrice\x1b[0m",
			"  \x1b[2m─────────────────────────┼─────┼──────\x1b[0m",
			"  a                       \x1b[2m │ \x1b[0m 1 \x1b[2m │ \x1b[0m  2.5",
			"  \x1b[2m─────────────────────────┼─────┼──────\x1b[0m",
			"  a name long enough to wr\x1b[2m │ \x1b[0m 4 \x1b[2m │ \x1b[0m    1",
			"  ap inside its column    \x1b[2m │ \x1b[0m   \x1b[2m │ \x1b[0m     ",
		}},
	{line: 2, in: "|a|" + strings.Repeat(strings.Repeat("x", 20)+"|", 5) + "\n" + strings.Repeat("|-", 6) + "|\n|1|" + strings.Repeat("y|", 5),
		at80: []string{
			"  \x1b[1ma\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mxxxxxxxxxxxxx\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mxxxxxxxxxxxxx\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mxxxxxxxxxxxx\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mxxxxxxxxxxxx\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mxxxxxxxxxxxx\x1b[0m",
			"   \x1b[2m │ \x1b[0m\x1b[1mxxxxxxx\x1b[0m      \x1b[2m │ \x1b[0m\x1b[1mxxxxxxx\x1b[0m      \x1b[2m │ \x1b[0m\x1b[1mxxxxxxxx\x1b[0m    \x1b[2m │ \x1b[0m\x1b[1mxxxxxxxx\x1b[0m    \x1b[2m │ \x1b[0m\x1b[1mxxxxxxxx\x1b[0m",
			"  \x1b[2m──┼───────────────┼───────────────┼──────────────┼──────────────┼─────────────\x1b[0m",
			"  1\x1b[2m │ \x1b[0my            \x1b[2m │ \x1b[0my            \x1b[2m │ \x1b[0my           \x1b[2m │ \x1b[0my           \x1b[2m │ \x1b[0my",
		},
		at40: []string{
			"  \x1b[1ma\x1b[0m: 1",
			"  \x1b[1mxxxxxxxxxxxxxxxxxxxx\x1b[0m: y",
			"  \x1b[1mxxxxxxxxxxxxxxxxxxxx\x1b[0m: y",
			"  \x1b[1mxxxxxxxxxxxxxxxxxxxx\x1b[0m: y",
			"  \x1b[1mxxxxxxxxxxxxxxxxxxxx\x1b[0m: y",
			"  \x1b[1mxxxxxxxxxxxxxxxxxxxx\x1b[0m: y",
		}},
	{line: 2, in: "| h | \u202e |\n|-|-|\n| 1 | 2 |",
		at80: []string{
			"  \x1b[1mh\x1b[0m\x1b[2m │ \x1b[0m\x1b[1m\\u202e\x1b[0m",
			"  \x1b[2m──┼───────\x1b[0m",
			"  1\x1b[2m │ \x1b[0m2",
		},
		at40: []string{
			"  \x1b[1mh\x1b[0m\x1b[2m │ \x1b[0m\x1b[1m\\u202e\x1b[0m",
			"  \x1b[2m──┼───────\x1b[0m",
			"  1\x1b[2m │ \x1b[0m2",
		}},
	{line: 3, in: "| a | b | c | d | e | f | g | h | i | j | k | l |\n|-|-|-|-|-|-|-|-|-|-|-|-|\n|1|2|3|4|5|6|7|8|9|10|11|12|\n|1|2|3|4|5|6|7|8|9|10|11|12|",
		at80: []string{
			"  \x1b[1ma\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mb\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mc\x1b[0m\x1b[2m │ \x1b[0m\x1b[1md\x1b[0m\x1b[2m │ \x1b[0m\x1b[1me\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mf\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mg\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mh\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mi\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mj\x1b[0m \x1b[2m │ \x1b[0m\x1b[1mk\x1b[0m \x1b[2m │ \x1b[0m\x1b[1ml\x1b[0m",
			"  \x1b[2m──┼───┼───┼───┼───┼───┼───┼───┼───┼────┼────┼───\x1b[0m",
			"  1\x1b[2m │ \x1b[0m2\x1b[2m │ \x1b[0m3\x1b[2m │ \x1b[0m4\x1b[2m │ \x1b[0m5\x1b[2m │ \x1b[0m6\x1b[2m │ \x1b[0m7\x1b[2m │ \x1b[0m8\x1b[2m │ \x1b[0m9\x1b[2m │ \x1b[0m10\x1b[2m │ \x1b[0m11\x1b[2m │ \x1b[0m12",
			"  1\x1b[2m │ \x1b[0m2\x1b[2m │ \x1b[0m3\x1b[2m │ \x1b[0m4\x1b[2m │ \x1b[0m5\x1b[2m │ \x1b[0m6\x1b[2m │ \x1b[0m7\x1b[2m │ \x1b[0m8\x1b[2m │ \x1b[0m9\x1b[2m │ \x1b[0m10\x1b[2m │ \x1b[0m11\x1b[2m │ \x1b[0m12",
		},
		at40: []string{
			"  \x1b[1ma\x1b[0m: 1",
			"  \x1b[1mb\x1b[0m: 2",
			"  \x1b[1mc\x1b[0m: 3",
			"  \x1b[1md\x1b[0m: 4",
			"  \x1b[1me\x1b[0m: 5",
			"  \x1b[1mf\x1b[0m: 6",
			"  \x1b[1mg\x1b[0m: 7",
			"  \x1b[1mh\x1b[0m: 8",
			"  \x1b[1mi\x1b[0m: 9",
			"  \x1b[1mj\x1b[0m: 10",
			"  \x1b[1mk\x1b[0m: 11",
			"  \x1b[1ml\x1b[0m: 12",
			"  ",
			"  \x1b[1ma\x1b[0m: 1",
			"  \x1b[1mb\x1b[0m: 2",
			"  \x1b[1mc\x1b[0m: 3",
			"  \x1b[1md\x1b[0m: 4",
			"  \x1b[1me\x1b[0m: 5",
			"  \x1b[1mf\x1b[0m: 6",
			"  \x1b[1mg\x1b[0m: 7",
			"  \x1b[1mh\x1b[0m: 8",
			"  \x1b[1mi\x1b[0m: 9",
			"  \x1b[1mj\x1b[0m: 10",
			"  \x1b[1mk\x1b[0m: 11",
			"  \x1b[1ml\x1b[0m: 12",
		}},
	{line: 3, in: "|aaaaa|bbbbb|ccccc|ddddd|eeeee|fffff|\n|-|-|-|-|-|-|",
		at80: []string{
			"  \x1b[1maaaaa\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mbbbbb\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mccccc\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mddddd\x1b[0m\x1b[2m │ \x1b[0m\x1b[1meeeee\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mfffff\x1b[0m",
			"  \x1b[2m──────┼───────┼───────┼───────┼───────┼──────\x1b[0m",
		},
		at40: []string{
			"  \x1b[1maaaaa\x1b[0m",
			"  \x1b[1mbbbbb\x1b[0m",
			"  \x1b[1mccccc\x1b[0m",
			"  \x1b[1mddddd\x1b[0m",
			"  \x1b[1meeeee\x1b[0m",
			"  \x1b[1mfffff\x1b[0m",
		}},
	{line: 3, in: strings.Repeat("| ", 12) + "|\n" + strings.Repeat("|-", 12) + "|\n" + strings.Repeat("| ", 12) + "|",
		at80: []string{
			"   \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m",
			"  \x1b[2m──┼───┼───┼───┼───┼───┼───┼───┼───┼───┼───┼──\x1b[0m",
			"   \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m \x1b[2m │ \x1b[0m",
		},
		at40: []string{
			"  ",
		}},
	{line: 4, in: "| a \\| b | c\\\\|\n|-|-|\n|x|y|",
		at80: []string{
			"  \x1b[1ma | b\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mc\\\x1b[0m",
			"  \x1b[2m──────┼───\x1b[0m",
			"  x    \x1b[2m │ \x1b[0my",
		},
		at40: []string{
			"  \x1b[1ma | b\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mc\\\x1b[0m",
			"  \x1b[2m──────┼───\x1b[0m",
			"  x    \x1b[2m │ \x1b[0my",
		}},
	{line: 4, in: strings.Repeat("|a", 65) + "|\n" + strings.Repeat("|-", 65) + "|",
		at80: []string{
			"  |a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a",
			"  |a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|",
			"  |-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-",
			"  |-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|",
		},
		at40: []string{
			"  |a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a",
			"  |a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a",
			"  |a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a|a",
			"  |a|a|a|a|a|a|a|a|",
			"  |-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-",
			"  |-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-",
			"  |-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-|-",
			"  |-|-|-|-|-|-|-|-|",
		}},
	{line: 4, in: "| a | b |\n|-|-|\n| 1 | 2 | 3 | 4\n| 5\n\nz",
		at80: []string{
			"  \x1b[1ma\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mb\x1b[0m",
			"  \x1b[2m──┼──────────\x1b[0m",
			"  1\x1b[2m │ \x1b[0m2 | 3 | 4",
			"  5\x1b[2m │ \x1b[0m",
			"  ",
			"  z",
		},
		at40: []string{
			"  \x1b[1ma\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mb\x1b[0m",
			"  \x1b[2m──┼──────────\x1b[0m",
			"  1\x1b[2m │ \x1b[0m2 | 3 | 4",
			"  5\x1b[2m │ \x1b[0m",
			"  ",
			"  z",
		}},
	{line: 4, in: "|" + strings.Repeat("hhhhhhhhhhhhh|", 6) + "\n" + strings.Repeat("|-", 6) + "|\n|1|2|3|4|5|6|7|8",
		at80: []string{
			"  \x1b[1mhhhhhhhhhhh\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mhhhhhhhhhhh\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mhhhhhhhhhhh\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mhhhhhhhhhh\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mhhhhhhhhhh\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mhhhhhhhhhh\x1b[0m",
			"  \x1b[1mhh\x1b[0m         \x1b[2m │ \x1b[0m\x1b[1mhh\x1b[0m         \x1b[2m │ \x1b[0m\x1b[1mhh\x1b[0m         \x1b[2m │ \x1b[0m\x1b[1mhhh\x1b[0m       \x1b[2m │ \x1b[0m\x1b[1mhhh\x1b[0m       \x1b[2m │ \x1b[0m\x1b[1mhhh\x1b[0m",
			"  \x1b[2m────────────┼─────────────┼─────────────┼────────────┼────────────┼───────────\x1b[0m",
			"  1          \x1b[2m │ \x1b[0m2          \x1b[2m │ \x1b[0m3          \x1b[2m │ \x1b[0m4         \x1b[2m │ \x1b[0m5         \x1b[2m │ \x1b[0m6|7|8",
		},
		at40: []string{
			"  \x1b[1mhhhhhhhhhhhhh\x1b[0m: 1",
			"  \x1b[1mhhhhhhhhhhhhh\x1b[0m: 2",
			"  \x1b[1mhhhhhhhhhhhhh\x1b[0m: 3",
			"  \x1b[1mhhhhhhhhhhhhh\x1b[0m: 4",
			"  \x1b[1mhhhhhhhhhhhhh\x1b[0m: 5",
			"  \x1b[1mhhhhhhhhhhhhh\x1b[0m: 6|7|8",
		}},
	{line: 5, in: "foo\n---",
		at80: []string{
			"  \x1b[1mfoo\x1b[0m",
		},
		at40: []string{
			"  \x1b[1mfoo\x1b[0m",
		}},
	{line: 5, in: "foo\nbar\n===",
		at80: []string{
			"  foo",
			"  bar",
			"  ===",
		},
		at40: []string{
			"  foo",
			"  bar",
			"  ===",
		}},
	{line: 5, in: "- a | b\n|-|-|",
		at80: []string{
			"  • a | b",
			"  |-|-|",
		},
		at40: []string{
			"  • a | b",
			"  |-|-|",
		}},
	{line: 5, in: "foo\n\n---",
		at80: []string{
			"  foo",
			"  ",
			"  \x1b[2m──────────────────────────────────────────────────────────────────────────────\x1b[0m",
		},
		at40: []string{
			"  foo",
			"  ",
			"  \x1b[2m──────────────────────────────────────\x1b[0m",
		}},
	{line: 5, in: "* * *",
		at80: []string{
			"  \x1b[2m──────────────────────────────────────────────────────────────────────────────\x1b[0m",
		},
		at40: []string{
			"  \x1b[2m──────────────────────────────────────\x1b[0m",
		}},
	{line: 6, in: "# a\n## b\n### c\n#",
		at80: []string{
			"  \x1b[1;4ma\x1b[0m",
			"  \x1b[1mb\x1b[0m",
			"  \x1b[1;3mc\x1b[0m",
			"  ",
		},
		at40: []string{
			"  \x1b[1;4ma\x1b[0m",
			"  \x1b[1mb\x1b[0m",
			"  \x1b[1;3mc\x1b[0m",
			"  ",
		}},
	{line: 7, in: "> first paragraph\n>\n> second paragraph, which is long enough to wrap at forty columns and at eighty columns too\n> - item one\n> - item two, long enough to wrap inside the quote at forty",
		at80: []string{
			"  \x1b[2m│ \x1b[0mfirst paragraph",
			"  \x1b[2m│ \x1b[0m",
			"  \x1b[2m│ \x1b[0msecond paragraph, which is long enough to wrap at forty columns and at ",
			"  \x1b[2m│ \x1b[0meighty columns too",
			"  \x1b[2m│ \x1b[0m• item one",
			"  \x1b[2m│ \x1b[0m• item two, long enough to wrap inside the quote at forty",
		},
		at40: []string{
			"  \x1b[2m│ \x1b[0mfirst paragraph",
			"  \x1b[2m│ \x1b[0m",
			"  \x1b[2m│ \x1b[0msecond paragraph, which is long ",
			"  \x1b[2m│ \x1b[0menough to wrap at forty columns and ",
			"  \x1b[2m│ \x1b[0mat eighty columns too",
			"  \x1b[2m│ \x1b[0m• item one",
			"  \x1b[2m│ \x1b[0m• item two, long enough to wrap ",
			"  \x1b[2m│ \x1b[0m  inside the quote at forty",
		}},
	{line: 7, in: "> outer\n> > inner",
		at80: []string{
			"  \x1b[2m│ \x1b[0mouter",
			"  \x1b[2m│ │ \x1b[0minner",
		},
		at40: []string{
			"  \x1b[2m│ \x1b[0mouter",
			"  \x1b[2m│ │ \x1b[0minner",
		}},
	{line: 7, in: "> | Name | Note |\n> |---|---|\n> | a | " + strings.Repeat("word ", 14) + "words |",
		at80: []string{
			"  \x1b[2m│ \x1b[0m\x1b[1mName\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mNote\x1b[0m",
			"  \x1b[2m│ ─────┼──────────────────────────────────────────────────────────────────────\x1b[0m",
			"  \x1b[2m│ \x1b[0ma   \x1b[2m │ \x1b[0mword word word word word word word word word word word word word word",
			"  \x1b[2m│ \x1b[0m    \x1b[2m │ \x1b[0m words",
		},
		at40: []string{
			"  \x1b[2m│ \x1b[0m\x1b[1mName\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mNote\x1b[0m",
			"  \x1b[2m│ ─────┼──────────────────────────────\x1b[0m",
			"  \x1b[2m│ \x1b[0ma   \x1b[2m │ \x1b[0mword word word word word word",
			"  \x1b[2m│ \x1b[0m    \x1b[2m │ \x1b[0m word word word word word wor",
			"  \x1b[2m│ \x1b[0m    \x1b[2m │ \x1b[0md word word words",
		}},
	{line: 8, in: "- a bullet item long enough to wrap onto a later row of the terminal at eighty columns\n\n  a paragraph under it\n\n  ```go\n  x := 1\n  ```",
		at80: []string{
			"  • a bullet item long enough to wrap onto a later row of the terminal at eighty",
			"    columns",
			"    ",
			"    a paragraph under it",
			"    ",
			"    [go]",
			"      \x1b[36mx := 1\x1b[0m",
		},
		at40: []string{
			"  • a bullet item long enough to wrap ",
			"    onto a later row of the terminal at ",
			"    eighty columns",
			"    ",
			"    a paragraph under it",
			"    ",
			"    [go]",
			"      \x1b[36mx := 1\x1b[0m",
		}},
	{line: 8, in: strings.Repeat(">", 9) + " deep",
		at80: []string{
			"  \x1b[2m│ │ │ │ │ │ │ │ \x1b[0m> deep",
		},
		at40: []string{
			"  \x1b[2m│ │ │ │ │ │ │ │ \x1b[0m> deep",
		}},
	{line: 9, in: "a\n" + strings.Repeat(" ", 31) + "- x",
		at80: []string{
			"  a",
			"                                 • x",
		},
		at40: []string{
			"  a",
			"                                 - x",
		}},
	{line: 9, in: "a\n" + strings.Repeat(" ", 71) + "- x",
		at80: []string{
			"  a",
			"                                                                         - x",
		},
		at40: []string{
			"  a",
			"                                        ",
			"                                   - x",
		}},
	{line: 9, in: "> \u202e",
		at80: []string{
			"  \x1b[2m│ \x1b[0m\\u202e",
		},
		at40: []string{
			"  \x1b[2m│ \x1b[0m\\u202e",
		}},
	{line: 10, in: "```\n\u202e\n```",
		at80: []string{
			"    \x1b[36m\\u202e\x1b[0m",
		},
		at40: []string{
			"    \x1b[36m\\u202e\x1b[0m",
		}},
	{line: 10, in: "> ```\n> \u202e\n> ```",
		at80: []string{
			"  \x1b[2m│ \x1b[0m  \x1b[36m\\u202e\x1b[0m",
		},
		at40: []string{
			"  \x1b[2m│ \x1b[0m  \x1b[36m\\u202e\x1b[0m",
		}},
	{line: 11, in: "- [ ] open\n- [x] done",
		at80: []string{
			"  ☐ open",
			"  ☑ done",
		},
		at40: []string{
			"  ☐ open",
			"  ☑ done",
		}},
	{line: 12, in: "**bold\ncontinues** here",
		at80: []string{
			"  \x1b[1mbold\x1b[0m",
			"  \x1b[1mcontinues\x1b[0m here",
		},
		at40: []string{
			"  \x1b[1mbold\x1b[0m",
			"  \x1b[1mcontinues\x1b[0m here",
		}},
	{line: 12, in: "one\ntwo\nthree",
		at80: []string{
			"  one",
			"  two",
			"  three",
		},
		at40: []string{
			"  one",
			"  two",
			"  three",
		}},
	{line: 12, in: "one\\\ntwo",
		at80: []string{
			"  one\\",
			"  two",
		},
		at40: []string{
			"  one\\",
			"  two",
		}},
	{line: 13, in: "```sh DO NOT RUN\nx\n```",
		at80: []string{
			"  [sh DO NOT RUN]",
			"    \x1b[36mx\x1b[0m",
		},
		at40: []string{
			"  [sh DO NOT RUN]",
			"    \x1b[36mx\x1b[0m",
		}},
	{line: 13, in: "```sh \u202e\nx\n```",
		at80: []string{
			"  [sh \\u202e]",
			"    \x1b[36mx\x1b[0m",
		},
		at40: []string{
			"  [sh \\u202e]",
			"    \x1b[36mx\x1b[0m",
		}},
	{line: 14, in: "~~gone~~ ~5 ~~a *b*~~",
		at80: []string{
			"  \x1b[9m~~gone~~\x1b[0m ~5 \x1b[9m~~a \x1b[0m\x1b[3;9mb\x1b[0m\x1b[9m~~\x1b[0m",
		},
		at40: []string{
			"  \x1b[9m~~gone~~\x1b[0m ~5 \x1b[9m~~a \x1b[0m\x1b[3;9mb\x1b[0m\x1b[9m~~\x1b[0m",
		}},
	{line: 15, in: "[a](https://example.org \"t\")",
		at80: []string{
			"  a (\x1b[4mhttps://example.org\x1b[0m \"t\")",
		},
		at40: []string{
			"  a (\x1b[4mhttps://example.org\x1b[0m \"t\")",
		}},
	{line: 15, in: "[a][r]\n[r][]\n[r]\n[r]: https://example.org \"t\"",
		at80: []string{
			"  a (\x1b[4mhttps://example.org\x1b[0m)",
			"  r (\x1b[4mhttps://example.org\x1b[0m)",
			"  r (\x1b[4mhttps://example.org\x1b[0m)",
			"  [r]: https://example.org \"t\"",
		},
		at40: []string{
			"  a (\x1b[4mhttps://example.org\x1b[0m)",
			"  r (\x1b[4mhttps://example.org\x1b[0m)",
			"  r (\x1b[4mhttps://example.org\x1b[0m)",
			"  [r]: https://example.org \"t\"",
		}},
	{line: 15, in: "[a][missing]\n[a](unfinished\n[a][unfinished\n[a]: https://example.org",
		at80: []string{
			"  [a][missing]",
			"  [a](unfinished",
			"  [a][unfinished",
			"  [a]: https://example.org",
		},
		at40: []string{
			"  [a][missing]",
			"  [a](unfinished",
			"  [a][unfinished",
			"  [a]: https://example.org",
		}},
	{line: 15, in: "[a](<https://example.org>)",
		at80: []string{
			"  [a](\x1b[4mhttps://example.org\x1b[0m)",
		},
		at40: []string{
			"  [a](\x1b[4mhttps://example.org\x1b[0m)",
		}},
	{line: 15, in: "[r]: <https://example.org>\n[r]",
		at80: []string{
			"  [r]: \x1b[4mhttps://example.org\x1b[0m",
			"  [r]",
		},
		at40: []string{
			"  [r]: \x1b[4mhttps://example.org\x1b[0m",
			"  [r]",
		}},
	{line: 15, in: "<https://example.org>",
		at80: []string{
			"  \x1b[4mhttps://example.org\x1b[0m",
		},
		at40: []string{
			"  \x1b[4mhttps://example.org\x1b[0m",
		}},
	{line: 15, in: "[*a*](https://example.org)",
		at80: []string{
			"  \x1b[3ma\x1b[0m (\x1b[4mhttps://example.org\x1b[0m)",
		},
		at40: []string{
			"  \x1b[3ma\x1b[0m (\x1b[4mhttps://example.org\x1b[0m)",
		}},
	{line: 15, in: "```\n[r]: https://example.org\n```\n[r]",
		at80: []string{
			"    \x1b[36m[r]: https://example.org\x1b[0m",
			"  [r]",
		},
		at40: []string{
			"    \x1b[36m[r]: https://example.org\x1b[0m",
			"  [r]",
		}},
	{line: 15, in: "[r]: https://example.org \"*warning*\"\n[s]: https://example.org \"a ` and a \\\\ here\"",
		at80: []string{
			"  [r]: https://example.org \"*warning*\"",
			"  [s]: https://example.org \"a ` and a \\\\ here\"",
		},
		at40: []string{
			"  [r]: https://example.org \"*warning*\"",
			"  [s]: https://example.org \"a ` and a \\\\",
			"   here\"",
		}},
	{line: 15, in: "a **not closed\n[r]: https://example.org \"**\"",
		at80: []string{
			"  a **not closed",
			"  [r]: https://example.org \"**\"",
		},
		at40: []string{
			"  a **not closed",
			"  [r]: https://example.org \"**\"",
		}},
	{line: 16, in: "[^1]\n[^1]: a note",
		at80: []string{
			"  [^1]",
			"  [^1]: a note",
		},
		at40: []string{
			"  [^1]",
			"  [^1]: a note",
		}},
	{line: 16, in: "![alt](src)\n![](src)",
		at80: []string{
			"  !alt (\x1b[4msrc\x1b[0m)",
			"  ![](src)",
		},
		at40: []string{
			"  !alt (\x1b[4msrc\x1b[0m)",
			"  ![](src)",
		}},
	{line: 17, in: "\\(x_i * y_i\\) \\[x_i * y_i\\] $x_i * y_i$ $$a_i * b_i$$",
		at80: []string{
			"  \\(x_i * y_i\\) \\[x_i * y_i\\] $x_i * y_i$ $$a_i * b_i$$",
		},
		at40: []string{
			"  \\(x_i * y_i\\) \\[x_i * y_i\\] ",
			"  $x_i * y_i$ $$a_i * b_i$$",
		}},
	{line: 17, in: "$$\na_1 * a_2\n$$",
		at80: []string{
			"  $$",
			"  a_1 * a_2",
			"  $$",
		},
		at40: []string{
			"  $$",
			"  a_1 * a_2",
			"  $$",
		}},
	{line: 17, in: "\\(x\n\\(y\\)",
		at80: []string{
			"  (x",
			"  \\(y\\)",
		},
		at40: []string{
			"  (x",
			"  \\(y\\)",
		}},
	{line: 17, in: "<not a link and <https://example.org>",
		at80: []string{
			"  <not a link and \x1b[4mhttps://example.org\x1b[0m",
		},
		at40: []string{
			"  <not a link and \x1b[4mhttps://example.org\x1b[0m",
		}},
	{line: 17, in: "costs $5 and $10",
		at80: []string{
			"  costs $5 and $10",
		},
		at40: []string{
			"  costs $5 and $10",
		}},
	{line: 17, in: "`$x$`",
		at80: []string{
			"  \x1b[36m$x$\x1b[0m",
		},
		at40: []string{
			"  \x1b[36m$x$\x1b[0m",
		}},
	{line: 17, in: "$5 **today**, quoted in US$",
		at80: []string{
			"  $5 **today**, quoted in US$",
		},
		at40: []string{
			"  $5 **today**, quoted in US$",
		}},
	{line: 18, in: "a\n\n    text",
		at80: []string{
			"  a",
			"  ",
			"  \x1b[36mtext\x1b[0m",
		},
		at40: []string{
			"  a",
			"  ",
			"  \x1b[36mtext\x1b[0m",
		}},
	{line: 18, in: "1.  item\n    text",
		at80: []string{
			"  1. item",
			"     text",
		},
		at40: []string{
			"  1. item",
			"     text",
		}},
	{line: 19, in: "&amp; and <b>x</b>",
		at80: []string{
			"  &amp; and <b>x</b>",
		},
		at40: []string{
			"  &amp; and <b>x</b>",
		}},
	{line: 20, in: mdHostile,
		at80: []string{
			"  \x1b[1ma\\x1b[31m\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mb\\x0dc \\u202e\x1b[0m",
			"  \x1b[2m──────────┼──────────────\x1b[0m",
			"  \\u202e   \x1b[2m │ \x1b[0mx\\x1b[0m\\x0d",
			"  ",
			"  \x1b[2m│ \x1b[0mquote \\x1b[31m \\x0d \\u202e",
			"  ",
			"  l (\x1b[4mhttps://e.io/\\x1b[31m\\x0d\\u202e\x1b[0m)",
			"  ",
			"  [sh \\x1b[2J\\x0d\\u202e]",
			"    \x1b[36mcode\x1b[0m",
			"  ",
			"  $m\\x1b[31m\\x0d\\u202e$",
		},
		at40: []string{
			"  \x1b[1ma\\x1b[31m\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mb\\x0dc \\u202e\x1b[0m",
			"  \x1b[2m──────────┼──────────────\x1b[0m",
			"  \\u202e   \x1b[2m │ \x1b[0mx\\x1b[0m\\x0d",
			"  ",
			"  \x1b[2m│ \x1b[0mquote \\x1b[31m \\x0d \\u202e",
			"  ",
			"  l (\x1b[4mhttps://e.io/\\x1b[31m\\x0d\\u202e\x1b[0m)",
			"  ",
			"  [sh \\x1b[2J\\x0d\\u202e]",
			"    \x1b[36mcode\x1b[0m",
			"  ",
			"  $m\\x1b[31m\\x0d\\u202e$",
		}},
}

// mdAcceptanceInputs collects the inputs of the acceptance lines of section 5,
// the reference-frame fixtures and an answer of the earlier constructs, for the
// raw and colour-off line.
var mdAcceptanceInputs = func() []string {
	var ins []string
	for _, c := range mdLineCases {
		ins = append(ins, c.in)
	}
	for _, f := range mdFrameFixtures {
		ins = append(ins, f.md)
	}
	return append(ins, "# Title\n\n**bold** *em* `code` [l](https://e.io) ~~s~~\n\n1. one\n2. two")
}()

// rowsAt reports whether want appears as consecutive rows of the frame lines,
// trailing spaces aside.
func rowsAt(lines, want []string) bool {
	for at := 0; at+len(want) <= len(lines); at++ {
		k := 0
		for k < len(want) && strings.TrimRight(lines[at+k], " ") == strings.TrimRight(want[k], " ") {
			k++
		}
		if k == len(want) {
			return true
		}
	}
	return false
}

// Every line of section 5 that names an example, through the chat tab at 80
// columns with colour on and /raw off: the frame holds the exact rows, styles
// included (OQ-13).
func TestMarkdownSectionFiveOnTheChatTab(t *testing.T) {
	for i, c := range mdLineCases {
		v := mdFrame(t, c.in, 80, 200)
		assertFits(t, c.in, v, 80, 200)
		onlyStyleEscapes(t, c.in, v)
		if !strings.Contains(v, "[chat]") {
			t.Fatalf("case %d (line %d): not a chat tab frame:\n%s", i, c.line, v)
		}
		if !rowsAt(strings.Split(v, "\n"), c.at80) {
			t.Errorf("case %d (line %d) %q: the frame does not hold the rows\n%q\nframe:\n%s", i, c.line, c.in, c.at80, v)
		}
	}
}

// Every line of section 5 that names an example, through the renderer the chat
// tab uses at an available width of 40: the exact rows, styles included (OQ-13).
func TestMarkdownSectionFiveAt40(t *testing.T) {
	for _, c := range mdLineCases {
		checkRows(t, c.in, 40, c.at40...)
	}
}

// plainRows is the unformatted safe text of an answer at width, as the chat
// draws it with Markdown off.
func plainRows(in string, width int) []string {
	return SafeTextWithPrefix(in, width)
}

// The raw and colour-off line: through the commands and the App, every input
// is shown as unformatted safe text.
func TestMarkdownRawAndColourOffShowSafeText(t *testing.T) {
	for _, w := range []int{80} {
		for i, in := range mdAcceptanceInputs {
			want := plainRows(in, w)
			frame := func(a *App) string {
				a.Update(tea.WindowSizeMsg{Width: w, Height: 300})
				addTurn(a, "t1", 1, "approved", "q", in)
				approveBy(a, "t1", "alpha")
				return a.View()
			}
			check := func(what string, v string) {
				t.Helper()
				if ansi.Strip(v) != v {
					t.Errorf("input %d at %d, %s: escape sequences in the frame", i, w, what)
				}
				rows := strings.Split(v, "\n")
				at := -1
				for j := range rows {
					if strings.TrimRight(rows[j], " ") == strings.TrimRight(want[0], " ") {
						at = j
						break
					}
				}
				if at < 0 || at+len(want) > len(rows) {
					t.Errorf("input %d at %d, %s: first row %q not found:\n%s", i, w, what, want[0], v)
					return
				}
				for k, row := range want {
					if got := strings.TrimRight(rows[at+k], " "); got != strings.TrimRight(row, " ") {
						t.Errorf("input %d at %d, %s: row %d = %q, want %q", i, w, what, k, got, row)
						return
					}
				}
			}

			// /raw on, typed as a command, colour on
			asciiProfile(t)
			a := chatApp(t)
			a.input.SetValue("/raw on")
			press(a, tea.KeyMsg{Type: tea.KeyEnter})
			if !a.rawMode {
				t.Fatal("/raw on did not turn raw mode on")
			}
			check("raw on", frame(a))

			// colour off
			b := chatApp(t)
			b.terminalCapabilities = TerminalCapabilities{}
			check("colour off", frame(b))

			// TERM=dumb
			t.Setenv("TERM", "dumb")
			c := chatApp(t)
			c.terminalCapabilities = DetectTerminalCapabilities()
			if c.terminalCapabilities.Color {
				t.Fatal("TERM=dumb detected as colour")
			}
			check("dumb", frame(c))
			t.Setenv("TERM", "xterm")
		}
	}
}

// At width 40, where the App is in plain mode, the renderer's raw switch gives
// every input as unformatted safe text (OQ-13).
func TestMarkdownRawAtWidth40ShowsSafeText(t *testing.T) {
	for i, in := range mdAcceptanceInputs {
		want := strings.Join(plainRows(in, 40), "\n")
		if got := RenderMarkdown(in, 40, true); got != want {
			t.Errorf("input %d raw at 40:\n got %q\nwant %q", i, got, want)
		}
	}
}

// Section 5, fourth line: extra cells of a body line in the last column, with
// their pipe, in rows and stacked.
func TestMarkdownTableExtraCellsInRowsAndStacked(t *testing.T) {
	in := "| a | b |\n|-|-|\n| 1 | 2 | 3 | 4"
	checkRows(t, in, 80,
		"  \x1b[1ma\x1b[0m\x1b[2m │ \x1b[0m\x1b[1mb\x1b[0m",
		"  \x1b[2m──┼──────────\x1b[0m",
		"  1\x1b[2m │ \x1b[0m2 | 3 | 4")
	long := strings.Repeat("h", 9)
	stacked := "|" + strings.Repeat(long+"|", 6) + "\n" + strings.Repeat("|-", 6) + "|\n|1|2|3|4|5|6|7|8"
	h := "  \x1b[1m" + long + "\x1b[0m: "
	checkRows(t, stacked, 40, h+"1", h+"2", h+"3", h+"4", h+"5", h+"6|7|8")
}

// Rows of this task's fixtures are never wider than the terminal from 8 to 120.
func TestMarkdownFixturesFitEveryWidth(t *testing.T) {
	for _, in := range mdAcceptanceInputs {
		for w := 8; w <= 120; w++ {
			for _, row := range renderRows(in, w) {
				if cells := ansi.StringWidth(row); cells > w {
					t.Fatalf("%q at %d: row of %d cells: %q", in, w, cells, row)
				}
			}
		}
	}
}

// TestV6Addendum2Ledger keeps docs/acceptance/v6-addendum-2.md honest: its
// table has 23 rows and every test function it names exists.
func TestV6Addendum2Ledger(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v6-addendum-2.md"))
	if err != nil {
		t.Fatal(err)
	}
	cache := map[string]map[string]bool{}
	funcs := func(dir string) map[string]bool {
		if m, ok := cache[dir]; ok {
			return m
		}
		m := map[string]bool{}
		cache[dir] = m
		files, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*_test.go"))
		if len(files) == 0 {
			t.Errorf("no test files in %s", dir)
		}
		for _, name := range files {
			f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil {
					m[fn.Name.Name] = true
				}
			}
		}
		return m
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v6-addendum-2-markdown.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 5. Acceptance"):]
	section = section[:strings.Index(section, "\n## 6.")]
	var lines []string
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "- ") {
			lines = append(lines, strings.TrimPrefix(l, "- "))
		}
	}
	ref := regexp.MustCompile("`((?:cmd|internal)/[a-z/]+)\\.(Test[A-Za-z0-9_]+)`")
	rows := 0
	for _, line := range strings.Split(string(raw), "\n") {
		cells := splitRow(line)
		if len(cells) != 2 || cells[0] == "Line" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		if rows < len(lines) && cells[0] != lines[rows] {
			t.Errorf("row %d does not quote section 5 line %d verbatim:\n got %q\nwant %q", rows+1, rows+1, cells[0], lines[rows])
		}
		rows++
		found := ref.FindAllStringSubmatch(cells[1], -1)
		if len(found) == 0 {
			t.Errorf("row %s names no test", short(cells[0]))
		}
		for _, m := range found {
			if !funcs(m[1])[m[2]] {
				t.Errorf("row %s: %s has no test %s", short(cells[0]), m[1], m[2])
			}
		}
	}
	if len(lines) != 23 {
		t.Errorf("section 5 has %d lines, want 23", len(lines))
	}
	if rows != 23 {
		t.Errorf("the ledger has %d rows, want 23", rows)
	}
}
