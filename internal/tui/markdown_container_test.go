package tui

import (
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
)

const (
	dimBar  = "\x1b[2m│ \x1b[0m"
	codeSGR = "\x1b[36m"
)

func TestMarkdownBlockQuote(t *testing.T) {
	in := "> one two three four five six seven eight nine ten eleven twelve thirteen fourteen\n>\n> - a bullet\n> > inner quote"
	checkRows(t, in, 80,
		"  "+dimBar+"one two three four five six seven eight nine ten eleven twelve thirteen ",
		"  "+dimBar+"fourteen",
		"  "+dimBar,
		"  "+dimBar+"• a bullet",
		"  \x1b[2m│ │ \x1b[0minner quote")
	checkRows(t, in, 40,
		"  "+dimBar+"one two three four five six seven ",
		"  "+dimBar+"eight nine ten eleven twelve ",
		"  "+dimBar+"thirteen fourteen",
		"  "+dimBar,
		"  "+dimBar+"• a bullet",
		"  \x1b[2m│ │ \x1b[0minner quote")
}

func TestMarkdownBlockQuoteTwoParagraphsWithList(t *testing.T) {
	in := ">first paragraph\n>\n> second paragraph which is long enough to wrap\n> - item one\n> - item two long enough to wrap here"
	checkRows(t, in, 40,
		"  "+dimBar+"first paragraph",
		"  "+dimBar,
		"  "+dimBar+"second paragraph which is long ",
		"  "+dimBar+"enough to wrap",
		"  "+dimBar+"• item one",
		"  "+dimBar+"• item two long enough to wrap here")
}

func TestMarkdownBlockQuoteHasNoLazyContinuation(t *testing.T) {
	checkRows(t, "> a\nb", 80, "  "+dimBar+"a", "  b")
	// up to three spaces before the marker; four make indented text of the paragraph
	checkRows(t, "   > a\n  >b", 80, "  "+dimBar+"a", "  "+dimBar+"b")
	checkRows(t, "x\n> a", 80, "  x", "  "+dimBar+"a")
}

func TestMarkdownNestedQuoteDepth(t *testing.T) {
	bars := strings.Repeat("│ ", 8)
	for _, w := range []int{80, 40} {
		checkRows(t, strings.Repeat(">", 9)+" deep", w, "  \x1b[2m"+bars+"\x1b[0m> deep")
		checkRows(t, strings.Repeat("> ", 12)+"deep", w, "  \x1b[2m"+bars+"\x1b[0m> > > > deep")
	}
	// the ninth level counts quotes and list items together
	checkRows(t, strings.Repeat("> - ", 5)+"x", 80, "  "+strings.Repeat(dimBar+"• ", 4)+"> - x")
}

func TestMarkdownListItemWrapsAtItsText(t *testing.T) {
	in := "- a long bullet item that wraps well past the edge"
	checkRows(t, in, 30, "  • a long bullet item that ", "    wraps well past the edge")
	checkRows(t, "12. ordered item that wraps past the edge", 30,
		"  12. ordered item that wraps ", "      past the edge")
	checkRows(t, "  - indented", 40, "    • indented")
	checkRows(t, "-", 40, "  • ")
	checkRows(t, "-   four spaces", 40, "  • four spaces")
	// more than four spaces: the text column is one in, and four of the rest make code
	checkRows(t, "-      six spaces", 40, "  • "+codeSGR+" six spaces\x1b[0m")
}

func TestMarkdownListItemTextColumn(t *testing.T) {
	// one to four spaces set the text column; none or more than four set it one in
	checkRows(t, "-   item\n    text", 80, "  • item", "    text")
	checkRows(t, "-   item\n   text", 80, "  • item", "     text")
	checkRows(t, "- item\n text", 80, "  • item", "   text")
	// the item continues over blank lines but not over trailing ones
	checkRows(t, "- a\n\n  b\n\nc", 80, "  • a", "    ", "    b", "  ", "  c")
	// a sibling at the same indentation starts a new item
	checkRows(t, "- a\n- b\n+ c", 80, "  • a", "  • b", "  • c")
}

func TestMarkdownListItemParagraphAndCode(t *testing.T) {
	in := "- item\n\n  paragraph under it\n\n  ```go\n  x := 1\n  ```"
	checkRows(t, in, 80,
		"  • item",
		"    ",
		"    paragraph under it",
		"    ",
		"    [go]",
		"      "+codeSGR+"x := 1\x1b[0m")
}

func TestMarkdownIndentedTextUnderItem(t *testing.T) {
	// directly under an item whose text column is four it is the item's paragraph
	checkRows(t, "1.  item\n    text", 80, "  1. item", "     text")
	checkRows(t, "1.  item\n\n    text", 80, "  1. item", "     ", "     text")
	// not under an item, after a blank line, the same text is code
	checkRows(t, "item\n\n    text", 80, "  item", "  ", "  "+codeSGR+"text\x1b[0m")
}

func TestMarkdownTaskItems(t *testing.T) {
	for _, w := range []int{80, 40} {
		checkRows(t, "- [ ] open\n- [x] done\n* [X] DONE\n+ [ ]", w, "  ☐ open", "  ☑ done", "  ☑ DONE", "  ☐ ")
		checkRows(t, "- [y] no\n- [x]no\n1. [x] ordered", w, "  • [y] no", "  • [x]no", "  1. [x] ordered")
	}
}

func TestMarkdownContainerTooNarrow(t *testing.T) {
	// at 40 columns the content is 38 wide: an item at column 32 keeps six cells
	checkRows(t, "a\n"+strings.Repeat(" ", 30)+"- x", 40, "  a", "  "+strings.Repeat(" ", 30)+"• x")
	// one more space leaves five: the line is text of the paragraph
	checkRows(t, "a\n"+strings.Repeat(" ", 31)+"- x", 40, "  a", "  "+strings.Repeat(" ", 31)+"- x")
	// not a container, so a paragraph by the word rule: the word wider than the
	// rest of the row starts a row of its own
	checkRows(t, "- abcdef", 8, "  - ", "  abcdef")
	checkRows(t, "- abcdef", 9, "  - ", "  abcdef")
	checkRows(t, "- abcdef", 10, "  • abcdef")
	// a quote needs eight columns of content to hold six
	checkRows(t, "> abcdef", 9, "  > ", "  abcdef")
	checkRows(t, "> abcdef", 10, "  "+dimBar+"abcdef")
}

func TestMarkdownQuoteHoldsReplacementWhole(t *testing.T) {
	// at a terminal of 8 the quote could not hold six cells: its line is text
	checkRows(t, "> \u202e", 8, "  > ", "  \\u202e")
	// at 10 the quote's available width is six
	checkRows(t, "> \u202e", 10, "  "+dimBar+"\\u202e")
	checkRows(t, "> ```\n> \u202e\n> ```", 10, "  "+dimBar+codeSGR+"\\u202e\x1b[0m")
}

func TestMarkdownContainerRowsFitWidth(t *testing.T) {
	ins := []string{
		"> quote \u202e\u202e long long long\n> > nested \u202e text here\n> - item \u202e\u202e",
		"- item \u202e\u202e long long long\n  more \u202e\n  - inner \u202e\u202e item long\n- [x] done \u202e\u202e",
		"10. ordered \u202e\u202e\n    ```\n    code \u202e\u202e line\n    ```\n> - > - \u202e\u202e x y z",
		strings.Repeat("> ", 9) + "\u202e\u202e deep",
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

func TestMarkdownContainerClausesAtEightyAndForty(t *testing.T) {
	long := strings.Repeat("0123456789", 9) // 90 cells, wraps at both widths
	cases := []struct {
		name string
		in   string
		w    int
		want []string
	}{
		{"bullet wraps 80", "- " + long, 80, []string{"  • " + long[:76], "    " + long[76:]}},
		{"bullet wraps 40", "- " + long, 40, []string{"  • " + long[:36], "    " + long[36:72], "    " + long[72:]}},
		{"item paragraph and code 40", "- item\n\n  paragraph under it\n\n  ```go\n  x := 1\n  ```", 40, []string{
			"  • item", "    ", "    paragraph under it", "    ", "    [go]", "      " + codeSGR + "x := 1\x1b[0m"}},
		{"quote two paragraphs 80", ">first paragraph\n>\n> second " + long + "\n> - item one\n> - item two " + long, 80, []string{
			"  " + dimBar + "first paragraph",
			"  " + dimBar,
			"  " + dimBar + "second ",
			"  " + dimBar + long[:76],
			"  " + dimBar + long[76:],
			"  " + dimBar + "• item one",
			"  " + dimBar + "• item two ",
			"  " + dimBar + "  " + long[:74],
			"  " + dimBar + "  " + long[74:],
		}},
		{"too narrow 80", "a\n" + strings.Repeat(" ", 70) + "- x", 80, []string{"  a", "  " + strings.Repeat(" ", 70) + "• x"}},
		{"too narrow 80 text", "a\n" + strings.Repeat(" ", 71) + "- x", 80, []string{"  a", "  " + strings.Repeat(" ", 71) + "- x"}},
		{"text under column four 40", "1.  item\n    text", 40, []string{"  1. item", "     text"}},
		{"text under column four, blank, 40", "1.  item\n\n    text", 40, []string{"  1. item", "     ", "     text"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { checkRows(t, c.in, c.w, c.want...) })
	}
}
