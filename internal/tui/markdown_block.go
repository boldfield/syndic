package tui

import "strings"

// mdBlock is one block of a content, drawn in an available width.
type mdBlock interface {
	// draw returns the rows of the block, each at most width cells wide
	// (a single unit wider than width stands alone), without the content prefix.
	draw(width int) [][]styledTok
}

// blockStart tries to open a block at lines[i]. It returns the block and the
// index of the first line after it, or nil when the line does not start one.
type blockStart struct {
	name string
	try  func(lines [][]safeToken, i int, ctx blockCtx) (mdBlock, int)
}

// blockCtx is where a content is divided: the available width its blocks are
// drawn in, and how many containers enclose it. With probe set, a start only
// reports whether the line matches: a container does not divide its content,
// so asking whether a line ends a paragraph costs no more than one line.
type blockCtx struct {
	width int
	depth int
	probe bool
	defs  *linkDefs // the answer's reference definitions, shared by every content
}

// blockStarts is the addendum's order for a line no open block claims, blocks
// 1 to 8. Block 9 (indented
// code) and block 10 (paragraph) follow and cannot interrupt a paragraph, so
// they are tried by divideBlocks itself. It is a function because the
// containers divide their content with divideBlocks.
func blockStarts() []blockStart {
	return []blockStart{
		{"fenced code", startFencedCode},
		{"display math", startDisplayMath},
		{"block quote", startBlockQuote},
		{"thematic break", startThematicBreak},
		{"heading", startHeading},
		{"list item", startListItem},
		{"reference definition", startDefinition},
		{"table", startTable},
	}
}

// divideBlocks is the block pass over one content, a sequence of lines.
func divideBlocks(content [][]safeToken, ctx blockCtx) []mdBlock {
	var blocks []mdBlock
	starts := blockStarts()
	for i := 0; i < len(content); {
		blk, next := startBlock(content, i, ctx, starts)
		blocks = append(blocks, located{mdBlock: blk, line: i + 1})
		i = next
	}
	return blocks
}

func startBlock(content [][]safeToken, i int, ctx blockCtx, starts []blockStart) (mdBlock, int) {
	if b, next := tryStarts(content, i, ctx, starts); b != nil {
		return b, next
	}
	if allSpaces(content[i]) {
		return blankBlock{}, i + 1
	}
	if countLeadingSpaces(content[i]) >= 4 && (i == 0 || allSpaces(content[i-1])) {
		return startIndentedCode(content, i)
	}
	return startParagraph(content, i, ctx, starts)
}

func tryStarts(content [][]safeToken, i int, ctx blockCtx, starts []blockStart) (mdBlock, int) {
	for _, s := range starts {
		if s.try == nil {
			continue
		}
		if b, next := s.try(content, i, ctx); b != nil {
			return b, next
		}
	}
	return nil, i
}

// rowFact is what the chat's scrolling needs to know of a drawn row (v6
// addendum 5, section 3): whether it is a rule row between the body rows of a
// table, and the number of the source line it is first drawn from. The number
// counts from 1 and is 0 for a row that is not the first a source line draws.
type rowFact struct {
	rule bool
	line int
}

// factBlock is a block that says which source line each row it draws is first
// drawn from, counting lines from the block's own first line. A block that does
// not implement it draws its first line's rows from its first row.
type factBlock interface {
	drawFacts(width int) ([][]styledTok, []rowFact)
}

// located is a block with the number, in its content, of its first line.
type located struct {
	mdBlock
	line int
}

func (l located) drawFacts(width int) ([][]styledTok, []rowFact) {
	rows, facts := blockFacts(l.mdBlock, width)
	for i, f := range facts {
		if f.line > 0 {
			facts[i].line += l.line - 1
		}
	}
	return rows, facts
}

func blockFacts(b mdBlock, width int) ([][]styledTok, []rowFact) {
	if fb, ok := b.(factBlock); ok {
		return fb.drawFacts(width)
	}
	rows := b.draw(width)
	facts := make([]rowFact, len(rows))
	if len(facts) > 0 {
		facts[0].line = 1
	}
	return rows, facts
}

// drawBlocksFacts is the draw pass: each block is drawn in the available width,
// and each row comes with its rowFact.
func drawBlocksFacts(blocks []mdBlock, width int) ([][]styledTok, []rowFact) {
	var rows [][]styledTok
	var facts []rowFact
	for _, b := range blocks {
		r, f := blockFacts(b, width)
		rows = append(rows, r...)
		facts = append(facts, f...)
	}
	return rows, facts
}

type blankBlock struct{}

func (blankBlock) draw(int) [][]styledTok { return [][]styledTok{nil} }

// fenceRun recognises a run of three or more backticks or tildes after at most
// three spaces. It returns the marker, the run length, the indentation and the
// tokens after the run.
func fenceRun(line []safeToken) (marker string, n, indent int, rest []safeToken, ok bool) {
	indent = countLeadingSpaces(line)
	if indent > 3 || indent >= len(line) || (line[indent].text != "`" && line[indent].text != "~") {
		return "", 0, 0, nil, false
	}
	marker = line[indent].text
	j := indent
	for j < len(line) && line[j].text == marker {
		j++
	}
	if j-indent < 3 {
		return "", 0, 0, nil, false
	}
	return marker, j - indent, indent, line[j:], true
}

type fencedCode struct {
	info   []safeToken
	indent int
	lines  [][]safeToken
}

func startFencedCode(content [][]safeToken, i int, _ blockCtx) (mdBlock, int) {
	marker, n, indent, rest, ok := fenceRun(content[i])
	if !ok {
		return nil, i
	}
	info := trimTrailingSpaces(rest)
	info = info[countLeadingSpaces(info):]
	b := &fencedCode{info: info, indent: indent}
	j := i + 1
	for ; j < len(content); j++ {
		if m, cn, _, tail, ok := fenceRun(content[j]); ok && m == marker && cn >= n && allSpaces(tail) {
			j++
			break
		}
		b.lines = append(b.lines, content[j])
	}
	return b, j
}

// proseWidth is the widest a paragraph, heading, thematic break or prompt is drawn.
const proseWidth = 100

const (
	codeIndent = "  "
	// codeIndentMinWidth is the narrowest available width that draws codeIndent.
	codeIndentMinWidth = 8
)

func (b *fencedCode) draw(width int) [][]styledTok {
	rows, _ := b.drawFacts(width)
	return rows
}

// drawFacts: the opening fence is the block's first line, drawn as the info
// label when there is one; the closing fence draws nothing.
func (b *fencedCode) drawFacts(width int) ([][]styledTok, []rowFact) {
	var rows [][]styledTok
	var facts []rowFact
	add := func(r [][]styledTok, line int) {
		for i := range r {
			f := rowFact{}
			if i == 0 {
				f.line = line
			}
			facts = append(facts, f)
		}
		rows = append(rows, r...)
	}
	if len(b.info) > 0 {
		label := plainToks(stText("["), 0)
		label = append(label, plainToks(b.info, 0)...)
		label = append(label, plainToks(stText("]"), 0)...)
		add(wrapUnits(label, width), 1)
	}
	for i, line := range b.lines {
		line = line[min(countLeadingSpaces(line), b.indent):]
		add(codeRows(line, width, width >= codeIndentMinWidth), i+2)
	}
	return rows, facts
}

// codeRows wraps one line of code. With indent, every row, wrapped ones
// included, begins with two spaces and the code is wrapped to width less two.
func codeRows(line []safeToken, width int, indent bool) [][]styledTok {
	if !indent {
		return wrapUnits(plainToks(line, styleCode), width)
	}
	rows := wrapUnits(plainToks(line, styleCode), width-len(codeIndent))
	for i, r := range rows {
		rows[i] = append(plainToks(stText(codeIndent), 0), r...)
	}
	return rows
}

type thematicBreak struct{}

func startThematicBreak(content [][]safeToken, i int, _ blockCtx) (mdBlock, int) {
	line := content[i]
	ind := countLeadingSpaces(line)
	if ind > 3 {
		return nil, i
	}
	count := 0
	var c string
	for _, t := range line[ind:] {
		switch {
		case isSpaceTok(t):
		case t.text != "-" && t.text != "*" && t.text != "_":
			return nil, i
		case c != "" && t.text != c:
			return nil, i
		default:
			c = t.text
			count++
		}
	}
	if count < 3 {
		return nil, i
	}
	return thematicBreak{}, i + 1
}

func (thematicBreak) draw(width int) [][]styledTok {
	width = min(width, proseWidth)
	row := make([]styledTok, width)
	for i := range row {
		row[i] = styledTok{safeToken: safeToken{text: "─", width: 1}, st: styleDim}
	}
	return [][]styledTok{row}
}

type heading struct {
	level int
	text  []safeToken
	defs  *linkDefs
}

func startHeading(content [][]safeToken, i int, ctx blockCtx) (mdBlock, int) {
	line := content[i]
	ind := countLeadingSpaces(line)
	if ind > 3 {
		return nil, i
	}
	rest := line[ind:]
	h := 0
	for h < len(rest) && h < 7 && rest[h].text == "#" {
		h++
	}
	if h < 1 || h > 6 || (h != len(rest) && !isSpaceTok(rest[h])) {
		return nil, i
	}
	body := trimTrailingSpaces(rest[h:])
	body = body[countLeadingSpaces(body):]
	e := len(body)
	for e > 0 && body[e-1].text == "#" {
		e--
	}
	if e < len(body) && (e == 0 || isSpaceTok(body[e-1])) {
		body = trimTrailingSpaces(body[:e])
	}
	return &heading{level: h, text: body, defs: ctx.defs}, i + 1
}

func (h *heading) draw(width int) [][]styledTok {
	if len(h.text) == 0 {
		return [][]styledTok{nil}
	}
	var st mdStyle
	switch h.level {
	case 1:
		st = styleBold | styleUnderline
	case 2:
		st = styleBold
	default:
		st = styleBold | styleItalic
	}
	return wrapInline(renderInline(h.text, st, h.defs), min(width, proseWidth))
}

// setextLevel reports the level of a setext underline: three or more of `=`
// (1) or `-` (2), indented by at most three, with only trailing spaces after.
func setextLevel(line []safeToken) int {
	ind := countLeadingSpaces(line)
	if ind > 3 {
		return 0
	}
	body := trimTrailingSpaces(line[ind:])
	if len(body) < 3 {
		return 0
	}
	for _, t := range body {
		if t.text != body[0].text {
			return 0
		}
	}
	switch body[0].text {
	case "=":
		return 1
	case "-":
		return 2
	}
	return 0
}

type indentedCode struct{ lines [][]safeToken }

func startIndentedCode(content [][]safeToken, i int) (mdBlock, int) {
	b := &indentedCode{}
	end := i
	j := i
	for ; j < len(content); j++ {
		if allSpaces(content[j]) {
			continue
		}
		if countLeadingSpaces(content[j]) < 4 {
			break
		}
		end = j + 1
	}
	for _, l := range content[i:end] {
		if len(l) >= 4 {
			l = l[4:]
		}
		b.lines = append(b.lines, l)
	}
	return b, end
}

func (b *indentedCode) draw(width int) [][]styledTok {
	rows, _ := b.drawFacts(width)
	return rows
}

func (b *indentedCode) drawFacts(width int) ([][]styledTok, []rowFact) {
	var rows [][]styledTok
	var facts []rowFact
	for i, l := range b.lines {
		rows, facts = appendLineRows(rows, facts, wrapUnits(plainToks(l, styleCode), width), i+1)
	}
	return rows, facts
}

// appendLineRows adds the rows one source line draws, the first of which is
// first drawn from that line.
func appendLineRows(rows [][]styledTok, facts []rowFact, add [][]styledTok, line int) ([][]styledTok, []rowFact) {
	for i := range add {
		f := rowFact{}
		if i == 0 {
			f.line = line
		}
		facts = append(facts, f)
	}
	return append(rows, add...), facts
}

type paragraph struct {
	lines [][]safeToken
	defs  *linkDefs
}

func startParagraph(content [][]safeToken, i int, ctx blockCtx, starts []blockStart) (mdBlock, int) {
	if i+1 < len(content) {
		if level := setextLevel(content[i+1]); level > 0 {
			text := trimTrailingSpaces(content[i])
			text = text[countLeadingSpaces(text):]
			return &heading{level: level, text: text, defs: ctx.defs}, i + 2
		}
	}
	probe := ctx
	probe.probe = true
	j := i + 1
	for ; j < len(content); j++ {
		if allSpaces(content[j]) {
			break
		}
		if b, _ := tryStarts(content, j, probe, starts); b != nil {
			break
		}
	}
	return &paragraph{lines: content[i:j], defs: ctx.defs}, j
}

func (b *paragraph) draw(width int) [][]styledTok {
	rows, _ := b.drawFacts(width)
	return rows
}

func (b *paragraph) drawFacts(width int) ([][]styledTok, []rowFact) {
	return wrapInlineLines(renderInline(joinInlineLines(b.lines), 0, b.defs), min(width, proseWidth))
}

// displayMath is a block drawn as written: its delimiter lines too.
type displayMath struct{ lines [][]safeToken }

// startDisplayMath recognises a line that is "$$" alone or "\\[" alone, apart
// from spaces at its ends, and runs to the next line that is "$$" alone or
// "\\]" alone respectively, or to the end of the content.
func startDisplayMath(content [][]safeToken, i int, _ blockCtx) (mdBlock, int) {
	closer := ""
	switch mathDelimiterLine(content[i]) {
	case "$$":
		closer = "$$"
	case "\\[":
		closer = "\\]"
	default:
		return nil, i
	}
	j := i + 1
	for ; j < len(content); j++ {
		if mathDelimiterLine(content[j]) == closer {
			j++
			break
		}
	}
	return &displayMath{lines: content[i:j]}, j
}

// mathDelimiterLine is the text of a line apart from its spaces at both ends
// when that is one of the display math delimiters, and "" otherwise.
func mathDelimiterLine(line []safeToken) string {
	body := trimTrailingSpaces(line)
	body = body[countLeadingSpaces(body):]
	var text strings.Builder
	for _, t := range body {
		text.WriteString(t.text)
	}
	switch s := text.String(); s {
	case "$$", "\\[", "\\]":
		return s
	}
	return ""
}

func (b *displayMath) draw(width int) [][]styledTok {
	rows, _ := b.drawFacts(width)
	return rows
}

func (b *displayMath) drawFacts(width int) ([][]styledTok, []rowFact) {
	var rows [][]styledTok
	var facts []rowFact
	for i, l := range b.lines {
		rows, facts = appendLineRows(rows, facts, wrapUnits(plainToks(l, 0), width), i+1)
	}
	return rows, facts
}
