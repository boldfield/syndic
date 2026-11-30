package tui

import (
	"fmt"
	"strings"
	"testing"
)

// underlined is s in the underline style, as the renderer emits it.
func underlined(s string) string { return "\x1b[4m" + s + "\x1b[0m" }

const exampleOrg = "https://example.org"

func TestMarkdownInlineLink(t *testing.T) {
	for _, w := range []int{80, 40} {
		checkRows(t, `[a](https://example.org "t")`, w, "  a ("+underlined(exampleOrg)+` "t")`)
		checkRows(t, `[a](https://example.org 'it''s')`, w, "  [a](https://example.org 'it''s')")
		checkRows(t, `[a](https://example.org (t))`, w, "  a ("+underlined(exampleOrg)+" (t))")
		checkRows(t, "[*a*](https://example.org)", w, "  \x1b[3ma\x1b[0m ("+underlined(exampleOrg)+")")
		checkRows(t, "[a](u_(b))", w, "  a ("+underlined("u_(b)")+")")
		checkRows(t, `[a](u\)x)`, w, "  a ("+underlined(`u\)x`)+")")
		checkRows(t, "[a\nb](u)", w, "  a", "  b ("+underlined("u")+")")
	}
}

func TestMarkdownInlineLinkFailuresAreDrawnAsWritten(t *testing.T) {
	for _, in := range []string{
		"[a](unfinished", "[a](u (x)", "[a]()", "[a](u )", "[a](u \"t)", "[a](u \"t\" )", "[a](u\nx)",
		"[a](u v)", "[a](u\\", "[](u)", "[a][unfinished", "[a][missing]\n\n[x]: u",
		"[a](" + strings.Repeat("d", 1025) + ")",
	} {
		for _, w := range []int{80, 40} {
			rows := renderRows(in, w)
			if strings.Contains(strings.Join(rows, "\n"), "\x1b[4m") {
				t.Errorf("%q at %d drew a link: %q", in, w, rows)
			}
		}
	}
	checkRows(t, "[a](unfinished", 80, "  [a](unfinished")
	checkRows(t, "[a][unfinished\n\n[a]: u", 80, "  [a][unfinished", "  ", "  [a]: u")
	checkRows(t, "[a](u )", 80, "  [a](u )")
	checkRows(t, "[](u)", 80, "  [](u)")
	checkRows(t, "[a]: u\n\n[a](unfinished", 80, "  [a]: u", "  ", "  [a](unfinished")
}

func TestMarkdownReferenceLinks(t *testing.T) {
	def := `[r]: https://example.org "t"`
	for _, w := range []int{80, 40} {
		for _, in := range []string{"[a][r]", "[r][]", "[r]", "[a][R]", "[R][]"} {
			text := "r"
			if strings.HasPrefix(in, "[a]") {
				text = "a"
			} else if strings.HasPrefix(in, "[R]") {
				text = "R"
			}
			checkRows(t, in+"\n\n"+def, w, "  "+text+" ("+underlined(exampleOrg)+")", "  ", "  "+def)
		}
		// a definition may come first, and is drawn as written wherever it is
		checkRows(t, def+"\n[r]", w, "  "+def, "  r ("+underlined(exampleOrg)+")")
		checkRows(t, "[a][missing] [a]\n[a]: u", w, "  [a][missing] a ("+underlined("u")+")", "  [a]: u")
		checkRows(t, "[a](unfinished\n[a]: u", w, "  [a](unfinished", "  [a]: u")
	}
}

func TestMarkdownReferenceLabelComparison(t *testing.T) {
	checkRows(t, "[Foo   Bar] [foo bar][] [ FOO bar ][]\n[FOO BAR]: first\n[foo bar]: second", 80,
		"  Foo   Bar (\x1b[4mfirst\x1b[0m) foo bar ("+underlined("first")+")  FOO bar  ("+underlined("first")+")",
		"  [FOO BAR]: first", "  [foo bar]: second")
	// only ASCII letters are folded
	checkRows(t, "[É]\n[é]: u", 80, "  [É]", "  [é]: u")
}

func TestMarkdownDefinitionRules(t *testing.T) {
	u := "u"
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"title with asterisks", "[r]: https://example.org \"*warning*\"\n[r]", []string{`  [r]: https://example.org "*warning*"`, "  r (" + underlined(exampleOrg) + ")"}},
		{"angle destination defines nothing", "[r]: <https://example.org>\n\n[r]", []string{"  [r]: " + underlined(exampleOrg), "  ", "  [r]"}},
		{"label with a caret", "[^1]\n[^1]: a note", []string{"  [^1]", "  [^1]: a note"}},
		{"first definition wins", "[r]: one\n[r]: two\n[r]", []string{"  [r]: one", "  [r]: two", "  r (" + underlined("one") + ")"}},
		{"indented by four is code", "\n    [r]: u\n\n[r]", []string{"  ", "  \x1b[36m[r]: u\x1b[0m", "  ", "  [r]"}},
		{"indented by three", "   [r]: u\n[r]", []string{"     [r]: u", "  r (" + underlined(u) + ")"}},
		{"title must be closed", "[r]: u \"t\n[r]", []string{`  [r]: u "t`, "  [r]"}},
		{"text after the title", "[r]: u \"t\" x\n[r]", []string{`  [r]: u "t" x`, "  [r]"}},
		{"no destination", "[r]:\n[r]", []string{"  [r]:", "  [r]"}},
		{"in a fence", "```\n[r]: u\n```\n[r]", []string{"    \x1b[36m[r]: u\x1b[0m", "  [r]"}},
		{"in display math", "$$\n[r]: u\n$$\n[r]", []string{"  $$", "  [r]: u", "  $$", "  [r]"}},
		{"unclosed bold stays", "**not closed\n[r]: u \"**\"", []string{"  **not closed", `  [r]: u "**"`}},
		{"in a quote and a list item", "> [q]: one\n- [l]: two\n\n[q] [l]", []string{"  \x1b[2m│ \x1b[0m[q]: one", "  • [l]: two", "  ", "  q (" + underlined("one") + ") l (" + underlined("two") + ")"}},
		{"in a table body it defines nothing", "| a |\n|---|\n| [r]: u |\n\n[r]", []string{"  \x1b[1ma\x1b[0m", "  \x1b[2m──────\x1b[0m", "  [r]: u", "  ", "  [r]"}},
	}
	for _, c := range cases {
		for _, w := range []int{80, 40} {
			t.Run(c.name, func(t *testing.T) { checkRows(t, c.in, w, c.want...) })
		}
	}
	// drawn as written, with no inline text looked for in them
	for _, in := range []string{"[r]: u '*x* `y` \\z'", "[r]: u 'a`b\\c'", "[r]: u \"*warning*\""} {
		checkRows(t, in, 80, "  "+in)
	}
	// a definition is no setext text line and no table header
	checkRows(t, "[r]: u\n---", 80, "  [r]: u", "  \x1b[2m"+strings.Repeat("─", 78)+"\x1b[0m")
	checkRows(t, "[r]: u \"a | b\"\n|---|---|", 80, "  [r]: u \"a | b\"", "  |---|---|")
}

func TestMarkdownDefinitionLimit(t *testing.T) {
	var b strings.Builder
	for i := 0; i < maxDefinitions+1; i++ {
		fmt.Fprintf(&b, "[d%d]: u%d\n", i, i)
	}
	b.WriteString("\n[d999] [d1000]")
	rows := renderRows(b.String(), 80)
	if got, want := rows[len(rows)-1], "  d999 ("+underlined("u999")+") [d1000]"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	// the 1,001st line is paragraph text: it is joined to nothing and drawn whole
	if got := rows[maxDefinitions]; got != "  [d1000]: u1000" {
		t.Errorf("got %q", got)
	}
}

func TestMarkdownAutolink(t *testing.T) {
	for _, w := range []int{80, 40} {
		checkRows(t, "<https://example.org>", w, "  "+underlined(exampleOrg))
		checkRows(t, "<not a link and <https://example.org>", w, "  <not a link and "+underlined(exampleOrg))
		checkRows(t, "[a](<https://example.org>)", w, "  [a]("+underlined(exampleOrg)+")")
		checkRows(t, "[r]: <https://example.org>", w, "  [r]: "+underlined(exampleOrg))
		checkRows(t, "<ab:c> <mailto:x@y.z> <x-y.z+1:q>", w, "  "+underlined("ab:c")+" "+underlined("mailto:x@y.z")+" "+underlined("x-y.z+1:q"))
		// not autolinks
		for _, in := range []string{"<a>", "<1a:b>", "<:b>", "<https://exa mple>", "<b>x</b>", "&amp;", "<https://a<b>", "<https://a\nb>", "<" + strings.Repeat("a", 33) + ":b>"} {
			if got := strings.Join(renderRows(in, w), "\n"); strings.Contains(got, "\x1b") {
				t.Errorf("%q at %d drew markup: %q", in, w, got)
			}
		}
		// inside link text no autolink is recognised
		checkRows(t, "[<https://a.b>](u)", w, "  <https://a.b> ("+underlined("u")+")")
	}
}

func TestMarkdownLinkTextHoldsNoLink(t *testing.T) {
	checkRows(t, "[a [b](c) d](e)", 80, "  a [b](c) d ("+underlined("e")+")")
	checkRows(t, "[x]\n[a [x] d](e)\n[x]: u", 80, "  x ("+underlined("u")+")", "  a [x] d ("+underlined("e")+")", "  [x]: u")
	// a link that fails leaves its text to be scanned as any other
	checkRows(t, "[a [b](c) d]", 80, "  [a b ("+underlined("c")+") d]")
}

func TestMarkdownImagesAreLinks(t *testing.T) {
	for _, w := range []int{80, 40} {
		checkRows(t, "![alt](src)", w, "  !alt ("+underlined("src")+")")
		checkRows(t, "![](src)", w, "  ![](src)")
		checkRows(t, "![alt][r]\n[r]: d", w, "  !alt ("+underlined("d")+")", "  [r]: d")
		checkRows(t, "[^1] and\n[^1]: a note", w, "  [^1] and", "  [^1]: a note")
	}
}

func TestMarkdownLinkRowsFitEveryWidth(t *testing.T) {
	ins := []string{
		`[a](https://example.org "t") <https://example.org> ![x](y)`,
		"[r]: https://example.org/very/long/destination \"a long title\"\n[a][r] [r] [r][]",
		"> [x](https://e.io/\u202e)\n- [r]: d\n- [r]",
		"| [a](u) | <u:v> |\n|--|--|\n| [r] | [r][] |\n[r]: dest",
	}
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

func TestMarkdownLinkDestinationReplacementIsWhole(t *testing.T) {
	out := RenderMarkdown("[a](u\x1b[31mv) <https://x/\u202e>", 80, false)
	for _, want := range []string{underlined("u\\x1b[31mv"), underlined("https://x/\\u202e")} {
		if !strings.Contains(out, want) {
			t.Errorf("%q lacks %q", out, want)
		}
	}
}
