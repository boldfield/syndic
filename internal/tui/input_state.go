package tui

import (
	"maps"
	"slices"

	"github.com/charmbracelet/bubbles/textarea"
)

// inputState is a saved input: its text, the cursor in it as a rune offset,
// and the pending attachments. It shares nothing with the live input, and the
// text area's scroll position is not part of it.
type inputState struct {
	text   string
	cursor int // in runes of text
	tokens []attachmentToken
	sizes  map[string]int64
}

// saveInput captures the input as it stands.
func (a *App) saveInput() inputState {
	s := inputState{
		text:   a.input.Value(),
		cursor: inputOffset(a.input),
		tokens: slices.Clone(a.attached.tokens),
	}
	if a.attached.sizes != nil {
		s.sizes = maps.Clone(a.attached.sizes)
	}
	return s
}

// restoreInput puts a saved input back: its text, its cursor and its tokens
// and sizes exactly as saved. The tokens are set directly, not reconciled
// against the text being replaced.
func (a *App) restoreInput(s inputState) {
	a.attached.tokens = slices.Clone(s.tokens)
	a.attached.sizes = nil
	if s.sizes != nil {
		a.attached.sizes = maps.Clone(s.sizes)
	}
	a.setInputText(s.text, s.cursor)
}

// replaceInput makes the input plain text with no attachment and the cursor at
// off, a rune offset. Text that looks like a token attaches nothing.
func (a *App) replaceInput(text string, off int) {
	a.attached.clear()
	a.setInputText(text, off)
}

// setInputText sets the text and cursor, then settles the text area's scroll
// and the flags the edit path keeps, as that path would for the same input.
func (a *App) setInputText(text string, off int) {
	runes := []rune(text)
	setInputOffset(&a.input, runes, off)
	// The scroll position is worked out afresh: the area draws the lines it
	// has, then scrolls to the cursor.
	_ = a.input.View()
	a.input, _ = a.input.Update(nil)
	a.inputOverflow = inputLines(a.input) > maxInputRows
	if text != "" {
		a.showShortHelp = false
	}
}

// size is the saved input's weight for undo's bound: the bytes of its text
// plus the bytes of its attachments' paths, each path once.
func (s inputState) size() int {
	n := len(s.text)
	seen := make(map[string]bool, len(s.tokens))
	for _, t := range s.tokens {
		if !seen[t.path] {
			seen[t.path] = true
			n += len(t.path)
		}
	}
	return n
}

// cursorOnFirstRow reports whether the cursor is on the first row of the whole
// input as wrapped and drawn.
func cursorOnFirstRow(in textarea.Model) bool {
	return in.Line() == 0 && in.LineInfo().RowOffset == 0
}

// cursorOnLastRow reports whether the cursor is on the last row of the whole
// input as wrapped and drawn.
func cursorOnLastRow(in textarea.Model) bool {
	li := in.LineInfo()
	return in.Line() == in.LineCount()-1 && li.RowOffset == li.Height-1
}
