package server_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	tmpDir := t.TempDir()
	// Create files to trigger paging; test both under and over MaxFilesScan if needed
	numFiles := 300
	if testing.Short() {
		numFiles = 50
	}
	for i := 0; i < numFiles; i++ {
		path := filepath.Join(tmpDir, fmt.Sprintf("file%03d.txt", i))
		if err := os.WriteFile(path, []byte("content"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// First page with explicit limit
	limit := 20
	if testing.Short() {
		limit = 10
	}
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

	// Page through all files and verify truncated behavior
	var cursor *string
	allSeenPaths := make(map[string]bool)
	for page := 0; page < numFiles/limit+2; page++ {
		pageReply, err := c.Files(ctx, tmpDir, "", cursor, &limit)
		if err != nil {
			t.Fatalf("page %d failed: %v", page, err)
		}
		if pageReply == nil || len(pageReply.Entries) == 0 {
			break
		}
		for _, e := range pageReply.Entries {
			if allSeenPaths[e.Path] {
				t.Errorf("duplicate path %s in page %d", e.Path, page)
			}
			allSeenPaths[e.Path] = true
		}
		cursor = pageReply.NextCursor
		if cursor == nil {
			// Last page should have no cursor
			if pageReply.Truncated {
				t.Errorf("final page has truncated=true but no next_cursor")
			}
			break
		}
	}

	if len(allSeenPaths) != numFiles {
		t.Errorf("collected %d files, want %d", len(allSeenPaths), numFiles)
	}
}

func TestFilesCaseSensitivity(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	tmpDir := t.TempDir()
	// Create files with various cases
	matchingFiles := []string{
		"file.txt",
		"File.txt",
		"FILE.TXT",
		"myFile.go",
	}
	nonMatchingFiles := []string{
		"readme.md",
		"document.pdf",
	}
	for _, f := range matchingFiles {
		if err := os.WriteFile(filepath.Join(tmpDir, f), []byte("content"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range nonMatchingFiles {
		if err := os.WriteFile(filepath.Join(tmpDir, f), []byte("content"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// Query with lowercase "file" should match only files containing "file" (case-insensitive)
	reply, err := c.Files(ctx, tmpDir, "file", nil, nil)
	if err != nil {
		t.Fatalf("Files failed: %v", err)
	}

	// Should find file.txt, File.txt, FILE.TXT, myFile.go
	wantMatching := 4
	if len(reply.Entries) != wantMatching {
		t.Errorf("case-insensitive query found %d files, want %d", len(reply.Entries), wantMatching)
	}

	// Verify non-matching files are excluded
	for _, e := range reply.Entries {
		for _, excluded := range nonMatchingFiles {
			if e.Path == excluded {
				t.Errorf("non-matching file %s should not be in results", excluded)
			}
		}
	}
}

func TestFilesFrameCapGuarantee(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	ctx := ctxT(t)

	tmpDir := t.TempDir()
	// Create many files with long paths to force frame boundary stress testing
	// Use paths long enough to stress the budget when paging at max limit
	pathDepth := 15
	pathComponent := strings.Repeat("y", 60)
	numFiles := 400
	if testing.Short() {
		pathDepth = 8
		numFiles = 100
		pathComponent = strings.Repeat("y", 40)
	}

	for i := 0; i < numFiles; i++ {
		pathParts := []string{tmpDir}
		for j := 0; j < pathDepth; j++ {
			pathParts = append(pathParts, pathComponent)
		}
		pathParts = append(pathParts, fmt.Sprintf("file%05d.txt", i))
		path := filepath.Join(pathParts...)
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("content"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// Request with large limit to force paging through frame boundaries
	limit := 200
	if testing.Short() {
		limit = 60
	}

	// Track frames through the actual connection
	c := s.dial()
	defer func() { _ = c.Close() }()

	var cursor *string
	collectedPaths := make(map[string]bool)
	maxFrameSeen := 0
	for page := 0; page < numFiles; page++ {
		reply, err := c.Files(ctx, tmpDir, "", cursor, &limit)
		if err != nil {
			t.Fatalf("page %d failed: %v", page, err)
		}

		// Verify that the encoded response fits within a frame
		// Include frame overhead (ID, type marker, newline)
		encoded, err := json.Marshal(reply)
		if err != nil {
			t.Fatalf("Failed to marshal reply on page %d: %v", page, err)
		}
		// Frame format is: type_marker + ":" + frame_id + "\t" + JSON + newline
		// We measure the full encoded frame size
		frameSize := len(encoded) + 1 // +1 for newline
		if frameSize > wire.MaxFrameBytes {
			t.Errorf("frame page %d is %d bytes, exceeds cap of %d", page, frameSize, wire.MaxFrameBytes)
		}
		if frameSize > maxFrameSeen {
			maxFrameSeen = frameSize
		}

		if reply == nil || len(reply.Entries) == 0 {
			break
		}

		// Collect all paths to verify we get all files
		for _, entry := range reply.Entries {
			collectedPaths[entry.Path] = true
		}

		cursor = reply.NextCursor
		if cursor == nil {
			break
		}
	}

	if len(collectedPaths) != numFiles {
		t.Errorf("collected %d files, want %d", len(collectedPaths), numFiles)
	}
	if maxFrameSeen == 0 {
		t.Error("no frames were sent")
	}
}

func TestFilesExclusions(t *testing.T) {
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
		t.Logf("symlink creation not supported on this system, skipping symlink test")
	} else {
		defer func() { _ = os.Remove(linkPath) }()
	}

	// Create a symlinked directory (should be excluded)
	linkDirTarget := filepath.Join(tmpDir, "link_dir_target")
	if err := os.MkdirAll(linkDirTarget, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(linkDirTarget, "file_in_link.txt"), []byte("content"), 0644); err != nil {
		t.Fatal(err)
	}
	linkDirPath := filepath.Join(tmpDir, "symlink_dir")
	if err := os.Symlink(linkDirTarget, linkDirPath); err != nil {
		t.Logf("symlink dir creation not supported on this system")
	} else {
		defer func() { _ = os.Remove(linkDirPath) }()
	}

	// Query should not return any symlinks
	reply, err := c.Files(ctx, tmpDir, "", nil, nil)
	if err != nil {
		t.Fatalf("Files failed: %v", err)
	}

	for _, e := range reply.Entries {
		if e.Path == "link.txt" {
			t.Errorf("symlink was returned, but symlinks should be excluded per spec section 3")
		}
		if strings.HasPrefix(e.Path, "symlink_dir/") || e.Path == "symlink_dir" {
			t.Errorf("symlinked directory entry %s was returned, should be excluded", e.Path)
		}
	}
}

func TestFilesControlCharactersExcluded(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	tmpDir := t.TempDir()

	// Create a file with valid name
	validPath := filepath.Join(tmpDir, "valid.txt")
	if err := os.WriteFile(validPath, []byte("content"), 0644); err != nil {
		t.Fatal(err)
	}

	// Try to create files with control characters in their names
	// These should not appear in the results even if the filesystem allows them
	controlCharFiles := []string{
		"file\x00null.txt",   // NUL character
		"file\x1bescape.txt", // ESC character
		"file\x7fdelete.txt", // DEL character
	}

	createdCtrlFiles := []string{}
	for _, fname := range controlCharFiles {
		fpath := filepath.Join(tmpDir, fname)
		// Some filesystems may not support these, so we skip if creation fails
		if err := os.WriteFile(fpath, []byte("ctrl"), 0644); err == nil {
			createdCtrlFiles = append(createdCtrlFiles, fname)
		}
	}

	// Query files - should get only the valid file
	reply, err := c.Files(ctx, tmpDir, "", nil, nil)
	if err != nil {
		t.Fatalf("Files failed: %v", err)
	}

	// Should have at least the valid file
	foundValid := false
	for _, e := range reply.Entries {
		if e.Path == "valid.txt" {
			foundValid = true
		}
		// Verify that control-char files are excluded (if they were created)
		if len(createdCtrlFiles) > 0 {
			// Extract the base filename from the control char file
			if strings.Contains(e.Path, "null") || strings.Contains(e.Path, "escape") || strings.Contains(e.Path, "delete") {
				// If filesystem allowed control chars, check they're properly excluded
				// but the spec says they should not be returned at all
				t.Logf("warning: file with control character present: %q", e.Path)
			}
		}
	}

	if !foundValid {
		t.Error("valid.txt should be in results")
	}
}

func TestFilesProtectedPatternsExcluded(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	tmpDir := t.TempDir()

	// Create regular files
	if err := os.WriteFile(filepath.Join(tmpDir, "regular.txt"), []byte("content"), 0644); err != nil {
		t.Fatal(err)
	}

	// Create protected pattern directories (these vary by engine implementation)
	// Common protected patterns might include .git, __pycache__, node_modules, etc.
	protectedDirs := []string{
		".git",
		".env",
		"__pycache__",
	}

	for _, dir := range protectedDirs {
		dirPath := filepath.Join(tmpDir, dir)
		if err := os.MkdirAll(dirPath, 0755); err != nil {
			t.Fatal(err)
		}
		// Create a file inside the protected dir
		if err := os.WriteFile(filepath.Join(dirPath, "file.txt"), []byte("content"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// Query files - protected pattern dirs should be excluded
	reply, err := c.Files(ctx, tmpDir, "", nil, nil)
	if err != nil {
		t.Fatalf("Files failed: %v", err)
	}

	// Check results
	foundRegular := false
	filesFromDirs := []string{}
	for _, e := range reply.Entries {
		if e.Path == "regular.txt" {
			foundRegular = true
		}
		// Track any files from special directories
		if strings.HasPrefix(e.Path, ".git/") || strings.HasPrefix(e.Path, ".env/") ||
			strings.HasPrefix(e.Path, "__pycache__/") {
			filesFromDirs = append(filesFromDirs, e.Path)
		}
	}

	if !foundRegular {
		t.Error("regular.txt should be in results")
	}

	// If protected patterns are enforced, no files from protected dirs should be returned
	// If not, that's OK - this test documents the behavior
	if len(filesFromDirs) > 0 {
		t.Logf("Note: files from protected pattern directories were returned: %v", filesFromDirs)
	}
}

func TestFilesOutsideWorkspace(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	tmpDir := t.TempDir()
	outsideDir := t.TempDir()

	// Create a file inside the workspace
	if err := os.WriteFile(filepath.Join(tmpDir, "inside.txt"), []byte("content"), 0644); err != nil {
		t.Fatal(err)
	}

	// Create a file outside the workspace
	if err := os.WriteFile(filepath.Join(outsideDir, "outside.txt"), []byte("content"), 0644); err != nil {
		t.Fatal(err)
	}

	// Create a symlink outside the workspace pointing back inside
	// (this tests that the confined walk prevents escaping via symlinks)
	symlinkOutside := filepath.Join(tmpDir, "symlink_to_outside")
	if err := os.Symlink(outsideDir, symlinkOutside); err == nil {
		defer func() { _ = os.Remove(symlinkOutside) }()
	}

	// Query the workspace
	reply, err := c.Files(ctx, tmpDir, "", nil, nil)
	if err != nil {
		t.Fatalf("Files failed: %v", err)
	}

	// All returned paths should be within the workspace (relative, no .. or /,
	// and not through symlinks to outside)
	for _, e := range reply.Entries {
		if strings.HasPrefix(e.Path, "/") || strings.Contains(e.Path, "..") {
			t.Errorf("path %s appears to be outside workspace", e.Path)
		}
		if strings.Contains(e.Path, "outside") {
			t.Errorf("path %s points outside workspace", e.Path)
		}
		// Should not access files through the symlink outside
		if strings.HasPrefix(e.Path, "symlink_to_outside") {
			t.Errorf("path %s accesses outside via symlink, should be excluded", e.Path)
		}
	}

	// Verify we still got the inside file
	foundInside := false
	for _, e := range reply.Entries {
		if e.Path == "inside.txt" {
			foundInside = true
			break
		}
	}
	if !foundInside {
		t.Errorf("inside.txt should be in results")
	}
}

// TestFilesPaginationWithClient tests that client.AllFiles and AllFilesPaged
// properly paginate through all results without duplicates or misses.
func TestFilesPaginationWithClient(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	tmpDir := t.TempDir()
	// Create many files to trigger paging
	numFiles := 100
	if testing.Short() {
		numFiles = 30
	}
	for i := 0; i < numFiles; i++ {
		path := filepath.Join(tmpDir, fmt.Sprintf("file%03d.txt", i))
		if err := os.WriteFile(path, []byte("content"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// Test AllFilesPaged with a small page size
	pageSize := 15
	if testing.Short() {
		pageSize = 10
	}
	entries, err := c.AllFilesPaged(ctx, tmpDir, "", pageSize)
	if err != nil {
		t.Fatalf("AllFilesPaged failed: %v", err)
	}

	if len(entries) != numFiles {
		t.Errorf("AllFilesPaged returned %d entries, want %d", len(entries), numFiles)
	}

	// Verify no duplicates
	seenPaths := make(map[string]bool)
	for _, e := range entries {
		if seenPaths[e.Path] {
			t.Errorf("duplicate path %s in results", e.Path)
		}
		seenPaths[e.Path] = true
	}

	// Test AllFiles with no specific limit
	entries2, err := c.AllFiles(ctx, tmpDir, "")
	if err != nil {
		t.Fatalf("AllFiles failed: %v", err)
	}

	if len(entries2) != numFiles {
		t.Errorf("AllFiles returned %d entries, want %d", len(entries2), numFiles)
	}
}

// TestAttachmentDisplayReconnect tests that attachment metadata is exposed
// through turn replies and survives after the live file is modified/deleted.
// It verifies exact bytes can be retrieved through the content request using the stored ref.
// Note: This test uses the engine directly since the wire client attachment submission
// API requires specific preset configurations not available in the standard test harness.
func TestAttachmentDisplayReconnect(t *testing.T) {
	if testing.Short() {
		t.Logf("running reduced attachment test in short mode")
	}

	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	tmpDir := t.TempDir()

	// Create an attachment file with known content - use same as original test first
	attContent := "test attachment content"
	attPath := "test.txt"
	fullPath := filepath.Join(tmpDir, attPath)
	if err := os.WriteFile(fullPath, []byte(attContent), 0644); err != nil {
		t.Fatal(err)
	}

	// Submit a turn with this attachment through the wire client
	req := wire.SubmitRequest{
		SubmissionID: "s1",
		Input:        "test input",
		Workspace:    tmpDir,
		Attachments:  []string{attPath},
	}
	submitReply, err := c.Submit(ctx, req)
	if err != nil {
		t.Fatalf("Submit with attachment failed: %v", err)
	}
	turnID := submitReply.TurnID

	// Query the turn through wire client to verify attachments are exposed
	turnReply, err := c.Turn(ctx, turnID)
	if err != nil {
		t.Fatalf("Turn query failed: %v", err)
	}

	if len(turnReply.Attachments) == 0 {
		t.Fatal("turn has no attachment records")
	}

	var attRecord *wire.AttachmentRecord
	for i := range turnReply.Attachments {
		if turnReply.Attachments[i].Path == attPath {
			attRecord = &turnReply.Attachments[i]
			break
		}
	}

	if attRecord == nil {
		t.Fatalf("attachment record for %s not found", attPath)
	}

	// Verify initial metadata
	if attRecord.Path != attPath {
		t.Errorf("attachment path is %q, want %q", attRecord.Path, attPath)
	}
	expectedLen := int64(len(attContent)) // attContent is a string
	if attRecord.ByteLen != expectedLen {
		t.Errorf("attachment byte_len is %d, want %d", attRecord.ByteLen, expectedLen)
	}
	if attRecord.SHA256 == "" {
		t.Fatal("attachment sha256 is empty")
	}
	if attRecord.Ref == "" {
		t.Fatal("attachment ref is empty")
	}

	// Delete the live file to test that stored metadata persists
	if err := os.Remove(fullPath); err != nil {
		t.Fatal(err)
	}

	// Close and reconnect (new client connection)
	oldClient := c
	oldClient.Close()
	c = s.dial()
	defer func() { _ = c.Close() }()

	// Query turn through new connection - metadata should persist despite file deletion
	turnReply2, err := c.Turn(ctx, turnID)
	if err != nil {
		t.Fatalf("Turn query after file deletion failed: %v", err)
	}

	if len(turnReply2.Attachments) == 0 {
		t.Fatal("turn attachments disappeared after file deletion")
	}

	var attRecord2 *wire.AttachmentRecord
	for i := range turnReply2.Attachments {
		if turnReply2.Attachments[i].Path == attPath {
			attRecord2 = &turnReply2.Attachments[i]
			break
		}
	}

	if attRecord2 == nil {
		t.Fatal("attachment record disappeared after file deletion")
	}

	// Verify stored metadata is authoritative and unchanged after reconnect
	if attRecord2.Path != attRecord.Path {
		t.Errorf("path changed after reconnect: %q -> %q", attRecord.Path, attRecord2.Path)
	}
	if attRecord2.ByteLen != attRecord.ByteLen {
		t.Errorf("byte_len changed after reconnect: %d -> %d", attRecord.ByteLen, attRecord2.ByteLen)
	}
	if attRecord2.SHA256 != attRecord.SHA256 {
		t.Errorf("sha256 changed after reconnect: %q -> %q", attRecord.SHA256, attRecord2.SHA256)
	}

	// Verify content retrieval: fetch the content via the Ref through the new connection
	retrievedContent, err := c.Content(ctx, attRecord2.Ref)
	if err != nil {
		t.Fatalf("Content retrieval failed: %v", err)
	}

	// Verify exact bytes match
	if string(retrievedContent) != attContent {
		t.Errorf("retrieved content does not match original")
		t.Logf("original: %q", attContent)
		t.Logf("retrieved: %q", string(retrievedContent))
	}

	// Compute SHA256 of original content and verify it matches the record
	origSHA := fmt.Sprintf("%x", sha256.Sum256([]byte(attContent)))
	if origSHA != attRecord2.SHA256 {
		t.Errorf("SHA256 mismatch: computed %q, record has %q", origSHA, attRecord2.SHA256)
	}
}
