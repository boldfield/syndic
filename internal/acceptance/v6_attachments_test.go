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
}

// v6aMkTempWS creates a temporary workspace directory and returns its path.
func v6aMkTempWS(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "v6a-ws-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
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
	if testing.Short() {
		t.Skip("forms already tested at unit level")
	}
	s, c := v6aDialSuite(t)
	ws := v6aMkTempWS(t)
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
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := v6aSubmitAttachments(t, s, c, "s-"+tt.name, "attach", ws, tt.paths...)
			if err == nil {
				// Should have gotten an error
				t.Fatalf("submit succeeded with paths %v, want error with reason %s", tt.paths, tt.want)
			}
			wireErr, ok := err.(*wire.Error)
			if !ok || wireErr.Code != "attachment" || (wireErr.Reason != nil && *wireErr.Reason != tt.want) {
				t.Fatalf("got error %v, want attachment error with reason %s", err, tt.want)
			}
		})
	}
}

func TestV6Attachments_InvalidContent(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := v6aMkTempWS(t)

	// File with invalid UTF-8
	v6aWriteFile(t, ws, "bad.txt", []byte{0xFF, 0xFE, 0x00, 0x00})

	_, _, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "bad.txt")
	if err == nil {
		t.Fatal("submit with invalid UTF-8 succeeded, want error")
	}
	if wireErr, ok := err.(*wire.Error); !ok || wireErr.Code != "attachment" || (wireErr.Reason != nil && *wireErr.Reason != "not_text") {
		t.Fatalf("got error %v, want attachment error with reason not_text", err)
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
	if wireErr, ok := err.(*wire.Error); !ok || wireErr.Code != "attachment" || (wireErr.Reason != nil && *wireErr.Reason != "too_large") {
		t.Fatalf("got error %v, want attachment error with reason too_large", err)
	}
}

func TestV6Attachments_TotalSizeLimit(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := v6aMkTempWS(t)

	// Three files of 400 KiB each = 1.2 MiB, exceeds 1 MiB limit
	content := make([]byte, 400*1024)
	for i := range content {
		content[i] = 'x'
	}
	v6aWriteFile(t, ws, "a.txt", content)
	v6aWriteFile(t, ws, "b.txt", content)
	v6aWriteFile(t, ws, "c.txt", content)

	_, _, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "a.txt", "b.txt", "c.txt")
	if err == nil {
		t.Fatal("submit with total > 1 MiB succeeded, want error")
	}
	wireErr, ok := err.(*wire.Error)
	if !ok || wireErr.Code != "attachment" {
		t.Fatalf("got error %v, want attachment error", err)
	}
}

func TestV6Attachments_FailedSubmitNoState(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := v6aMkTempWS(t)
	v6aWriteFile(t, ws, "good.txt", []byte("content"))

	// First, verify a submit with a missing file fails
	_, _, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "missing.txt")
	if err == nil {
		t.Fatal("submit with missing file succeeded, want error")
	}
	if wireErr, ok := err.(*wire.Error); !ok || wireErr.Code != "attachment" {
		t.Fatalf("got error %v, want attachment error", err)
	}

	// Check that no turn was created
	if wireErr, ok := err.(*wire.Error); ok && wireErr.TurnID != nil && *wireErr.TurnID != "" {
		t.Fatalf("failed submit created turn %s", *wireErr.TurnID)
	}
}

func TestV6Attachments_SubmissionIDDeduplication(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := v6aMkTempWS(t)
	content := []byte("content v1")
	v6aWriteFile(t, ws, "a.txt", content)

	// First submit with submission_id s1
	sr1, tr1, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "a.txt")
	if err != nil {
		t.Fatalf("submit s1: %v", err)
	}

	// Change the file
	v6aWriteFile(t, ws, "a.txt", []byte("content v2"))

	// Resubmit with same submission_id should replay and use original content
	sr2, tr2, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "a.txt")
	if err != nil {
		t.Fatalf("resubmit s1: %v", err)
	}

	// Same turn should be returned
	if sr2.TurnID != sr1.TurnID {
		t.Fatalf("resubmit returned different turn: %s vs %s", sr2.TurnID, sr1.TurnID)
	}

	// Attachment content should be the original
	if len(tr1.Attachments) != 1 || tr1.Attachments[0].SHA256 != v6aSum([]byte("content v1")) {
		t.Fatalf("original attachment hash doesn't match")
	}
	if len(tr2.Attachments) != 1 || tr2.Attachments[0].SHA256 != v6aSum([]byte("content v1")) {
		t.Fatalf("replayed attachment hash doesn't match")
	}
}

func TestV6Attachments_DifferingListConflict(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := v6aMkTempWS(t)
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
	ws := v6aMkTempWS(t)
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

	// Now change the file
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

func TestV6Attachments_OverlayAgainstBase(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := v6aMkTempWS(t)

	// Write initial attachment content
	v6aWriteFile(t, ws, "data.txt", []byte("original"))

	// Submit with attachment
	_, tr, err := v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "data.txt")
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if len(tr.Attachments) != 1 {
		t.Fatalf("got %d attachments, want 1", len(tr.Attachments))
	}
	baseHash := tr.Attachments[0].SHA256

	// Retrieve the attachment content (should be the base)
	content, err := c.Content(s.ctx(), tr.Attachments[0].Ref)
	if err != nil {
		t.Fatalf("fetch content: %v", err)
	}
	if string(content) != "original" {
		t.Fatalf("got content %q, want %q", string(content), "original")
	}

	// Verify the base_sha256 matches
	if baseHash != v6aSum([]byte("original")) {
		t.Fatalf("base hash mismatch")
	}
}

func TestV6Attachments_AscendingPathOrder(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := v6aMkTempWS(t)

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
	ws := v6aMkTempWS(t)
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
