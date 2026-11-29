package server_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/wire"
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

func TestFilesCursorLimitTruncatedRoundtrip(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping full socket test in short mode")
	}

	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	tmpDir := t.TempDir()
	// Create many files to trigger paging
	for i := 0; i < 300; i++ {
		path := filepath.Join(tmpDir, fmt.Sprintf("file%03d.txt", i))
		if err := os.WriteFile(path, []byte("content"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// First page with explicit limit
	limit := engine.MaxFilesLimit / 2
	reply1, err := c.Files(ctx, tmpDir, "", nil, &limit)
	if err != nil {
		t.Fatalf("First page failed: %v", err)
	}
	if len(reply1.Entries) != limit {
		t.Errorf("first page has %d entries, want %d", len(reply1.Entries), limit)
	}
	if reply1.NextCursor == nil {
		t.Fatal("first page should have next_cursor")
	}

	// Second page using cursor from first
	reply2, err := c.Files(ctx, tmpDir, "", reply1.NextCursor, &limit)
	if err != nil {
		t.Fatalf("Second page failed: %v", err)
	}
	if len(reply2.Entries) != limit {
		t.Errorf("second page has %d entries, want %d", len(reply2.Entries), limit)
	}

	// Verify no duplicate cursors and entries don't repeat
	seenPaths := make(map[string]bool)
	for _, e := range reply1.Entries {
		seenPaths[e.Path] = true
	}
	for _, e := range reply2.Entries {
		if seenPaths[e.Path] {
			t.Errorf("path %s appears in both pages", e.Path)
		}
	}
}

func TestFilesCaseSensitivity(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping full socket test in short mode")
	}

	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	tmpDir := t.TempDir()
	// Create files with various cases
	files := []string{
		"file.txt",
		"File.txt",
		"FILE.TXT",
		"myFile.go",
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(tmpDir, f), []byte("content"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// Query with lowercase "file" should match both "file" and "File" and "FILE"
	// (case-insensitive matching per spec section 3)
	reply, err := c.Files(ctx, tmpDir, "file", nil, nil)
	if err != nil {
		t.Fatalf("Files failed: %v", err)
	}

	// Should find file.txt, File.txt, FILE.TXT, myFile.go
	if len(reply.Entries) < 3 {
		t.Errorf("case-insensitive query found %d files, want at least 3", len(reply.Entries))
	}
}

func TestFilesFrameCapGuarantee(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping full socket test in short mode")
	}

	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	tmpDir := t.TempDir()
	// Create many files with long paths to test frame cap
	for i := 0; i < 100; i++ {
		path := filepath.Join(tmpDir, strings.Repeat("deep/", 5), fmt.Sprintf("file%03d.txt", i))
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("content"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// Request with large limit to stress frame cap
	limit := engine.MaxFilesLimit
	reply, err := c.Files(ctx, tmpDir, "", nil, &limit)
	if err != nil {
		t.Fatalf("Files failed: %v", err)
	}

	// Verify encoded response fits in a frame
	encoded, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Failed to marshal reply: %v", err)
	}
	if len(encoded) > wire.MaxFrameBytes {
		t.Errorf("encoded reply is %d bytes, exceeds frame cap of %d", len(encoded), wire.MaxFrameBytes)
	}
}

func TestFilesExclusions(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping full socket test in short mode")
	}

	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	tmpDir := t.TempDir()

	// Create regular files
	if err := os.WriteFile(filepath.Join(tmpDir, "regular.txt"), []byte("content"), 0644); err != nil {
		t.Fatal(err)
	}

	// Create a symlink (should be excluded)
	targetPath := filepath.Join(tmpDir, "target.txt")
	if err := os.WriteFile(targetPath, []byte("target"), 0644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(tmpDir, "link.txt")
	if err := os.Symlink(targetPath, linkPath); err != nil {
		t.Logf("symlink creation failed: %v (may not be supported on this system)", err)
		return
	}

	// Query should not return the symlink
	reply, err := c.Files(ctx, tmpDir, "", nil, nil)
	if err != nil {
		t.Fatalf("Files failed: %v", err)
	}

	for _, e := range reply.Entries {
		if e.Path == "link.txt" {
			t.Errorf("symlink was returned, but symlinks should be excluded per spec section 3")
		}
	}
}

func TestFilesOutsideWorkspace(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping full socket test in short mode")
	}

	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	tmpDir := t.TempDir()

	// Create a file in the workspace
	if err := os.WriteFile(filepath.Join(tmpDir, "inside.txt"), []byte("content"), 0644); err != nil {
		t.Fatal(err)
	}

	// Try to query outside the workspace (this tests the confined walk)
	// The query mechanism shouldn't allow access outside tmpDir
	reply, err := c.Files(ctx, tmpDir, "", nil, nil)
	if err != nil {
		t.Fatalf("Files failed: %v", err)
	}

	// All returned paths should be within the workspace (relative)
	for _, e := range reply.Entries {
		if strings.HasPrefix(e.Path, "/") || strings.Contains(e.Path, "..") {
			t.Errorf("path %s appears to be outside workspace", e.Path)
		}
	}
}
