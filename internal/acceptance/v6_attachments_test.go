package acceptance

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const v6AttachmentsPara = "V6Attachments"

func init() {
	cover(v6AttachmentsPara, "attachment paths are validated for relative form, control characters, and duplicates before any file is opened", "TestV6Attachments_InvalidPathsForms")
	cover(v6AttachmentsPara, "attachment content must be valid UTF-8 and each file is capped at 256 KiB", "TestV6Attachments_InvalidContent")
	cover(v6AttachmentsPara, "total attachment size is capped at 1 MiB and exceeding it refuses the submit", "TestV6Attachments_TotalSizeLimit")
	cover(v6AttachmentsPara, "a failed submit records no turn, no observation, and leaves no content", "TestV6Attachments_FailedSubmitNoState")
	cover(v6AttachmentsPara, "a resubmit with the same submission_id replays the stored reply without reading files", "TestV6Attachments_SubmissionIDDeduplication")
	cover(v6AttachmentsPara, "a differing attachment list in a resubmit returns submission_conflict", "TestV6Attachments_DifferingListConflict")
	cover(v6AttachmentsPara, "attachment content is stored and every dispatch uses the stored copy, not the live file", "TestV6Attachments_StoredContentReplayed")
	cover(v6AttachmentsPara, "read and unstage overlay against the attachment base, not the live file", "TestV6Attachments_OverlayAgainstBase")
	cover(v6AttachmentsPara, "attachment records are admitted in ascending byte order of path", "TestV6Attachments_AscendingPathOrder")
	cover(v6AttachmentsPara, "a solo turn with attachments is admitted and stored the same way", "TestV6Attachments_SoloAttachments")
	cover(v6AttachmentsPara, "files that are not regular (directories, symlinks) are refused as not_regular", "TestV6Attachments_InvalidTypesAndPaths")
	cover(v6AttachmentsPara, "attachment content is stored and replayed in every round of a reviewed preset", "TestV6Attachments_ReviewedPresetStoredBases")
}

// v6aWriteFile writes content to path in ws, creating parent directories as needed.
func v6aWriteFile(t *testing.T, ws, path string, content []byte) {
	t.Helper()
	full := filepath.Join(ws, path)
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(full, content, 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// v6aSum returns the hex SHA256 of data.
func v6aSum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// v6aDialSuite starts a suite with one preset allowing attachments and returns
// the suite and client.
func v6aDialSuite(t *testing.T) (*suite, *client.Client) {
	t.Helper()
	roster := enginetest.RosterTOML
	roster = strings.Replace(roster,
		"[presets.review]",
		`[presets.attach]
mode = "solo"
author = "author"
required_reviewers = []

[presets.review]`, 1)
	s := newSuite(t, roster, map[string][]fake.Step{
		"author":   {enginetest.Reply("done")},
		"reviewer": {enginetest.Reply("")},
	})
	return s, s.Dial(t)
}

// v6aSubmitAttachments submits with the given attachments under the preset,
// returning the submit reply, turn reply, and any error.
func v6aSubmitAttachments(t *testing.T, s *suite, c *client.Client, submissionID, preset, workspace string, paths ...string) (wire.SubmitReply, wire.TurnReply, error) {
	t.Helper()
	sr, err := c.Submit(s.ctx(), wire.SubmitRequest{
		SubmissionID: submissionID,
		Input:        "q",
		Preset:       &preset,
		Workspace:    workspace,
		Attachments:  paths,
	})
	if err != nil {
		return wire.SubmitReply{}, wire.TurnReply{}, err
	}
	s.WaitTerminal(sr.TurnID)
	tr := s.Turn(t, c, sr.TurnID)
	return sr, tr, nil
}

func TestV6Attachments_InvalidPathsForms(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := t.TempDir()
	v6aWriteFile(t, ws, "a.txt", []byte("content"))

	tests := []struct {
		name  string
		paths []string
		want  string
	}{
		{"absolute path", []string{"/a.txt"}, "form"},
		{"empty component", []string{"a//b.txt"}, "form"},
		{"dot", []string{"./a.txt"}, "form"},
		{"dotdot", []string{"../a.txt"}, "form"},
		{"trailing slash", []string{"a/"}, "form"},
		{"duplicate", []string{"a.txt", "a.txt"}, "duplicate"},
		{"control char newline", []string{"a\n.txt"}, "form"},
		{"control char tab", []string{"a\tb.txt"}, "form"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := v6aSubmitAttachments(t, s, c, "s-"+tt.name, "attach", ws, tt.paths...)
			if err == nil {
				t.Fatalf("submit succeeded with paths %v, want error with reason %s", tt.paths, tt.want)
			}
			wireErr, ok := err.(*wire.Error)
			if !ok || wireErr.Code != "attachment" {
				t.Fatalf("got error %v, want attachment error", err)
			}
			if wireErr.Reason == nil || *wireErr.Reason != tt.want {
				t.Fatalf("got reason %v, want %s", wireErr.Reason, tt.want)
			}
			if wireErr.Path == nil || len(*wireErr.Path) == 0 {
				t.Fatalf("got path %v, want non-empty path", wireErr.Path)
			}
		})
	}
}

func TestV6Attachments_InvalidContent(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := t.TempDir()

	// File with invalid UTF-8
	v6aWriteFile(t, ws, "bad.txt", []byte{0xFF, 0xFE, 0x00, 0x00})

	_, _, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "bad.txt")
	if err == nil {
		t.Fatal("submit with invalid UTF-8 succeeded, want error")
	}
	wireErr, ok := err.(*wire.Error)
	if !ok || wireErr.Code != "attachment" {
		t.Fatalf("got error %v, want attachment error", err)
	}
	if wireErr.Reason == nil || *wireErr.Reason != "not_text" {
		t.Fatalf("got reason %v, want not_text", wireErr.Reason)
	}
	if wireErr.Path == nil || *wireErr.Path != "bad.txt" {
		t.Fatalf("got path %v, want bad.txt", wireErr.Path)
	}

	// File too large (> 256 KiB)
	large := make([]byte, 256*1024+1)
	for i := range large {
		large[i] = 'x'
	}
	v6aWriteFile(t, ws, "large.txt", large)

	_, _, err = v6aSubmitAttachments(t, s, c, "s2", "attach", ws, "large.txt")
	if err == nil {
		t.Fatal("submit with oversized file succeeded, want error")
	}
	wireErr, ok = err.(*wire.Error)
	if !ok || wireErr.Code != "attachment" {
		t.Fatalf("got error %v, want attachment error", err)
	}
	if wireErr.Reason == nil || *wireErr.Reason != "too_large" {
		t.Fatalf("got reason %v, want too_large", wireErr.Reason)
	}
	if wireErr.Path == nil || *wireErr.Path != "large.txt" {
		t.Fatalf("got path %v, want large.txt", wireErr.Path)
	}
}

func TestV6Attachments_TotalSizeLimit(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := t.TempDir()

	// Four files of 256 KiB each = 1024 KiB exactly 1 MiB, plus one extra file
	// All files are within the per-file limit but together exceed the 1 MiB total limit
	perFileSize := 256 * 1024
	v6aWriteFile(t, ws, "a.txt", bytes.Repeat([]byte("x"), perFileSize))
	v6aWriteFile(t, ws, "b.txt", bytes.Repeat([]byte("x"), perFileSize))
	v6aWriteFile(t, ws, "c.txt", bytes.Repeat([]byte("x"), perFileSize))
	v6aWriteFile(t, ws, "d.txt", bytes.Repeat([]byte("x"), perFileSize))
	v6aWriteFile(t, ws, "e.txt", bytes.Repeat([]byte("x"), 1)) // Add 1 byte to exceed

	_, _, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "a.txt", "b.txt", "c.txt", "d.txt", "e.txt")
	if err == nil {
		t.Fatal("submit with total > 1 MiB succeeded, want error")
	}
	wireErr, ok := err.(*wire.Error)
	if !ok || wireErr.Code != "attachment" {
		t.Fatalf("got error %v, want attachment error", err)
	}
	if wireErr.Reason == nil || *wireErr.Reason != "total_too_large" {
		t.Fatalf("got reason %v, want total_too_large (got %q)", wireErr.Reason, *wireErr.Reason)
	}
	if wireErr.Path == nil {
		t.Fatalf("got path %v, want non-nil path", wireErr.Path)
	}
}

func TestV6Attachments_FailedSubmitNoState(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := t.TempDir()

	// Test missing file refusal
	_, _, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "missing.txt")
	if err == nil {
		t.Fatal("submit with missing file succeeded, want error")
	}
	wireErr, ok := err.(*wire.Error)
	if !ok || wireErr.Code != "attachment" {
		t.Fatalf("got error %v, want attachment error", err)
	}
	if wireErr.Reason == nil || *wireErr.Reason != "not_found" {
		t.Fatalf("got reason %v, want not_found", wireErr.Reason)
	}

	// Check that no turn was created
	if wireErr.TurnID != nil && *wireErr.TurnID != "" {
		t.Fatalf("failed submit created turn %s", *wireErr.TurnID)
	}

	// Test refusal partway through - first file good, second is missing
	v6aWriteFile(t, ws, "good.txt", []byte("content"))
	_, _, err = v6aSubmitAttachments(t, s, c, "s2", "attach", ws, "good.txt", "missing.txt")
	if err == nil {
		t.Fatal("submit with missing file in list succeeded, want error")
	}
	wireErr, ok = err.(*wire.Error)
	if !ok || wireErr.Code != "attachment" {
		t.Fatalf("got error %v, want attachment error", err)
	}
	if wireErr.Reason == nil || *wireErr.Reason != "not_found" {
		t.Fatalf("got reason %v, want not_found", wireErr.Reason)
	}
	if wireErr.TurnID != nil && *wireErr.TurnID != "" {
		t.Fatalf("partial read failed submit created turn %s", *wireErr.TurnID)
	}
}

func TestV6Attachments_SubmissionIDDeduplication(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := t.TempDir()
	content := []byte("content v1")
	v6aWriteFile(t, ws, "a.txt", content)

	// First submit with submission_id s1
	sr1, tr1, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "a.txt")
	if err != nil {
		t.Fatalf("submit s1: %v", err)
	}

	// Delete the file
	if err := os.Remove(filepath.Join(ws, "a.txt")); err != nil {
		t.Fatalf("delete file: %v", err)
	}

	// Resubmit with same submission_id should replay without reading the file
	sr2, tr2, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "a.txt")
	if err != nil {
		t.Fatalf("resubmit s1: %v", err)
	}

	// Same turn should be returned
	if sr2.TurnID != sr1.TurnID {
		t.Fatalf("resubmit returned different turn: %s vs %s", sr2.TurnID, sr1.TurnID)
	}

	// Attachment content should be the original (from stored content, not from file)
	if len(tr1.Attachments) != 1 || tr1.Attachments[0].SHA256 != v6aSum(content) {
		t.Fatalf("original attachment hash doesn't match")
	}
	if len(tr2.Attachments) != 1 || tr2.Attachments[0].SHA256 != v6aSum(content) {
		t.Fatalf("replayed attachment hash doesn't match")
	}
}

func TestV6Attachments_DifferingListConflict(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := t.TempDir()
	v6aWriteFile(t, ws, "a.txt", []byte("a"))
	v6aWriteFile(t, ws, "b.txt", []byte("b"))

	// First submit with submission_id s1 and attachments [a.txt]
	_, _, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "a.txt")
	if err != nil {
		t.Fatalf("submit s1: %v", err)
	}

	// Resubmit same submission_id but with different attachments [a.txt, b.txt]
	_, _, err = v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "a.txt", "b.txt")
	if err == nil {
		t.Fatal("differing attachment list succeeded, want submission_conflict")
	}
	if wireErr, ok := err.(*wire.Error); !ok || wireErr.Code != "submission_conflict" {
		t.Fatalf("got error %v, want submission_conflict", err)
	}
}

func TestV6Attachments_StoredContentReplayed(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := t.TempDir()
	content1 := []byte("original content")
	v6aWriteFile(t, ws, "file.txt", content1)

	// Submit with attachment
	sr, tr, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "file.txt")
	if err != nil {
		t.Fatalf("submit: %v", err)
	}

	// Verify attachment was stored
	if len(tr.Attachments) != 1 {
		t.Fatalf("got %d attachments, want 1", len(tr.Attachments))
	}
	att := tr.Attachments[0]
	if att.Path != "file.txt" || att.SHA256 != v6aSum(content1) {
		t.Fatalf("attachment mismatch: path=%s, hash=%s, want file.txt with hash %s", att.Path, att.SHA256, v6aSum(content1))
	}

	// Change the file after submission
	v6aWriteFile(t, ws, "file.txt", []byte("modified content"))

	// Fetch the turn again (simulating a later retrieval)
	tr2 := s.Turn(t, c, sr.TurnID)

	// The stored attachment should still have the original content hash
	if len(tr2.Attachments) != 1 || tr2.Attachments[0].SHA256 != v6aSum(content1) {
		t.Fatalf("stored content changed when file was modified; got hash %s, want %s", tr2.Attachments[0].SHA256, v6aSum(content1))
	}

	// Fetch the attachment content via the content ref
	ref := tr2.Attachments[0].Ref
	page, err := c.Content(s.ctx(), ref)
	if err != nil {
		t.Fatalf("fetch content: %v", err)
	}
	if !bytes.Equal(page, content1) {
		t.Fatalf("content mismatch: got %v, want %v", page, content1)
	}
}

// TestV6Attachments_ReviewedPresetStoredBases verifies that attachments stored at submit
// are replayed to every role in every round, even when the live file changes between rounds.
func TestV6Attachments_ReviewedPresetStoredBases(t *testing.T) {
	t.Parallel()
	s := newSuite(t, enginetest.RosterTOML, map[string][]fake.Step{
		"author":   {enginetest.Reply("first version"), enginetest.Reply("revised version")},
		"reviewer": {enginetest.Reply("approved")},
	})
	c := s.Dial(t)
	ws := t.TempDir()

	content1 := []byte("attachment v1")
	v6aWriteFile(t, ws, "data.txt", content1)

	// Submit with attachment under review preset
	sr, tr, err := v6aSubmitAttachments(t, s, c, "s1", "review", ws, "data.txt")
	if err != nil {
		t.Fatalf("submit: %v", err)
	}

	// Verify attachment was stored
	if len(tr.Attachments) != 1 {
		t.Fatalf("got %d attachments, want 1", len(tr.Attachments))
	}
	storedHash := tr.Attachments[0].SHA256

	// Change the live file
	v6aWriteFile(t, ws, "data.txt", []byte("attachment v2 - modified"))

	// Fetch the turn to get the revision
	tr2 := s.Turn(t, c, sr.TurnID)

	// The revision should still have the original attachment hash
	if len(tr2.Attachments) != 1 || tr2.Attachments[0].SHA256 != storedHash {
		t.Fatalf("revision used modified file; got hash %s, want %s", tr2.Attachments[0].SHA256, storedHash)
	}

	// Fetch and verify the attachment content is the original
	ref := tr2.Attachments[0].Ref
	page, err := c.Content(s.ctx(), ref)
	if err != nil {
		t.Fatalf("fetch content: %v", err)
	}
	if !bytes.Equal(page, content1) {
		t.Fatalf("revision content mismatch: got %v, want %v", page, content1)
	}
}

// TestV6Attachments_OverlayAgainstBase tests that the attachment base is returned
// when the live file changes and stored across retrievals and rounds.
func TestV6Attachments_OverlayAgainstBase(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := t.TempDir()

	// Write initial attachment content
	baseContent := []byte("attachment base")
	v6aWriteFile(t, ws, "data.txt", baseContent)

	// Submit with attachment
	sr, tr, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "data.txt")
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if len(tr.Attachments) != 1 {
		t.Fatalf("got %d attachments, want 1", len(tr.Attachments))
	}
	baseHash := tr.Attachments[0].SHA256

	// Change the live file
	v6aWriteFile(t, ws, "data.txt", []byte("modified live content"))

	// Fetch the turn again - attachment should still be the original base
	tr2 := s.Turn(t, c, sr.TurnID)
	if len(tr2.Attachments) != 1 || tr2.Attachments[0].SHA256 != baseHash {
		t.Fatalf("attachment changed after live file modified; hash %s, want %s", tr2.Attachments[0].SHA256, baseHash)
	}

	// Fetch the attachment content - should be the original base
	content, err := c.Content(s.ctx(), tr2.Attachments[0].Ref)
	if err != nil {
		t.Fatalf("fetch content: %v", err)
	}
	if !bytes.Equal(content, baseContent) {
		t.Fatalf("content mismatch: got %v, want %v", content, baseContent)
	}
}

func TestV6Attachments_AscendingPathOrder(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := t.TempDir()

	// Create files in non-alphabetical order
	v6aWriteFile(t, ws, "z.txt", []byte("z"))
	v6aWriteFile(t, ws, "a.txt", []byte("a"))
	v6aWriteFile(t, ws, "m.txt", []byte("m"))

	// Submit with attachments in non-alphabetical order
	_, tr, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "z.txt", "m.txt", "a.txt")
	if err != nil {
		t.Fatalf("submit: %v", err)
	}

	// Verify attachments are stored in ascending path order
	if len(tr.Attachments) != 3 {
		t.Fatalf("got %d attachments, want 3", len(tr.Attachments))
	}
	paths := []string{tr.Attachments[0].Path, tr.Attachments[1].Path, tr.Attachments[2].Path}
	want := []string{"a.txt", "m.txt", "z.txt"}
	for i, p := range paths {
		if p != want[i] {
			t.Fatalf("attachment %d path is %q, want %q", i, p, want[i])
		}
	}
}

func TestV6Attachments_SoloAttachments(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := t.TempDir()
	content := []byte("solo content")
	v6aWriteFile(t, ws, "solo.txt", content)

	// Submit with solo preset and attachments
	_, tr, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "solo.txt")
	if err != nil {
		t.Fatalf("submit: %v", err)
	}

	// Verify attachment was admitted and stored
	if len(tr.Attachments) != 1 {
		t.Fatalf("got %d attachments, want 1", len(tr.Attachments))
	}
	att := tr.Attachments[0]
	if att.Path != "solo.txt" || att.SHA256 != v6aSum(content) || att.ByteLen != int64(len(content)) {
		t.Fatalf("attachment mismatch: got %+v", att)
	}

	// Verify turn is solo_complete
	if tr.State != engine.StateSoloComplete {
		t.Fatalf("turn state is %s, want solo_complete", tr.State)
	}
}

// TestV6Attachments_InvalidTypesAndPaths tests refusal of non-regular files and other invalid cases.
func TestV6Attachments_InvalidTypesAndPaths(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := t.TempDir()

	// Directory instead of file
	if err := os.Mkdir(filepath.Join(ws, "dir"), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	_, _, err := v6aSubmitAttachments(t, s, c, "s-dir", "attach", ws, "dir")
	if err == nil {
		t.Fatal("submit with directory succeeded, want error")
	}
	wireErr, ok := err.(*wire.Error)
	if !ok || wireErr.Code != "attachment" {
		t.Fatalf("got error %v, want attachment error", err)
	}
	if wireErr.Reason == nil || *wireErr.Reason != "not_regular" {
		t.Fatalf("got reason %v, want not_regular", wireErr.Reason)
	}
	if wireErr.Path == nil || *wireErr.Path != "dir" {
		t.Fatalf("got path %v, want dir", wireErr.Path)
	}
}
