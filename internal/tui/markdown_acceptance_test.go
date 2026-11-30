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

// mdAcceptanceInputs collects the inputs of the acceptance lines of section 5
// that the earlier tasks test, for the raw and colour-off line.
var mdAcceptanceInputs = []string{
	"| Name | Qty | Price |\n|:-----|:---:|------:|\n| a | 1 | 2.5 |\n| bb | 22 | 10 |\n| ccc | 3 | 100 |\n| d | 4 | 1 |",
	"| Name | Qty | Price |\n|:-----|:---:|------:|\n| a | 1 | 2.5 |\n| a name long enough to wrap inside its column | 4 | 1 |",
	"|a|" + strings.Repeat(strings.Repeat("x", 20)+"|", 5) + "\n" + strings.Repeat("|-", 6) + "|\n|1|" + strings.Repeat("y|", 5),
	"| h | \u202e |\n|-|-|\n| 1 | 2 |",
	"| a | b | c | d | e | f | g | h | i | j | k | l |\n|-|-|-|-|-|-|-|-|-|-|-|-|\n|1|2|3|4|5|6|7|8|9|10|11|12|",
	"|aaaaa|bbbbb|ccccc|ddddd|eeeee|fffff|\n|-|-|-|-|-|-|",
	"| a \\| b | c\\\\|\n|-|-|\n|x|y|",
	"| a | b |\n|-|-|\n| 1 | 2 | 3 | 4\n| 5\n\nz",
	strings.Repeat("|a", 65) + "|\n" + strings.Repeat("|-", 65) + "|",
	"foo\n---", "foo\nbar\n===", "- a | b\n|-|-|", "foo\n\n---", "* * *",
	"# a\n## b\n### c\n#", "#",
	"> one\n>\n> - item\n> > inner\n>\n> | a | b |\n> |-|-|\n> | 1 | 2 |",
	"- a bullet item long enough to wrap onto a later row of the terminal\n\n  a paragraph under it\n\n  ```go\n  x := 1\n  ```",
	strings.Repeat("> ", 9) + "deep", "- [ ] open\n- [x] done",
	"> \u202e\u202e deep", "```\n\u202e\n```",
	"**bold\ncontinues** here\none\\\ntwo",
	"```sh DO NOT RUN\nx\n```", "~~gone~~ ~5 ~~a *b*~~",
	"[a](https://example.org \"t\")\n[a][r] [r][] [r]\n[r]: https://example.org \"t\"",
	"[a][missing] [a](unfinished [a][unfinished\n[a]: u",
	"[a](<https://example.org>) <https://example.org> [*a*](https://example.org)\n[r]: <https://example.org>",
	"```\n[r]: u\n```\n[r]", "[r]: https://example.org \"*warning*\"", "**not closed\n[r]: u \"**\"",
	"[^1] and\n[^1]: a note", "![alt](src) ![](src)",
	"\\(x_i * y_i\\) \\[x_i * y_i\\] $x_i * y_i$ $$a_i * b_i$$", "$$\na_1 * a_2\n$$",
	"\\(x\n\\(y\\)", "<not a link and <https://example.org>", "costs $5 and $10", "`$x$`", "$5 **today**, quoted in US$",
	"para\n\n    code\n\n- item\n\n    text", "&amp; and <b>x</b>",
	mdHostile,
	"# Title\n\n**bold** *em* `code` [l](https://e.io) ~~s~~\n\n1. one\n2. two",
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
	for _, f := range mdFrameFixtures {
		for w := 8; w <= 120; w++ {
			for _, row := range renderRows(f.md, w) {
				if cells := ansi.StringWidth(row); cells > w {
					t.Fatalf("%s at %d: row of %d cells: %q", f.name, w, cells, row)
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
	ref := regexp.MustCompile("`((?:cmd|internal)/[a-z/]+)\\.(Test[A-Za-z0-9_]+)`")
	rows := 0
	for _, line := range strings.Split(string(raw), "\n") {
		cells := splitRow(line)
		if len(cells) != 2 || cells[0] == "Line" || strings.HasPrefix(cells[0], "---") {
			continue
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
	if rows != 23 {
		t.Errorf("the ledger has %d rows, want 23", rows)
	}
}
