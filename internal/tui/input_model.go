package tui

import (
	"github.com/charmbracelet/bubbles/textarea"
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

// InsertToken inserts a serialized attachment token at the current cursor position,
// adds the path to pending attachments, and tracks the token position.
func (im *InputModel) InsertToken(path string) {
	if im.pending == nil {
		return
	}

	text := im.textarea.Value()
	runes := []rune(text)

	// Calculate cursor position in runes based on line and column
	cursorRunePos := im.cursorRunePosition()

	// Serialize the token
	token := SerializeToken(path)
	tokenRunes := []rune(token)

	// Insert token at cursor
	newRunes := append(runes[:cursorRunePos], append(tokenRunes, runes[cursorRunePos:]...)...)
	im.textarea.SetValue(string(newRunes))

	// Update token tracking
	im.addToken(path, cursorRunePos, cursorRunePos+len(tokenRunes))

	// Add to pending attachments
	im.pending.Add(path)

	// Move cursor after the token
	im.textarea.SetCursor(cursorRunePos + len(tokenRunes))
}

// cursorRunePosition returns the cursor position as a rune index in the full text.
func (im *InputModel) cursorRunePosition() int {
	text := im.textarea.Value()
	line := im.textarea.Line()
	lines := lines(text)
	col := im.textarea.LineInfo().ColumnOffset

	pos := 0
	for i := 0; i < line && i < len(lines); i++ {
		pos += len([]rune(lines[i])) + 1 // +1 for newline
	}
	pos += col
	return pos
}

// lines splits text by newlines.
func lines(text string) []string {
	var result []string
	var current string
	for _, r := range text {
		if r == '\n' {
			result = append(result, current)
			current = ""
		} else {
			current += string(r)
		}
	}
	result = append(result, current)
	return result
}

// addToken registers a new token in the tracked positions, updating later tokens.
func (im *InputModel) addToken(path string, start, end int) {
	// Shift existing tokens that come after this insertion
	for i := range im.tokens {
		if im.tokens[i].Start >= start {
			shift := end - start
			im.tokens[i].Start += shift
			im.tokens[i].End += shift
		}
	}
	// Add the new token
	im.tokens = append(im.tokens, TokenPos{Start: start, End: end, Path: path})
}

// ReconcileTokens updates token positions based on the current textarea text and removes deleted tokens.
// This should be called after each update to maintain consistency between tokens and the pending set.
func (im *InputModel) ReconcileTokens() {
	text := im.textarea.Value()
	runes := []rune(text)

	// Check each token's position and remove if deleted or changed
	var validTokens []TokenPos
	for _, tok := range im.tokens {
		if tok.End <= len(runes) {
			// Token still exists, verify it matches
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

// TextArea returns the underlying textarea.
func (im *InputModel) TextArea() *textarea.Model {
	return im.textarea
}

// Tokens returns the current token positions.
func (im *InputModel) Tokens() []TokenPos {
	return im.tokens
}
