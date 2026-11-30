package tui

import (
	"slices"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/wire"
)

// fileListState is the file list's state beyond the input line itself.
type fileListState struct {
	sel          int    // selected row, -1 for none
	selFor       string // the input sel applies to
	dismissedFor string // the input the list was closed on
	dismissed    bool
	entries      []wire.FileEntry
	truncated    bool
	err          error
}

// fileListQuery extracts the @ word at the cursor position and returns the query.
// The @ word starts with @ and contains no space; it is recognized anywhere in the input,
// not just at the start. Returns the query string (without the @) and word boundaries if
// a non-empty @ word is found; empty query and (-1, -1) otherwise.
// cursorPos is the cursor position in the input line (in runes).
func fileListQuery(line string, cursorPos int) (query string, wordStart, wordEnd int) {
	runes := []rune(line)
	if cursorPos < 0 || cursorPos > len(runes) {
		return "", -1, -1
	}

	// Find the word boundary around the cursor: scan left for the start of the word,
	// right for the end. The word is the @ and everything after it until a space.
	start := cursorPos
	for start > 0 && runes[start-1] != ' ' && runes[start-1] != '\t' && runes[start-1] != '\n' {
		start--
	}
	if start >= len(runes) || runes[start] != '@' {
		return "", -1, -1
	}

	end := cursorPos
	for end < len(runes) && runes[end] != ' ' && runes[end] != '\t' && runes[end] != '\n' {
		end++
	}

	q := string(runes[start+1 : end])
	// Only return boundaries if the query is non-empty.
	if q == "" {
		return "", -1, -1
	}
	return q, start, end
}

// fileListOpen reports whether the file list is showing. It needs room, and the
// reviews drawer closes it.
func (a *App) fileListOpen() bool {
	if a.reviewsDrawer.IsOpen() || a.width < regionMinWidth || a.height < regionMinHeight {
		return false
	}
	line := a.input.Value()
	if a.fileList.dismissed && a.fileList.dismissedFor == line {
		return false
	}
	query, _, _ := fileListQuery(line, inputOffset(a.input))
	return query != "" && len(a.fileList.entries) > 0
}

// forgetStaleFileList drops a dismissal once the input is no longer the one it
// closed the list on, so typing the same text again later opens the list.
func (a *App) forgetStaleFileList() {
	if a.fileList.dismissed && a.fileList.dismissedFor != a.input.Value() {
		a.fileList.dismissed = false
	}
	if a.fileList.selFor != a.input.Value() {
		a.fileList.sel, a.fileList.selFor = -1, ""
	}
}

// fileListSel is the selected row, or -1.
func (a *App) fileListSel() int {
	if a.fileList.selFor != a.input.Value() {
		return -1
	}
	return a.fileList.sel
}

// closeFileList closes the list until the input changes.
func (a *App) closeFileList() {
	a.fileList.dismissed, a.fileList.dismissedFor = true, a.input.Value()
}

// moveFileListSel moves the selection by one row, without changing the input.
func (a *App) moveFileListSel(delta int) {
	n := len(a.fileList.entries)
	sel := a.fileListSel()
	switch {
	case sel < 0 && delta > 0:
		sel = 0
	case sel < 0:
		sel = n - 1
	default:
		sel = min(max(sel+delta, 0), n-1)
	}
	a.fileList.sel, a.fileList.selFor = sel, a.input.Value()
}

// completeFile replaces the @ word at the cursor with a token for the selected file.
// If the attachment hits the cap, the list closes silently with no insertion.
func (a *App) completeFile() {
	if len(a.fileList.entries) == 0 {
		return
	}
	sel := max(a.fileListSel(), 0)
	entry := a.fileList.entries[sel]

	line := a.input.Value()
	cursorPos := inputOffset(a.input)
	query, wordStart, wordEnd := fileListQuery(line, cursorPos)
	if query == "" || wordStart < 0 {
		return
	}

	// Check if adding this attachment would exceed the cap.
	if a.attached.refs(entry.Path) == 0 && len(a.attached.paths()) >= maxAttachments {
		a.closeFileList()
		return
	}

	text := serializeToken(entry.Path)
	runes := []rune(line)

	// Replace the @word (from wordStart to wordEnd) with the token.
	runes = append(runes[:wordStart], append([]rune(text), runes[wordEnd:]...)...)

	a.updateInputFn(func() tea.Cmd {
		setInputOffset(&a.input, runes, wordStart+len([]rune(text)))
		return nil
	})

	// Add the attachment to the set.
	if a.attached.sizes == nil {
		a.attached.sizes = map[string]int64{}
	}
	tokenStart := wordStart
	tokenEnd := wordStart + len([]rune(text))
	a.attached.tokens = append(a.attached.tokens, attachmentToken{path: entry.Path, start: tokenStart, end: tokenEnd})
	slices.SortStableFunc(a.attached.tokens, func(x, y attachmentToken) int { return x.start - y.start })
	a.attached.sizes[entry.Path] = entry.Size

	a.closeFileList()
}

// fileListLines is the list as drawn in rows lines: a window of the entries
// that always holds the selected row, each with the path and size. If there
// is an error or the results are truncated, an indicator line is shown first.
func (a *App) fileListLines(rows int) []string {
	entries := a.fileList.entries
	sel := a.fileListSel()

	var out []string

	// Show truncation or error indicator first if present.
	if a.fileList.err != nil {
		out = append(out, "! error: "+a.fileList.err.Error())
	} else if a.fileList.truncated {
		out = append(out, "⟡ results are partial")
	}

	first := 0
	if sel >= rows-len(out) {
		first = sel - (rows - len(out)) + 1
	}
	for i := first; i < len(entries) && len(out) < rows; i++ {
		e := entries[i]
		marker := "  "
		if i == sel {
			marker = "› "
		}
		line := marker + safeLine(e.Path) + " (" + formatAttachmentSize(e.Size) + ")"
		out = append(out, line)
	}
	return out
}

// updateFileList is a message handler for file list updates.
type updateFileListMsg struct {
	entries   []wire.FileEntry
	truncated bool
	err       error
	for_      string // the input query this was fetched for
}

// updateFileListBg starts a background fetch of the file list.
func (a *App) updateFileListBg() tea.Cmd {
	query, _, _ := fileListQuery(a.input.Value(), inputOffset(a.input))
	if query == "" || a.cl == nil {
		return nil
	}
	for_ := a.input.Value()
	cl, ctx, workDir := a.cl, a.ctx, a.workDir
	return func() tea.Msg {
		entries, truncated, err := cl.AllFiles(ctx, workDir, query)
		return updateFileListMsg{entries: entries, truncated: truncated, err: err, for_: for_}
	}
}

// onFileList processes a file list response.
func (a *App) onFileList(msg updateFileListMsg) (tea.Model, tea.Cmd) {
	if msg.for_ != a.input.Value() {
		return a, nil
	}
	a.fileList.entries = msg.entries
	a.fileList.truncated = msg.truncated
	a.fileList.err = msg.err
	a.forgetStaleFileList()
	return a, nil
}
