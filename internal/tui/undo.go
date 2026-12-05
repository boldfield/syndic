package tui

import (
	"slices"

	tea "github.com/charmbracelet/bubbletea"
)

const maxUndoSteps = 100

// maxUndoBytes is the bound on the bytes in all the steps. It is a variable
// only so a test can scale it: the text area takes seconds to lay out 8 MiB.
var maxUndoBytes = 8 << 20

// stepKind says what kind of change a key makes to the input, which decides
// whether a run of the same kind is one step of undo.
type stepKind int

const (
	stepOne    stepKind = iota // every change is a step of its own
	stepTyped                  // characters typed one after another
	stepDelete                 // single-character deletions one after another
)

// undoList is the steps of undo, oldest first. Each keeps the input as it was
// before the change, and total is the sum of their sizes.
type undoList struct {
	steps []undoStep
	total int
	// next is the seq the next step pushed gets, so a walk can find the steps
	// made since it began whatever the bounds have discarded.
	next int
	// run is the kind of run the last key continued or began (stepOne when it
	// made none), and prev the same as the current key found it, so a run
	// reaches only the key straight after it.
	run, prev stepKind
	// recalling is true while a run of recalls from the history is under way:
	// a further recall begins no step. Keys that change neither the text nor
	// the attachments leave it; any other step ends it.
	recalling bool
	// recallFrom is the input from before the first recall of a run that has
	// made no step yet, because the recalls so far changed only the cursor.
	// The step the run makes when it first changes the input keeps this.
	recallFrom *inputState
}

// undoStep is one step: the input from before the change, numbered in the
// order the steps were made.
type undoStep struct {
	saved inputState
	seq   int
}

// push keeps s as a new step under the bounds. A step over the byte bound
// empties the list and is not kept.
func (u *undoList) push(s inputState) {
	u.recalling, u.recallFrom = false, nil
	seq := u.next
	u.next++
	n := s.size()
	if n > maxUndoBytes {
		u.steps, u.total = nil, 0
		return
	}
	u.steps = append(u.steps, undoStep{saved: s, seq: seq})
	u.total += n
	for len(u.steps) > maxUndoSteps || u.total > maxUndoBytes {
		u.total -= u.steps[0].saved.size()
		u.steps = u.steps[1:]
	}
}

// dropSince discards the steps numbered seq or later that are still kept, and
// ends any run.
func (u *undoList) dropSince(seq int) {
	for n := len(u.steps); n > 0 && u.steps[n-1].seq >= seq; n-- {
		u.total -= u.steps[n-1].saved.size()
		u.steps = u.steps[:n-1]
	}
	u.run, u.recalling, u.recallFrom = stepOne, false, nil
}

// discardUndo drops every step and any run in progress. Every place that does
// so also ends a walk through the history: a submission attempt, a clear of
// the input by the application, a change of conversation and a prompt taking
// or giving back the input.
func (a *App) discardUndo() {
	a.undo = undoList{}
	a.endWalk()
	a.search = nil
}

// beginKeyUndo is called as a key starts: the run the last key made is now
// the one this key may continue.
func (a *App) beginKeyUndo() {
	a.undo.prev, a.undo.run = a.undo.run, stepOne
}

// sameInput reports whether two saved inputs have the same text and the same
// attachments.
func sameInput(x, y inputState) bool {
	return x.text == y.text && slices.Equal(x.tokens, y.tokens)
}

// recordStep runs an edit of the main input and keeps the input from before
// it as a step when the edit changed the text or the attachments. An edit of a
// run kind that continues the run the last key was in begins no step.
func (a *App) recordStep(kind stepKind, edit func() tea.Cmd) tea.Cmd {
	if kind != stepOne && a.undo.prev == kind {
		a.undo.run = kind
		return edit()
	}
	before := a.saveInput()
	cmd := edit()
	if sameInput(before, a.saveInput()) {
		return cmd
	}
	a.undo.push(before)
	// A step of its own ends any run, also where no key began it: the
	// clipboard's text arrives between keys.
	a.undo.run = kind
	return cmd
}

// undoKey is Ctrl+_: it restores the input saved before the last step, or does
// nothing when there is none. The kill buffer is left as it is.
func (a *App) undoKey() {
	n := len(a.undo.steps)
	if n == 0 {
		return
	}
	s := a.undo.steps[n-1].saved
	a.undo.steps = a.undo.steps[:n-1]
	a.undo.total -= s.size()
	a.undo.recalling, a.undo.recallFrom = false, nil
	a.restoreInput(s)
	a.recalled = nil // an input restored by undo is not a recalled entry
	a.endWalk()      // any undo that restores an input ends a walk
}

// stepKindOf is the kind of change a key that is not a paste makes.
func stepKindOf(k tea.KeyMsg) stepKind {
	switch k.String() {
	case "backspace", "ctrl+h", "ctrl+d", "delete":
		return stepDelete
	}
	if (k.Type == tea.KeyRunes && !k.Alt) || k.Type == tea.KeySpace {
		return stepTyped
	}
	return stepOne
}
