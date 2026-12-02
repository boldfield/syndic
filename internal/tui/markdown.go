package tui

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
)

// RenderMarkdown renders answer text at the given terminal width, with
// Markdown unless raw is true.
func RenderMarkdown(text string, width int, raw bool) string {
	return renderAnswerMarkdown(text, width, raw, false)
}

// renderAnswerMarkdown renders answer text for the chat tab. Raw and plain
// (no-colour) modes show unformatted safe text through SafeTextWithPrefix.
// Otherwise the bytes are escaped once into safe tokens, Markdown is parsed
// over those tokens (a visible escape is one atomic token the parser never
// looks inside) and only then does the TUI add its own SGR styling. The
// result is wrapped and indented to the same final content indentation as
// raw mode.
func renderAnswerMarkdown(text string, width int, raw bool, noColor bool) string {
	if width <= 0 {
		return ToSafeText([]byte(text))
	}
	if raw || noColor {
		return strings.Join(SafeTextWithPrefix(text, width), "\n")
	}
	out, _ := renderAnswerRows(text, width, raw, noColor)
	return strings.Join(out, "\n")
}

// renderAnswerRows is renderAnswerMarkdown by terminal row, with for each row
// the number of spaces the word rule left undrawn at its end.
func renderAnswerRows(text string, width int, raw bool, noColor bool) ([]string, []int) {
	out, undrawn, _ := renderAnswerRowFacts(text, width, raw, noColor)
	return out, undrawn
}

// MarkdownRow is one row of a rendered answer with the two facts the chat's
// scrolling uses (v6 addendum 5, section 3): Rule is true for a rule row
// between the body rows of a table drawn in rows, and Line is the number, from
// 1, of the answer's source line the row is first drawn from, or 0 for a row
// that is not the first its source line draws.
type MarkdownRow struct {
	Text string
	Rule bool
	Line int
}

// RenderMarkdownRows is RenderMarkdown by row, with each row's facts. The
// chat's scrolling uses them to tell the rule rows between body rows from the
// rule under a header, and to name a boundary by its source line.
func RenderMarkdownRows(text string, width int, raw bool) []MarkdownRow {
	out, _, facts := renderAnswerRowFacts(text, width, raw, false)
	rows := make([]MarkdownRow, len(out))
	for i, t := range out {
		rows[i] = MarkdownRow{Text: t, Rule: facts[i].rule, Line: facts[i].line}
	}
	return rows
}

// renderAnswerRowFacts is renderAnswerRows with a rowFact for each row. An
// answer drawn as written, in raw or plain mode or unwrapped, has no rule rows,
// and each of its source lines draws its first row from that line.
func renderAnswerRowFacts(text string, width int, raw bool, noColor bool) ([]string, []int, []rowFact) {
	if width <= 0 {
		out := strings.Split(ToSafeText([]byte(text)), "\n")
		facts := make([]rowFact, len(out))
		for i := range facts {
			facts[i].line = i + 1
		}
		return out, nil, facts
	}
	if raw || noColor {
		out, lines := safeTextRows(text, width)
		facts := make([]rowFact, len(out))
		for i, l := range lines {
			facts[i].line = l
		}
		return out, nil, facts
	}
	content := splitLines(safeTokens([]byte(text)))
	avail := max(width, minContentWidth) - len(contentPrefix)
	rows, facts := drawBlocksFacts(divideBlocks(content, blockCtx{width: avail, defs: &linkDefs{}}), avail)
	out, undrawn := emitRowsCounted(rows)
	return out, undrawn, facts
}

// mdStyle is a set of TUI-owned display styles; untrusted text never
// contributes an escape, only these do.
type mdStyle uint8

const (
	styleBold mdStyle = 1 << iota
	styleItalic
	styleCode
	styleUnderline
	styleDim
	styleStrike
)

// styledTok is a safe token with the style it is displayed in.
type styledTok struct {
	safeToken
	st   mdStyle
	span bool // a unit of a code or math span: its spaces are not spaces to the word rule
	// undrawn is how many spaces the word rule left undrawn after this unit, the
	// last of its row; they count in the row's positions and are never drawn.
	undrawn int
}

func (s mdStyle) sgr() string {
	var codes []string
	if s&styleBold != 0 {
		codes = append(codes, "1")
	}
	if s&styleDim != 0 {
		codes = append(codes, "2")
	}
	if s&styleItalic != 0 {
		codes = append(codes, "3")
	}
	if s&styleUnderline != 0 {
		codes = append(codes, "4")
	}
	if s&styleStrike != 0 {
		codes = append(codes, "9")
	}
	if s&styleCode != 0 {
		codes = append(codes, inlineCodeSGR())
	}
	return "\x1b[" + strings.Join(codes, ";") + "m"
}

// inlineCodeSGR is the colour of code spans, declared as a light/dark pair
// and chosen from the terminal's background like every other TUI colour.
func inlineCodeSGR() string {
	if lipgloss.HasDarkBackground() {
		return "36"
	}
	return "34"
}

const sgrReset = "\x1b[0m"

// wrapUnits lays one styled line out on rows of at most width cells by the
// wrap rule: a unit that does not fit in what remains of a row starts a new
// one, and nothing is removed or split. An empty line is one empty row.
func wrapUnits(line []styledTok, width int) [][]styledTok {
	var rows [][]styledTok
	var cur []styledTok
	col := 0
	for _, t := range line {
		if col > 0 && col+t.width > width {
			rows = append(rows, cur)
			cur, col = nil, 0
		}
		cur = append(cur, t)
		col += t.width
	}
	return append(rows, cur)
}

// wrapWords lays one styled line out on rows of at most width cells by the word
// rule (v6 addendum 4, section 2): the unit rule for the line's leading and
// trailing spaces and for a word wider than a row, a break between words
// otherwise, and the spaces between two words that do not fit on the row of the
// word before them left undrawn. An empty line is one empty row. The last unit
// of a row before such a break records how many spaces were left undrawn.
func wrapWords(line []styledTok, width int) [][]styledTok {
	var rows [][]styledTok
	var cur []styledTok
	col := 0
	endRow := func() {
		rows = append(rows, cur)
		cur, col = nil, 0
	}
	place := func(t styledTok) {
		if col > 0 && col+t.width > width {
			endRow()
		}
		cur = append(cur, t)
		col += t.width
	}
	isSpace := func(t styledTok) bool { return !t.span && isSpaceTok(t.safeToken) }
	n := len(line)
	i := 0
	for i < n && isSpace(line[i]) {
		place(line[i])
		i++
	}
	hasWord := false // the current row holds a word, not only leading spaces
	for i < n {
		j, w := i, 0
		for j < n && !isSpace(line[j]) {
			w += line[j].width
			j++
		}
		switch {
		case col+w <= width:
		case w <= width:
			endRow()
		case hasWord:
			endRow()
		}
		for _, t := range line[i:j] {
			place(t)
		}
		hasWord = true
		k := j
		for k < n && isSpace(line[k]) {
			k++
		}
		if k == n {
			for _, t := range line[j:k] {
				place(t)
			}
			break
		}
		gap := k - j
		fit := min(gap, max(width-col, 0))
		for _, t := range line[j : j+fit] {
			place(t)
		}
		if fit < gap {
			cur[len(cur)-1].undrawn = gap - fit
			endRow()
			hasWord = false
		}
		i = k
	}
	return append(rows, cur)
}

// spanToks is plainToks for the units of a code span or a math span.
func spanToks(toks []safeToken, st mdStyle) []styledTok {
	out := plainToks(toks, st)
	for i := range out {
		out[i].span = true
	}
	return out
}

// emitRowsCounted writes each row as a terminal line with the content prefix, and
// returns for each the spaces left undrawn at its end. Style
// is closed at the end of every row and reopened on the next, so the prefix
// and following rows are never styled.
func emitRowsCounted(rows [][]styledTok) ([]string, []int) {
	out := make([]string, 0, len(rows))
	undrawn := make([]int, 0, len(rows))
	for _, row := range rows {
		if len(row) > 0 {
			undrawn = append(undrawn, row[len(row)-1].undrawn)
		} else {
			undrawn = append(undrawn, 0)
		}
		var cur strings.Builder
		cur.WriteString(contentPrefix)
		var applied mdStyle
		for _, t := range row {
			if t.st != applied {
				if applied != 0 {
					cur.WriteString(sgrReset)
				}
				if t.st != 0 {
					cur.WriteString(t.st.sgr())
				}
				applied = t.st
			}
			cur.WriteString(t.text)
		}
		if applied != 0 {
			cur.WriteString(sgrReset)
		}
		out = append(out, cur.String())
	}
	return out, undrawn
}

func isSpaceTok(t safeToken) bool { return t.text == " " }

func isWordTok(t safeToken) bool {
	r, size := utf8.DecodeRuneInString(t.text)
	return size == len(t.text) && (r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r))
}

func plainToks(toks []safeToken, st mdStyle) []styledTok {
	out := make([]styledTok, len(toks))
	for i, t := range toks {
		out[i] = styledTok{safeToken: t, st: st}
	}
	return out
}

func stText(s string) []safeToken {
	toks := make([]safeToken, 0, len(s))
	for _, r := range s {
		toks = append(toks, safeToken{text: string(r), width: 1})
	}
	return toks
}

// splitLines splits tokens at line feeds. A trailing line feed ends the last
// line rather than opening another, as in raw mode.
func splitLines(toks []safeToken) [][]safeToken {
	var lines [][]safeToken
	var cur []safeToken
	pending := false
	for _, t := range toks {
		if t.nl {
			lines = append(lines, cur)
			cur = nil
			pending = false
			continue
		}
		cur = append(cur, t)
		pending = true
	}
	if pending {
		lines = append(lines, cur)
	}
	if len(lines) == 0 {
		lines = [][]safeToken{nil}
	}
	return lines
}

func countLeadingSpaces(toks []safeToken) int {
	n := 0
	for n < len(toks) && isSpaceTok(toks[n]) {
		n++
	}
	return n
}

func trimTrailingSpaces(toks []safeToken) []safeToken {
	for len(toks) > 0 && isSpaceTok(toks[len(toks)-1]) {
		toks = toks[:len(toks)-1]
	}
	return toks
}

func allSpaces(toks []safeToken) bool { return countLeadingSpaces(toks) == len(toks) }
