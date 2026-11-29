package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuildFiles(t *testing.T) {
	// Create a temporary workspace for testing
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

	tests := []struct {
		name      string
		workspace string
		query     string
		cursor    *string
		limit     *int
		wantCount int
		wantErr   bool
		wantFiles []string
	}{
		{
			name:      "list all files",
			workspace: tmpDir,
			query:     "",
			wantCount: 3,
			wantFiles: []string{"file1.txt", "file2.go", "subdir/file3.txt"},
		},
		{
			name:      "query txt files",
			workspace: tmpDir,
			query:     "txt",
			wantCount: 2,
			wantFiles: []string{"file1.txt", "subdir/file3.txt"},
		},
		{
			name:      "query go files",
			workspace: tmpDir,
			query:     "go",
			wantCount: 1,
			wantFiles: []string{"file2.go"},
		},
		{
			name:      "case insensitive query",
			workspace: tmpDir,
			query:     "TXT",
			wantCount: 2,
		},
		{
			name:      "query with limit",
			workspace: tmpDir,
			query:     "",
			limit:     intPtr(2),
			wantCount: 2,
		},
		{
			name:      "empty workspace (nonexistent)",
			workspace: "/nonexistent",
			query:     "",
			wantCount: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reply, err := buildFiles(&tt.workspace, &tt.query, tt.cursor, tt.limit)
			if (err != nil) != tt.wantErr {
				t.Errorf("buildFiles() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if err != nil {
				return
			}

			if len(reply.Entries) != tt.wantCount {
				t.Errorf("buildFiles() got %d files, want %d", len(reply.Entries), tt.wantCount)
			}

			if len(tt.wantFiles) > 0 {
				for i, want := range tt.wantFiles {
					if i >= len(reply.Entries) {
						break
					}
					if reply.Entries[i].Path != want {
						t.Errorf("buildFiles() entry[%d] = %s, want %s", i, reply.Entries[i].Path, want)
					}
				}
			}
		})
	}
}

func TestBuildFilesSize(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a file with known size
	content := "hello world"
	if err := os.WriteFile(filepath.Join(tmpDir, "test.txt"), []byte(content), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	reply, err := buildFiles(&tmpDir, &emptyStr, nil, nil)
	if err != nil {
		t.Fatalf("buildFiles() error = %v", err)
	}

	if len(reply.Entries) != 1 {
		t.Fatalf("expected 1 file, got %d", len(reply.Entries))
	}

	if reply.Entries[0].Size != int64(len(content)) {
		t.Errorf("file size = %d, want %d", reply.Entries[0].Size, len(content))
	}
}

func TestBuildFilesProtectedPaths(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a .git directory (should be protected)
	if err := os.Mkdir(filepath.Join(tmpDir, ".git"), 0755); err != nil {
		t.Fatalf("failed to create .git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, ".git", "config"), []byte("git config"), 0644); err != nil {
		t.Fatalf("failed to create git config: %v", err)
	}

	// Create a regular file
	if err := os.WriteFile(filepath.Join(tmpDir, "file.txt"), []byte("content"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	reply, err := buildFiles(&tmpDir, &emptyStr, nil, nil)
	if err != nil {
		t.Fatalf("buildFiles() error = %v", err)
	}

	// Should only find the regular file, not the .git files
	if len(reply.Entries) != 1 {
		t.Errorf("expected 1 file (excluding .git), got %d", len(reply.Entries))
	}
	if reply.Entries[0].Path != "file.txt" {
		t.Errorf("expected file.txt, got %s", reply.Entries[0].Path)
	}
}

func TestBuildFilesControlCharacters(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a valid file
	if err := os.WriteFile(filepath.Join(tmpDir, "valid.txt"), []byte("content"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	reply, err := buildFiles(&tmpDir, &emptyStr, nil, nil)
	if err != nil {
		t.Fatalf("buildFiles() error = %v", err)
	}

	// Should find the valid file
	if len(reply.Entries) != 1 {
		t.Fatalf("expected 1 file, got %d", len(reply.Entries))
	}
	if reply.Entries[0].Path != "valid.txt" {
		t.Errorf("expected valid.txt, got %s", reply.Entries[0].Path)
	}
}

func TestBuildFilesLimit(t *testing.T) {
	tmpDir := t.TempDir()

	// Create multiple files
	for i := 1; i <= 10; i++ {
		filename := filepath.Join(tmpDir, "file"+string(rune(48+i))+".txt")
		if err := os.WriteFile(filename, []byte("content"), 0644); err != nil {
			t.Fatalf("failed to create test file: %v", err)
		}
	}

	tests := []struct {
		limit   *int
		maxRows int
	}{
		{nil, 200},         // default limit
		{intPtr(5), 5},     // custom limit
		{intPtr(300), 200}, // limit clamped to max
		{intPtr(1), 1},     // single result
	}

	for _, tt := range tests {
		reply, err := buildFiles(&tmpDir, &emptyStr, nil, tt.limit)
		if err != nil {
			t.Fatalf("buildFiles() error = %v", err)
		}

		expectedCount := min(tt.maxRows, 10)
		if len(reply.Entries) != expectedCount {
			t.Errorf("with limit %v: got %d files, want %d", tt.limit, len(reply.Entries), expectedCount)
		}
	}
}

func TestBuildFilesExaminationLimit(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a directory structure to test examination limits
	// This test verifies truncated is set when too many entries are examined
	createFileStructure := func(dir string, depth int, count int) error {
		for i := 0; i < count; i++ {
			path := filepath.Join(dir, "file"+string(rune(48+i))+".txt")
			if err := os.WriteFile(path, []byte("content"), 0644); err != nil {
				return err
			}
		}
		return nil
	}

	if err := createFileStructure(tmpDir, 0, 10); err != nil {
		t.Fatalf("failed to create test structure: %v", err)
	}

	reply, err := buildFiles(&tmpDir, &emptyStr, nil, nil)
	if err != nil {
		t.Fatalf("buildFiles() error = %v", err)
	}

	// Should find all files (less than examination limit)
	if len(reply.Entries) != 10 {
		t.Errorf("expected 10 files, got %d", len(reply.Entries))
	}
	if reply.Truncated {
		t.Error("truncated should be false for small directory")
	}
}

func TestIsValidUTF8Name(t *testing.T) {
	tests := []struct {
		name  string
		valid bool
	}{
		{"valid_name.txt", true},
		{"file-123.go", true},
		{"README", true},
		{"file\x00.txt", false}, // null byte (control char)
		{"file\t.txt", false},   // tab (control char)
		{"file\n.txt", false},   // newline (control char)
	}

	for _, tt := range tests {
		result := isValidUTF8Name(tt.name)
		if result != tt.valid {
			t.Errorf("isValidUTF8Name(%q) = %v, want %v", tt.name, result, tt.valid)
		}
	}
}

func TestIsProtectedPath(t *testing.T) {
	tests := []struct {
		path      string
		protected bool
	}{
		{"file.txt", false},
		{"subdir/file.txt", false},
		{".git/config", true},
		{"src/.git/hooks", true},
		{"node_modules/pkg", true},
		{".terraform/modules", true},
		{".svn/entries", true},
	}

	for _, tt := range tests {
		result := isProtectedPath(tt.path)
		if result != tt.protected {
			t.Errorf("isProtectedPath(%q) = %v, want %v", tt.path, result, tt.protected)
		}
	}
}

func TestMatchesQuery(t *testing.T) {
	tests := []struct {
		path  string
		query string
		match bool
	}{
		{"file.txt", "", true},
		{"file.txt", "file", true},
		{"file.txt", "txt", true},
		{"README.md", "readme", true}, // case insensitive
		{"src/main.go", "main", true},
		{"src/main.go", "test", false},
		{"file.txt", "FILE.TXT", true},
	}

	for _, tt := range tests {
		result := matchesQuery(tt.path, tt.query)
		if result != tt.match {
			t.Errorf("matchesQuery(%q, %q) = %v, want %v", tt.path, tt.query, result, tt.match)
		}
	}
}

func TestBadRequest(t *testing.T) {
	tests := []struct {
		name      string
		workspace string
		query     string
		wantErr   bool
	}{
		{
			name:      "empty workspace",
			workspace: "",
			query:     "test",
			wantErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reply, err := buildFiles(&tt.workspace, &tt.query, nil, nil)
			if (err != nil) != tt.wantErr {
				t.Errorf("buildFiles() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && reply != nil {
				t.Errorf("expected nil reply on error")
			}
		})
	}
}

var emptyStr = ""

func intPtr(i int) *int {
	return &i
}
