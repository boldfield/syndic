package tui

import (
	"testing"
)

func TestSerializeToken(t *testing.T) {
	tests := []struct {
		path     string
		expected string
	}{
		{"file.txt", "@file.txt"},
		{"path/to/file.txt", "@path/to/file.txt"},
		{"file_name-123.txt", "@file_name-123.txt"},
		{"path with space.txt", `@"path with space.txt"`},
		{`path"with"quotes.txt`, `@"path\"with\"quotes.txt"`},
		{`path\with\backslash.txt`, `@"path\\with\\backslash.txt"`},
		{`path"and\backslash.txt`, `@"path\"and\\backslash.txt"`},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			got := SerializeToken(tt.path)
			if got != tt.expected {
				t.Errorf("SerializeToken(%q) = %q, want %q", tt.path, got, tt.expected)
			}
		})
	}
}

func TestIsSimplePath(t *testing.T) {
	tests := []struct {
		path     string
		expected bool
	}{
		{"file.txt", true},
		{"path/to/file.txt", true},
		{"file_name-123.txt", true},
		{"file", true},
		{"", true},
		{"path with space.txt", false},
		{`path"with"quotes.txt`, false},
		{`path\with\backslash.txt`, false},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			got := isSimplePath(tt.path)
			if got != tt.expected {
				t.Errorf("isSimplePath(%q) = %v, want %v", tt.path, got, tt.expected)
			}
		})
	}
}

func TestUnquoteTokenPath(t *testing.T) {
	tests := []struct {
		quoted   string
		expected string
		ok       bool
	}{
		{`"file.txt"`, "file.txt", true},
		{`"path with space.txt"`, "path with space.txt", true},
		{`"path\"with\"quotes.txt"`, `path"with"quotes.txt`, true},
		{`"path\\with\\backslash.txt"`, `path\with\backslash.txt`, true},
		{`"path\"and\\backslash.txt"`, `path"and\backslash.txt`, true},
		{`file.txt`, "", false},
		{`"unclosed`, "", false},
		{`unclosed"`, "", false},
	}

	for _, tt := range tests {
		t.Run(tt.quoted, func(t *testing.T) {
			got, ok := UnquoteTokenPath(tt.quoted)
			if ok != tt.ok || (ok && got != tt.expected) {
				t.Errorf("UnquoteTokenPath(%q) = %q, %v, want %q, %v", tt.quoted, got, ok, tt.expected, tt.ok)
			}
		})
	}
}

func TestPendingAttachments(t *testing.T) {
	t.Run("add and has", func(t *testing.T) {
		pa := NewPendingAttachments()
		if pa.Has("file.txt") {
			t.Error("Has should return false for new attachment set")
		}
		pa.Add("file.txt")
		if !pa.Has("file.txt") {
			t.Error("Has should return true after Add")
		}
	})

	t.Run("remove", func(t *testing.T) {
		pa := NewPendingAttachments()
		pa.Add("file.txt")
		pa.Remove("file.txt")
		if pa.Has("file.txt") {
			t.Error("Has should return false after Remove")
		}
	})

	t.Run("paths returns sorted list", func(t *testing.T) {
		pa := NewPendingAttachments()
		pa.Add("zebra.txt")
		pa.Add("apple.txt")
		pa.Add("banana.txt")
		paths := pa.Paths()
		expected := []string{"apple.txt", "banana.txt", "zebra.txt"}
		if len(paths) != len(expected) {
			t.Fatalf("Paths length mismatch: got %v, want %v", paths, expected)
		}
		for i, p := range paths {
			if p != expected[i] {
				t.Errorf("Paths[%d] = %q, want %q", i, p, expected[i])
			}
		}
	})

	t.Run("count and ref count", func(t *testing.T) {
		pa := NewPendingAttachments()
		if pa.Count() != 0 {
			t.Error("Count should be 0 for new attachment set")
		}
		pa.Add("file1.txt")
		if pa.Count() != 1 {
			t.Error("Count should be 1 after one Add")
		}
		if pa.RefCount("file1.txt") != 1 {
			t.Error("RefCount should be 1 after one Add")
		}
		pa.Add("file2.txt")
		if pa.Count() != 2 {
			t.Error("Count should be 2 after two Adds")
		}
		pa.Add("file1.txt")
		if pa.Count() != 2 {
			t.Error("Count should be 2 after adding duplicate")
		}
		if pa.RefCount("file1.txt") != 2 {
			t.Error("RefCount should be 2 after adding duplicate")
		}
	})

	t.Run("clear", func(t *testing.T) {
		pa := NewPendingAttachments()
		pa.Add("file1.txt")
		pa.Add("file2.txt")
		pa.Clear()
		if pa.Count() != 0 {
			t.Error("Count should be 0 after Clear")
		}
	})

	t.Run("duplicate remove", func(t *testing.T) {
		pa := NewPendingAttachments()
		pa.Add("file.txt")
		pa.Add("file.txt")
		if pa.RefCount("file.txt") != 2 {
			t.Errorf("RefCount should be 2 after two Adds, got %d", pa.RefCount("file.txt"))
		}
		pa.Remove("file.txt")
		if pa.RefCount("file.txt") != 1 {
			t.Errorf("RefCount should be 1 after first Remove, got %d", pa.RefCount("file.txt"))
		}
		if !pa.Has("file.txt") {
			t.Error("Has should return true while ref count > 0")
		}
		pa.Remove("file.txt")
		if pa.Has("file.txt") {
			t.Error("Has should return false after last Remove")
		}
	})
}
