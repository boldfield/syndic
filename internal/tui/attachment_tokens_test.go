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

	t.Run("count", func(t *testing.T) {
		pa := NewPendingAttachments()
		if pa.Count() != 0 {
			t.Error("Count should be 0 for new attachment set")
		}
		pa.Add("file1.txt")
		if pa.Count() != 1 {
			t.Error("Count should be 1 after one Add")
		}
		pa.Add("file2.txt")
		if pa.Count() != 2 {
			t.Error("Count should be 2 after two Adds")
		}
		pa.Add("file1.txt")
		if pa.Count() != 2 {
			t.Error("Count should be 2 after adding duplicate")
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
}

func TestExtractTokenPaths(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		pending  *PendingAttachments
		expected []string
	}{
		{
			name: "single simple token",
			text: "Here is @file.txt",
			pending: func() *PendingAttachments {
				pa := NewPendingAttachments()
				pa.Add("file.txt")
				return pa
			}(),
			expected: []string{"file.txt"},
		},
		{
			name: "multiple tokens",
			text: "Files: @file1.txt and @file2.txt",
			pending: func() *PendingAttachments {
				pa := NewPendingAttachments()
				pa.Add("file1.txt")
				pa.Add("file2.txt")
				return pa
			}(),
			expected: []string{"file1.txt", "file2.txt"},
		},
		{
			name: "quoted token with space",
			text: `Attachment: @"my file.txt"`,
			pending: func() *PendingAttachments {
				pa := NewPendingAttachments()
				pa.Add("my file.txt")
				return pa
			}(),
			expected: []string{"my file.txt"},
		},
		{
			name: "typed @ word not in pending",
			text: "Some @notadded file.txt",
			pending: func() *PendingAttachments {
				pa := NewPendingAttachments()
				pa.Add("file.txt")
				return pa
			}(),
			expected: []string{},
		},
		{
			name: "duplicate tokens",
			text: "@file.txt some text @file.txt",
			pending: func() *PendingAttachments {
				pa := NewPendingAttachments()
				pa.Add("file.txt")
				return pa
			}(),
			expected: []string{"file.txt"},
		},
		{
			name: "empty text",
			text: "",
			pending: func() *PendingAttachments {
				return NewPendingAttachments()
			}(),
			expected: []string{},
		},
		{
			name: "quoted token with escaped quotes",
			text: `Attachment: @"file\"with\"quotes.txt"`,
			pending: func() *PendingAttachments {
				pa := NewPendingAttachments()
				pa.Add(`file"with"quotes.txt`)
				return pa
			}(),
			expected: []string{`file"with"quotes.txt`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractTokenPaths(tt.text, tt.pending)
			if len(got) != len(tt.expected) {
				t.Fatalf("ExtractTokenPaths length mismatch: got %v, want %v", got, tt.expected)
			}
			for i, p := range got {
				if p != tt.expected[i] {
					t.Errorf("ExtractTokenPaths[%d] = %q, want %q", i, p, tt.expected[i])
				}
			}
		})
	}
}
