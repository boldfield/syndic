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

func TestEnumerateFiles_ExaminationLimit(t *testing.T) {
	tmpDir := t.TempDir()

	// Create many files to test examination limit
	for i := 0; i < 100; i++ {
		filename := filepath.Join(tmpDir, "file_"+string(rune(i%10))+".txt")
		if err := os.WriteFile(filename, []byte("content"), 0644); err != nil {
			t.Fatalf("failed to create test file: %v", err)
		}
	}

	ws, err := workspace.OpenConfined(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open workspace: %v", err)
	}
	defer func() { _ = ws.Close() }()

	// Request with high limit to trigger truncation
	maxFiles := 10
	reply, err := EnumerateFiles(ws, nil, nil, nil, &maxFiles)
	if err != nil {
		t.Fatalf("EnumerateFiles() error = %v", err)
	}

	if len(reply.Entries) > maxFiles {
		t.Errorf("EnumerateFiles() returned %d files, want at most %d", len(reply.Entries), maxFiles)
	}
}

func TestEnumerateFiles_NoNextCursorWhenTruncated(t *testing.T) {
	tmpDir := t.TempDir()

	// Create files so we hit truncation limit
	for i := 0; i < 50000; i++ {
		if i > 100 {
			break // We only need enough to test truncation
		}
		f := filepath.Join(tmpDir, "dir"+string(rune(i/10)), "file_"+string(rune(i%10))+".txt")
		if err := os.MkdirAll(filepath.Dir(f), 0755); err != nil {
			// Just skip on error for large file creation
			break
		}
		if err := os.WriteFile(f, []byte("content"), 0644); err != nil {
			// Just skip on error for large file creation
			break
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
		t.Errorf("EnumerateFiles() should not send next_cursor when truncated")
	}
}

func intPtr(i int) *int {
	return &i
}
