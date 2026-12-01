package acceptance

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
	"golang.org/x/sys/unix"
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
	cover(v6AttachmentsPara, "files that are not regular (directories, symlinks, FIFOs) are refused as not_regular, symlinks that escape are outside, protected paths are protected, ninth attachments and growing files are refused", "TestV6Attachments_InvalidTypesAndPaths")
	cover(v6AttachmentsPara, "attachment content is stored and replayed in every round of a reviewed preset", "TestV6Attachments_ReviewedPresetStoredBases")
	cover(v6AttachmentsPara, "a file growing past its size limit during read is refused", "engine/attachment_read.TestReadAttachmentsGrowingFile")
}

// v6aWriteFile writes content to path in ws, creating parent directories as needed.
func v6aWriteFile(t *testing.T, ws, path string, content []byte) {
	t.Helper()
	full := filepath.Join(ws, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(full, content, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// v6aSymlink creates a symlink from linkPath to target.
func v6aSymlink(t *testing.T, ws, linkPath, target string) {
	t.Helper()
	full := filepath.Join(ws, linkPath)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(target, full); err != nil {
		t.Fatalf("symlink: %v", err)
	}
}

// v6aSum returns the hex SHA256 of data.
func v6aSum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// v6aDatabaseTables are the records a committed attachment submit writes.
var v6aDatabaseTables = []string{"turns", "conversations", "turn_attachments", "observations", "tool_content", "events"}

// v6aTableCounts snapshots the counts of key database tables.
func v6aTableCounts(t *testing.T, s *suite) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, table := range v6aDatabaseTables {
		var n int
		if err := s.DB.Conn().QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		counts[table] = n
	}
	return counts
}

// v6aWantTablesUnchanged verifies that table counts haven't changed.
func v6aWantTablesUnchanged(t *testing.T, s *suite, before map[string]int) {
	t.Helper()
	if after := v6aTableCounts(t, s); !reflect.DeepEqual(before, after) {
		t.Fatalf("a refused submit wrote records: before %v, after %v", before, after)
	}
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

	// Four files of 256 KiB each = exactly 1 MiB, plus one extra byte file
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
		t.Fatalf("got reason %v, want total_too_large", wireErr.Reason)
	}
	if wireErr.Path == nil || *wireErr.Path != "e.txt" {
		t.Fatalf("got path %v, want e.txt (the crossing file)", wireErr.Path)
	}
}

func TestV6Attachments_FailedSubmitNoState(t *testing.T) {
	t.Parallel()
	s, c := v6aDialSuite(t)
	ws := t.TempDir()

	// First, create an admitted turn so we can tell if any rows are added.
	v6aWriteFile(t, ws, "seed.txt", []byte("seed content"))
	_, _, err := v6aSubmitAttachments(t, s, c, "seed", "attach", ws, "seed.txt")
	if err != nil {
		t.Fatalf("seed submit: %v", err)
	}
	before := v6aTableCounts(t, s)

	// Test missing file refusal - check no turn is created and state is unchanged
	_, _, err = v6aSubmitAttachments(t, s, c, "s1", "attach", ws, "missing.txt")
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
	if wireErr.TurnID != nil && *wireErr.TurnID != "" {
		t.Fatalf("failed submit created turn %s", *wireErr.TurnID)
	}
	v6aWantTablesUnchanged(t, s, before)

	// Test refusal partway through - first file good, second is missing
	// This also verifies no durable state was recorded after partial read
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
	v6aWantTablesUnchanged(t, s, before)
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
	// Set up a roster with revision rounds: author makes first candidate, reviewer requests
	// changes via VerdictBlock, then author revises, reviewer re-reviews and approves
	roster := enginetest.RosterTOML
	roster = strings.Replace(roster, "[revision]\nmax_rounds = 0", "[revision]\nmax_rounds = 2", 1)
	roster = strings.Replace(roster,
		`[presets.review]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]`,
		`[presets.review]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read"]
reviewer_tools = ["read"]`, 1)
	content1 := []byte("attachment v1")
	s := newSuite(t, roster, map[string][]fake.Step{
		"author": {
			enginetest.Reply("first version"),
			enginetest.Reply("revised version"),
		},
		"reviewer": {
			fake.Step{
				Kind:            fake.StepKindReply,
				Status:          transport.StatusToolCalls,
				TransportStatus: transport.TransportStatusOK,
				ToolCalls:       []transport.ToolCall{v6aSnapRead("r1", "data.txt")},
				Build: func(r transport.CompleteRequest) string {
					return fake.VerdictBlock(r.Envelope.CandidateHash, r.Envelope.AttemptID, "needs_work", "major", "needs revision", "", "code")
				},
			},
			fake.Step{
				Kind:            fake.StepKindReply,
				Status:          transport.StatusToolCalls,
				TransportStatus: transport.TransportStatusOK,
				ToolCalls:       []transport.ToolCall{v6aSnapRead("r2", "data.txt")},
				Build: func(r transport.CompleteRequest) string {
					return fake.VerdictApprove(r.Envelope.CandidateHash, r.Envelope.AttemptID)
				},
			},
		},
	})
	c := s.Dial(t)
	ws := t.TempDir()
	v6aWriteFile(t, ws, "data.txt", content1)

	// Submit with attachment under review preset
	sr, tr, err := v6aSubmitAttachments(t, s, c, "s1", "review", ws, "data.txt")
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if len(tr.Attachments) != 1 {
		t.Fatalf("got %d attachments, want 1", len(tr.Attachments))
	}
	storedHash := tr.Attachments[0].SHA256

	// Change the live file during the review/revision process
	v6aWriteFile(t, ws, "data.txt", []byte("attachment v2 - modified during review"))

	// Wait for turn to reach terminal state
	s.WaitTerminal(sr.TurnID)

	// Verify that all adapter calls received the original attachment bytes
	res := v6aSnapResults(t, s, sr.TurnID, "reviewer")
	if res["r1"] != string(content1) {
		t.Fatalf("reviewer initial read (r1) = %q, want %q (original bytes)", res["r1"], string(content1))
	}
	if res["r2"] != string(content1) {
		t.Fatalf("reviewer re-review read (r2) = %q, want %q (original bytes, not live)", res["r2"], string(content1))
	}

	// Fetch the final turn - attachment should still be the original
	tr2 := s.Turn(t, c, sr.TurnID)
	if len(tr2.Attachments) != 1 || tr2.Attachments[0].SHA256 != storedHash {
		t.Fatalf("revision round changed attachment hash; got %s, want %s", tr2.Attachments[0].SHA256, storedHash)
	}

	// Fetch and verify the attachment content is the original
	ref := tr2.Attachments[0].Ref
	page, err := c.Content(s.ctx(), ref)
	if err != nil {
		t.Fatalf("fetch content: %v", err)
	}
	if !bytes.Equal(page, content1) {
		t.Fatalf("stored content = %q, want %q", page, content1)
	}
}

// v6aSnapCall creates a tool call with arguments.
func v6aSnapCall(id, name string, kv ...string) transport.ToolCall {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	b, _ := json.Marshal(m)
	return transport.ToolCall{ID: id, Type: "function", Function: transport.ToolCallFunction{Name: name, Arguments: string(b)}}
}

// v6aSnapRead creates a read_file tool call.
func v6aSnapRead(id, path string) transport.ToolCall {
	return v6aSnapCall(id, tools.NameReadFile, "path", path)
}

// v6aSnapWrite creates a write_file tool call.
func v6aSnapWrite(id, path, content string) transport.ToolCall {
	return v6aSnapCall(id, tools.NameWriteFile, "path", path, "content", content)
}

// v6aSnapUnstage creates an unstage tool call.
func v6aSnapUnstage(id, path string) transport.ToolCall {
	return v6aSnapCall(id, tools.NameUnstage, "path", path)
}

// v6aSnapStep is a tool step carrying calls, with optional before mutation.
func v6aSnapStep(before func(), calls ...transport.ToolCall) fake.Step {
	return fake.Step{
		Kind:            fake.StepKindReply,
		Status:          transport.StatusToolCalls,
		TransportStatus: transport.TransportStatusOK,
		ToolCalls:       calls,
		Build: func(transport.CompleteRequest) string {
			if before != nil {
				before()
			}
			return "using tools"
		},
	}
}

// v6aSnapResults returns tool call results by call ID for a participant.
func v6aSnapResults(t *testing.T, s *suite, turnID, participant string) map[string]string {
	t.Helper()
	calls, err := s.Store.ToolCallsByTurn(turnID, participant)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, c := range calls {
		if c.Result != nil && c.Result.ResultSHA256 != "" {
			body, err := s.Store.Content(c.Result.ResultSHA256)
			if err != nil {
				t.Fatal(err)
			}
			out[c.ProviderCallID] = string(body)
		}
	}
	return out
}

// TestV6Attachments_OverlayAgainstBase tests that read and unstage overlay against
// the attachment base, not the live file, through tool calls.
func TestV6Attachments_OverlayAgainstBase(t *testing.T) {
	t.Parallel()
	// First, submit to create an attachment in a simple solo preset
	s1, c1 := v6aDialSuite(t)
	ws := t.TempDir()
	baseContent := []byte("attachment base")
	v6aWriteFile(t, ws, "data.txt", baseContent)
	_, _, err := v6aSubmitAttachments(t, s1, c1, "s1", "attach", ws, "data.txt")
	if err != nil {
		t.Fatalf("initial submit: %v", err)
	}

	// Now test overlay with tool calls using review mode (which allows tools)
	roster := enginetest.RosterTOML
	roster = strings.Replace(roster,
		`[presets.review]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]`,
		`[presets.review]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "write"]
reviewer_tools = ["read"]`, 1)
	s2 := newSuite(t, roster, map[string][]fake.Step{
		"author": {
			v6aSnapStep(nil, v6aSnapRead("r1", "data.txt")),
			v6aSnapStep(func() { v6aWriteFile(t, ws, "data.txt", []byte("live modified")) }, v6aSnapRead("r2", "data.txt")),
			v6aSnapStep(nil, v6aSnapWrite("w1", "data.txt", "staged edit")),
			v6aSnapStep(nil, v6aSnapRead("r3", "data.txt")),
			v6aSnapStep(nil, v6aSnapUnstage("u1", "data.txt")),
			v6aSnapStep(nil, v6aSnapRead("r4", "data.txt")),
			enginetest.Reply("done"),
		},
		"reviewer": {enginetest.Reply("approved")},
	})
	c2 := s2.Dial(t)

	sr2, _, err := v6aSubmitAttachments(t, s2, c2, "s2", "review", ws, "data.txt")
	if err != nil {
		t.Fatalf("submit s2: %v", err)
	}
	s2.WaitTerminal(sr2.TurnID)

	res := v6aSnapResults(t, s2, sr2.TurnID, "author")
	if res["r1"] != string(baseContent) {
		t.Fatalf("r1 (initial read) = %q, want %q", res["r1"], string(baseContent))
	}
	if res["r2"] != string(baseContent) {
		t.Fatalf("r2 (after live change) = %q, want %q (attachment base, not live)", res["r2"], string(baseContent))
	}
	if res["r3"] != "staged edit" {
		t.Fatalf("r3 (after staged write) = %q, want staged edit", res["r3"])
	}
	if res["r4"] != string(baseContent) {
		t.Fatalf("r4 (after unstage) = %q, want %q (attachment base again)", res["r4"], string(baseContent))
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

// TestV6Attachments_InvalidTypesAndPaths tests refusal of non-regular files, symlinks,
// protected paths, count cap, and other invalid cases.
func TestV6Attachments_InvalidTypesAndPaths(t *testing.T) {
	t.Parallel()
	// Use a preset with protected pattern for .env files
	roster := enginetest.RosterTOML
	roster = strings.Replace(roster,
		"[presets.review]",
		`[presets.attach]
	mode = "solo"
	author = "author"
	required_reviewers = []

	[presets.review]`, 1)
	roster = strings.Replace(roster,
		"[tools]",
		`[tools]
protected_paths = [".env*"]
`, 1)
	s := newSuite(t, roster, map[string][]fake.Step{
		"author":   {enginetest.Reply("done")},
		"reviewer": {enginetest.Reply("")},
	})
	c := s.Dial(t)
	ws := t.TempDir()

	// Directory instead of file
	if err := os.Mkdir(filepath.Join(ws, "dir"), 0o755); err != nil {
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

	// FIFO
	if err := unix.Mkfifo(filepath.Join(ws, "fifo"), 0o644); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	_, _, err = v6aSubmitAttachments(t, s, c, "s-fifo", "attach", ws, "fifo")
	if err == nil {
		t.Fatal("submit with FIFO succeeded, want error")
	}
	wireErr, ok = err.(*wire.Error)
	if !ok || wireErr.Code != "attachment" {
		t.Fatalf("got error %v, want attachment error", err)
	}
	if wireErr.Reason == nil || *wireErr.Reason != "not_regular" {
		t.Fatalf("got reason %v, want not_regular for FIFO", wireErr.Reason)
	}

	// Protected path (.env)
	v6aWriteFile(t, ws, ".env", []byte("SECRET=1"))
	_, _, err = v6aSubmitAttachments(t, s, c, "s-protected", "attach", ws, ".env")
	if err == nil {
		t.Fatal("submit with protected path succeeded, want error")
	}
	wireErr, ok = err.(*wire.Error)
	if !ok || wireErr.Code != "attachment" {
		t.Fatalf("got error %v, want attachment error", err)
	}
	if wireErr.Reason == nil || *wireErr.Reason != "protected" {
		t.Fatalf("got reason %v, want protected", wireErr.Reason)
	}
	if wireErr.Path == nil || *wireErr.Path != ".env" {
		t.Fatalf("got path %v, want .env", wireErr.Path)
	}

	// Symlink to real file
	v6aWriteFile(t, ws, "real.txt", []byte("real content"))
	v6aSymlink(t, ws, "link", "real.txt")
	_, _, err = v6aSubmitAttachments(t, s, c, "s-symlink", "attach", ws, "link")
	if err == nil {
		t.Fatal("submit with symlink succeeded, want error")
	}
	wireErr, ok = err.(*wire.Error)
	if !ok || wireErr.Code != "attachment" {
		t.Fatalf("got error %v, want attachment error", err)
	}
	if wireErr.Reason == nil || *wireErr.Reason != "outside" {
		t.Fatalf("got reason %v, want outside for symlink", wireErr.Reason)
	}

	// Symlink escaping workspace
	v6aSymlink(t, ws, "escape", "/etc/passwd")
	_, _, err = v6aSubmitAttachments(t, s, c, "s-escape", "attach", ws, "escape")
	if err == nil {
		t.Fatal("submit with escaping symlink succeeded, want error")
	}
	wireErr, ok = err.(*wire.Error)
	if !ok || wireErr.Code != "attachment" {
		t.Fatalf("got error %v, want attachment error", err)
	}
	if wireErr.Reason == nil || *wireErr.Reason != "outside" {
		t.Fatalf("got reason %v, want outside for escaping symlink", wireErr.Reason)
	}

	// Count cap: MaxAttachments is 8, so 9 should fail
	var paths []string
	for i := 0; i < 9; i++ {
		name := fmt.Sprintf("f%d.txt", i)
		v6aWriteFile(t, ws, name, []byte("content"))
		paths = append(paths, name)
	}
	_, _, err = v6aSubmitAttachments(t, s, c, "s-count", "attach", ws, paths...)
	if err == nil {
		t.Fatal("submit with 9 attachments succeeded, want error")
	}
	wireErr, ok = err.(*wire.Error)
	if !ok || wireErr.Code != "bad_request" {
		t.Fatalf("got error %v, want bad_request", err)
	}
}
