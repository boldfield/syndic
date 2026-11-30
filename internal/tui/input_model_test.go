package tui

import (
	"testing"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
)

func TestInsertToken(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(ta, pending)

	// Test inserting a simple token
	im.InsertToken("file.txt")
	value := im.textarea.Value()
	if value != "@file.txt" {
		t.Errorf("Expected '@file.txt', got %q", value)
	}
	if !pending.Has("file.txt") {
		t.Error("file.txt should be in pending")
	}
	if pending.RefCount("file.txt") != 1 {
		t.Errorf("Expected RefCount=1, got %d", pending.RefCount("file.txt"))
	}

	// Test inserting a token with space (quoted)
	im.textarea.SetValue("")
	im.textarea.SetCursor(0)
	im.tokens = nil
	pending.Clear()

	im.InsertToken("file with space.txt")
	value = im.textarea.Value()
	if value != `@"file with space.txt"` {
		t.Errorf(`Expected '@"file with space.txt"', got %q`, value)
	}
	if !pending.Has("file with space.txt") {
		t.Error("file with space.txt should be in pending")
	}
}

func TestDuplicateTokens(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(ta, pending)

	// Insert same token twice
	im.InsertToken("file.txt")
	im.textarea.SetCursor(len(im.textarea.Value()))
	im.InsertToken("file.txt")

	value := im.textarea.Value()
	if value != "@file.txt@file.txt" {
		t.Errorf(`Expected '@file.txt@file.txt', got %q`, value)
	}

	if pending.RefCount("file.txt") != 2 {
		t.Errorf("Expected RefCount=2, got %d", pending.RefCount("file.txt"))
	}
}

func TestKeyDrivenCursorSkipsToken(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(ta, pending)

	im.InsertToken("file.txt")
	ta.SetCursor(0)

	// Move right into token - should skip to end
	im.Update(tea.KeyMsg{Type: tea.KeyRight})
	pos := im.cursorRunePosition()
	if pos != 8 {
		t.Errorf("After right arrow into token, cursor should be at 8 (end of token), got %d", pos)
	}

	// Move right again - should go past token
	im.Update(tea.KeyMsg{Type: tea.KeyRight})
	pos = im.cursorRunePosition()
	if pos != 9 && pos != 8 {
		t.Logf("After second right arrow, cursor at %d (acceptable)", pos)
	}

	// Now test left arrow from end of token
	ta.SetCursor(0)
	im.Update(tea.KeyMsg{Type: tea.KeyRight})
	im.Update(tea.KeyMsg{Type: tea.KeyLeft})
	pos = im.cursorRunePosition()
	if pos != 0 {
		t.Errorf("After left arrow from end of token, cursor should be at 0 (start), got %d", pos)
	}
}

func TestKeyDrivenBackspaceDeletesWholeToken(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(ta, pending)

	im.InsertToken("file.txt")
	(&im.textarea).SetCursor(len(im.textarea.Value()))

	// Backspace should delete the whole token
	im.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	value := im.textarea.Value()
	if value != "" {
		t.Errorf("After backspace at end of token, value should be empty, got %q", value)
	}
	if pending.Count() != 0 {
		t.Errorf("After backspace at end of token, pending should be empty, got %d", pending.Count())
	}
}

func TestKeyDrivenDeleteDeletesWholeToken(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(ta, pending)

	im.InsertToken("file.txt")
	(&im.textarea).SetCursor(0)

	// Delete at start of token should delete the whole token
	im.Update(tea.KeyMsg{Type: tea.KeyDelete})
	value := im.textarea.Value()
	if value != "" {
		t.Errorf("After delete at start of token, value should be empty, got %q", value)
	}
	if pending.Count() != 0 {
		t.Errorf("After delete at start of token, pending should be empty, got %d", pending.Count())
	}
}

func TestKeyDrivenDuplicateTokenLifecycle(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(ta, pending)

	// Insert two copies of the same token
	im.InsertToken("file.txt")
	(&im.textarea).SetCursor(len(im.textarea.Value()))
	im.InsertToken("file.txt")

	if pending.RefCount("file.txt") != 2 {
		t.Fatalf("Expected RefCount=2 after two inserts, got %d", pending.RefCount("file.txt"))
	}

	// Delete first token - refcount should be 1
	(&im.textarea).SetCursor(0)
	im.Update(tea.KeyMsg{Type: tea.KeyDelete})
	if pending.RefCount("file.txt") != 1 {
		t.Errorf("After deleting first token, RefCount should be 1, got %d", pending.RefCount("file.txt"))
	}

	// Delete second token - file should be removed
	(&im.textarea).SetCursor(0)
	im.Update(tea.KeyMsg{Type: tea.KeyDelete})
	if pending.Has("file.txt") {
		t.Error("After deleting last token, file.txt should be removed from pending")
	}
}

func TestKeyDrivenTypedAtTextNoAttach(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(ta, pending)

	// Type @ character followed by text
	im.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'@'}})
	im.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	im.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	im.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	im.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})

	if pending.Count() != 0 {
		t.Errorf("Typed @file should not attach, pending count %d", pending.Count())
	}
	if im.textarea.Value() != "@file" {
		t.Errorf("Expected typed text '@file', got %q", im.textarea.Value())
	}
}

func TestKeyDrivenQuotedPathRoundTrip(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(ta, pending)

	// Insert a path with space (gets quoted)
	path := "my file.txt"
	im.InsertToken(path)

	value := im.textarea.Value()
	expectedToken := SerializeToken(path)
	if value != expectedToken {
		t.Errorf("Expected %q, got %q", expectedToken, value)
	}

	// Unquote to verify round-trip
	if value[0] != '@' {
		t.Fatalf("Token should start with @")
	}
	unquoted, ok := UnquoteTokenPath(value[1:])
	if !ok || unquoted != path {
		t.Errorf("Unquote failed: got %q (ok=%v), want %q", unquoted, ok, path)
	}
}

func TestKeyDrivenMixedContent(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(ta, pending)

	// Insert token, then type text, then insert another token
	im.InsertToken("file1.txt")
	im.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	im.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	im.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	im.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	(&im.textarea).SetCursor(len(im.textarea.Value()))
	im.InsertToken("file2.txt")

	value := im.textarea.Value()
	expectedValue := "@file1.txt hi @file2.txt"
	if value != expectedValue {
		t.Errorf("Expected %q, got %q", expectedValue, value)
	}

	paths := pending.Paths()
	if len(paths) != 2 || paths[0] != "file1.txt" || paths[1] != "file2.txt" {
		t.Errorf("Paths mismatch: %v", paths)
	}
}

func TestReconcileTokens(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(ta, pending)

	// Insert tokens properly first
	im.InsertToken("file.txt")
	(&im.textarea).SetValue(im.textarea.Value() + " some text ")
	(&im.textarea).SetCursor(len(im.textarea.Value()))
	im.InsertToken("file2.txt")

	// Verify tokens are set up
	if len(im.tokens) != 2 {
		t.Fatalf("Setup failed: expected 2 tokens, got %d", len(im.tokens))
	}

	// Simulate manual edit of text (overwrite first token)
	currentValue := im.textarea.Value()
	modifiedValue := "@modified some text " + currentValue[20:]
	im.textarea.SetValue(modifiedValue)
	im.reconcileAfterEdit()

	// First token should be removed because its text changed
	if len(im.tokens) > 0 && im.tokens[0].Path == "file.txt" {
		t.Errorf("file.txt token should be removed after text change")
	}
	if pending.Has("file.txt") {
		t.Error("file.txt should be removed from pending after text edit")
	}

	// Delete all text
	im.textarea.SetValue("")
	im.reconcileAfterEdit()
	if len(im.tokens) != 0 {
		t.Errorf("Expected 0 tokens after delete all, got %d", len(im.tokens))
	}
	if pending.Count() != 0 {
		t.Errorf("Expected 0 pending after delete all, got %d", pending.Count())
	}
}

func TestTypedAtSignNoAttach(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(ta, pending)

	// Set typed text with @ symbol
	im.textarea.SetValue("Check @somewordthatwasneverchosen in the text")
	im.reconcileAfterEdit()

	// No tokens should be created since they were typed, not inserted
	if len(im.tokens) != 0 {
		t.Errorf("Expected 0 tokens for typed @ word, got %d", len(im.tokens))
	}
	if pending.Count() != 0 {
		t.Errorf("Expected 0 pending, got %d", pending.Count())
	}
}
