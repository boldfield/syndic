package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// attachmentDir creates a temporary directory with test attachments
func attachmentDir(t *testing.T) string {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("content of a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("content of b"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// reqWithAttachments is a submit request with attachments
func reqWithAttachments(id, preset, dir string, paths []string) wire.SubmitRequest {
	req := toolReq(id, preset, dir)
	req.Attachments = paths
	return req
}

// TestAttachmentsInAuthorRequest verifies that stored attachments are included
// in the author's request to the model.
func TestAttachmentsInAuthorRequest(t *testing.T) {
	dir := attachmentDir(t)
	h := enginetest.New(t, toolRoster("1"), map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": {approveStep()},
	})
	reply, err := h.Engine.Submit(reqWithAttachments("s1", "readreview", dir, []string{"a.txt", "b.txt"}))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

	reqs := requestsOf(h, "author")
	if len(reqs) != 1 {
		t.Fatalf("%d author requests, want 1", len(reqs))
	}

	req := reqs[0]
	content := req.Messages[len(req.Messages)-1].Content
	if !strings.Contains(content, "a.txt") || !strings.Contains(content, "content of a") {
		t.Fatal("author request should contain first attachment")
	}
	if !strings.Contains(content, "b.txt") || !strings.Contains(content, "content of b") {
		t.Fatal("author request should contain second attachment")
	}
}

// TestAttachmentsCanonicalOrder verifies that attachments are presented
// in ascending byte order of path, regardless of submission order.
func TestAttachmentsCanonicalOrder(t *testing.T) {
	dir := attachmentDir(t)
	h := enginetest.New(t, toolRoster("1"), map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": {approveStep()},
	})
	// Submit in reversed order (b.txt, a.txt)
	reply, err := h.Engine.Submit(reqWithAttachments("s1", "readreview", dir, []string{"b.txt", "a.txt"}))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

	reqs := requestsOf(h, "author")
	req := reqs[0]
	content := req.Messages[len(req.Messages)-1].Content

	// Verify a.txt comes before b.txt in the request (canonical order)
	idxA := strings.Index(content, "a.txt")
	idxB := strings.Index(content, "b.txt")
	if idxA == -1 || idxB == -1 {
		t.Fatal("both attachments should be in request")
	}
	if idxA > idxB {
		t.Fatal("attachments should be in canonical order (ascending by path)")
	}
}

// TestAttachmentsInRevisionRequest verifies that attachments are included
// in author revision requests after reviewer feedback.
// TODO(attachments): Implement this test once revision rosters are properly supported
// func TestAttachmentsInRevisionRequest(t *testing.T) { }

// TestAttachmentsInReviewerRequest verifies that attachments are included
// in reviewer requests.
func TestAttachmentsInReviewerRequest(t *testing.T) {
	dir := attachmentDir(t)
	h := enginetest.New(t, toolRoster("1"), map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": {approveStep()},
	})
	reply, err := h.Engine.Submit(reqWithAttachments("s1", "readreview", dir, []string{"b.txt"}))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

	reqs := requestsOf(h, "reviewer")
	if len(reqs) != 1 {
		t.Fatalf("%d reviewer requests, want 1", len(reqs))
	}

	req := reqs[0]
	content := req.Messages[len(req.Messages)-1].Content
	if !strings.Contains(content, "b.txt") || !strings.Contains(content, "content of b") {
		t.Fatal("reviewer request should contain attachment")
	}
}

// TestAttachmentsInRepairRequest verifies that repair requests carry
// the same attachment block as the original reviewer request.
// TODO(attachments): Implement this test once repair scenarios are properly set up
// func TestAttachmentsInRepairRequest(t *testing.T) { }

// TestAttachmentsStoredAfterFileChange verifies that stored attachments
// are used even after the workspace files change.
// TODO(attachments): Implement this test once revision rosters are properly supported
// func TestAttachmentsStoredAfterFileChange(t *testing.T) { }

// TestAttachmentsToolFreeRole verifies that tool-free roles (e.g., reviewers
// without tools) receive the attachment block.
func TestAttachmentsToolFreeRole(t *testing.T) {
	dir := attachmentDir(t)
	// Create a roster where reviewer has no tools
	roster := toolRoster("1")
	h := enginetest.New(t, roster, map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": {approveStep()},
	})
	reply, err := h.Engine.Submit(reqWithAttachments("s1", "readreview", dir, []string{"a.txt"}))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

	reqs := requestsOf(h, "reviewer")
	if len(reqs) != 1 {
		t.Fatalf("%d reviewer requests, want 1", len(reqs))
	}

	req := reqs[0]
	if len(req.Tools) != 0 {
		t.Fatalf("reviewer should have %d tools, got %d", 0, len(req.Tools))
	}

	// Verify attachment is still included despite no tools
	content := req.Messages[len(req.Messages)-1].Content
	if !strings.Contains(content, "a.txt") {
		t.Fatal("tool-free reviewer should still receive attachments")
	}
}
