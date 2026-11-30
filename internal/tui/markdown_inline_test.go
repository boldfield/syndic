package tui

import (
	"strings"
	"testing"
)

func TestMarkdownEmphasisAcrossLines(t *testing.T) {
	for _, w := range []int{80, 40} {
		checkRows(t, "**bold\ntext** and more", w, "  \x1b[1mbold\x1b[0m", "  \x1b[1mtext\x1b[0m and more")
		// a line break counts as a space: it cannot close a delimiter run
		checkRows(t, "*a\n*b", w, "  *a", "  *b")
		checkRows(t, "`code\nspan` x", w, "  \x1b[36mcode\x1b[0m", "  \x1b[36mspan\x1b[0m x")
	}
}

func TestMarkdownStrikethrough(t *testing.T) {
	for _, w := range []int{80, 40} {
		checkRows(t, "~~gone~~", w, "  \x1b[9m~~gone~~\x1b[0m")
		checkRows(t, "~5 and ~~ x~~ and ~~y ~~", w, "  ~5 and ~~ x~~ and ~~y ~~")
		checkRows(t, "~~a *b*~~", w, "  \x1b[9m~~a \x1b[0m\x1b[3;9mb\x1b[0m\x1b[9m~~\x1b[0m")
		checkRows(t, "~~a\nb~~", w, "  \x1b[9m~~a\x1b[0m", "  \x1b[9mb~~\x1b[0m")
	}
}

func TestMarkdownMathIsDrawnAsWritten(t *testing.T) {
	for _, w := range []int{80, 40} {
		for _, in := range []string{
			`\(x_i * y_i\)`, `\[x_i * y_i\]`, `$x_i * y_i$`, `$$a_i * b_i$$`,
			"$$\na_1 * a_2\n$$", "\\[\na_1 * a_2\n\\]",
			`costs $5 and $10`, `$5 **today**, quoted in US$`,
		} {
			checkRows(t, in, w, splitIndented(in)...)
		}
		checkRows(t, "`$x$` and $y$", w, "  \x1b[36m$x$\x1b[0m and $y$")
		checkRows(t, `\(x`+"\n"+`\(y\)`, w, `  (x`, `  \(y\)`)
		checkRows(t, `\\(x*a*\\)`, w, "  \\(x\x1b[3ma\x1b[0m\\)")
	}
}

func splitIndented(in string) []string {
	lines := strings.Split(in, "\n")
	for i := range lines {
		lines[i] = "  " + lines[i]
	}
	return lines
}

func TestMarkdownMathRules(t *testing.T) {
	cases := []struct{ in, want string }{
		{`$ x$ *a*`, "  $ x$ \x1b[3ma\x1b[0m"},
		{`$x $ *a*`, "  $x $ \x1b[3ma\x1b[0m"},
		{`\$x$ *a*`, "  $x$ \x1b[3ma\x1b[0m"},
		{`$x\$ *a*`, "  $x$ \x1b[3ma\x1b[0m"},
		{`$x\\$ *a*`, `  $x\\$ ` + "\x1b[3ma\x1b[0m"},
		{"$a\nb$ *c*", "  $a\n  b$ \x1b[3mc\x1b[0m"},
		{`$$$$ *a*`, "  $$$$ \x1b[3ma\x1b[0m"},
		{`$$a $ *b*`, "  $$a $ \x1b[3mb\x1b[0m"},
		{`$$a$$ *b*`, "  $$a$$ \x1b[3mb\x1b[0m"},
	}
	for _, c := range cases {
		if got := RenderMarkdown(c.in, 40, false); got != c.want {
			t.Errorf("%q:\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

func TestMarkdownInlineNestingStopsAtEightLevels(t *testing.T) {
	// eight levels: a link, ***, ___, **, __, *, _ and ~~; the ninth, a link,
	// is drawn as written (as is any link in link text, by rule 5)
	in := "[***___**__*_~~[z](u)~~_*__**___***](u)"
	checkRows(t, in, 80, "  \x1b[1;3;9m~~[z](u)~~\x1b[0m (\x1b[4mu\x1b[0m)")
}

func TestMarkdownStrikethroughEscapedCloser(t *testing.T) {
	// the closer search walks from the first inner unit, so escapes pair alike
	checkRows(t, `~~\~~x~~`, 80, "  \x1b[9m~~~~x~~\x1b[0m")
	checkRows(t, `~~a\~~b~~`, 80, "  \x1b[9m~~a~~b~~\x1b[0m")
	checkRows(t, `~~a ~~\~~b~~`, 80, "  \x1b[9m~~a ~~~~b~~\x1b[0m")
	checkRows(t, `~~a ~~\~~b`, 80, "  ~~a ~~~~b")
	checkRows(t, `a ~~\~~b`, 80, "  a ~~~~b")
}

func TestMarkdownDisplayMathSuppressesMarkdown(t *testing.T) {
	for _, in := range []string{"$$\n*x* ~~y~~\n$$", "\\[\n*x* ~~y~~\n\\]"} {
		checkRows(t, in, 80, splitIndented(in)...)
	}
}

func TestMarkdownInlineRowsFitEveryWidth(t *testing.T) {
	ins := []string{"**bold\ntext** ~~x\ny~~", "$$a b c$$ \\(x y z\\) $p q$", "`a\nb` and ~~~~", "\\[\nxx yy\n\\]"}
	for _, in := range ins {
		for w := 8; w <= 120; w++ {
			for _, r := range renderRows(in, w) {
				if cells := len([]rune(sgrRe.ReplaceAllString(r, ""))); cells > max(w, 8) {
					t.Errorf("%q at %d: row %q is %d cells", in, w, r, cells)
				}
			}
		}
	}
}
