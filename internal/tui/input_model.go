package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
)

// InputModel wraps a textarea and manages attachment tokens atomically.
// It tracks token positions as rune indices in the full text value.
type InputModel struct {
	textarea *textarea.Model
	tokens   []TokenPos
	pending  *PendingAttachments
}

// NewInputModel creates a new input model wrapping the textarea.
func NewInputModel(ta *textarea.Model, pending *PendingAttachments) *InputModel {
	return &InputModel{
		textarea: ta,
		tokens:   []TokenPos{},
		pending:  pending,
	}
}

// Update processes messages, handling atomic token operations.
func (im *InputModel) Update(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd

	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "left", "ctrl+b":
			return im.handleLeft()
		case "right", "ctrl+f":
			return im.handleRight()
		case "backspace", "ctrl+h":
			return im.handleBackspace()
		case "delete", "ctrl+d":
			return im.handleDelete()
		default:
			// Let textarea handle other keys, then reconcile
			*im.textarea, cmd = im.textarea.Update(msg)
			im.reconcileAfterEdit()
			return cmd
		}
	}

	*im.textarea, cmd = im.textarea.Update(msg)
	im.reconcileAfterEdit()
	return cmd
}

// handleLeft moves cursor left, skipping over tokens atomically.
func (im *InputModel) handleLeft() tea.Cmd {
	var cmd tea.Cmd
	oldPos := im.cursorRunePosition()

	// Let textarea handle the left movement
	*im.textarea, cmd = im.textarea.Update(tea.KeyMsg{Type: tea.KeyLeft})

	newPos := im.cursorRunePosition()
	if newPos == oldPos {
		return cmd // cursor didn't move
	}

	// Check if we moved into the middle of a token
	for _, tok := range im.tokens {
		if newPos > tok.Start && newPos < tok.End {
			// We're inside a token, move to its start
			im.setCursorRunePosition(tok.Start)
			return cmd
		}
	}

	return cmd
}

// handleRight moves cursor right, skipping over tokens atomically.
func (im *InputModel) handleRight() tea.Cmd {
	var cmd tea.Cmd
	oldPos := im.cursorRunePosition()

	// Let textarea handle the right movement
	*im.textarea, cmd = im.textarea.Update(tea.KeyMsg{Type: tea.KeyRight})

	newPos := im.cursorRunePosition()
	if newPos == oldPos {
		return cmd // cursor didn't move
	}

	// Check if we moved into the middle of a token
	for _, tok := range im.tokens {
		if newPos > tok.Start && newPos < tok.End {
			// We're inside a token, move to its end
			im.setCursorRunePosition(tok.End)
			return cmd
		}
	}

	return cmd
}

// handleBackspace deletes a whole token or one rune.
func (im *InputModel) handleBackspace() tea.Cmd {
	cursorPos := im.cursorRunePosition()
	if cursorPos <= 0 {
		var cmd tea.Cmd
		*im.textarea, cmd = im.textarea.Update(tea.KeyMsg{Type: tea.KeyBackspace})
		im.reconcileAfterEdit()
		return cmd
	}

	text := im.textarea.Value()
	runes := []rune(text)

	// Check if we're at the end of a token; if so, delete the whole token
	for i, tok := range im.tokens {
		if tok.End == cursorPos {
			// Delete the entire token
			newRunes := append(runes[:tok.Start], runes[tok.End:]...)
			im.textarea.SetValue(string(newRunes))
			im.setCursorRunePosition(tok.Start)

			// Remove from pending and tokens list
			if im.pending != nil {
				im.pending.Remove(tok.Path)
			}
			im.tokens = append(im.tokens[:i], im.tokens[i+1:]...)

			// Shift remaining tokens
			im.shiftTokens(tok.End, -len(runes[tok.Start:tok.End]))
			return nil
		}
	}

	// Normal backspace - let textarea handle it
	var cmd tea.Cmd
	*im.textarea, cmd = im.textarea.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	im.reconcileAfterEdit()
	return cmd
}

// handleDelete deletes a whole token or one rune.
func (im *InputModel) handleDelete() tea.Cmd {
	cursorPos := im.cursorRunePosition()
	text := im.textarea.Value()
	runes := []rune(text)

	if cursorPos >= len(runes) {
		var cmd tea.Cmd
		*im.textarea, cmd = im.textarea.Update(tea.KeyMsg{Type: tea.KeyDelete})
		im.reconcileAfterEdit()
		return cmd
	}

	// Check if we're at the start of a token; if so, delete the whole token
	for i, tok := range im.tokens {
		if tok.Start == cursorPos {
			// Delete the entire token
			newRunes := append(runes[:tok.Start], runes[tok.End:]...)
			im.textarea.SetValue(string(newRunes))
			// Cursor stays at the same position (which is now the next character)

			// Remove from pending and tokens list
			if im.pending != nil {
				im.pending.Remove(tok.Path)
			}
			im.tokens = append(im.tokens[:i], im.tokens[i+1:]...)

			// Shift remaining tokens
			im.shiftTokens(tok.End, -len(runes[tok.Start:tok.End]))
			return nil
		}
	}

	// Normal delete - let textarea handle it
	var cmd tea.Cmd
	*im.textarea, cmd = im.textarea.Update(tea.KeyMsg{Type: tea.KeyDelete})
	im.reconcileAfterEdit()
	return cmd
}

// reconcileAfterEdit checks token positions after a regular edit and removes any that were damaged.
func (im *InputModel) reconcileAfterEdit() {
	text := im.textarea.Value()
	runes := []rune(text)

	var validTokens []TokenPos
	for _, tok := range im.tokens {
		if tok.End <= len(runes) {
			tokenText := string(runes[tok.Start:tok.End])
			expected := SerializeToken(tok.Path)
			if tokenText == expected {
				validTokens = append(validTokens, tok)
			} else {
				// Token was partially edited, remove it
				if im.pending != nil {
					im.pending.Remove(tok.Path)
				}
			}
		} else {
			// Token extends past text end, it was deleted
			if im.pending != nil {
				im.pending.Remove(tok.Path)
			}
		}
	}
	im.tokens = validTokens
}

// InsertToken inserts a serialized attachment token at the current cursor position,
// adds the path to pending attachments, and tracks the token position.
func (im *InputModel) InsertToken(path string) {
	if im.pending == nil {
		return
	}

	text := im.textarea.Value()
	runes := []rune(text)
	cursorRunePos := im.cursorRunePosition()

	token := SerializeToken(path)
	tokenRunes := []rune(token)

	newRunes := append(runes[:cursorRunePos], append(tokenRunes, runes[cursorRunePos:]...)...)
	im.textarea.SetValue(string(newRunes))

	// Shift existing tokens after the insertion point
	im.shiftTokens(cursorRunePos, len(tokenRunes))

	// Add the new token
	im.tokens = append(im.tokens, TokenPos{Start: cursorRunePos, End: cursorRunePos + len(tokenRunes), Path: path})

	// Add to pending
	im.pending.Add(path)

	// Move cursor after the token
	im.setCursorRunePosition(cursorRunePos + len(tokenRunes))
}

// shiftTokens updates token positions after an edit at a certain position.
// delta is positive for insertions, negative for deletions.
func (im *InputModel) shiftTokens(afterPos int, delta int) {
	for i := range im.tokens {
		if im.tokens[i].Start >= afterPos {
			im.tokens[i].Start += delta
			im.tokens[i].End += delta
		} else if im.tokens[i].End > afterPos {
			// Token spans the edit point; it was damaged
			if im.pending != nil {
				im.pending.Remove(im.tokens[i].Path)
			}
			im.tokens = append(im.tokens[:i], im.tokens[i+1:]...)
		}
	}
}

// cursorRunePosition returns the cursor position as a rune index in the full text.
func (im *InputModel) cursorRunePosition() int {
	text := im.textarea.Value()
	lines := strings.Split(text, "\n")
	line := im.textarea.Line()
	li := im.textarea.LineInfo()

	// Calculate rune position: sum of runes in all lines before current, plus current line offset
	pos := 0
	for i := 0; i < line && i < len(lines); i++ {
		pos += len([]rune(lines[i])) + 1 // +1 for newline
	}

	// Add column offset on the current line, accounting for wrapped lines
	col := li.ColumnOffset + li.StartColumn
	pos += col
	return pos
}

// setCursorRunePosition sets the cursor to a specific rune position in the full text.
func (im *InputModel) setCursorRunePosition(runePos int) {
	text := im.textarea.Value()
	lines := strings.Split(text, "\n")
	runes := []rune(text)

	if runePos < 0 || runePos > len(runes) {
		return
	}

	// Find which line and column this rune position is on
	pos := 0
	targetLine := 0
	for i, l := range lines {
		lineRunes := len([]rune(l))
		if pos+lineRunes >= runePos {
			targetLine = i
			break
		}
		pos += lineRunes + 1 // +1 for newline
	}

	col := runePos - pos
	im.textarea.CursorUp()
	for im.textarea.Line() > targetLine {
		im.textarea.CursorUp()
	}
	for im.textarea.Line() < targetLine {
		im.textarea.CursorDown()
	}
	im.textarea.SetCursor(col)
}

// TextArea returns a pointer to the underlying textarea.
func (im *InputModel) TextArea() *textarea.Model {
	return im.textarea
}

// Tokens returns the current token positions.
func (im *InputModel) Tokens() []TokenPos {
	return im.tokens
}

// Reset clears the input model and all tokens.
func (im *InputModel) Reset() {
	im.textarea.Reset()
	im.tokens = []TokenPos{}
}
