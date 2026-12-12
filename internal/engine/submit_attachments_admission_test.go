package engine_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/candidate"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// admissionTables are the records a committed attachment submit writes; a
// refused submit leaves every count as it found it.
var admissionTables = []string{"turns", "conversations", "turn_attachments", "observations", "tool_content", "events", "history_documents"}

func tableCounts(t *testing.T, h *enginetest.Harness) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, table := range admissionTables {
		var n int
		if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		counts[table] = n
	}
	return counts
}

func wantUnchanged(t *testing.T, h *enginetest.Harness, before map[string]int) {
	t.Helper()
	if after := tableCounts(t, h); !reflect.DeepEqual(before, after) {
		t.Fatalf("a refused submit wrote records: before %v, after %v", before, after)
	}
}

// An identical retry after the attachment file is gone replays the original
// reply without reading, a second turn or a model call.
func TestSubmitAttachmentRetryAfterDeletionReplays(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{"author": {enginetest.Reply("a1"), enginetest.Reply("unused")}})
	dir := workspaceWith(t, map[string]string{"data.txt": "attached text"})
	req := attachReq("s1", "solo", dir, nil, "data.txt")
	first := submitSolo(t, h, req)
	calls := len(h.Adapters["author"].Calls())
	counts := tableCounts(t, h)

	if err := os.Remove(filepath.Join(dir, "data.txt")); err != nil {
		t.Fatal(err)
	}
	again, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatalf("retry after deletion: %v", err)
	}
	if !reflect.DeepEqual(again, first) {
		t.Fatalf("replayed reply = %+v, want %+v", again, first)
	}
	if got := len(h.Adapters["author"].Calls()); got != calls {
		t.Fatalf("author calls = %d after the replay, want %d", got, calls)
	}
	wantUnchanged(t, h, counts)
	if atts := attachmentsOf(t, h, first.TurnID); len(atts) != 1 || string(atts[0].Content) != "attached text" {
		t.Fatalf("stored attachments = %+v", atts)
	}
}

// A changed attachment list, or any other changed member beside the same
// list, is a conflict decided before any file is opened: the changed lists
// name files that do not exist, and the conflict still wins.
func TestSubmitChangedAttachmentsConflictBeforeReads(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{"author": {enginetest.Reply("a1")}})
	dir := workspaceWith(t, map[string]string{"a.txt": "one"})
	first := submitSolo(t, h, attachReq("s1", "solo", dir, nil, "a.txt"))
	counts := tableCounts(t, h)

	for name, paths := range map[string][]string{
		"added":   {"a.txt", "missing.txt"},
		"removed": nil,
		"renamed": {"gone.txt"},
	} {
		_, err := h.Engine.Submit(attachReq("s1", "solo", dir, nil, paths...))
		we := wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
		if we.TurnID == nil || *we.TurnID != first.TurnID {
			t.Fatalf("%s: conflict = %+v, want turn %s", name, we, first.TurnID)
		}
	}
	other := attachReq("s1", "solo", dir, nil, "a.txt")
	other.Input = "another input"
	_, err := h.Engine.Submit(other)
	_ = wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
	otherPreset := attachReq("s1", "review", dir, nil, "a.txt")
	_, err = h.Engine.Submit(otherPreset)
	_ = wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)

	wantUnchanged(t, h, counts)
	row, found, err := h.Store.FindSubmission("s1")
	if err != nil || !found || row.ID != first.TurnID {
		t.Fatalf("s1 maps to %+v, %v, %v", row, found, err)
	}
	if atts := attachmentsOf(t, h, first.TurnID); len(atts) != 1 || atts[0].Path != "a.txt" {
		t.Fatalf("stored attachments = %+v", atts)
	}
}

// Every admission failure of an attachment submit leaves no turn,
// conversation, taint, observation, attachment or content behind.
func TestSubmitAttachmentAdmissionFailuresLeaveNothing(t *testing.T) {
	h := attachedHarness(t, map[string][]fake.Step{"author": {enginetest.Reply("a")}})
	// Seed the tables with one admitted turn, then compare around each refusal.
	seed := workspaceWith(t, map[string]string{"seed.txt": "seed"})
	submitSolo(t, h, attachReq("seed", "solo", seed, nil, "seed.txt"))
	before := tableCounts(t, h)

	dir := workspaceWith(t, map[string]string{".env": "SECRET=1", "ok.txt": "fine", "big.txt": string(make([]byte, 40000))})
	over := attachReq("over", "solo", dir, nil, "ok.txt", "big.txt")
	over.Input = string(make([]byte, 80000))
	cases := map[string]struct {
		req  wire.SubmitRequest
		code string
	}{
		"policy":  {attachReq("p", "webreview", dir, nil, "ok.txt"), wire.ErrorCodeEgress},
		"read":    {attachReq("r", "solo", dir, nil, "ok.txt", ".env"), wire.ErrorCodeAttachment},
		"missing": {attachReq("m", "solo", dir, nil, "ok.txt", "nope.txt"), wire.ErrorCodeAttachment},
		"budget":  {over, wire.ErrorCodeBudget},
	}
	for name, c := range cases {
		_, err := h.Engine.Submit(c.req)
		if _, ok := err.(*wire.Error); !ok {
			t.Fatalf("%s: err = %v", name, err)
		}
		if we := err.(*wire.Error); string(we.Code) != c.code {
			t.Fatalf("%s: code = %q, want %q", name, we.Code, c.code)
		}
		wantNoSubmission(t, h, c.req.SubmissionID)
		wantUnchanged(t, h, before)
	}
	var tainted int
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM turns WHERE file_tainted`).Scan(&tainted); err != nil || tainted != 1 {
		t.Fatalf("tainted turns = %d, %v, want only the seed turn", tainted, err)
	}
}

// The adapter's first call happens after the turn, its attachment records,
// the snapshot base and the taint are durable, and the submission replays.
func TestSubmitAttachmentCommitPrecedesDispatch(t *testing.T) {
	var first, seen bool
	var check func(transport.CompleteRequest) string
	var h *enginetest.Harness
	check = func(transport.CompleteRequest) string {
		if first {
			return "later"
		}
		first = true
		row, found, err := h.Store.FindSubmission("s1")
		if err != nil || !found {
			t.Errorf("dispatch before the submission committed: %v, %v", found, err)
			return "x"
		}
		if atts, err := h.Store.TurnAttachments(row.ID); err != nil || len(atts) != 1 {
			t.Errorf("dispatch before attachments committed: %v, %v", atts, err)
		}
		turn, err := h.Store.GetTurn(row.ID)
		if err != nil || !turn.FileTainted {
			t.Errorf("dispatch before the taint committed: %+v, %v", turn, err)
		}
		var obs int
		if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM observations WHERE turn_id = ?`, row.ID).Scan(&obs); err != nil || obs != 1 {
			t.Errorf("dispatch before the snapshot base committed: %d, %v", obs, err)
		}
		seen = true
		return "reply"
	}
	h = newAttachHarness(t, map[string][]fake.Step{"author": {enginetest.ReplyFunc(check)}})
	dir := workspaceWith(t, map[string]string{"data.txt": "attached text"})
	submitSolo(t, h, attachReq("s1", "solo", dir, nil, "data.txt"))
	if !seen {
		t.Fatal("the adapter was never called")
	}
}

// The candidate hash of a reviewed attachment turn binds the attachments'
// path and content, in the first round and after a revision.
func TestCandidateHashBindsAttachments(t *testing.T) {
	roster := strings.Replace(egressRoster(t, "lan"), "max_rounds = 0", "max_rounds = 2", 1)
	h := newEgressHarness(t, roster, map[string][]fake.Step{
		"author":   {enginetest.Reply("answer one"), enginetest.Reply("answer two")},
		"reviewer": {blockStep("b1"), v2Verdict("1", "approve", "", "b1 withdrawn")},
	})
	dir := workspaceWith(t, map[string]string{"f.txt": "body"})
	reply := submitReply(t, h, attachReq("s1", "review", dir, nil, "f.txt"))
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	calls := h.Adapters["reviewer"].Calls()
	if len(calls) != 2 {
		t.Fatalf("reviewer calls = %d, want 2", len(calls))
	}
	manifest := ""
	if mh := h.Engine.Hello().ManifestHash; mh != nil {
		manifest = *mh
	}
	stored := attachmentsOf(t, h, reply.TurnID)
	meta := candidate.Attachment{Path: stored[0].Path, ContentSHA256: stored[0].SHA256, ContentLen: stored[0].ByteLen}
	want := func(text string, round int, with ...candidate.Attachment) string {
		got, err := candidate.Hash(candidate.Identity{
			ManifestHash:    manifest,
			TurnID:          reply.TurnID,
			AuthorAttemptID: attemptsOf(h, reply.TurnID, "author")[round],
			ContextHash:     reply.ContextHash,
			Round:           round,
			Content:         []byte(text),
			Attachments:     with,
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	pathOnly, contentOnly := meta, meta
	pathOnly.Path = "g.txt"
	contentOnly.ContentSHA256 = "00" + meta.ContentSHA256[2:]
	for round, text := range []string{"answer one", "answer two"} {
		got := calls[round].Request.Envelope.CandidateHash
		if got != want(text, round, meta) {
			t.Fatalf("round %d hash = %s, want the identity with its attachments", round, got)
		}
		for name, other := range map[string][]candidate.Attachment{"none": nil, "path": {pathOnly}, "content": {contentOnly}} {
			if got == want(text, round, other...) {
				t.Fatalf("round %d hash ignores a %s change of the attachments", round, name)
			}
		}
	}
}

// A provisional-deadline refusal comes after the attachment is read and the
// conversation work has begun, and still leaves nothing behind.
func TestSubmitAttachmentProvisionalRefusalLeavesNothing(t *testing.T) {
	roster := strings.Replace(egressRoster(t, "lan"), "provisional = false", "provisional = true", 1)
	h := newEgressHarness(t, roster, map[string][]fake.Step{"author": {enginetest.Reply("a")}})
	dir := workspaceWith(t, map[string]string{"ok.txt": "fine"})
	before := tableCounts(t, h)

	_, err := h.Engine.Submit(attachReq("p", "solo", dir, nil, "ok.txt"))
	_ = wantRefusal(t, err, wire.ErrorCodeProvisional)
	wantNoSubmission(t, h, "p")
	wantUnchanged(t, h, before)
	if n := len(h.Adapters["author"].Calls()); n != 0 {
		t.Fatalf("author calls = %d, want 0", n)
	}
}

// A solo turn's attachment hash is stored with the turn and matches the
// manifest of its attachments.
func TestSoloAttachmentHashStored(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{"author": {enginetest.Reply("solo answer")}})
	dir := workspaceWith(t, map[string]string{"f.txt": "content"})
	reply := submitSolo(t, h, attachReq("s1", "solo", dir, nil, "f.txt"))

	turn, err := h.Store.GetTurn(reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}

	stored := attachmentsOf(t, h, reply.TurnID)
	manifest := make([]candidate.Attachment, len(stored))
	for i, a := range stored {
		manifest[i] = candidate.Attachment{Path: a.Path, ContentSHA256: a.SHA256, ContentLen: a.ByteLen}
	}
	want, err := candidate.AttachmentManifestHash(manifest)
	if err != nil {
		t.Fatal(err)
	}

	if turn.AttachmentsHash != want {
		t.Fatalf("turn AttachmentsHash = %q, want %q", turn.AttachmentsHash, want)
	}
}

// A solo turn without attachments has attachment hash "none".
func TestSoloNoAttachmentsHashNone(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{"author": {enginetest.Reply("answer")}})
	dir := workspaceWith(t, map[string]string{})
	reply := submitSolo(t, h, attachReq("s1", "solo", dir, nil))

	turn, err := h.Store.GetTurn(reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}

	if turn.AttachmentsHash != "none" {
		t.Fatalf("turn AttachmentsHash = %q, want %q", turn.AttachmentsHash, "none")
	}
}
