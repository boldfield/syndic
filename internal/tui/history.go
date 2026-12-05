package tui

import "unicode/utf8"

const (
	maxHistoryEntries = 500
	maxHistoryBytes   = 1 << 20
)

// history is the texts of the submission attempts made from the main input in
// this process, oldest first. It is in memory only and belongs to the process:
// a new conversation and a reconnection leave it as it is.
type history struct {
	entries []string
	bytes   int
}

// add keeps text as the newest entry under the bounds. A text equal to the
// newest entry is not added again, and one over the byte bound by itself is
// not kept.
func (h *history) add(text string) {
	if len(text) > maxHistoryBytes {
		return
	}
	if n := len(h.entries); n > 0 && h.entries[n-1] == text {
		return
	}
	h.entries = append(h.entries, text)
	h.bytes += len(text)
	drop := 0
	for len(h.entries)-drop > maxHistoryEntries || h.bytes > maxHistoryBytes {
		h.bytes -= len(h.entries[drop])
		drop++
	}
	if drop > 0 {
		h.entries = append([]string(nil), h.entries[drop:]...)
	}
}

// walk is a walk of the history under way: the input as it stood when the walk
// began, the index of the entry last recalled, and the sequence number of the
// undo list when the walk began.
type walk struct {
	draft    inputState
	pos      int
	startSeq int
}

// endWalk ends a walk under way and drops its draft. The run of recalls that
// the walk made is over with it.
func (a *App) endWalk() {
	a.walk = nil
	a.undo.recall = false
}

// recallKey is Ctrl+P (older) or Ctrl+N (newer) on the main input. It reports
// whether it took the key: off the first row for Ctrl+P and off the last row
// for Ctrl+N the key is the text area's, which moves the cursor a row.
func (a *App) recallKey(older bool) bool {
	if older && !cursorOnFirstRow(a.input) || !older && !cursorOnLastRow(a.input) {
		return false
	}
	entries := a.history.entries
	w := a.walk
	switch {
	case older && w == nil:
		if len(entries) == 0 {
			return true
		}
		w = &walk{draft: a.saveInput(), pos: len(entries), startSeq: a.undo.seq}
	case older:
		if w.pos == 0 {
			return true
		}
	case w == nil:
		return true
	case w.pos == len(entries)-1:
		a.returnToDraft()
		return true
	}
	if older {
		w.pos--
	} else {
		w.pos++
	}
	a.recallStep(entries[w.pos])
	a.walk = w
	return true
}

// recallStep replaces the input with an entry, text only, the cursor at its
// end. A run of recalls is one step of undo, which keeps the input from before
// the first of them.
func (a *App) recallStep(text string) {
	before := a.saveInput()
	a.replaceInput(text, utf8.RuneCountInString(text))
	if a.undo.recall || sameInput(before, a.saveInput()) {
		return
	}
	a.undo.push(before)
	a.undo.recall = true
}

// returnToDraft is Ctrl+N from the newest entry: the draft comes back, the
// walk ends, and the steps made since it began that are still kept are
// discarded.
func (a *App) returnToDraft() {
	w := a.walk
	a.restoreInput(w.draft)
	a.undo.dropSince(w.startSeq)
	a.endWalk()
}
