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
	content := splitLines(safeTokens([]byte(text)))
	avail := max(width, minContentWidth) - len(contentPrefix)
	rows := drawBlocks(divideBlocks(content, blockCtx{width: avail, defs: &linkDefs{}}), avail)
	return strings.Join(emitRows(rows), "\n")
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
	st mdStyle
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

// emitRows writes each row as a terminal line with the content prefix. Style
// is closed at the end of every row and reopened on the next, so the prefix
// and following rows are never styled.
func emitRows(rows [][]styledTok) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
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
	return out
}

func isSpaceTok(t safeToken) bool { return t.text == " " }

func isWordTok(t safeToken) bool {
	r, size := utf8.DecodeRuneInString(t.text)
	return size == len(t.text) && (r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r))
}

func plainToks(toks []safeToken, st mdStyle) []styledTok {
	out := make([]styledTok, len(toks))
	for i, t := range toks {
		out[i] = styledTok{t, st}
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
