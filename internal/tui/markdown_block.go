package tui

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
	try  func(lines [][]safeToken, i int) (mdBlock, int)
}

// blockStarts is the addendum's order for a line no open block claims, blocks
// 1 to 8. Entries with a nil try are named extension points for later tasks:
// display math (2), block quote (3), reference definition (7) and table (8).
// Block 9 (indented code) and block 10 (paragraph) follow and cannot
// interrupt a paragraph, so they are tried by divideBlocks itself.
var blockStarts = []blockStart{
	{"fenced code", startFencedCode},
	{"display math", nil},
	{"block quote", nil},
	{"thematic break", startThematicBreak},
	{"heading", startHeading},
	// Block 6. A later task replaces this with the list item container.
	{"list item", startListLine},
	{"reference definition", nil},
	{"table", nil},
}

// divideBlocks is the block pass over one content, a sequence of lines.
func divideBlocks(content [][]safeToken) []mdBlock {
	var blocks []mdBlock
	for i := 0; i < len(content); {
		blk, next := startBlock(content, i)
		blocks = append(blocks, blk)
		i = next
	}
	return blocks
}

func startBlock(content [][]safeToken, i int) (mdBlock, int) {
	if b, next := tryStarts(content, i); b != nil {
		return b, next
	}
	if allSpaces(content[i]) {
		return blankBlock{}, i + 1
	}
	if countLeadingSpaces(content[i]) >= 4 && (i == 0 || allSpaces(content[i-1])) {
		return startIndentedCode(content, i)
	}
	return startParagraph(content, i)
}

func tryStarts(content [][]safeToken, i int) (mdBlock, int) {
	for _, s := range blockStarts {
		if s.try == nil {
			continue
		}
		if b, next := s.try(content, i); b != nil {
			return b, next
		}
	}
	return nil, i
}

// drawBlocks is the draw pass: each block is drawn in the available width.
func drawBlocks(blocks []mdBlock, width int) [][]styledTok {
	var rows [][]styledTok
	for _, b := range blocks {
		rows = append(rows, b.draw(width)...)
	}
	return rows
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

func startFencedCode(content [][]safeToken, i int) (mdBlock, int) {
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

const (
	codeIndent = "  "
	// codeIndentMinWidth is the narrowest available width that draws codeIndent.
	codeIndentMinWidth = 8
)

func (b *fencedCode) draw(width int) [][]styledTok {
	var rows [][]styledTok
	if len(b.info) > 0 {
		label := plainToks(stText("["), 0)
		label = append(label, plainToks(b.info, 0)...)
		label = append(label, plainToks(stText("]"), 0)...)
		rows = append(rows, wrapUnits(label, width)...)
	}
	for _, line := range b.lines {
		line = line[min(countLeadingSpaces(line), b.indent):]
		rows = append(rows, codeRows(line, width, width >= codeIndentMinWidth)...)
	}
	return rows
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

func startThematicBreak(content [][]safeToken, i int) (mdBlock, int) {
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
	row := make([]styledTok, width)
	for i := range row {
		row[i] = styledTok{safeToken{text: "─", width: 1}, styleDim}
	}
	return [][]styledTok{row}
}

type heading struct {
	level int
	text  []safeToken
}

func startHeading(content [][]safeToken, i int) (mdBlock, int) {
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
	return &heading{level: h, text: body}, i + 1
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
	return wrapUnits(renderInline(h.text, st), width)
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

// listLine is a bullet or ordered line, drawn one line at a time as built.
// A later task replaces it with the list item container.
type listLine struct{ line []safeToken }

func startListLine(content [][]safeToken, i int) (mdBlock, int) {
	line := content[i]
	ind := countLeadingSpaces(line)
	rest := line[ind:]
	if len(rest) >= 2 && (rest[0].text == "-" || rest[0].text == "*" || rest[0].text == "+") && isSpaceTok(rest[1]) {
		return listLine{line}, i + 1
	}
	d := 0
	for d < len(rest) && len(rest[d].text) == 1 && rest[d].text[0] >= '0' && rest[d].text[0] <= '9' {
		d++
	}
	if d > 0 && d+1 < len(rest) && (rest[d].text == "." || rest[d].text == ")") && isSpaceTok(rest[d+1]) {
		return listLine{line}, i + 1
	}
	return nil, i
}

func (b listLine) draw(width int) [][]styledTok {
	line := b.line
	ind := countLeadingSpaces(line)
	rest := line[ind:]
	var out []styledTok
	if rest[0].text == "-" || rest[0].text == "*" || rest[0].text == "+" {
		out = plainToks(line[:ind], 0)
		out = append(out, plainToks(stText("• "), 0)...)
		out = append(out, renderInline(rest[1+countLeadingSpaces(rest[1:]):], 0)...)
		return wrapUnits(out, width)
	}
	d := 0
	for d < len(rest) && len(rest[d].text) == 1 && rest[d].text[0] >= '0' && rest[d].text[0] <= '9' {
		d++
	}
	out = plainToks(line[:ind+d+2], 0)
	out = append(out, renderInline(rest[d+1+countLeadingSpaces(rest[d+1:]):], 0)...)
	return wrapUnits(out, width)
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
	var rows [][]styledTok
	for _, l := range b.lines {
		rows = append(rows, wrapUnits(plainToks(l, styleCode), width)...)
	}
	return rows
}

type paragraph struct{ lines [][]safeToken }

func startParagraph(content [][]safeToken, i int) (mdBlock, int) {
	if i+1 < len(content) {
		if level := setextLevel(content[i+1]); level > 0 {
			text := trimTrailingSpaces(content[i])
			text = text[countLeadingSpaces(text):]
			return &heading{level: level, text: text}, i + 2
		}
	}
	j := i + 1
	for ; j < len(content); j++ {
		if allSpaces(content[j]) {
			break
		}
		if b, _ := tryStarts(content, j); b != nil {
			break
		}
	}
	return &paragraph{lines: content[i:j]}, j
}

func (b *paragraph) draw(width int) [][]styledTok {
	var rows [][]styledTok
	for _, l := range b.lines {
		rows = append(rows, wrapUnits(renderInline(l, 0), width)...)
	}
	return rows
}
