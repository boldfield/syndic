package tui

import "slices"

// FollowRow is one row of a scrolling view as drawn at the current width: the item it
// belongs to and the characters [Char, End) of that item that it shows. Item ids are
// opaque, unique within a view and stable across renders; an item's rows are adjacent.
type FollowRow struct {
	Item string
	Char int
	End  int
	// Rule is true for a rule row between the body rows of a table: it holds no
	// character, so Char equals End, the character at which the row after it begins.
	Rule bool
	// Line is the number of the item's source line this row is first drawn from, or 0
	// for a row that is not the first its source line draws (v6 addendum 5, section 3).
	Line int
}

// followPos is a place in the content: an item and a character of it.
type followPos struct {
	item string
	char int
}

// Follow decides, for one scrolling view, which row is shown first, whether the view is
// at the bottom, and how many rows are new (v6 addendum 1, section 3). It holds its place
// by content, never by a row number: away from the bottom it keeps an anchor (the item and
// character at which the first shown row begins) and a seen mark (the item and character
// at which the last shown row ended). The zero value is at the bottom.
type Follow struct {
	away     bool
	anchor   followPos
	seen     followPos
	seenNone bool // the mark is before the first row, so every row counts as new

	// anchorLine, when positive, makes the anchor a boundary: the place before source
	// line anchorLine of the anchor's item, taken when the first shown row was a rule row
	// between body rows. seenLine, when positive, makes the mark a boundary noted as past
	// the rule row before that line. The char of a boundary is not used.
	anchorLine int
	seenLine   int

	// The rows and height of the last layout. Movement is applied to them, and the order
	// of their items finds the neighbours of an item that has gone.
	rows   []FollowRow
	height int
	// spans are followSpans(rows), kept for as long as rows is the same slice.
	spans map[string][2]int
}

// NewFollow returns a model at the bottom.
func NewFollow() *Follow { return &Follow{} }

// AtBottom reports whether the view was at the bottom at its last layout or movement.
func (f *Follow) AtBottom() bool { return !f.away }

// Layout places the view on rows with the given height. It returns the first row to show,
// whether the view is at the bottom, and the number of rows after the seen mark. The anchor
// is resolved to a row, the position is clamped to the content, and then the test for being
// at the bottom is applied, in that order.
func (f *Follow) Layout(rows []FollowRow, height int) (first int, bottom bool, count int) {
	return f.layout(slices.Clone(rows), height)
}

// LayoutShared is Layout for a caller that never changes rows afterwards: the model keeps
// the slice itself, and while the same slice is laid out again it keeps what it worked out
// from it, so a layout of unchanged rows costs nothing in their number.
func (f *Follow) LayoutShared(rows []FollowRow, height int) (first int, bottom bool, count int) {
	return f.layout(rows, height)
}

// isSameFollowRows reports whether a and b are the same slice.
func isSameFollowRows(a, b []FollowRow) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

// layout is Layout on rows the model may keep.
func (f *Follow) layout(rows []FollowRow, height int) (first int, bottom bool, count int) {
	height = max(height, 1)
	same := isSameFollowRows(rows, f.rows)
	spans := f.spans
	if !same {
		spans = nil
	}
	defer func() { f.rows, f.height, f.spans = rows, height, spans }()

	last := max(len(rows)-height, 0)
	if !f.away {
		return last, true, 0
	}
	if spans == nil {
		spans = followSpans(rows)
	}
	first, ok := f.resolveAnchor(rows, spans)
	if !ok || first >= last {
		f.toBottom()
		return last, true, 0
	}
	seen := f.resolveSeen(rows, spans)
	return first, false, len(rows) - 1 - seen
}

// MarkOvertaken is told that rows were put before items of the content that the
// view had drawn after them: overtaken maps each such item to the index, in rows,
// of the first row now before it. A seen mark in one of those items was set while
// the item stood before those rows, so they are after the mark and unseen: the mark
// moves to the end of the row before them, or before the first row when there is
// none. The anchor is not moved; it holds by content (v6 addendum 1, section 3).
func (f *Follow) MarkOvertaken(rows []FollowRow, overtaken map[string]int) {
	if !f.away || f.seenNone {
		return
	}
	i, ok := overtaken[f.seen.item]
	if !ok {
		return
	}
	if i <= 0 || i > len(rows) {
		f.seen, f.seenNone, f.seenLine = followPos{}, true, 0
		return
	}
	r := rows[i-1]
	f.seen, f.seenNone, f.seenLine = followPos{r.Item, r.End}, false, 0
}

// Scroll moves the view n rows down, or up when n is negative.
func (f *Follow) Scroll(n int) { f.move(func(first int) int { return first + n }) }

// Home moves the view to the first row.
func (f *Follow) Home() { f.move(func(int) int { return 0 }) }

// End puts the view at the bottom.
func (f *Follow) End() { f.toBottom() }

// move takes the view from its current first row to target(first), clamped to the content.
// It leaves the bottom only if the last row is then not shown.
func (f *Follow) move(target func(first int) int) {
	rows, height := f.rows, f.height
	first, _, _ := f.layout(rows, height)
	last := max(len(rows)-height, 0)
	to := min(max(target(first), 0), last)
	if to >= last {
		f.toBottom()
		return
	}
	switch {
	case !f.away:
		// Leaving the bottom: the last shown row was the content's last row.
		f.away = true
		end := rows[len(rows)-1]
		f.seen, f.seenNone, f.seenLine = followPos{end.Item, end.End}, false, 0
	case to > first:
		// Scrolling down moves the mark forward to the end of the last row shown, never back.
		seen := f.resolveSeen(rows, f.spans)
		shown := to + height - 1
		r := rows[shown]
		if shown > seen || (shown == seen && !f.seenNone && f.seenLine == 0 && !r.Rule && r.Item == f.seen.item && r.End > f.seen.char) {
			if line := boundaryLine(rows, shown); line > 0 {
				f.seen, f.seenNone, f.seenLine = followPos{r.Item, 0}, false, line
			} else {
				f.seen, f.seenNone, f.seenLine = followPos{r.Item, r.End}, false, 0
			}
		}
	}
	f.anchor, f.anchorLine = followPos{rows[to].Item, rows[to].Char}, boundaryLine(rows, to)
}

// boundaryLine is the source line the rule row at index i precedes, or 0 when row i is
// not a rule row between body rows, or no row after it says which line it begins.
func boundaryLine(rows []FollowRow, i int) int {
	if !rows[i].Rule || i+1 >= len(rows) || rows[i+1].Item != rows[i].Item {
		return 0
	}
	return rows[i+1].Line
}

// lineRow returns the index of the first row of the span that is first drawn from source
// line line, and whether there is one.
func lineRow(rows []FollowRow, sp [2]int, line int) (int, bool) {
	for i := sp[0]; i <= sp[1]; i++ {
		if rows[i].Line == line {
			return i, true
		}
	}
	return 0, false
}

func (f *Follow) toBottom() {
	f.away = false
	f.anchor, f.seen, f.seenNone = followPos{}, followPos{}, false
	f.anchorLine, f.seenLine = 0, 0
}

// resolveAnchor returns the row that now contains the anchor. If the anchor's item is
// shorter than the anchor's character, the anchor moves to the start of the item's last
// row; if the item is gone, to the start of the next item that remains, else the previous
// one. It reports false when no such item remains.
func (f *Follow) resolveAnchor(rows []FollowRow, spans map[string][2]int) (int, bool) {
	if sp, ok := spans[f.anchor.item]; ok {
		if f.anchorLine > 0 {
			r, ok := lineRow(rows, sp, f.anchorLine)
			if ok {
				if r > sp[0] && rows[r-1].Rule {
					r--
				}
				return r, true
			}
			// The item no longer draws the line: as for an anchor past the item's end.
			f.anchor, f.anchorLine = followPos{f.anchor.item, rows[sp[1]].Char}, 0
			return sp[1], true
		}
		if rows[sp[1]].End <= f.anchor.char {
			f.anchor.char = rows[sp[1]].Char
			return sp[1], true
		}
		r := sp[0]
		for i := sp[0]; i <= sp[1] && rows[i].Char <= f.anchor.char; i++ {
			r = i
		}
		return r, true
	}
	for _, after := range []bool{true, false} {
		if id, ok := f.neighbour(f.anchor.item, spans, after); ok {
			r := spans[id][0]
			f.anchor, f.anchorLine = followPos{id, rows[r].Char}, 0
			return r, true
		}
	}
	return 0, false
}

// resolveSeen returns the index of the last row at or before the seen mark, or -1 when the
// mark is before the first row. If the mark's item now ends before the mark, the mark moves
// to the item's end; if the item is gone, to the end of the nearest earlier item that
// remains, else to before the first row.
func (f *Follow) resolveSeen(rows []FollowRow, spans map[string][2]int) int {
	if f.seenNone {
		return -1
	}
	sp, ok := spans[f.seen.item]
	if !ok {
		id, ok := f.neighbour(f.seen.item, spans, false)
		if !ok {
			f.seen, f.seenNone, f.seenLine = followPos{}, true, 0
			return -1
		}
		sp = spans[id]
		f.seen, f.seenLine = followPos{id, rows[sp[1]].End}, 0
	}
	if f.seenLine > 0 {
		// A mark past a rule is directly before its line's row, after the rule row
		// drawn before it.
		if r, ok := lineRow(rows, sp, f.seenLine); ok {
			return r - 1
		}
		f.seen, f.seenLine = followPos{f.seen.item, rows[sp[1]].End}, 0
	}
	if end := rows[sp[1]].End; end < f.seen.char {
		f.seen.char = end
	}
	r := sp[0] - 1
	for i := sp[0]; i <= sp[1]; i++ {
		if !rows[i].Rule && (rows[i].Char < f.seen.char || rows[i].End <= f.seen.char) {
			r = i
		}
	}
	return r
}

// neighbour finds, in the item order of the last layout, the nearest item after (or
// before) id that is present in spans.
func (f *Follow) neighbour(id string, spans map[string][2]int, after bool) (string, bool) {
	var order []string
	for i, r := range f.rows {
		if i == 0 || f.rows[i-1].Item != r.Item {
			order = append(order, r.Item)
		}
	}
	at := slices.Index(order, id)
	if at < 0 {
		return "", false
	}
	step := -1
	if after {
		step = 1
	}
	for i := at + step; i >= 0 && i < len(order); i += step {
		if _, ok := spans[order[i]]; ok {
			return order[i], true
		}
	}
	return "", false
}

// followSpans maps each item to the indexes of its first and last rows.
func followSpans(rows []FollowRow) map[string][2]int {
	spans := make(map[string][2]int)
	for i, r := range rows {
		sp, ok := spans[r.Item]
		if !ok {
			sp[0] = i
		}
		sp[1] = i
		spans[r.Item] = sp
	}
	return spans
}
