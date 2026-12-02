package tui

import "sort"

// run counts consecutive tokens equal to text from i, up to hi.
func run(toks []safeToken, i, hi int) int {
	n := 0
	for i+n < hi && toks[i+n].text == toks[i].text {
		n++
	}
	return n
}

// Bounds that keep inline parsing linear in the length of an inline text:
// nesting is limited and a failed search for a closer is never repeated over
// the text it covered.
const (
	maxInlineDepth = 8
)

// lineBreak is the token that stands for a line break inside an inline text.
var lineBreak = safeToken{text: "\n", nl: true}

// joinInlineLines makes the one inline text of several lines.
func joinInlineLines(lines [][]safeToken) []safeToken {
	var toks []safeToken
	for i, l := range lines {
		if i > 0 {
			toks = append(toks, lineBreak)
		}
		toks = append(toks, l...)
	}
	return toks
}

// wrapInline lays rendered inline text out on rows: each line of it is
// wrapped by the word rule, and a line break stays a line break.
func wrapInline(text []styledTok, width int) [][]styledTok {
	rows, _ := wrapInlineLines(text, width)
	return rows
}

// wrapInlineLines is wrapInline with a rowFact for each row: the first row of
// each line of the text is first drawn from that line of the block.
func wrapInlineLines(text []styledTok, width int) ([][]styledTok, []rowFact) {
	var rows [][]styledTok
	var facts []rowFact
	start, line := 0, 1
	for i := 0; i <= len(text); i++ {
		if i == len(text) || text[i].nl {
			rows, facts = appendLineRows(rows, facts, wrapWords(text[start:i], width), line)
			start = i + 1
			line++
		}
	}
	return rows, facts
}

// renderInline renders one inline text, in which a line break is a token with
// nl set.
func renderInline(toks []safeToken, st mdStyle, defs *linkDefs) []styledTok {
	s := &inlineScanner{toks: toks, defs: defs}
	s.scan(0, len(toks), st, 0, false)
	return s.out
}

func isEscapable(t safeToken) bool {
	return len(t.text) == 1 && t.text[0] > ' ' && t.text[0] < 0x7f && !isWordTok(t)
}

// isInlineSpace is a space of the safe text or a line break, which counts as a
// space wherever a rule asks what precedes or follows a delimiter.
func isInlineSpace(t safeToken) bool { return t.nl || isSpaceTok(t) }

func isDigitTok(t safeToken) bool { return len(t.text) == 1 && t.text[0] >= '0' && t.text[0] <= '9' }

// matchBrackets pairs '[' with ']' in one pass; escaped brackets and those in
// code spans are not special to the caller, which skips them itself.
func matchBrackets(toks []safeToken) map[int]int {
	var m map[int]int
	var stack []int
	for i := 0; i < len(toks); i++ {
		switch toks[i].text {
		case "\\":
			i++
		case "[":
			stack = append(stack, i)
		case "]":
			if len(stack) > 0 {
				if m == nil {
					m = map[int]int{}
				}
				m[stack[len(stack)-1]] = i
				stack = stack[:len(stack)-1]
			}
		}
	}
	return m
}

// inlineScanner scans one inline text. What is indexed once for the whole text
// (line ends, bracket pairs, backtick runs) is kept here; what a failed search
// has learned is kept per range, in scanState.
type inlineScanner struct {
	toks         []safeToken
	defs         *linkDefs
	titleFailed  map[titleKey]int
	out          []styledTok
	lineEnds     []int
	brackets     map[int]int
	bracketsDone bool
	ticks        map[int][]int
	ticksDone    bool
}

// scanState is the failed searches of one range of the text.
type scanState struct {
	strikeFailed bool
	emphFailed   map[string]bool
	mathFailed   map[mathKey]bool
}

type mathKey struct {
	kind string
	line int
}

// lineEnd is the index of the line break that ends the line holding i, or the
// length of the text.
func (s *inlineScanner) lineEnd(i int) int {
	if s.lineEnds == nil {
		s.lineEnds = make([]int, len(s.toks)+1)
		end := len(s.toks)
		s.lineEnds[end] = end
		for j := end - 1; j >= 0; j-- {
			if s.toks[j].nl {
				end = j
			}
			s.lineEnds[j] = end
		}
	}
	return s.lineEnds[i]
}

// tickRuns indexes the backtick runs of the whole text once: the starts of the
// runs of each length, in order.
func (s *inlineScanner) tickRuns() map[int][]int {
	if !s.ticksDone {
		s.ticksDone = true
		s.ticks = map[int][]int{}
		for i := 0; i < len(s.toks); {
			if s.toks[i].text != "`" {
				i++
				continue
			}
			n := run(s.toks, i, len(s.toks))
			s.ticks[n] = append(s.ticks[n], i)
			i += n
		}
	}
	return s.ticks
}

// findCodeClose is the start of the first run of exactly n backticks at or
// after from that ends by hi, or -1.
func (s *inlineScanner) findCodeClose(from, hi, n int) int {
	starts := s.tickRuns()[n]
	k := sort.SearchInts(starts, from)
	if k < len(starts) && starts[k]+n <= hi {
		return starts[k]
	}
	return -1
}

// scan renders toks[lo:hi] onto the output in style st. At each position the
// addendum's rules are tried in order and the first that matches takes its
// text.
func (s *inlineScanner) scan(lo, hi int, st mdStyle, depth int, inLink bool) {
	toks := s.toks
	state := &scanState{}
	for i := lo; i < hi; {
		t := toks[i]
		switch t.text {
		case "`":
			n := run(toks, i, hi)
			if j := s.findCodeClose(i+n, hi, n); j >= 0 {
				code := toks[i+n : j]
				if len(code) >= 2 && isSpaceTok(code[0]) && isSpaceTok(code[len(code)-1]) && !allSpaces(code) {
					code = code[1 : len(code)-1]
				}
				s.out = append(s.out, spanToks(code, st|styleCode)...)
				i = j + n
				continue
			}
			s.out = append(s.out, plainToks(toks[i:i+n], st)...)
			i += n
			continue
		case "$", "\\":
			if end, plain := s.matchMath(i, hi, state); end > 0 {
				s.out = append(s.out, spanToks(toks[i:end], st)...)
				i = end
				continue
			} else if plain > 0 {
				s.out = append(s.out, plainToks(toks[i:i+plain], st)...)
				i += plain
				continue
			}
			if t.text == "\\" && i+1 < hi && isEscapable(toks[i+1]) {
				s.out = append(s.out, styledTok{safeToken: toks[i+1], st: st})
				i += 2
				continue
			}
		case "<":
			if !inLink {
				if end := matchAutolink(toks, i, hi); end > 0 {
					s.out = append(s.out, plainToks(toks[i+1:end], st|styleUnderline)...)
					i = end + 1
					continue
				}
			}
		case "[":
			if !inLink && depth < maxInlineDepth {
				if !s.bracketsDone {
					s.brackets, s.bracketsDone = matchBrackets(toks), true
				}
				if l, ok := matchLink(s, i, hi); ok {
					s.scan(i+1, l.textEnd, st, depth+1, true)
					s.out = append(s.out, plainToks(stText(" ("), st)...)
					s.out = append(s.out, plainToks(l.dest, st|styleUnderline)...)
					if l.title != nil {
						s.out = append(s.out, plainToks(stText(" "), st)...)
						s.out = append(s.out, plainToks(l.title, st)...)
					}
					s.out = append(s.out, plainToks(stText(")"), st)...)
					i = l.end + 1
					continue
				}
			}
		case "~":
			if depth < maxInlineDepth && !state.strikeFailed && i+2 < hi && toks[i+1].text == "~" && !isInlineSpace(toks[i+2]) {
				if j := findStrikeClose(toks, i+2, hi); j >= 0 {
					cross := st | styleStrike
					s.out = append(s.out, plainToks(toks[i:i+2], cross)...)
					s.scan(i+2, j, cross, depth+1, inLink)
					s.out = append(s.out, plainToks(toks[j:j+2], cross)...)
					i = j + 2
					continue
				}
				state.strikeFailed = true
			}
		case "*", "_":
			n := run(toks, i, hi)
			key := t.text + string(rune('0'+min(n, 9)))
			if n <= 3 && depth < maxInlineDepth && !state.emphFailed[key] && openerOK(toks, i, n, lo, hi) {
				if j := findEmphClose(toks, i+n, hi, n); j >= 0 {
					sty := styleItalic
					switch n {
					case 2:
						sty = styleBold
					case 3:
						sty = styleBold | styleItalic
					}
					s.scan(i+n, j, st|sty, depth+1, inLink)
					i = j + n
					continue
				}
				if state.emphFailed == nil {
					state.emphFailed = map[string]bool{}
				}
				state.emphFailed[key] = true
			}
			s.out = append(s.out, plainToks(toks[i:i+n], st)...)
			i += n
			continue
		}
		s.out = append(s.out, styledTok{safeToken: t, st: st})
		i++
	}
}

// findDelim finds the first occurrence of the tokens pat in toks[from:lim]
// whose first token is preceded by an even number of backslashes (a backslash
// or dollar preceded by an odd number opens and closes nothing).
func findDelim(toks []safeToken, from, lim int, pat ...string) int {
	backslashes := 0
	for k := from; k+len(pat) <= lim; k++ {
		if backslashes%2 == 0 {
			match := true
			for p, want := range pat {
				if toks[k+p].text != want {
					match = false
					break
				}
			}
			if match {
				return k
			}
		}
		if toks[k].text == "\\" {
			backslashes++
		} else {
			backslashes = 0
		}
	}
	return -1
}

// matchMath recognises a math span opening at i, within one line and before
// hi. It returns the index after the span; or, when the opener is ordinary
// text that no other rule may take, the number of units of it; or zero for
// both when i opens no math.
func (s *inlineScanner) matchMath(i, hi int, state *scanState) (end, plain int) {
	toks := s.toks
	lineEnd := s.lineEnd(i)
	lim := min(lineEnd, hi)
	if i+1 >= lim {
		return 0, 0
	}
	// A failed "$$" is ordinary text. A failed "\\(" or "\\[" is left to the
	// escape rule, which draws the bracket without its backslash.
	delimited := func(kind string, closer ...string) (int, int) {
		failed := 0
		if kind == "$$" {
			failed = 2
		}
		key := mathKey{kind, lineEnd}
		if state.mathFailed[key] {
			return 0, failed
		}
		j := findDelim(toks, i+2, lim, closer...)
		if j < 0 {
			if state.mathFailed == nil {
				state.mathFailed = map[mathKey]bool{}
			}
			state.mathFailed[key] = true
			return 0, failed
		}
		if kind == "$$" && j == i+2 {
			return 0, failed
		}
		return j + 2, 0
	}
	switch {
	case toks[i].text == "$" && toks[i+1].text == "$":
		return delimited("$$", "$", "$")
	case toks[i].text == "\\" && toks[i+1].text == "(":
		return delimited("\\(", "\\", ")")
	case toks[i].text == "\\" && toks[i+1].text == "[":
		return delimited("\\[", "\\", "]")
	case toks[i].text == "$":
		if isInlineSpace(toks[i+1]) {
			return 0, 0
		}
		j := findDelim(toks, i+1, lim, "$")
		if j > i && !isSpaceTok(toks[j-1]) && (j+1 >= lim || !isDigitTok(toks[j+1])) {
			return j + 1, 0
		}
	}
	return 0, 0
}

// findStrikeClose finds the next "~~" in toks[from:hi], after at least one
// inner unit, that is preceded by a unit that is not a space. The search walks
// from the first inner unit so escaped tildes are skipped uniformly.
func findStrikeClose(toks []safeToken, from, hi int) int {
	for j := from; j+1 < hi; j++ {
		switch {
		case toks[j].text == "\\":
			j++
		case j > from && toks[j].text == "~" && toks[j+1].text == "~" && !isInlineSpace(toks[j-1]):
			return j
		}
	}
	return -1
}

// openerOK reports whether the delimiter run at i of length n can open
// emphasis in toks[lo:hi]: followed by non-space and, for '_', not inside a
// word.
func openerOK(toks []safeToken, i, n, lo, hi int) bool {
	if i+n >= hi || isInlineSpace(toks[i+n]) {
		return false
	}
	if i > lo && toks[i-1].text == toks[i].text {
		return false
	}
	if i > lo && toks[i].text == "_" && isWordTok(toks[i-1]) {
		return false
	}
	return true
}

// findEmphClose finds the closing run before hi: exactly n identical
// delimiters, or three closing a double. A closer is not preceded by space
// and, for '_', not followed by a word character. Escaped delimiters are
// skipped.
func findEmphClose(toks []safeToken, from, hi, n int) int {
	delim := toks[from-1].text
	for j := from; j < hi; {
		if toks[j].text == "\\" {
			j += 2
			continue
		}
		if toks[j].text != delim {
			j++
			continue
		}
		m := run(toks, j, hi)
		if (m == n || (n == 2 && m == 3)) && j > from && !isInlineSpace(toks[j-1]) &&
			(delim != "_" || j+m >= hi || !isWordTok(toks[j+m])) {
			return j
		}
		j += m
	}
	return -1
}
