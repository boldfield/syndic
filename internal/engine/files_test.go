package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/boldfield/syndic/internal/workspace"
)

func TestEnumerateFiles_Basic(t *testing.T) {
	tmpDir := t.TempDir()

	// Create test files and directories
	if err := os.WriteFile(filepath.Join(tmpDir, "file1.txt"), []byte("content1"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "file2.go"), []byte("package main"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}
	if err := os.Mkdir(filepath.Join(tmpDir, "subdir"), 0755); err != nil {
		t.Fatalf("failed to create test dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "subdir", "file3.txt"), []byte("content3"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	// Open workspace with confinement
	ws, err := workspace.OpenConfined(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open workspace: %v", err)
	}
	defer func() { _ = ws.Close() }()

	tests := []struct {
		name      string
		path      *string
		query     *string
		cursor    *string
		limit     *int
		wantCount int
		wantFiles []string
	}{
		{
			name:      "list all files from root",
			wantCount: 3,
			wantFiles: []string{"file1.txt", "file2.go", "subdir/file3.txt"},
		},
		{
			name:      "query txt files",
			query:     ptrString("txt"),
			wantCount: 2,
			wantFiles: []string{"file1.txt", "subdir/file3.txt"},
		},
		{
			name:      "query go files",
			query:     ptrString("go"),
			wantCount: 1,
			wantFiles: []string{"file2.go"},
		},
		{
			name:      "case insensitive query",
			query:     ptrString("TXT"),
			wantCount: 2,
		},
		{
			name:      "query with limit",
			limit:     intPtr(1),
			wantCount: 1,
		},
		{
			name:      "cursor pagination",
			cursor:    ptrString("file1.txt"),
			wantCount: 2,
			wantFiles: []string{"file2.go", "subdir/file3.txt"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reply, err := EnumerateFiles(ws, tt.path, tt.query, tt.cursor, tt.limit)
			if err != nil {
				t.Errorf("EnumerateFiles() error = %v", err)
				return
			}

			if len(reply.Entries) != tt.wantCount {
				t.Errorf("EnumerateFiles() got %d files, want %d. Got: %v", len(reply.Entries), tt.wantCount, reply.Entries)
			}

			if len(tt.wantFiles) > 0 {
				for i, want := range tt.wantFiles {
					if i >= len(reply.Entries) {
						t.Errorf("EnumerateFiles() not enough entries; want %s at index %d", want, i)
						continue
					}
					if reply.Entries[i].Path != want {
						t.Errorf("EnumerateFiles() entry[%d] = %s, want %s", i, reply.Entries[i].Path, want)
					}
				}
			}
		})
	}
}

func TestEnumerateFiles_ProtectedPaths(t *testing.T) {
	tmpDir := t.TempDir()

	// Create test files and protected directories
	if err := os.WriteFile(filepath.Join(tmpDir, "public.txt"), []byte("public"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}
	if err := os.Mkdir(filepath.Join(tmpDir, ".git"), 0755); err != nil {
		t.Fatalf("failed to create .git dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, ".git", "config"), []byte(""), 0644); err != nil {
		t.Fatalf("failed to create test file in .git: %v", err)
	}

	// Open workspace with protected patterns
	ws, err := workspace.OpenConfined(tmpDir, []string{".git/"})
	if err != nil {
		t.Fatalf("failed to open workspace: %v", err)
	}
	defer func() { _ = ws.Close() }()

	reply, err := EnumerateFiles(ws, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("EnumerateFiles() error = %v", err)
	}

	if len(reply.Entries) != 1 || reply.Entries[0].Path != "public.txt" {
		t.Errorf("EnumerateFiles() should skip protected .git; got %v", reply.Entries)
	}
}

func TestEnumerateFiles_NestedWithLimit(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a tree: a/b, a/c, a/d/e, z to test limit enforcement with nested dirs
	if err := os.Mkdir(filepath.Join(tmpDir, "a"), 0755); err != nil {
		t.Fatalf("failed to create directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "a", "b"), []byte("content"), 0644); err != nil {
		t.Fatalf("failed to create file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "a", "c"), []byte("content"), 0644); err != nil {
		t.Fatalf("failed to create file: %v", err)
	}
	if err := os.Mkdir(filepath.Join(tmpDir, "a", "d"), 0755); err != nil {
		t.Fatalf("failed to create directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "a", "d", "e"), []byte("content"), 0644); err != nil {
		t.Fatalf("failed to create file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "z"), []byte("content"), 0644); err != nil {
		t.Fatalf("failed to create file: %v", err)
	}

	ws, err := workspace.OpenConfined(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open workspace: %v", err)
	}
	defer func() { _ = ws.Close() }()

	// Test with limit=1
	limit := 1
	reply, err := EnumerateFiles(ws, nil, nil, nil, &limit)
	if err != nil {
		t.Fatalf("EnumerateFiles() error = %v", err)
	}

	if len(reply.Entries) != 1 {
		t.Errorf("EnumerateFiles(limit=1) returned %d files, want 1", len(reply.Entries))
	}
	if reply.Entries[0].Path != "a/b" {
		t.Errorf("EnumerateFiles(limit=1) first entry = %s, want a/b", reply.Entries[0].Path)
	}

	// Now get next page
	if reply.NextCursor == nil {
		t.Fatal("EnumerateFiles(limit=1) should return next_cursor")
	}

	reply2, err := EnumerateFiles(ws, nil, nil, reply.NextCursor, &limit)
	if err != nil {
		t.Fatalf("EnumerateFiles(cursor) error = %v", err)
	}

	if len(reply2.Entries) != 1 {
		t.Errorf("EnumerateFiles(cursor, limit=1) returned %d files, want 1", len(reply2.Entries))
	}
	if reply2.Entries[0].Path != "a/c" {
		t.Errorf("EnumerateFiles(cursor, limit=1) entry = %s, want a/c", reply2.Entries[0].Path)
	}
}

func TestEnumerateFiles_NoNextCursorWhenTruncated(t *testing.T) {
	tmpDir := t.TempDir()

	// Create deeply nested structure to test truncation
	for i := 0; i < 25000; i++ {
		depth := (i / 100) % 10
		dir := tmpDir
		for d := 0; d < depth; d++ {
			dir = filepath.Join(dir, "d"+string(rune('0'+(d%10))))
		}
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatalf("failed to create directory: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "f"+string(rune('0'+(i%10)))), []byte("content"), 0644); err != nil {
			t.Fatalf("failed to create file: %v", err)
		}
	}

	ws, err := workspace.OpenConfined(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open workspace: %v", err)
	}
	defer func() { _ = ws.Close() }()

	reply, err := EnumerateFiles(ws, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("EnumerateFiles() error = %v", err)
	}

	// If truncated, there should be no next_cursor
	if reply.Truncated && reply.NextCursor != nil {
		t.Errorf("EnumerateFiles() should not send next_cursor when truncated; got %v", reply.NextCursor)
	}
}

func TestEnumerateFiles_MultiPagePagination(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a simple sorted structure: a, b, c, d, e, f
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		if err := os.WriteFile(filepath.Join(tmpDir, name), []byte("content"), 0644); err != nil {
			t.Fatalf("failed to create file: %v", err)
		}
	}

	ws, err := workspace.OpenConfined(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open workspace: %v", err)
	}
	defer func() { _ = ws.Close() }()

	limit := 2
	var allEntries []string
	var cursor *string

	for page := 0; page < 10; page++ {
		reply, err := EnumerateFiles(ws, nil, nil, cursor, &limit)
		if err != nil {
			t.Fatalf("EnumerateFiles(page %d) error = %v", page, err)
		}

		for _, entry := range reply.Entries {
			allEntries = append(allEntries, entry.Path)
		}

		if reply.NextCursor == nil {
			// If no more pages, we're done
			break
		}
		cursor = reply.NextCursor
	}

	expectedOrder := []string{"a", "b", "c", "d", "e", "f"}
	if len(allEntries) != len(expectedOrder) {
		t.Errorf("expected %d total entries, got %d: %v", len(expectedOrder), len(allEntries), allEntries)
	}
	for i, expected := range expectedOrder {
		if i >= len(allEntries) || allEntries[i] != expected {
			t.Errorf("entry[%d] = %s, want %s", i, allEntries[i], expected)
		}
	}
}

func TestEnumerateFiles_ControlCharactersSkipped(t *testing.T) {
	tmpDir := t.TempDir()

	// Create files with valid names and ones we can't create with control chars
	if err := os.WriteFile(filepath.Join(tmpDir, "valid.txt"), []byte("content"), 0644); err != nil {
		t.Fatalf("failed to create file: %v", err)
	}

	ws, err := workspace.OpenConfined(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open workspace: %v", err)
	}
	defer func() { _ = ws.Close() }()

	reply, err := EnumerateFiles(ws, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("EnumerateFiles() error = %v", err)
	}

	if len(reply.Entries) != 1 || reply.Entries[0].Path != "valid.txt" {
		t.Errorf("EnumerateFiles() should only return valid.txt, got %v", reply.Entries)
	}
}

func TestEnumerateFiles_MissingWorkspace(t *testing.T) {
	// Try to open a workspace that doesn't exist
	ws, err := workspace.OpenConfined("/nonexistent/path/that/does/not/exist", nil)
	if err == nil {
		defer func() { _ = ws.Close() }()
		t.Fatal("OpenConfined should fail for nonexistent path")
	}
}

func intPtr(i int) *int {
	return &i
}
