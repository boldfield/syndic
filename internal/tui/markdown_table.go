package tui

const maxTableColumns = 64

const (
	alignLeft = iota
	alignRight
	alignCenter
)

var (
	tableSeparator = stText(" │ ")
	tableRuleCross = stText("─┼─")
)

// table is block 8: a header line, a delimiter line and the body lines.
type table struct {
	header [][]safeToken
	aligns []int
	body   [][][]safeToken // each row has exactly len(header) cells
	defs   *linkDefs
}

// splitTableLine finds a table line's cells. A cell boundary is a `|` preceded
// by an even number of consecutive backslashes. With limit above zero, the
// last cell of a line with more cells runs to the end of the line. It also
// returns how many cell boundaries the line holds, leading and trailing ones
// included.
func splitTableLine(line []safeToken, limit int) (cells [][]safeToken, boundaries int) {
	s := trimTrailingSpaces(line[countLeadingSpaces(line):])
	isBoundary := make([]bool, len(s))
	backslashes := 0
	for i, t := range s {
		switch t.text {
		case "\\":
			backslashes++
			continue
		case "|":
			if backslashes%2 == 0 {
				isBoundary[i] = true
				boundaries++
			}
		}
		backslashes = 0
	}
	start, end := 0, len(s)
	if end > 0 && isBoundary[0] {
		start = 1
	}
	if end-1 >= start && isBoundary[end-1] {
		end--
	}
	cellStart := start
	for i := start; i < end; i++ {
		if !isBoundary[i] {
			continue
		}
		if limit > 0 && len(cells) == limit-1 {
			break
		}
		cells = append(cells, trimCell(s[cellStart:i]))
		cellStart = i + 1
	}
	return append(cells, trimCell(s[cellStart:end])), boundaries
}

func trimCell(cell []safeToken) []safeToken {
	cell = trimTrailingSpaces(cell)
	return cell[countLeadingSpaces(cell):]
}

// delimiterAligns reports whether line is a delimiter line and gives the
// alignment of each of its cells.
func delimiterAligns(line []safeToken) ([]int, bool) {
	if countLeadingSpaces(line) > 3 {
		return nil, false
	}
	dashes := false
	for _, t := range line {
		switch t.text {
		case "-":
			dashes = true
		case ":", "|", " ", "\\":
		default:
			return nil, false
		}
	}
	if !dashes {
		return nil, false
	}
	cells, boundaries := splitTableLine(line, 0)
	if boundaries == 0 || len(cells) > maxTableColumns {
		return nil, false
	}
	aligns := make([]int, len(cells))
	for i, c := range cells {
		left := len(c) > 0 && c[0].text == ":"
		if left {
			c = c[1:]
		}
		right := len(c) > 0 && c[len(c)-1].text == ":"
		if right {
			c = c[:len(c)-1]
		}
		if len(c) == 0 {
			return nil, false
		}
		for _, t := range c {
			if t.text != "-" {
				return nil, false
			}
		}
		switch {
		case left && right:
			aligns[i] = alignCenter
		case right:
			aligns[i] = alignRight
		}
	}
	return aligns, true
}

// startTable is block 8.
func startTable(content [][]safeToken, i int, ctx blockCtx) (mdBlock, int) {
	if i+1 >= len(content) {
		return nil, i
	}
	if countLeadingSpaces(content[i]) >= 4 && (i == 0 || allSpaces(content[i-1])) {
		return nil, i // indented code takes it
	}
	aligns, ok := delimiterAligns(content[i+1])
	if !ok {
		return nil, i
	}
	header, boundaries := splitTableLine(content[i], 0)
	if boundaries == 0 || len(header) != len(aligns) {
		return nil, i
	}
	if ctx.probe {
		return &table{}, i + 1
	}
	probe := ctx
	probe.probe = true
	starts := blockStarts()[:6]
	t := &table{header: header, aligns: aligns, defs: ctx.defs}
	j := i + 2
	for ; j < len(content); j++ {
		if allSpaces(content[j]) {
			break
		}
		if b, _ := tryStarts(content, j, probe, starts); b != nil {
			break
		}
		cells, _ := splitTableLine(content[j], len(header))
		for len(cells) < len(header) {
			cells = append(cells, nil)
		}
		t.body = append(t.body, cells)
	}
	return t, j
}

func renderCells(cells [][]safeToken, st mdStyle, defs *linkDefs) [][]styledTok {
	out := make([][]styledTok, len(cells))
	for i, c := range cells {
		out[i] = renderInline(c, st, defs)
	}
	return out
}

func toksWidth(toks []styledTok) int {
	w := 0
	for _, t := range toks {
		w += t.width
	}
	return w
}

func (t *table) draw(width int) [][]styledTok {
	rows, _ := t.drawFacts(width)
	return rows
}

// drawFacts draws the table with a rowFact for each row: the header is the
// table's first line and body line r is its line r+3, the delimiter line
// drawing nothing.
func (t *table) drawFacts(width int) ([][]styledTok, []rowFact) {
	n := len(t.header)
	header := renderCells(t.header, styleBold, t.defs)
	body := make([][][]styledTok, len(t.body))
	nat := make([]int, n)
	for c := range nat {
		nat[c] = 1
	}
	measure := func(cells [][]styledTok) {
		for c, cell := range cells {
			nat[c] = max(nat[c], toksWidth(cell))
		}
	}
	measure(header)
	for r, cells := range t.body {
		body[r] = renderCells(cells, 0, t.defs)
		measure(body[r])
	}
	widths, ok := narrowColumns(nat, width)
	if !ok {
		return t.drawStacked(header, body, width)
	}
	return t.drawRows(header, body, widths)
}

// narrowColumns applies the narrowing loop of the addendum: while the table
// is wider than avail, the widest column above its floor, the rightmost of
// equals first, loses one cell. It reaches the same widths without taking one
// step per cell: every narrowable column ends at a common level L, or at
// L+1 for the leftmost few. It reports false when the floors do not fit.
func narrowColumns(nat []int, avail int) ([]int, bool) {
	n := len(nat)
	sep := 3 * (n - 1)
	floor := make([]int, n)
	sumNat, sumFloor, widest := 0, 0, 0
	for c, w := range nat {
		floor[c] = min(w, 6)
		sumNat += w
		sumFloor += floor[c]
		widest = max(widest, w)
	}
	if sumNat+sep <= avail {
		return nat, true
	}
	if sumFloor+sep > avail {
		return nil, false
	}
	at := func(level int) ([]int, int) {
		w := make([]int, n)
		sum := 0
		for c := range w {
			w[c] = max(floor[c], min(nat[c], level))
			sum += w[c]
		}
		return w, sum
	}
	lo, hi := 0, widest // lo fits, hi does not
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		if _, sum := at(mid); sum+sep <= avail {
			lo = mid
		} else {
			hi = mid
		}
	}
	w, sum := at(lo + 1)
	excess := sum + sep - avail
	for c := n - 1; c >= 0 && excess > 0; c-- {
		if w[c] > floor[c] && w[c] == lo+1 {
			w[c] = lo
			excess--
		}
	}
	return w, true
}

func cellPadding(n int) []styledTok {
	pad := make([]styledTok, n)
	for i := range pad {
		pad[i] = styledTok{safeToken: safeToken{text: " ", width: 1}, st: 0}
	}
	return pad
}

func (t *table) drawRows(header [][]styledTok, body [][][]styledTok, widths []int) ([][]styledTok, []rowFact) {
	n := len(widths)
	var rows [][]styledTok
	var facts []rowFact
	wrapRow := func(cells [][]styledTok) ([][][]styledTok, int) {
		wrapped := make([][][]styledTok, n)
		height := 1
		for c, cell := range cells {
			wrapped[c] = wrapUnits(cell, widths[c])
			height = max(height, len(wrapped[c]))
		}
		return wrapped, height
	}
	drawRow := func(wrapped [][][]styledTok, height, line int) {
		for h := 0; h < height; h++ {
			var row []styledTok
			for c := 0; c < n; c++ {
				if c > 0 {
					row = append(row, plainToks(tableSeparator, styleDim)...)
				}
				var text []styledTok
				if h < len(wrapped[c]) {
					text = wrapped[c][h]
				}
				spare := widths[c] - toksWidth(text)
				left, right := 0, spare
				switch t.aligns[c] {
				case alignRight:
					left, right = spare, 0
				case alignCenter:
					left = spare / 2
					right = spare - left
				}
				if c == n-1 {
					right = 0
				}
				row = append(row, cellPadding(left)...)
				row = append(row, text...)
				row = append(row, cellPadding(right)...)
			}
			rows = append(rows, row)
			f := rowFact{}
			if h == 0 {
				f.line = line
			}
			facts = append(facts, f)
		}
	}
	headerCells, headerHeight := wrapRow(header)
	drawRow(headerCells, headerHeight, 1)
	var rule []styledTok
	for c, w := range widths {
		if c > 0 {
			rule = append(rule, plainToks(tableRuleCross, styleDim)...)
		}
		for i := 0; i < w; i++ {
			rule = append(rule, styledTok{safeToken: safeToken{text: "─", width: 1}, st: styleDim})
		}
	}
	rows = append(rows, rule)
	facts = append(facts, rowFact{})
	// Each body row is wrapped once; what the wrapping shows, that some row is
	// more than one line tall, decides whether the rows are ruled apart.
	wrappedBody := make([][][][]styledTok, len(body))
	heights := make([]int, len(body))
	tall := false
	for r, cells := range body {
		wrappedBody[r], heights[r] = wrapRow(cells)
		tall = tall || heights[r] > 1
	}
	for r := range body {
		if tall && r > 0 {
			rows = append(rows, rule)
			facts = append(facts, rowFact{rule: true})
		}
		drawRow(wrappedBody[r], heights[r], r+3)
		// Drawn: the wrapped cells are copied into rows, so let them go now
		// rather than holding every row twice until the table is done.
		wrappedBody[r] = nil
	}
	return rows, facts
}

// drawStacked draws a table that does not fit in rows: one line per column
// for each body line, with the header cell, `:` and the body cell.
func (t *table) drawStacked(header [][]styledTok, body [][][]styledTok, width int) ([][]styledTok, []rowFact) {
	var rows [][]styledTok
	var facts []rowFact
	// group notes that the rows from index first on are one source line's.
	group := func(first, line int) {
		for len(facts) < len(rows) {
			facts = append(facts, rowFact{})
		}
		if first < len(facts) {
			facts[first].line = line
		}
	}
	if len(body) == 0 {
		allEmpty := true
		for _, h := range header {
			if len(h) > 0 {
				allEmpty = false
			}
		}
		if allEmpty {
			return [][]styledTok{nil}, []rowFact{{line: 1}}
		}
		for _, h := range header {
			if len(h) == 0 {
				rows = append(rows, nil)
				continue
			}
			rows = append(rows, wrapUnits(h, width)...)
		}
		group(0, 1)
		return rows, facts
	}
	for r, cells := range body {
		if r > 0 {
			rows = append(rows, nil)
		}
		first := len(rows)
		drawn := false
		for c, cell := range cells {
			h := header[c]
			var line []styledTok
			switch {
			case len(h) == 0 && len(cell) == 0:
				continue
			case len(h) == 0:
				line = cell
			default:
				line = append(append([]styledTok(nil), h...), plainToks(stText(":"), 0)...)
				if len(cell) > 0 {
					line = append(line, plainToks(stText(" "), 0)...)
					line = append(line, cell...)
				}
			}
			rows = append(rows, wrapUnits(line, width)...)
			drawn = true
		}
		if !drawn {
			rows = append(rows, nil)
		}
		group(first, r+3)
	}
	return rows, facts
}
