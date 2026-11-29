package tui

import (
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
)

func renderRows(in string, width int) []string {
	return strings.Split(RenderMarkdown(in, width, false), "\n")
}

func checkRows(t *testing.T, in string, width int, want ...string) {
	t.Helper()
	got := renderRows(in, width)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%q at %d:\n got %q\nwant %q", in, width, got, want)
	}
}

func TestMarkdownSetextAndThematicBreak(t *testing.T) {
	for _, w := range []int{80, 40} {
		rule := "  \x1b[2m" + strings.Repeat("─", w-2) + "\x1b[0m"
		checkRows(t, "foo\n---", w, "  \x1b[1mfoo\x1b[0m")
		checkRows(t, "foo\n===", w, "  \x1b[1;4mfoo\x1b[0m")
		checkRows(t, "foo\nbar\n===", w, "  foo", "  bar", "  ===")
		checkRows(t, "foo\n\n---", w, "  foo", "  ", rule)
		checkRows(t, "* * *", w, rule)
		checkRows(t, "_ _ _  ", w, rule)
		checkRows(t, "--", w, "  --")
	}
}

func TestMarkdownHeadingStyles(t *testing.T) {
	for _, w := range []int{80, 40} {
		checkRows(t, "# a", w, "  \x1b[1;4ma\x1b[0m")
		checkRows(t, "## a", w, "  \x1b[1ma\x1b[0m")
		checkRows(t, "### a", w, "  \x1b[1;3ma\x1b[0m")
	}
	checkRows(t, "###### a ##", 40, "  \x1b[1;3ma\x1b[0m")
	checkRows(t, "#", 80, "  ")
	checkRows(t, "# #", 80, "  ")
	checkRows(t, "#", 40, "  ")
}

func TestMarkdownFencedCodeRules(t *testing.T) {
	code := "\x1b[36m"
	for _, w := range []int{80, 40} {
		checkRows(t, "```sh DO NOT RUN\nx\n```", w, "  [sh DO NOT RUN]", "    "+code+"x\x1b[0m")
		checkRows(t, "```a\x1b\nx\n```", w, "  [a\\x1b]", "    "+code+"x\x1b[0m")
	}
	checkRows(t, "~~~\n a\n~~~~", 80, "    "+code+" a\x1b[0m")
	checkRows(t, "  ```\n  a\n   b\n    c\n  ```", 80,
		"    "+code+"a\x1b[0m", "    "+code+" b\x1b[0m", "    "+code+"  c\x1b[0m")
	// unclosed runs to the end; a shorter run does not close
	checkRows(t, "````\na\n```\nb", 80, "    "+code+"a\x1b[0m", "    "+code+"```\x1b[0m", "    "+code+"b\x1b[0m")
	// four spaces of indentation is not a fence but indented code
	checkRows(t, "    ```", 80, "  "+code+"```\x1b[0m")
	// the info string is wrapped to the available width
	checkRows(t, "```abcdefghij\n```", 8, "  [abcde", "  fghij]")
	// two spaces on every wrapped row at available width 8 or more
	checkRows(t, "```\nabcdefgh\n```", 10, "    "+code+"abcdef\x1b[0m", "    "+code+"gh\x1b[0m")
}

func TestMarkdownFencedCodeBidiWidths(t *testing.T) {
	code := "\x1b[36m"
	in := "```\n\u202e\n```"
	checkRows(t, in, 8, "  "+code+"\\u202e\x1b[0m")
	checkRows(t, in, 9, "  "+code+"\\u202e\x1b[0m")
	checkRows(t, in, 10, "    "+code+"\\u202e\x1b[0m")
	checkRows(t, "```\nab\u202e\n```", 10, "    "+code+"ab\x1b[0m", "    "+code+"\\u202e\x1b[0m")
}

func TestMarkdownParagraphKeepsLines(t *testing.T) {
	checkRows(t, "one\ntwo\nthree", 80, "  one", "  two", "  three")
	checkRows(t, "one\ntwo\nthree", 40, "  one", "  two", "  three")
	for _, w := range []int{80, 40} {
		checkRows(t, "one\\\n  two", w, "  one\\", "    two")
	}
	checkRows(t, "a\n\n\nb", 40, "  a", "  ", "  ", "  b")
	checkRows(t, "a\n    b", 40, "  a", "      b")
}

func TestMarkdownIndentedCode(t *testing.T) {
	code := "\x1b[36m"
	for _, w := range []int{80, 40} {
		checkRows(t, "a\n\n    x\n\n      y\n\nb", w,
			"  a", "  ", "  "+code+"x\x1b[0m", "  ", "  "+code+"  y\x1b[0m", "  ", "  b")
	}
	checkRows(t, "    x", 80, "  "+code+"x\x1b[0m")
}

func TestMarkdownLiteralMarkup(t *testing.T) {
	for _, w := range []int{80, 40} {
		checkRows(t, "&amp; and <b>x</b>", w, "  &amp; and <b>x</b>")
	}
}

func TestMarkdownBlockRowsFitWidth(t *testing.T) {
	ins := []string{
		"# \u202e\u202e head\n## ok\nsetext \u202e\n---\n***",
		"```\u202e\u202e info\n\u202e\u202e\u202e code line here\n```",
		"para \u202e\u202e text\nline two\u202e\n\n    indented \u202e code",
		"- item \u202e\u202e long long long\n1. ordered long long long",
	}
	for _, in := range ins {
		for w := 8; w <= 120; w++ {
			for _, row := range renderRows(in, w) {
				plain := sgrRe.ReplaceAllString(row, "")
				if runewidth.StringWidth(plain) > w {
					t.Fatalf("%q at %d: row %q is wider", in, w, plain)
				}
				if strings.Contains(plain, "\\u20") && !strings.Contains(plain, "\\u202e") {
					t.Fatalf("%q at %d: replacement split in %q", in, w, plain)
				}
			}
		}
	}
}
