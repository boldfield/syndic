package tui

import (
	"context"
	"strconv"
	"sync/atomic"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
)

// fileListDelay is how long the input rests on an @ word before the file list
// is asked for, so typing a query is one request and not one per key.
const defaultFileListDelay = 150 * time.Millisecond

var fileListDelay = defaultFileListDelay

// fileWord is the @ word at the cursor: a run of non-space runes that begins
// with @, with the rest of the run as the query. The rune span [start, end) is
// the whole word.
type fileWord struct {
	query      string
	start, end int
}

// fileListState is the file list beyond the input itself. The entries are the
// engine's answer for queryFor and for nothing else: they are shown and chosen
// from only while the @ word at the cursor still has that query.
type fileListState struct {
	requested    string // the query last asked for, "" for none
	queryFor     string // the query the stored result is for
	have         bool   // a result is stored
	entries      []wire.FileEntry
	truncated    bool
	err          error
	sel          int
	dismissed    bool
	dismissedFor string       // the input the list was closed on
	gen          atomic.Int64 // bumped for every request, so an older wait gives up
	// wantPath is the entry to select when the answer for wantQuery arrives:
	// the one selected when a walk began, put back when it returned to its draft.
	wantPath, wantQuery string
}

// fileListMsg carries the engine's answer for one query, with the generation
// of the request it answers.
type fileListMsg struct {
	gen       int64
	query     string
	entries   []wire.FileEntry
	truncated bool
	err       error
}

// fileWordAtCursor finds the @ word the cursor is in or at the end of. A word
// that is, or touches, an attachment token is not one: a chosen token is not a
// query.
func (a *App) fileWordAtCursor() (fileWord, bool) {
	runes, cur := []rune(a.input.Value()), inputOffset(a.input)
	if cur > len(runes) {
		return fileWord{}, false
	}
	start := cur
	for start > 0 && !unicode.IsSpace(runes[start-1]) {
		start--
	}
	end := cur
	for end < len(runes) && !unicode.IsSpace(runes[end]) {
		end++
	}
	if end-start < 2 || runes[start] != '@' {
		return fileWord{}, false
	}
	for _, t := range a.attached.tokens {
		if t.start <= end && t.end >= start {
			return fileWord{}, false
		}
	}
	return fileWord{query: string(runes[start+1 : end]), start: start, end: end}, true
}

// fileListRoom reports whether the terminal and the drawer let the list show.
func (a *App) fileListRoom() bool {
	return !a.reviewsDrawer.IsOpen() && a.width >= regionMinWidth && a.height >= regionMinHeight
}

// fileListActive is the @ word the list is for, when it may show or fetch:
// there is room, the list was not closed on this input, and the word is a
// query.
func (a *App) fileListActive() (fileWord, bool) {
	if !a.fileListRoom() || a.commandListOpen() || a.onRecalled() {
		return fileWord{}, false
	}
	if a.files.dismissed && a.files.dismissedFor == a.input.Value() {
		return fileWord{}, false
	}
	return a.fileWordAtCursor()
}

// fileListFresh is the active word, when the stored result is its own.
func (a *App) fileListFresh() (fileWord, bool) {
	w, ok := a.fileListActive()
	if !ok || !a.files.have || a.files.queryFor != w.query {
		return fileWord{}, false
	}
	return w, true
}

// fileListOpen reports whether the list is showing: the result for the
// current query has rows, is partial, or is an error.
func (a *App) fileListOpen() bool {
	_, ok := a.fileListFresh()
	return ok && (len(a.files.entries) > 0 || a.files.truncated || a.files.err != nil)
}

// fileListNote is the line above the rows that says the list is not whole.
func (a *App) fileListNote() string {
	switch {
	case a.files.err != nil:
		return "! cannot list files: " + safeLine(a.files.err.Error())
	case a.files.truncated:
		return "⟡ results are partial: narrow the query"
	}
	return ""
}

// fileListWant is the lines the list needs: its rows and its note.
func (a *App) fileListWant() int {
	n := len(a.files.entries)
	if a.fileListNote() != "" {
		n++
	}
	return n
}

// fileListSel is the selected row, kept inside the entries.
func (a *App) fileListSel() int {
	return min(max(a.files.sel, 0), max(len(a.files.entries)-1, 0))
}

// moveFileSel moves the selection by one row, without changing the input.
func (a *App) moveFileSel(delta int) {
	if len(a.files.entries) == 0 {
		return
	}
	a.files.sel = min(max(a.fileListSel()+delta, 0), len(a.files.entries)-1)
}

// closeFileList closes the list until the input changes.
func (a *App) closeFileList() {
	a.files.dismissed, a.files.dismissedFor = true, a.input.Value()
}

// forgetStaleFileList drops a dismissal once the input is no longer the one it
// closed the list on, so typing the same text again later opens the list.
func (a *App) forgetStaleFileList() {
	if a.files.dismissed && a.files.dismissedFor != a.input.Value() {
		a.files.dismissed = false
	}
}

// completeFile replaces the @ word with a token for the selected entry and
// adds the path to the pending set. At the cap it refuses, visibly, and
// leaves the input, the set and the list as they were.
func (a *App) completeFile() {
	w, ok := a.fileListFresh()
	if !ok || len(a.files.entries) == 0 {
		a.closeFileList() // a note or an error only: nothing to choose
		return
	}
	e := a.files.entries[a.fileListSel()]
	if e.Path == "" || (a.attached.refs(e.Path) == 0 && len(a.attached.paths()) >= maxAttachments) {
		a.refusal = "cannot attach more than " + strconv.Itoa(maxAttachments) + " files; " + safeLine(e.Path) + " not attached"
		return
	}
	// Remove the typed query, then insert at the cursor the token that
	// replaces it. No token overlaps the word, so the removal touches none.
	runes := []rune(a.input.Value())
	_ = a.updateInputFn(func() tea.Cmd {
		setInputOffset(&a.input, append(append([]rune(nil), runes[:w.start]...), runes[w.end:]...), w.start)
		return nil
	})
	a.insertAttachment(e.Path, e.Size)
	a.files.requested, a.files.have = "", false
	a.refusal = ""
}

// fileListLines is the list as drawn in rows lines: the note, when there is
// one and room for it beside a row, then a window of the entries that always
// holds the selected one, each as marker, size and path.
func (a *App) fileListLines(rows int) []string {
	var out []string
	if note := a.fileListNote(); note != "" && (rows > 1 || len(a.files.entries) == 0) {
		out = append(out, note)
	}
	room := rows - len(out)
	sel := a.fileListSel()
	first := 0
	if sel >= room {
		first = sel - room + 1
	}
	for i := first; i < len(a.files.entries) && len(out) < rows; i++ {
		e := a.files.entries[i]
		marker := "  "
		if i == sel {
			marker = "› "
		}
		out = append(out, marker+padRight(formatAttachmentSize(e.Size), 9)+safeLine(e.Path))
	}
	return out
}

// syncFileList asks the engine for the list when the @ word at the cursor has
// a query that has not been asked for. The request waits for the input to rest
// and carries the workspace, the client and the context from here, not from
// the App it will run beside.
func (a *App) syncFileList() tea.Cmd {
	w, ok := a.fileListActive()
	if !ok || a.cl == nil || (a.files.requested == w.query && a.files.requested != "") {
		return nil
	}
	a.files.requested = w.query
	gen := a.files.gen.Add(1)
	latest, cl, ctx, workspace, query := &a.files.gen, a.cl, a.ctx, a.workDir, w.query
	return func() tea.Msg {
		if !waitFileList(ctx, fileListDelay) || latest.Load() != gen {
			return nil
		}
		entries, truncated, err := fetchFiles(ctx, cl, workspace, query)
		return fileListMsg{gen: gen, query: query, entries: entries, truncated: truncated, err: err}
	}
}

func waitFileList(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func fetchFiles(ctx context.Context, cl *client.Client, workspace, query string) ([]wire.FileEntry, bool, error) {
	return cl.AllFiles(ctx, workspace, query)
}

// onFileList stores the answer to the request last made; an answer to an
// earlier request, even one for the same query, is late and dropped.
func (a *App) onFileList(msg fileListMsg) {
	if msg.gen != a.files.gen.Load() || msg.query != a.files.requested {
		return
	}
	a.files.queryFor, a.files.have = msg.query, true
	a.files.entries, a.files.truncated, a.files.err = msg.entries, msg.truncated, msg.err
	a.files.sel = 0
	if a.files.wantPath != "" && msg.query == a.files.wantQuery {
		for i, e := range msg.entries {
			if e.Path == a.files.wantPath {
				a.files.sel = i
				break
			}
		}
	}
	a.files.wantPath, a.files.wantQuery = "", ""
}
