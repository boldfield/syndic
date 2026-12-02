package tui

import "testing"

// ruleRows builds the rows of one item "a" drawn as: a body row, a rule row between
// body rows, a second body row, then a paragraph row. Source lines are 1, 2 and 3 for
// the two body rows and the paragraph.
func ruleRows() []FollowRow {
	return []FollowRow{
		{Item: "a", Char: 0, End: 10, Line: 1},
		{Item: "a", Char: 10, End: 10, Rule: true},
		{Item: "a", Char: 10, End: 20, Line: 2},
		{Item: "a", Char: 20, End: 30, Line: 3},
		{Item: "b", Char: 0, End: 5, Line: 1},
		{Item: "b", Char: 5, End: 10, Line: 2},
		{Item: "b", Char: 10, End: 15, Line: 3},
		{Item: "b", Char: 15, End: 20, Line: 4},
	}
}

// withoutRule is ruleRows when the table is not tall: the rule row is not drawn and the
// positions of the other rows are the same.
func withoutRule() []FollowRow {
	rows := ruleRows()
	return append(rows[:1:1], rows[2:]...)
}

func TestFollowAnchorOnARuleRowIsABoundary(t *testing.T) {
	f := NewFollow()
	rows := ruleRows()
	f.Layout(rows, 3)
	f.Scroll(-8)
	f.Scroll(1) // the rule row is first
	if first, _, _ := f.Layout(rows, 3); first != 1 {
		t.Fatalf("first = %d, want the rule row", first)
	}
	if f.anchorLine != 2 || f.anchor.item != "a" {
		t.Fatalf("anchor = %+v line %d, want the boundary before line 2 of a", f.anchor, f.anchorLine)
	}
	// The rule row is gone: the boundary's row is first.
	if first, _, _ := f.Layout(withoutRule(), 3); first != 1 {
		t.Fatalf("without the rule row first = %d, want the body row at 1", first)
	}
	// The rule row is back: the row drawn before the boundary's row is first.
	if first, _, _ := f.Layout(rows, 3); first != 1 || !rows[first].Rule {
		t.Fatalf("with the rule row first = %d, want the rule row", first)
	}
}

func TestFollowBoundaryWhoseLineDrawsNoRow(t *testing.T) {
	f := NewFollow()
	rows := ruleRows()
	f.Layout(rows, 2)
	f.Scroll(-8)
	f.Scroll(1)
	// Line 2 of a is no longer drawn: the anchor moves to the start of the item's last row.
	shorter := []FollowRow{rows[0], {Item: "a", Char: 10, End: 20, Line: 3}, rows[4], rows[5], rows[6], rows[7]}
	first, bottom, _ := f.Layout(shorter, 2)
	if bottom || first != 1 || f.anchorLine != 0 || f.anchor.char != 10 {
		t.Fatalf("first %d bottom %t anchor %+v line %d, want the item's last row, anchored by character", first, bottom, f.anchor, f.anchorLine)
	}
}

func TestFollowBoundaryWhoseRuleRowIsNotDrawn(t *testing.T) {
	f := NewFollow()
	rows := ruleRows()
	f.Layout(rows, 3)
	f.Scroll(-8)
	f.Scroll(1)
	// A character anchor never resolves to a rule row: it lands on the row after it.
	g := NewFollow()
	g.Layout(rows, 3)
	g.away, g.anchor = true, followPos{"a", 10}
	if first, _, _ := g.Layout(rows, 3); first != 2 {
		t.Fatalf("character anchor resolved to row %d, want the body row 2", first)
	}
	if first, _, _ := f.Layout(withoutRule(), 3); first != 1 {
		t.Fatalf("first = %d, want the body row of the boundary", first)
	}
}

func TestFollowSeenMarkPastARule(t *testing.T) {
	rows := ruleRows()
	// A view whose mark is at the end of the first body row.
	f := NewFollow()
	f.Layout(rows, 1)
	f.away, f.seen, f.anchor = true, followPos{"a", 10}, followPos{"a", 0}
	if _, _, count := f.Layout(rows, 1); count != 7 {
		t.Fatalf("count = %d, want the 7 rows after the first, the rule row among them", count)
	}
	f.Scroll(1) // the rule row is shown last
	if f.seenLine != 2 {
		t.Fatalf("mark line = %d, want past the rule before line 2", f.seenLine)
	}
	if _, _, count := f.Layout(rows, 1); count != 6 {
		t.Fatalf("count = %d, want 6: the rule row the mark is past is not counted", count)
	}
	f.Scroll(-1)
	if _, _, count := f.Layout(rows, 1); count != 6 || f.seenLine != 2 {
		t.Fatalf("after scrolling back count = %d line %d, want it unchanged", count, f.seenLine)
	}
	// The rule row is gone: the mark is before the row of its line.
	if _, _, count := f.Layout(withoutRule(), 1); count != 6 {
		t.Fatalf("without the rule row count = %d, want the 6 rows from line 2 on", count)
	}
	if _, _, count := f.Layout(rows, 1); count != 6 {
		t.Fatalf("with the rule row back count = %d, want 6", count)
	}
}

func TestFollowSeenMarkLaterThanTheRuleIsKept(t *testing.T) {
	f := NewFollow()
	rows := ruleRows()
	f.Layout(rows, 1)
	f.away, f.seen, f.anchor = true, followPos{"a", 30}, followPos{"a", 0}
	f.Scroll(1)
	f.Scroll(1) // the rule row is shown last
	if f.seen != (followPos{"a", 30}) || f.seenLine != 0 {
		t.Fatalf("mark = %+v line %d, want the later mark kept", f.seen, f.seenLine)
	}
}

func TestFollowSeenBoundaryWhoseLineDrawsNoRow(t *testing.T) {
	f := NewFollow()
	rows := ruleRows()
	f.Layout(rows, 1)
	f.away, f.seen, f.seenLine, f.anchor = true, followPos{"a", 0}, 2, followPos{"a", 0}
	shorter := []FollowRow{rows[0], {Item: "a", Char: 10, End: 20, Line: 3}, rows[4], rows[5], rows[6], rows[7]}
	if _, _, count := f.Layout(shorter, 1); count != 4 {
		t.Fatalf("count = %d, want the 4 rows after the item's end", count)
	}
	if f.seenLine != 0 || f.seen != (followPos{"a", 20}) {
		t.Fatalf("mark = %+v line %d, want the item's end", f.seen, f.seenLine)
	}
}

func TestFollowBoundaryDiscardedWithItemAndAtBottom(t *testing.T) {
	f := NewFollow()
	rows := ruleRows()
	f.Layout(rows, 3)
	f.Scroll(-8)
	f.Scroll(1)
	f.Layout(rows[4:], 3) // item a is gone
	if f.anchorLine != 0 {
		t.Fatalf("anchor line = %d after the item went", f.anchorLine)
	}
	f.End()
	if f.anchorLine != 0 || f.seenLine != 0 {
		t.Fatal("reaching the bottom keeps a boundary")
	}
}
