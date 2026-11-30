package tui

import "strings"

// Bounds on the pieces of a link and of a reference definition.
const (
	maxLinkDest      = 1024
	maxLabelUnits    = 256
	maxDefinitions   = 1000
	maxAutolinkUnits = 1024
)

// linkDefs is the answer's reference definitions, collected by the block pass
// before any inline text is rendered. The first definition of a label is the
// one used.
type linkDefs struct {
	dests map[string][]safeToken
	count int
}

// full reports whether the answer already holds the most definitions it may.
func (d *linkDefs) full() bool { return d != nil && d.count >= maxDefinitions }

func (d *linkDefs) add(label, dest []safeToken) {
	if d == nil {
		return
	}
	d.count++
	key, ok := labelKey(label)
	if !ok {
		return
	}
	if d.dests == nil {
		d.dests = map[string][]safeToken{}
	}
	if _, dup := d.dests[key]; !dup {
		d.dests[key] = dest
	}
}

// lookup is the destination of a label, in time proportional to its length.
func (d *linkDefs) lookup(label []safeToken) ([]safeToken, bool) {
	if d == nil || len(label) > maxLabelUnits {
		return nil, false
	}
	key, ok := labelKey(label)
	if !ok {
		return nil, false
	}
	dest, found := d.dests[key]
	return dest, found
}

// labelKey compares labels as the addendum says: spaces at both ends removed,
// each run of spaces counted as one, ASCII letters folded to lower case. A
// label holding a bracket or a line break is no label.
func labelKey(label []safeToken) (string, bool) {
	var b strings.Builder
	pendingSpace := false
	for _, t := range label {
		switch {
		case t.nl || t.text == "[" || t.text == "]":
			return "", false
		case isSpaceTok(t):
			pendingSpace = b.Len() > 0
			continue
		}
		if pendingSpace {
			b.WriteString(" \x00")
			pendingSpace = false
		}
		if len(t.text) == 1 && t.text[0] >= 'A' && t.text[0] <= 'Z' {
			b.WriteByte(t.text[0] + 'a' - 'A')
		} else {
			b.WriteString(t.text)
		}
		b.WriteByte(0) // units never run together: a replacement is not its letters
	}
	return b.String(), true
}

// definition is block 7, drawn as written.
type definition struct{ line []safeToken }

// startDefinition is block 7: a line of the form `[label]: destination` with an
// optional title. Whether a line is one is decided from the line alone; the
// first 1,000 are collected, in the order of the answer's lines.
func startDefinition(content [][]safeToken, i int, ctx blockCtx) (mdBlock, int) {
	line := content[i]
	ind := countLeadingSpaces(line)
	if ind > 3 || ctx.defs.full() {
		return nil, i
	}
	label, dest, ok := parseDefinition(line[ind:])
	if !ok {
		return nil, i
	}
	if !ctx.probe {
		ctx.defs.add(label, dest)
	}
	return &definition{line: line}, i + 1
}

// parseDefinition splits `[label]:`, spaces, a destination and an optional
// title (one or more spaces and text between two `"`, two `'` or `(` and `)`),
// then only spaces.
func parseDefinition(line []safeToken) (label, dest []safeToken, ok bool) {
	if len(line) == 0 || line[0].text != "[" {
		return nil, nil, false
	}
	j := 1
	for j < len(line) && j <= maxLabelUnits && line[j].text != "]" && line[j].text != "[" {
		j++
	}
	if j >= len(line) || line[j].text != "]" || j == 1 || line[1].text == "^" {
		return nil, nil, false
	}
	label = line[1:j]
	if j+1 >= len(line) || line[j+1].text != ":" {
		return nil, nil, false
	}
	k := j + 2
	k += countLeadingSpaces(line[k:])
	start := k
	for k < len(line) && !isSpaceTok(line[k]) {
		k++
	}
	if k == start || k-start > maxLinkDest || line[start].text == "<" {
		return nil, nil, false
	}
	dest = line[start:k]
	rest := line[k:]
	if allSpaces(rest) {
		return label, dest, true
	}
	rest = rest[countLeadingSpaces(rest):]
	if end := titleEnd(rest, 0, len(rest)); end > 0 && allSpaces(rest[end+1:]) {
		return label, dest, true
	}
	return nil, nil, false
}

// titleCloser is the unit that closes a title opened by t, or "".
func titleCloser(t safeToken) string {
	switch t.text {
	case `"`, "'":
		return t.text
	case "(":
		return ")"
	}
	return ""
}

// titleEnd is the index of the unit closing the title that opens at toks[p], or
// -1, looking no further than lim.
func titleEnd(toks []safeToken, p, lim int) int {
	closer := titleCloser(toks[p])
	if closer == "" {
		return -1
	}
	for q := p + 1; q < lim; q++ {
		if toks[q].nl {
			return -1
		}
		if toks[q].text == closer {
			return q
		}
	}
	return -1
}

// titleKey names a failed search for a title's closer: the closer and the end
// of the range searched.
type titleKey struct {
	closer string
	lim    int
}

// closeTitle is titleEnd, except that a search which has found no closer in
// the text from some point on is not repeated for a title opening after it.
func (s *inlineScanner) closeTitle(p, hi int) int {
	lim := min(s.lineEnd(p), hi)
	key := titleKey{titleCloser(s.toks[p]), lim}
	if from, failed := s.titleFailed[key]; failed && p >= from {
		return -1
	}
	q := titleEnd(s.toks, p, lim)
	if q < 0 && key.closer != "" {
		if s.titleFailed == nil {
			s.titleFailed = map[titleKey]int{}
		}
		if from, failed := s.titleFailed[key]; !failed || p < from {
			s.titleFailed[key] = p
		}
	}
	return q
}

func (b *definition) draw(width int) [][]styledTok {
	return wrapUnits(plainToks(b.line, 0), width)
}

// linkMatch is a link found at a '[': the index of the ']' closing its text,
// the index of the last unit of the whole link, the destination, and the title
// with its delimiters, when there is one.
type linkMatch struct {
	textEnd, end int
	dest, title  []safeToken
}

// matchLink tries the one form of link that the unit after the ']' selects:
// `(` the inline form, `[` a reference form, anything else the shortcut form.
func matchLink(s *inlineScanner, i, hi int) (linkMatch, bool) {
	toks := s.toks
	k, found := s.brackets[i]
	if !found || k >= hi || k == i+1 {
		return linkMatch{}, false
	}
	l := linkMatch{textEnd: k, end: k}
	text := toks[i+1 : k]
	switch {
	case k+1 < hi && toks[k+1].text == "(":
		return s.matchInlineLink(l, k+2, hi)
	case k+1 < hi && toks[k+1].text == "[":
		label := text
		j := k + 2
		if j < hi && toks[j].text != "]" {
			for ; j < hi && j-(k+2) <= maxLabelUnits && toks[j].text != "]" && toks[j].text != "[" && !toks[j].nl; j++ {
			}
			if j >= hi || toks[j].text != "]" {
				return linkMatch{}, false
			}
			label = toks[k+2 : j]
		} else if j >= hi {
			return linkMatch{}, false
		}
		l.end = j
		return s.withDefinition(l, label)
	}
	return s.withDefinition(l, text)
}

// withDefinition completes a reference form whose label is given.
func (s *inlineScanner) withDefinition(l linkMatch, label []safeToken) (linkMatch, bool) {
	if len(label) == 0 || label[0].text == "^" {
		return linkMatch{}, false
	}
	dest, ok := s.defs.lookup(label)
	l.dest = dest
	return l, ok
}

// matchInlineLink matches the rest of `[text](` from the destination at p: a
// destination, optionally spaces and a title, and `)`, all on the line of the
// ']'.
func (s *inlineScanner) matchInlineLink(l linkMatch, p, hi int) (linkMatch, bool) {
	toks := s.toks
	j, units, depth := p, 0, 0
scan:
	for j < hi && units <= maxLinkDest {
		t := toks[j]
		switch {
		case t.nl || isSpaceTok(t):
			break scan
		case t.text == "\\":
			if j+1 >= hi || toks[j+1].nl {
				return linkMatch{}, false
			}
			j += 2
			units += 2
			continue
		case t.text == "(":
			depth++
		case t.text == ")":
			if depth == 0 {
				break scan
			}
			depth--
		}
		j++
		units++
	}
	if j >= hi || j == p || units > maxLinkDest || depth != 0 || toks[p].text == "<" {
		return linkMatch{}, false
	}
	l.dest = toks[p:j]
	if toks[j].text != ")" {
		q := j + countLeadingSpaces(toks[j:hi])
		if q == j || q >= hi {
			return linkMatch{}, false
		}
		e := s.closeTitle(q, hi)
		if e < 0 || e+1 >= hi || toks[e+1].text != ")" {
			return linkMatch{}, false
		}
		l.title = toks[q : e+1]
		j = e + 1
	}
	l.end = j
	return l, true
}

// matchAutolink matches `<`, a destination and `>` at i: a scheme of a letter
// and 1 to 31 letters, digits, `+`, `.` or `-`, then `:` and units other than
// spaces, `<` and `>`, in at most 1,024 units on one line. It returns the index
// of the `>`, or -1.
func matchAutolink(toks []safeToken, i, hi int) int {
	j := i + 1
	isASCII := func(t safeToken, digits, marks bool) bool {
		if len(t.text) != 1 {
			return false
		}
		c := t.text[0]
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
			digits && c >= '0' && c <= '9' || marks && (c == '+' || c == '.' || c == '-')
	}
	if j >= hi || !isASCII(toks[j], false, false) {
		return -1
	}
	for j++; j < hi && isASCII(toks[j], true, true); j++ {
	}
	if n := j - i - 1; n < 2 || n > 32 || j >= hi || toks[j].text != ":" {
		return -1
	}
	for j++; j < hi && j-i-1 <= maxAutolinkUnits; j++ {
		t := toks[j]
		switch {
		case t.text == ">":
			return j
		case t.nl || isSpaceTok(t) || t.text == "<":
			return -1
		}
	}
	return -1
}
