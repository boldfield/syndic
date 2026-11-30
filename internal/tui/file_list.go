package tui

import (
	"strings"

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

// fileListQuery extracts the @ prefix and query from the input line.
// Returns the query string if the input starts with @ and has no space; empty string otherwise.
func fileListQuery(line string) string {
	if !strings.HasPrefix(line, "@") || strings.ContainsAny(line, " \t\n") {
		return ""
	}
	return strings.TrimPrefix(line, "@")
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
	query := fileListQuery(line)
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

// completeFile puts the selected file (the first when none is selected)
// in the input as a token and clears the selection.
func (a *App) completeFile() {
	if len(a.fileList.entries) == 0 {
		return
	}
	sel := max(a.fileListSel(), 0)
	entry := a.fileList.entries[sel]
	a.insertAttachment(entry.Path, entry.Size)
	a.closeFileList()
}

// fileListLines is the list as drawn in rows lines: a window of the entries
// that always holds the selected row, each with the path and size.
func (a *App) fileListLines(rows int) []string {
	entries := a.fileList.entries
	sel := a.fileListSel()
	first := 0
	if sel >= rows {
		first = sel - rows + 1
	}
	var out []string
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
	query := fileListQuery(a.input.Value())
	if query == "" || a.cl == nil {
		return nil
	}
	for_ := a.input.Value()
	return func() tea.Msg {
		entries, truncated, err := a.cl.AllFiles(a.ctx, "", query)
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
