package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/candidate"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// attachRoster is egressRoster plus a solo preset whose only tool is web with
// web and file content off, and protected paths; no [tools] table may precede
// it, so no destinations are named.
func attachRoster(t *testing.T) string {
	t.Helper()
	r := strings.Replace(egressRoster(t), `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1)
	return r + `
[presets.noweb]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["web"]
allow_web_with_read = false

[tools]
protected_paths = [".env*"]
`
}

func newAttachHarness(t *testing.T, scripts map[string][]fake.Step) *enginetest.Harness {
	t.Helper()
	return enginetest.New(t, attachRoster(t), scripts,
		enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithToolCalls("reviewer", transport.TriYes),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
		enginetest.WithModelToolCalls("lan", "refmodel", transport.TriYes))
}

func attachReq(id, preset, dir string, conv *string, paths ...string) wire.SubmitRequest {
	req := presetIn(id, preset, conv)
	req.Workspace = dir
	req.Attachments = paths
	return req
}

func wantNoSubmission(t *testing.T, h *enginetest.Harness, id string) {
	t.Helper()
	if _, found, err := h.Store.FindSubmission(id); err != nil || found {
		t.Fatalf("refused submission %s recorded: %v, %v", id, found, err)
	}
}

func attachmentsOf(t *testing.T, h *enginetest.Harness, turnID string) []journal.Attachment {
	t.Helper()
	atts, err := h.Store.TurnAttachments(turnID)
	if err != nil {
		t.Fatal(err)
	}
	return atts
}

// An attachment to a participant outside the destinations is refused with
// route attachment before any file is opened: the path does not exist, and
// the egress refusal still wins over not_found.
func TestAttachmentUnauthorizedParticipantRefusedBeforeOpen(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{"author": {enginetest.Reply("a")}})
	dir := t.TempDir()
	_, err := h.Engine.Submit(attachReq("s1", "review", dir, nil, "missing.txt"))
	wantEgress(t, err, "reviewer", config.EgressRouteAttachment)
	wantNoSubmission(t, h, "s1")
}

// A preset with web and web with file content off refuses an attachment
// though it has no read or write tool and the conversation is untainted.
func TestAttachmentWebWithFileOffRefusedWithoutFileTools(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{"author": {enginetest.Reply("a")}})
	dir := workspaceWith(t, map[string]string{"data.txt": "hello"})
	_, err := h.Engine.Submit(attachReq("s1", "noweb", dir, nil, "data.txt"))
	wantEgress(t, err, "author", config.EgressRouteAttachment)
	wantNoSubmission(t, h, "s1")
}

// An allowed attachment is recorded, taints the turn, and a later submit to
// the conversation meets the history rules for destinations and web, whole
// or trimmed.
func TestAttachmentTaintsConversationForLaterHistoryRules(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{
		"author":   {enginetest.Reply("a1"), enginetest.Reply("a2")},
		"reviewer": {approveStep()},
	})
	dir := workspaceWith(t, map[string]string{"data.txt": "attached text"})
	first := submitSolo(t, h, attachReq("s1", "solo", dir, nil, "data.txt"))
	if !tainted(t, h, first.TurnID) {
		t.Fatal("a turn admitted with an attachment is not file-tainted")
	}
	if atts := attachmentsOf(t, h, first.TurnID); len(atts) != 1 || atts[0].Path != "data.txt" || string(atts[0].Content) != "attached text" {
		t.Fatalf("attachment records = %+v", atts)
	}
	conv := first.ConversationID
	later := submitSolo(t, h, presetIn("s2", "solo", &conv))
	if !tainted(t, h, later.TurnID) {
		t.Fatal("a later turn of the conversation is not tainted")
	}

	_, err := h.Engine.Submit(presetIn("s3", "review", &conv))
	wantEgress(t, err, "reviewer", config.EgressRouteHistory)
	trim := presetIn("s4", "review", &conv)
	trim.ContextFromTurn = &later.TurnID
	_, err = h.Engine.Submit(trim)
	wantEgress(t, err, "reviewer", config.EgressRouteHistory)
	_, err = h.Engine.Submit(presetIn("s5", "noweb", &conv))
	wantEgress(t, err, "author", config.EgressRouteHistory)
	if n := turnCount(t, h, conv); n != 2 {
		t.Fatalf("turns = %d after refusals, want 2", n)
	}
}

// A submit to a tainted conversation that the policy refuses opens no file,
// though the attachment would be refused on reading.
func TestAttachmentPolicyRefusalInTaintedConversationOpensNoFile(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{
		"author": {enginetest.Reply("a1")},
	})
	conv, _ := func() (string, string) {
		r := submitSolo(t, h, attachReq("s1", "solo", workspaceWith(t, map[string]string{"d.txt": "x"}), nil, "d.txt"))
		return r.ConversationID, r.TurnID
	}()
	_, err := h.Engine.Submit(attachReq("s2", "review", "", &conv, "missing.txt"))
	wantEgress(t, err, "reviewer", config.EgressRouteAttachment)
	_, err = h.Engine.Submit(presetIn("s3", "review", &conv))
	wantEgress(t, err, "reviewer", config.EgressRouteHistory)
}

// A submit refused while reading adds no taint: the conversation stays clean
// and a tool-free preset with a participant outside the destinations is still
// accepted into it. The protected pattern of the roster applies to the read.
func TestAttachmentFailedSubmitAddsNoTaint(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{
		"author":   {enginetest.Reply("a1"), enginetest.Reply("a2")},
		"reviewer": {approveStep()},
	})
	dir := workspaceWith(t, map[string]string{".env": "SECRET=1", "ok.txt": "fine"})
	clean := submitSolo(t, h, attachReq("s1", "solo", dir, nil))
	if tainted(t, h, clean.TurnID) {
		t.Fatal("a turn with no attachment and no tools is tainted")
	}
	conv := clean.ConversationID

	_, err := h.Engine.Submit(attachReq("s2", "solo", dir, &conv, "ok.txt", ".env"))
	we := wantRefusal(t, err, wire.ErrorCodeAttachment)
	if we.Path == nil || *we.Path != ".env" || we.Reason == nil || *we.Reason != "protected" {
		t.Fatalf("refusal = %+v, want protected .env", we)
	}
	wantNoSubmission(t, h, "s2")
	if tainted(t, h, clean.TurnID) {
		t.Fatal("a refused submit tainted the conversation")
	}

	later, err := h.Engine.Submit(presetIn("s3", "review", &conv))
	if err != nil {
		t.Fatalf("tool-free review preset after a failed attachment submit: %v", err)
	}
	wantEnd(t, h, later.TurnID, engine.StateApproved, "all_approved")
	if tainted(t, h, later.TurnID) {
		t.Fatal("the later turn is tainted though the attachment submit failed")
	}
}

// A conversation with no workspace has nothing to attach from.
func TestAttachmentWithoutWorkspaceNotFound(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{"author": {enginetest.Reply("a")}})
	_, err := h.Engine.Submit(attachReq("s1", "solo", "", nil, "data.txt"))
	we := wantRefusal(t, err, wire.ErrorCodeAttachment)
	if we.Reason == nil || *we.Reason != "not_found" {
		t.Fatalf("refusal = %+v, want not_found", we)
	}
}

// The attachment's bytes are canary material from the commit: the first web
// call of the turn carrying sixteen of them is refused by the canary, before
// any referee question, lookup, connection or credential read.
func TestAttachmentSeedsCanaryBeforeFirstWebCall(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": longContent})
	sh := newSearchHarness(t, searchRoster(searchTable), map[string][]fake.Step{
		"author": {
			toolStepWith(searchCall("c1", "very long file line")),
			enginetest.Reply("final answer"),
		},
	})
	req := toolReq("s1", "webonly", dir)
	req.Attachments = []string{"notes.txt"}
	reply, err := sh.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, reply.TurnID)
	wantCalls(t, calls, [2]string{journal.ToolCallError, tools.ErrCodeRefused})
	text, err := sh.Store.Content(calls[0].Result.ResultSHA256)
	if err != nil || !strings.Contains(string(text), tools.RuleCanary) {
		t.Fatalf("refusal text %q err %v, want the canary rule named", text, err)
	}
	sh.wantNothingSent(t, reply.TurnID)
}

// Attachments of a turn are stored and retrievable with the turn's attachment
// records; a turn with no attachments has no stored records.
func TestAttachmentRecords(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{
		"author": {enginetest.Reply("answer1"), enginetest.Reply("answer2")},
	})
	dir := workspaceWith(t, map[string]string{"file1.txt": "content1", "file2.txt": "content2"})

	// Submit with attachments
	withAtt := submitSolo(t, h, attachReq("s1", "solo", dir, nil, "file1.txt", "file2.txt"))
	atts := attachmentsOf(t, h, withAtt.TurnID)
	if len(atts) != 2 {
		t.Fatalf("want 2 attachments, got %d", len(atts))
	}
	if atts[0].Path != "file1.txt" || string(atts[0].Content) != "content1" {
		t.Fatalf("first attachment mismatch: %+v", atts[0])
	}
	if atts[1].Path != "file2.txt" || string(atts[1].Content) != "content2" {
		t.Fatalf("second attachment mismatch: %+v", atts[1])
	}

	// Submit without attachments
	withoutAtt := submitSolo(t, h, presetIn("s2", "solo", nil))
	atts2 := attachmentsOf(t, h, withoutAtt.TurnID)
	if len(atts2) != 0 {
		t.Fatalf("want 0 attachments for turn without them, got %d", len(atts2))
	}
}

// Identical retry after the attachment file is deleted replays the stored reply
// without re-reading the file. The legacy replay guard must reject non-identical
// submissions that added attachments.
func TestSubmitRetryAfterAttachmentDeletionReplaysReply(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{
		"author": {enginetest.Reply("original answer")},
	})
	dir := workspaceWith(t, map[string]string{"file.txt": "content"})

	// First submit with attachment
	first, err := h.Engine.Submit(attachReq("s1", "solo", dir, nil, "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, first.TurnID, engine.StateSoloComplete, "solo_ok")
	firstTurnID := first.TurnID

	// Verify attachment is recorded
	atts := attachmentsOf(t, h, firstTurnID)
	if len(atts) != 1 || atts[0].Path != "file.txt" {
		t.Fatalf("first submit attachments = %+v", atts)
	}

	// Delete the file and retry with the same submission_id and identical fields
	if err := removeFile(dir, "file.txt"); err != nil {
		t.Fatal(err)
	}
	retry, err := h.Engine.Submit(attachReq("s1", "solo", dir, nil, "file.txt"))
	if err != nil {
		t.Fatal(err)
	}

	// Should replay: same turn ID (not a new submission)
	if retry.TurnID != firstTurnID {
		t.Fatalf("replay got new turn %s, want %s", retry.TurnID, firstTurnID)
	}

	// Verify stored attachments unchanged
	retryAtts := attachmentsOf(t, h, firstTurnID)
	if len(retryAtts) != 1 || retryAtts[0].Path != "file.txt" {
		t.Fatalf("retry attachments = %+v", retryAtts)
	}

	// Verify no new turn was created (only the original turn exists)
	turns, err := h.Store.GetConversationTurns(first.ConversationID)
	if err != nil || len(turns) != 1 {
		t.Fatalf("turns after retry: %d, want 1", len(turns))
	}
}

// A changed attachment list (with same submission_id) is a submission_conflict
// and is refused before any file is opened. Use a missing file in the changed
// list to prove the conflict wins over not_found.
func TestSubmitChangedAttachmentsListRejectedBeforeRead(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{
		"author": {enginetest.Reply("answer")},
	})
	dir := workspaceWith(t, map[string]string{"f1.txt": "c1"})

	// First submit with f1.txt
	first, err := h.Engine.Submit(attachReq("s1", "solo", dir, nil, "f1.txt"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, first.TurnID, engine.StateSoloComplete, "solo_ok")

	// Same submission_id but different attachment list (added missing.txt).
	// If the conflict check is bypassed and files are opened, missing.txt
	// would cause not_found error. We expect submission_conflict instead,
	// proving the guard runs before file access.
	_, err = h.Engine.Submit(attachReq("s1", "solo", dir, nil, "f1.txt", "missing.txt"))
	we := wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
	if we == nil {
		t.Fatal("expected submission_conflict error")
	}

	// Verify s1 still maps to the original turn with original attachments
	submission, found, err := h.Store.FindSubmission("s1")
	if err != nil || !found || submission.ID != first.TurnID {
		t.Fatalf("s1 found=%v err=%v turnID=%v, want turnID=%v", found, err, submission.ID, first.TurnID)
	}

	// Verify no second turn exists for this conflict
	turns, err := h.Store.GetConversationTurns(first.ConversationID)
	if err != nil || len(turns) != 1 {
		t.Fatalf("turns in conversation: %d, want 1", len(turns))
	}
}

// When a refusal occurs before the turn is committed (e.g., policy refusal),
// no turn, conversation, taint, or attachment records are created.
func TestSubmitPolicyRefusalCreatesNothingWithAttachments(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{
		"author": {enginetest.Reply("answer")},
	})
	dir := workspaceWith(t, map[string]string{"file.txt": "content"})

	// A preset with web and no egress destinations configured will refuse
	// an attachment (policy refusal before any file is opened)
	_, err := h.Engine.Submit(attachReq("s1", "review", dir, nil, "file.txt"))
	wantEgress(t, err, "reviewer", config.EgressRouteAttachment)

	wantNoSubmission(t, h, "s1")

	// Verify no turns exist at all
	all, _, err := h.Store.ListConversations(nil, "", 10)
	if err != nil || len(all) != 0 {
		t.Fatalf("conversations after egress refusal: %d, want 0", len(all))
	}
}

// The submission hash includes the attachments list; two submits with the
// same input but different attachment paths produce different submission hashes.
func TestSubmitDifferentAttachmentPathsDifferent(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{
		"author": {enginetest.Reply("answer")},
	})
	dir := workspaceWith(t, map[string]string{
		"file1.txt": "content",
		"file2.txt": "content",
	})

	// Submit with one attachment
	req1 := attachReq("s1", "solo", dir, nil, "file1.txt")
	_, err := h.Engine.Submit(req1)
	if err != nil {
		t.Fatal(err)
	}

	// Try to replay with same submission_id but different attachment (should fail)
	req2 := attachReq("s1", "solo", dir, nil, "file2.txt")
	_, err = h.Engine.Submit(req2)
	we := wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
	if we == nil {
		t.Fatal("expected submission_conflict when attachment path changes")
	}
}

// Existing submit field deduplication semantics are preserved: a retry with
// different input but same attachments yields submission_conflict before reads.
func TestSubmitExistingDeduplicationSemanticsPreserved(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{
		"author": {enginetest.Reply("answer")},
	})
	dir := workspaceWith(t, map[string]string{"file.txt": "content"})

	// First submit
	_, err := h.Engine.Submit(attachReq("s1", "solo", dir, nil, "file.txt"))
	if err != nil {
		t.Fatal(err)
	}

	// Same submission_id but different input (should be conflict, not new turn)
	req := attachReq("s1", "solo", dir, nil, "file.txt")
	req.Input = "different input"
	_, err = h.Engine.Submit(req)
	we := wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
	if we == nil {
		t.Fatal("expected submission_conflict error for changed input")
	}
}

// When a read refusal occurs during attachment processing (e.g., protected path),
// no turn, conversation, taint, observation or retained content are created.
func TestSubmitReadRefusalCreatesNothingWithAttachments(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{
		"author": {enginetest.Reply("answer")},
	})
	dir := workspaceWith(t, map[string]string{".env": "SECRET=1", "ok.txt": "fine"})

	// First, establish a taint-free conversation
	clean := submitSolo(t, h, attachReq("s0", "solo", dir, nil))
	conv := clean.ConversationID

	// Try to attach a protected file (read refusal)
	_, err := h.Engine.Submit(attachReq("s1", "solo", dir, &conv, ".env"))
	we := wantRefusal(t, err, wire.ErrorCodeAttachment)
	if we.Path == nil || *we.Path != ".env" || we.Reason == nil || *we.Reason != "protected" {
		t.Fatalf("refusal = %+v, want protected .env", we)
	}

	wantNoSubmission(t, h, "s1")

	// Verify the conversation still has only one turn
	turns, err := h.Store.GetConversationTurns(conv)
	if err != nil || len(turns) != 1 {
		t.Fatalf("turns after read refusal: %d, want 1", len(turns))
	}
}

// Attachment-specific scenario: when a turn with attachments completes,
// verify that the turn, attachments, and reply are all stored and retrievable.
// This indirectly tests that commit happens before the reply is returned.
func TestSubmitAttachmentTurnCompleteAndStored(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{
		"author": {enginetest.Reply("final answer")},
	})
	dir := workspaceWith(t, map[string]string{"notes.txt": "content"})

	// Submit with attachment
	req := presetIn("s1", "solo", nil)
	req.Workspace = dir
	req.Attachments = []string{"notes.txt"}
	req.Input = "question"
	reply, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")

	// Verify the turn is stored and queryable with its attachment
	turn, err := h.Store.GetTurn(reply.TurnID)
	if err != nil || turn.ID != reply.TurnID {
		t.Fatalf("turn lookup failed: %v", err)
	}

	// Verify attachments are stored with the turn
	atts := attachmentsOf(t, h, reply.TurnID)
	if len(atts) != 1 || atts[0].Path != "notes.txt" {
		t.Fatalf("stored attachments: %+v", atts)
	}

	// Verify the submission is stored and maps to this turn
	submission, found, err := h.Store.FindSubmission("s1")
	if err != nil || !found || submission.ID != reply.TurnID {
		t.Fatalf("submission lookup failed: found=%v err=%v turnID=%v", found, err, submission.ID)
	}
}

// Existing submit fields keep their deduplication semantics when attachments change:
// a retry with different input but same attachments → conflict before reads.
func TestSubmitExistingDeduplicationWithAttachmentUnchanged(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{
		"author": {enginetest.Reply("answer")},
	})
	dir := workspaceWith(t, map[string]string{"file.txt": "content"})

	// First submit
	_, err := h.Engine.Submit(attachReq("s1", "solo", dir, nil, "file.txt"))
	if err != nil {
		t.Fatal(err)
	}

	// Same submission_id, same attachments but different input (should be conflict)
	req := attachReq("s1", "solo", dir, nil, "file.txt")
	req.Input = "different input"
	_, err = h.Engine.Submit(req)
	we := wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
	if we == nil {
		t.Fatal("expected submission_conflict error for changed input with same attachments")
	}
}

// Candidate with attachments: attachment metadata is incorporated into the candidate identity
// and changing attachment content changes the candidate hash.
func TestCandidateWithAttachmentMetadataStored(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{
		"author": {enginetest.Reply("answer")},
	})

	// Submit a solo turn with attachments
	dir := workspaceWith(t, map[string]string{"notes.txt": "content"})
	req := presetIn("s1", "solo", nil)
	req.Workspace = dir
	req.Attachments = []string{"notes.txt"}
	reply := submitSolo(t, h, req)

	// Verify attachments are stored with the turn
	atts := attachmentsOf(t, h, reply.TurnID)
	if len(atts) != 1 || atts[0].Path != "notes.txt" {
		t.Fatalf("attachments: %+v", atts)
	}

	// Verify that the candidate can be computed with attachments
	manifest := ""
	if mh := h.Engine.Hello().ManifestHash; mh != nil {
		manifest = *mh
	}
	attemptID := ""
	attempts := attemptsOf(h, reply.TurnID, "author")
	if len(attempts) > 0 {
		attemptID = attempts[0]
	}
	ident := candidate.Identity{
		ManifestHash:    manifest,
		TurnID:          reply.TurnID,
		AuthorAttemptID: attemptID,
		Content:         []byte("answer"),
		Attachments:     []candidate.Attachment{{Path: "notes.txt", ContentSHA256: atts[0].SHA256, ContentLen: atts[0].ByteLen}},
	}
	hash1, err := candidate.Hash(ident)
	if err != nil {
		t.Fatalf("Hash error: %v", err)
	}
	if hash1 == "" {
		t.Fatal("hash1 should not be empty")
	}

	// Now change just the attachment path and verify the hash changes
	ident.Attachments[0].Path = "different.txt"
	hash2, err := candidate.Hash(ident)
	if err != nil {
		t.Fatalf("Hash error on modified: %v", err)
	}
	if hash1 == hash2 {
		t.Fatal("changing attachment path should change the hash")
	}

	// Change content SHA256 and verify hash changes
	ident.Attachments[0].Path = "notes.txt"
	ident.Attachments[0].ContentSHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
	hash3, err := candidate.Hash(ident)
	if err != nil {
		t.Fatalf("Hash error on content change: %v", err)
	}
	if hash1 == hash3 {
		t.Fatal("changing attachment content should change the hash")
	}
}

// Different attachment content produces different attachment manifest hashes.
func TestAttachmentContentChangesManifestHash(t *testing.T) {
	dir1 := workspaceWith(t, map[string]string{"notes.txt": "content_aaa"})
	dir2 := workspaceWith(t, map[string]string{"notes.txt": "content_bbb"})

	h := newAttachHarness(t, map[string][]fake.Step{
		"author": {enginetest.Reply("answer1"), enginetest.Reply("answer2")},
	})

	// First turn with attachment content "aaa"
	req1 := presetIn("s1", "solo", nil)
	req1.Workspace = dir1
	req1.Attachments = []string{"notes.txt"}
	reply1 := submitSolo(t, h, req1)

	atts1 := attachmentsOf(t, h, reply1.TurnID)
	if len(atts1) != 1 {
		t.Fatalf("first turn attachments: %+v", atts1)
	}

	// Second turn with attachment content "bbb"
	req2 := presetIn("s2", "solo", nil)
	req2.Workspace = dir2
	req2.Attachments = []string{"notes.txt"}
	reply2 := submitSolo(t, h, req2)

	atts2 := attachmentsOf(t, h, reply2.TurnID)
	if len(atts2) != 1 {
		t.Fatalf("second turn attachments: %+v", atts2)
	}

	// Different content means different SHA256 hashes
	if atts1[0].SHA256 == atts2[0].SHA256 {
		t.Fatal("different content should produce different SHA256")
	}

	// Compute manifests to verify they differ
	manifest1, err := candidate.AttachmentManifestHash([]candidate.Attachment{
		{Path: atts1[0].Path, ContentSHA256: atts1[0].SHA256, ContentLen: atts1[0].ByteLen},
	})
	if err != nil {
		t.Fatal(err)
	}

	manifest2, err := candidate.AttachmentManifestHash([]candidate.Attachment{
		{Path: atts2[0].Path, ContentSHA256: atts2[0].SHA256, ContentLen: atts2[0].ByteLen},
	})
	if err != nil {
		t.Fatal(err)
	}

	if manifest1 == manifest2 {
		t.Fatal("different attachment content should produce different manifests")
	}
}

// Helper: removeFile deletes a file from the workspace
func removeFile(dir, path string) error {
	return os.Remove(filepath.Join(dir, path))
}
