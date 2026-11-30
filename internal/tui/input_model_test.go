package tui

import (
	"testing"

	"github.com/charmbracelet/bubbles/textarea"
)

func TestInsertToken(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(&ta, pending)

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
	im := NewInputModel(&ta, pending)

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

	// Simulate deleting one token (delete the first @file.txt)
	im.tokens = []TokenPos{
		{Start: 0, End: 8, Path: "file.txt"},
		{Start: 8, End: 16, Path: "file.txt"},
	}

	// Remove the first token
	if len(im.tokens) > 0 {
		deleted := im.tokens[0]
		pending.Remove(deleted.Path)
		im.tokens = im.tokens[1:]
	}

	if pending.RefCount("file.txt") != 1 {
		t.Errorf("Expected RefCount=1 after first deletion, got %d", pending.RefCount("file.txt"))
	}
	if !pending.Has("file.txt") {
		t.Error("file.txt should still be in pending with one ref")
	}

	// Remove the last token
	if len(im.tokens) > 0 {
		deleted := im.tokens[0]
		pending.Remove(deleted.Path)
		im.tokens = im.tokens[1:]
	}

	if pending.Has("file.txt") {
		t.Error("file.txt should be removed from pending after last token deleted")
	}
}

func TestReconcileTokens(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(&ta, pending)

	// Insert tokens properly first
	im.InsertToken("file.txt")
	ta.SetValue(ta.Value() + " some text ")
	ta.SetCursor(len(ta.Value()))
	im.InsertToken("file2.txt")

	// Verify tokens are set up
	if len(im.tokens) != 2 {
		t.Fatalf("Setup failed: expected 2 tokens, got %d", len(im.tokens))
	}

	// Simulate manual edit of text (overwrite first token)
	currentValue := im.textarea.Value()
	modifiedValue := "@modified some text " + currentValue[20:]
	im.textarea.SetValue(modifiedValue)
	im.ReconcileTokens()

	// First token should be removed because its text changed
	if len(im.tokens) > 0 && im.tokens[0].Path == "file.txt" {
		t.Errorf("file.txt token should be removed after text change")
	}
	if pending.Has("file.txt") {
		t.Error("file.txt should be removed from pending after text edit")
	}

	// Delete all text
	im.textarea.SetValue("")
	im.ReconcileTokens()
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
	im := NewInputModel(&ta, pending)

	// Set typed text with @ symbol
	im.textarea.SetValue("Check @somewordthatwasneverchosen in the text")
	im.ReconcileTokens()

	// No tokens should be created since they were typed, not inserted
	if len(im.tokens) != 0 {
		t.Errorf("Expected 0 tokens for typed @ word, got %d", len(im.tokens))
	}
	if pending.Count() != 0 {
		t.Errorf("Expected 0 pending, got %d", pending.Count())
	}
}

func TestModelInputValueAndPaths(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(&ta, pending)

	// Insert tokens and add regular text
	im.InsertToken("file.txt")
	ta.SetValue(ta.Value() + " some text ")
	ta.SetCursor(len(ta.Value()))
	im.InsertToken("file2.txt")

	value := im.textarea.Value()
	paths := pending.Paths()

	expectedValue := "@file.txt some text @file2.txt"
	if value != expectedValue {
		t.Errorf("Expected %q, got %q", expectedValue, value)
	}

	if len(paths) != 2 {
		t.Fatalf("Expected 2 paths, got %d", len(paths))
	}
	if paths[0] != "file.txt" || paths[1] != "file2.txt" {
		t.Errorf("Paths mismatch: %v", paths)
	}
}

func TestQuotedPathRoundTrip(t *testing.T) {
	ta := textarea.New()
	ta.Focus()
	pending := NewPendingAttachments()
	im := NewInputModel(&ta, pending)

	// Insert a path with quotes and backslashes
	path := `file"with"and\backslash.txt`
	im.InsertToken(path)

	value := im.textarea.Value()
	if !pending.Has(path) {
		t.Errorf("Path %q should be in pending", path)
	}

	// Extract the token text to verify quoting
	tokenText := value
	expectedToken := SerializeToken(path)
	if tokenText != expectedToken {
		t.Errorf("Token mismatch: got %q, want %q", tokenText, expectedToken)
	}

	// Unquote should recover the original path
	quoted := tokenText[1:] // skip @
	unquoted, ok := UnquoteTokenPath(quoted)
	if !ok || unquoted != path {
		t.Errorf("Unquote failed: got %q (ok=%v), want %q", unquoted, ok, path)
	}
}
