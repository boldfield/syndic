package server_test

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFilesRequest(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	// Create a temporary workspace with test files
	tmpDir := t.TempDir()

	// Create some test files
	testFiles := map[string]string{
		"file1.txt":           "content1",
		"file2.txt":           "content2",
		"dir/file3.txt":       "content3",
		"dir/subdir/file4.go": "content4",
	}

	for path, content := range testFiles {
		fullPath := filepath.Join(tmpDir, path)
		dir := filepath.Dir(fullPath)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// Query for files matching a pattern
	reply, err := c.Files(ctx, tmpDir, "file", nil, nil)
	if err != nil {
		t.Fatalf("Files failed: %v", err)
	}

	if reply == nil {
		t.Fatal("files reply is nil")
	}
	if len(reply.Entries) == 0 {
		t.Fatal("files reply has no entries")
	}

	// Verify that all entries are present
	foundPaths := make(map[string]bool)
	for _, entry := range reply.Entries {
		foundPaths[entry.Path] = true
		if entry.Size == 0 {
			t.Errorf("entry %s has size 0", entry.Path)
		}
	}

	expectedCount := len(testFiles)
	if len(foundPaths) != expectedCount {
		t.Errorf("found %d files, want %d", len(foundPaths), expectedCount)
	}
}

func TestFilesMissingWorkspace(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	// Query with a non-existent workspace
	_, err := c.Files(ctx, "/nonexistent/workspace", "query", nil, nil)
	if err == nil {
		t.Fatal("expected error for missing workspace")
	}
}

func TestFilesEmptyQuery(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	// Create a temporary workspace
	tmpDir := t.TempDir()

	// Create a test file
	if err := os.WriteFile(filepath.Join(tmpDir, "test.txt"), []byte("content"), 0644); err != nil {
		t.Fatal(err)
	}

	// Query with empty query string should match all files
	reply, err := c.Files(ctx, tmpDir, "", nil, nil)
	if err != nil {
		t.Fatalf("Files failed: %v", err)
	}

	if len(reply.Entries) == 0 {
		t.Fatal("empty query should match all files")
	}
}
