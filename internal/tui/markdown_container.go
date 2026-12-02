package tui

const (
	// maxContainerDepth is how many containers, quotes and list items together,
	// may enclose one another.
	maxContainerDepth = 8
	// minContainerContentWidth is the narrowest available width a container's
	// content may have.
	minContainerContentWidth = 6
)

// quoteBar is drawn before every row of a block quote's content.
var quoteBar = stText("│ ")

// containerFits reports whether another container may open in ctx with its
// content drawn left cells in from the edge.
func containerFits(ctx blockCtx, left int) (blockCtx, bool) {
	if ctx.depth >= maxContainerDepth || ctx.width-left < minContainerContentWidth {
		return blockCtx{}, false
	}
	return blockCtx{width: ctx.width - left, depth: ctx.depth + 1, defs: ctx.defs}, true
}

type blockQuote struct{ children []mdBlock }

// startBlockQuote is block 3: a line indented by at most three whose next
// character is `>`, and each directly following line of that form.
func startBlockQuote(content [][]safeToken, i int, ctx blockCtx) (mdBlock, int) {
	inner, ok := containerFits(ctx, len(quoteBar))
	if !ok || quoteMarkerAt(content[i]) < 0 {
		return nil, i
	}
	if ctx.probe {
		return &blockQuote{}, i + 1
	}
	var lines [][]safeToken
	j := i
	for ; j < len(content); j++ {
		k := quoteMarkerAt(content[j])
		if k < 0 {
			break
		}
		line := content[j][k+1:]
		if len(line) > 0 && isSpaceTok(line[0]) {
			line = line[1:]
		}
		lines = append(lines, line)
	}
	return &blockQuote{children: divideBlocks(lines, inner)}, j
}

// quoteMarkerAt returns the index of the `>` of a quote line, or -1.
func quoteMarkerAt(line []safeToken) int {
	ind := countLeadingSpaces(line)
	if ind > 3 || ind >= len(line) || line[ind].text != ">" {
		return -1
	}
	return ind
}

func (b *blockQuote) draw(width int) [][]styledTok {
	rows, _ := b.drawFacts(width)
	return rows
}

// drawFacts: a quote's lines are its content's lines, one for one.
func (b *blockQuote) drawFacts(width int) ([][]styledTok, []rowFact) {
	rows, facts := drawBlocksFacts(b.children, width-len(quoteBar))
	for i, r := range rows {
		rows[i] = append(plainToks(quoteBar, styleDim), r...)
	}
	return rows, facts
}

type listItem struct {
	indent   int
	marker   []safeToken
	children []mdBlock
}

// listMarker recognises a bullet or ordered marker after the indentation and
// returns its length in units. It is zero when the line holds no marker.
func listMarker(rest []safeToken) (n int, bullet bool) {
	if len(rest) == 0 {
		return 0, false
	}
	if t := rest[0].text; t == "-" || t == "*" || t == "+" {
		n, bullet = 1, true
	} else {
		for n < len(rest) && n < 9 && len(rest[n].text) == 1 && rest[n].text[0] >= '0' && rest[n].text[0] <= '9' {
			n++
		}
		if n == 0 || n >= len(rest) || (rest[n].text != "." && rest[n].text != ")") {
			return 0, false
		}
		n++
	}
	if n < len(rest) && !isSpaceTok(rest[n]) {
		return 0, false
	}
	return n, bullet
}

// isTaskBox reports whether content begins `[ ]`, `[x]` or `[X]` followed by a
// space or the end of the line, and whether the box is checked.
func isTaskBox(content []safeToken) (ok, checked bool) {
	if len(content) < 3 || content[0].text != "[" || content[2].text != "]" {
		return false, false
	}
	switch content[1].text {
	case " ":
	case "x", "X":
		checked = true
	default:
		return false, false
	}
	return len(content) == 3 || isSpaceTok(content[3]), checked
}

// startListItem is block 6.
func startListItem(content [][]safeToken, i int, ctx blockCtx) (mdBlock, int) {
	line := content[i]
	n := countLeadingSpaces(line)
	mlen, bullet := listMarker(line[n:])
	if mlen == 0 {
		return nil, i
	}
	after := countLeadingSpaces(line[n+mlen:])
	textCol := n + mlen + 1
	if after >= 1 && after <= 4 {
		textCol = n + mlen + after
	}
	shown := stText("•")
	if !bullet {
		shown = line[n : n+mlen]
	}
	first := line[min(textCol, len(line)):]
	task, checked := false, false
	if bullet {
		task, checked = isTaskBox(first)
	}
	if task {
		shown = stText("☐")
		if checked {
			shown = stText("☑")
		}
		first = first[3:]
		if len(first) > 0 {
			first = first[1:]
		}
	}
	inner, ok := containerFits(ctx, n+len(shown)+1)
	if !ok {
		return nil, i
	}
	if ctx.probe {
		return &listItem{}, i + 1
	}
	lines := [][]safeToken{first}
	end := i + 1 // one past the last line that is the item's
	for j := i + 1; j < len(content); j++ {
		ind := countLeadingSpaces(content[j])
		blank := ind == len(content[j])
		if !blank && ind < textCol {
			break
		}
		lines = append(lines, content[j][min(textCol, ind):])
		if !blank {
			end = j + 1
		}
	}
	lines = lines[:end-i]
	return &listItem{indent: n, marker: shown, children: divideBlocks(lines, inner)}, end
}

func (b *listItem) draw(width int) [][]styledTok {
	rows, _ := b.drawFacts(width)
	return rows
}

// drawFacts: an item's lines are its content's lines, one for one.
func (b *listItem) drawFacts(width int) ([][]styledTok, []rowFact) {
	col := b.indent + len(b.marker) + 1
	rows, facts := drawBlocksFacts(b.children, width-col)
	first := plainToks(stText(spaces(b.indent)), 0)
	first = append(first, plainToks(b.marker, 0)...)
	first = append(first, plainToks(stText(" "), 0)...)
	for i, r := range rows {
		pre := first
		if i > 0 {
			pre = plainToks(stText(spaces(col)), 0)
		}
		rows[i] = append(append([]styledTok(nil), pre...), r...)
	}
	return rows, facts
}

func spaces(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = ' '
	}
	return string(b)
}
