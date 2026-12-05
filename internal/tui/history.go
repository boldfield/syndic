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
		a.walk = &historyWalk{draft: a.saveInput(), since: a.undo.next}
	}
	a.walk.pos = pos
	if !a.undo.recalling && a.undo.recallFrom == nil {
		before := a.saveInput()
		a.undo.recallFrom = &before
	}
	text := a.history.entries[pos]
	a.replaceInput(text, len([]rune(text)))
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
	a.undo.dropSince(a.walk.since)
	a.endWalk()
}
