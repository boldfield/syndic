package tui

import "strings"

// pinningOn switches the pin off for the tests that compare a frame with the same content
// laid out with nothing pinned.
var pinningOn = true

// pinnedProgressRow says which row of the chat's content, if any, is drawn over the first
// row of the chat's area in this frame (v6 addendum 9, section 2). rows are the content's
// rows as the frame laid them out, first is the first row shown, height is the number of
// rows in the chat's area, onChat is whether the tab shows the chat itself (not another tab
// and not a panel or the conversation list), and loading is whether a first load is
// running. The row is the progress row of the running turn: the first row of the item
// `<turn id>/progress`. The result is its index in rows, and true when it is pinned.
func pinnedProgressRow(rows []FollowRow, first, height int, onChat, loading bool) (int, bool) {
	if !onChat || loading || height < 2 {
		return 0, false
	}
	for i, r := range rows {
		if strings.HasSuffix(r.Item, "/progress") {
			// Only a progress row above the window is pinned: not one shown in it, and not
			// one below its last row.
			return i, i < first
		}
	}
	return 0, false
}
