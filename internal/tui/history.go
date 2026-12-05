package tui

const (
	maxHistoryEntries = 500
	maxHistoryBytes   = 1 << 20
)

// inputHistory is the texts of the submission attempts made from the main
// input in this process, oldest first. It is in memory only and belongs to the
// process, not to a conversation.
type inputHistory struct {
	entries []string
	total   int // bytes of UTF-8 in all the entries
}

// add keeps text as the newest entry, unless it equals the newest already or
// is over the byte bound by itself, then drops the oldest until both bounds
// hold.
func (h *inputHistory) add(text string) {
	if n := len(h.entries); n > 0 && h.entries[n-1] == text {
		return
	}
	if len(text) > maxHistoryBytes {
		return
	}
	h.entries = append(h.entries, text)
	h.total += len(text)
	for len(h.entries) > maxHistoryEntries || h.total > maxHistoryBytes {
		h.total -= len(h.entries[0])
		h.entries = h.entries[1:]
	}
}

// historyWalk is a walk through the history under way: the entry shown, the
// input the walk began from, and the first step of undo made since.
type historyWalk struct {
	pos   int // index in the history's entries of the entry recalled last
	draft inputState
	since int // seq of the first step of undo the walk may have made
	lists listSnapshot
}

// listSnapshot is the state of the command list and the file list when a walk
// began, put back when it returns to its draft.
type listSnapshot struct {
	recalled      *inputState // the draft was a recalled entry not yet edited
	cmdDismissed  bool
	fileDismissed bool
	cmdOpen       bool   // the command list was open
	cmdName       string // the command selected, "" for none
	filePath      string // the file selected, "" for none
}

// onRecalled reports whether the input is a recalled entry not yet edited,
// where no list opens.
func (a *App) onRecalled() bool {
	return a.recalled != nil && sameInput(*a.recalled, a.saveInput())
}

// endRecallIfEdited ends the lists-stay-closed state once the text or the
// attachments differ from the recalled entry.
func (a *App) endRecallIfEdited() {
	if a.recalled != nil && !a.onRecalled() {
		a.recalled = nil
	}
}

// snapshotLists captures the lists' state for a walk beginning now.
func (a *App) snapshotLists() listSnapshot {
	text := a.input.Value()
	s := listSnapshot{
		cmdDismissed:  a.list.dismissed && a.list.dismissedFor == text,
		fileDismissed: a.files.dismissed && a.files.dismissedFor == text,
	}
	if a.recalled != nil {
		r := *a.recalled
		s.recalled = &r
	}
	if matches := commandListMatches(text); a.commandListOpen() {
		s.cmdOpen = true
		if sel := a.commandListSel(); sel >= 0 && sel < len(matches) {
			s.cmdName = matches[sel].name
		}
	}
	if a.fileListOpen() && len(a.files.entries) > 0 {
		s.filePath = a.files.entries[a.fileListSel()].Path
	} else if w, ok := a.fileWordAtCursor(); ok && a.files.wantPath != "" && w.query == a.files.wantQuery {
		// the list is waiting for the answer that selects this file again
		s.filePath = a.files.wantPath
	}
	return s
}

// restoreLists puts the lists back as snapshotted, for the draft now in the
// input. The entries of a file list are asked for afresh.
func (a *App) restoreLists(s listSnapshot) {
	text := a.input.Value()
	a.recalled = s.recalled
	a.list.dismissed, a.list.dismissedFor = s.cmdDismissed, text
	a.files.dismissed, a.files.dismissedFor = s.fileDismissed, text
	a.list.sel, a.list.selFor = -1, ""
	if s.cmdOpen {
		sel := 0
		for i, e := range commandListMatches(text) {
			if e.name == s.cmdName {
				sel = i
				break
			}
		}
		a.list.sel, a.list.selFor = sel, text
	}
	a.files.requested, a.files.have = "", false
	a.files.gen.Add(1) // an answer already on its way was worked out before the walk
	a.files.wantPath, a.files.wantQuery = "", ""
	if w, ok := a.fileWordAtCursor(); ok && s.filePath != "" {
		a.files.wantPath, a.files.wantQuery = s.filePath, w.query
	}
}

// endWalk ends a walk under way and forgets its draft.
func (a *App) endWalk() {
	a.walk = nil
}

// historyKey handles Ctrl+P and Ctrl+N where the main input has the keyboard:
// from the first row Ctrl+P recalls the next older entry, from the last row
// Ctrl+N the next newer one or the draft. On any other row they move the
// cursor a row, as the text area does. ok is false when the key is the text
// area's.
func (a *App) historyKey(k string) (ok bool) {
	switch {
	case k == "ctrl+p" && cursorOnFirstRow(a.input):
		pos := len(a.history.entries) - 1
		if a.walk != nil {
			pos = a.walk.pos - 1
		}
		if pos >= 0 {
			a.recall(pos)
		}
		return true
	case k == "ctrl+n" && cursorOnLastRow(a.input):
		switch {
		case a.walk == nil:
		case a.walk.pos == len(a.history.entries)-1:
			a.returnToDraft()
		default:
			a.recall(a.walk.pos + 1)
		}
		return true
	}
	return false
}

// recall replaces the input with the entry at pos, text only and the cursor at
// its end. The first recall of a walk saves the input as the draft, and a run
// of recalls is one step of undo, saving the input from before its first.
func (a *App) recall(pos int) {
	if a.walk == nil {
		a.walk = &historyWalk{draft: a.saveInput(), since: a.undo.next, lists: a.snapshotLists()}
	}
	a.walk.pos = pos
	if !a.undo.recalling && a.undo.recallFrom == nil {
		before := a.saveInput()
		a.undo.recallFrom = &before
	}
	text := a.history.entries[pos]
	a.replaceInput(text, len([]rune(text)))
	r := a.saveInput()
	a.recalled = &r
	// A recall that changes only the cursor makes no step, but the run keeps
	// the input from before it, so the step a later recall makes restores it.
	if from := a.undo.recallFrom; from != nil && !sameInput(*from, a.saveInput()) {
		a.undo.push(*from)
		a.undo.recalling = true
	}
}

// returnToDraft is Ctrl+N from the newest entry: the draft is restored with
// its cursor and attachments, the walk ends, and the steps of undo made since
// it began are discarded.
func (a *App) returnToDraft() {
	a.restoreInput(a.walk.draft)
	a.restoreLists(a.walk.lists)
	a.undo.dropSince(a.walk.since)
	a.endWalk()
}
