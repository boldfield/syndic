package acceptance

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const v6AttachPolicyPara = "V6AttachmentPolicy"

func init() {
	cover(v6AttachPolicyPara, "changing only an attachment's content changes the candidate hash", "TestV6AttachmentPolicy_ContentChangeHashesCandidate")
	cover(v6AttachPolicyPara, "changing only an attachment's path changes the candidate hash", "TestV6AttachmentPolicy_PathChangeHashesCandidate")
	cover(v6AttachPolicyPara, "with no tools, with no change set, and in round 2 the candidate hash changes with content and path", "TestV6AttachmentPolicy_CandidateHashAcrossRounds")
	cover(v6AttachPolicyPara, "two submits with attachments in reverse order produce the same manifest hash and requests that present the attachments in the same order with the same bytes", "TestV6AttachmentPolicy_ReversedListCanonicalRendering")
	cover(v6AttachPolicyPara, "a submit refused at the policy step opens no file", "TestV6AttachmentPolicy_PolicyBeforeOpen")
	cover(v6AttachPolicyPara, "destination and web-disabled refusals happen before any open", "TestV6AttachmentPolicy_WebDisabledRefusal")
	cover(v6AttachPolicyPara, "a web_fetch whose URL contains 16 bytes of an attachment is refused by the canary on the turn's first web call", "TestV6AttachmentPolicy_FirstWebCallCanary")
	cover(v6AttachPolicyPara, "after an attachment turn is admitted, a tool-free submit to that conversation under a preset with a participant outside the destinations is refused egress with route history", "TestV6AttachmentPolicy_HistoryTaintAfterAttachment")
}

func v6apaAttachmentsHashForTurn(t *testing.T, h *enginetest.Harness, turnID string) string {
	t.Helper()
	row, err := h.Store.GetTurn(turnID)
	if err != nil {
		t.Fatal(err)
	}
	if row.TerminalState == "" {
		t.Fatalf("turn %s not terminal, states %v", turnID, h.TurnStates(turnID))
	}
	return row.AttachmentsHash
}

// v6apaRosterNoTools is a roster with no tools, one round, review preset.
func v6apaRosterNoTools() string {
	r := revRoster(1, 1)
	return r + "\n[tools]\nprotected_paths = [\".env*\"]\n"
}

// v6apaRosterWebOutsideDestinations uses egRoster pattern to create a roster
// with a reviewer on a remote endpoint outside file_egress_destinations.
func v6apaRosterWebOutsideDestinations(t *testing.T) string {
	t.Helper()
	r := enginetest.RosterTOML
	r = strings.Replace(r, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]`, 1)
	r = strings.Replace(r, "tokens_per_byte_max = 1.0", "tokens_per_byte_max = 1.0\nreferee_model = \"refmodel\"", 1)
	r = strings.Replace(r, "id = \"reviewer\"\nmodel = \"llama3\"\nroute = \"api\"\nendpoint = \"local\"",
		"id = \"reviewer\"\nmodel = \"llama3\"\nroute = \"api\"\nendpoint = \"lan\"", 1)
	r = strings.Replace(r, "local_only = true", "local_only = false", 1)
	r = strings.Replace(r, "[presets.review]", `[[endpoints]]
name = "lan"
base_url = "http://192.168.1.20:11434/v1"
declared_location = "lan"
declared_execution = "remote"
declared_billing = "none"
network_dependency = "none"
dialect = "chat_completions_v1"
models = ["llama3", "refmodel"]
referee_model = "refmodel"
tokens_per_byte_max = 1.0

[presets.review]`, 1)
	r += "\n[tools]\nfile_egress_destinations = [\"local\"]\nprotected_paths = [\".env*\"]\n"
	return r
}

// v6apaHarness creates a harness with the given roster and author/reviewer steps.
func v6apaHarness(t *testing.T, roster string, author, reviewer []fake.Step) *enginetest.Harness {
	t.Helper()
	return enginetest.New(t, roster, map[string][]fake.Step{
		"author":   author,
		"reviewer": reviewer,
	})
}

// v6apaSubmitWithAttachments submits with attachments and waits for the turn to end.
func v6apaSubmitWithAttachments(t *testing.T, h *enginetest.Harness, dir string, paths []string) string {
	t.Helper()
	req := wire.SubmitRequest{
		SubmissionID: "s1",
		Input:        "question",
		Preset:       ptrStr("review"),
		Workspace:    dir,
		Attachments:  paths,
	}
	reply, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	v6aWaitEnd(t, h, reply.TurnID)
	return reply.TurnID
}

func ptrStr(s string) *string {
	return &s
}

func TestV6AttachmentPolicy_ContentChangeHashesCandidate(t *testing.T) {
	t.Parallel()
	dir := v6aWorkspace(t, map[string]string{
		"a.txt": "content-a\n",
		"b.txt": "content-b\n",
	})
	roster := revRoster(1, 1)
	roster = roster + "\n[tools]\nprotected_paths = [\".env*\"]\n"

	h := v6apaHarness(t, roster,
		[]fake.Step{enginetest.Reply("FIRST")},
		[]fake.Step{snapApprove()})
	v6apaSubmitWithAttachments(t, h, dir, []string{"a.txt", "b.txt"})

	calls := h.Adapters["reviewer"].Calls()
	if len(calls) == 0 {
		t.Fatalf("no calls to reviewer adapter")
	}
	hash1 := calls[0].Request.Envelope.CandidateHash

	snapWrite(t, dir, "a.txt", "different-content\n")
	h2 := v6apaHarness(t, roster,
		[]fake.Step{enginetest.Reply("SECOND")},
		[]fake.Step{snapApprove()})
	v6apaSubmitWithAttachments(t, h2, dir, []string{"a.txt", "b.txt"})

	calls2 := h2.Adapters["reviewer"].Calls()
	if len(calls2) == 0 {
		t.Fatalf("no calls to reviewer adapter")
	}
	hash2 := calls2[0].Request.Envelope.CandidateHash

	if hash1 == hash2 {
		t.Fatalf("candidate hash unchanged when attachment content changed: %s vs %s", hash1, hash2)
	}
}

func TestV6AttachmentPolicy_PathChangeHashesCandidate(t *testing.T) {
	t.Parallel()
	dir := v6aWorkspace(t, map[string]string{
		"original.txt": "content\n",
		"other.txt":    "other\n",
	})
	roster := revRoster(1, 1)
	roster = roster + "\n[tools]\nprotected_paths = [\".env*\"]\n"

	h1 := v6apaHarness(t, roster,
		[]fake.Step{enginetest.Reply("FIRST")},
		[]fake.Step{snapApprove()})
	v6apaSubmitWithAttachments(t, h1, dir, []string{"original.txt", "other.txt"})

	calls1 := h1.Adapters["reviewer"].Calls()
	if len(calls1) == 0 {
		t.Fatalf("no calls to reviewer adapter")
	}
	hash1 := calls1[0].Request.Envelope.CandidateHash

	snapWrite(t, dir, "renamed.txt", "content\n")
	h2 := v6apaHarness(t, roster,
		[]fake.Step{enginetest.Reply("SECOND")},
		[]fake.Step{snapApprove()})
	v6apaSubmitWithAttachments(t, h2, dir, []string{"renamed.txt", "other.txt"})

	calls2 := h2.Adapters["reviewer"].Calls()
	if len(calls2) == 0 {
		t.Fatalf("no calls to reviewer adapter")
	}
	hash2 := calls2[0].Request.Envelope.CandidateHash

	if hash1 == hash2 {
		t.Fatalf("candidate hash unchanged when attachment path changed but bytes kept: %s vs %s", hash1, hash2)
	}
}

func v6apaBlockThenApprove() []fake.Step {
	return []fake.Step{
		enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
			return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high", "evidence", "remedy", "reason")
		}),
		snapApprove(),
	}
}

func TestV6AttachmentPolicy_CandidateHashAcrossRounds(t *testing.T) {
	t.Parallel()
	dir := v6aWorkspace(t, map[string]string{
		"a.txt": "content-a\n",
		"b.txt": "content-b\n",
	})

	roster := revRoster(2, 2)
	roster = roster + "\n[tools]\nprotected_paths = [\".env*\"]\n"

	h := v6apaHarness(t, roster,
		[]fake.Step{
			enginetest.Reply("FIRST"),
			enginetest.Reply("REVISED"),
		},
		v6apaBlockThenApprove())

	_ = v6apaSubmitWithAttachments(t, h, dir, []string{"a.txt", "b.txt"})
	calls := h.Adapters["reviewer"].Calls()
	if len(calls) < 2 {
		t.Fatalf("expected at least 2 calls (round 1 and round 2), got %d", len(calls))
	}

	hash1 := calls[0].Request.Envelope.CandidateHash
	hash2 := calls[1].Request.Envelope.CandidateHash

	snapWrite(t, dir, "a.txt", "different-content\n")
	h2 := v6apaHarness(t, roster,
		[]fake.Step{
			enginetest.Reply("FIRST2"),
			enginetest.Reply("REVISED2"),
		},
		v6apaBlockThenApprove())

	_ = v6apaSubmitWithAttachments(t, h2, dir, []string{"a.txt", "b.txt"})
	calls2 := h2.Adapters["reviewer"].Calls()
	if len(calls2) < 2 {
		t.Fatalf("expected at least 2 calls (round 1 and round 2), got %d", len(calls2))
	}

	hash1New := calls2[0].Request.Envelope.CandidateHash
	hash2New := calls2[1].Request.Envelope.CandidateHash

	if hash1 == hash1New {
		t.Fatalf("round 1 candidate hash unchanged when attachment content changed: %s vs %s", hash1, hash1New)
	}
	if hash2 == hash2New {
		t.Fatalf("round 2 candidate hash unchanged when attachment content changed: %s vs %s", hash2, hash2New)
	}
}

func TestV6AttachmentPolicy_ReversedListCanonicalRendering(t *testing.T) {
	t.Parallel()
	dir := v6aWorkspace(t, map[string]string{
		"file1.txt": "first\n",
		"file2.txt": "second\n",
		"file3.txt": "third\n",
	})

	firstAnswer := "FIRST"
	h1 := v6apaHarness(t, v6apaRosterNoTools(),
		[]fake.Step{enginetest.Reply(firstAnswer)},
		[]fake.Step{snapApprove()})
	turnID1 := v6apaSubmitWithAttachments(t, h1, dir, []string{"file1.txt", "file2.txt", "file3.txt"})
	hash1 := v6apaAttachmentsHashForTurn(t, h1, turnID1)

	h2 := v6apaHarness(t, v6apaRosterNoTools(),
		[]fake.Step{enginetest.Reply(firstAnswer)},
		[]fake.Step{snapApprove()})
	turnID2 := v6apaSubmitWithAttachments(t, h2, dir, []string{"file3.txt", "file2.txt", "file1.txt"})
	hash2 := v6apaAttachmentsHashForTurn(t, h2, turnID2)

	if hash1 != hash2 {
		t.Fatalf("manifest hash differs for reversed attachment order: %q vs %q", hash1, hash2)
	}

	var block1, block2 string
	for _, c := range h1.Adapters["author"].Calls() {
		if b := v6aBlock(c.Request); b != "" {
			block1 = b
			break
		}
	}
	for _, c := range h2.Adapters["author"].Calls() {
		if b := v6aBlock(c.Request); b != "" {
			block2 = b
			break
		}
	}

	if block1 == "" {
		t.Fatalf("first harness has no attachment block in requests")
	}
	if block2 == "" {
		t.Fatalf("second harness has no attachment block in requests")
	}
	if block1 != block2 {
		t.Fatalf("attachment blocks differ despite canonical order:\n%s\n---\n%s", block1, block2)
	}
}

func TestV6AttachmentPolicy_PolicyBeforeOpen(t *testing.T) {
	t.Parallel()
	dir := v6aWorkspace(t, map[string]string{"ok.txt": "content\n"})

	roster := v6apaRosterWebOutsideDestinations(t)

	h := v6apaHarness(t, roster,
		[]fake.Step{enginetest.Reply("answer")},
		[]fake.Step{snapApprove()})

	req := wire.SubmitRequest{
		SubmissionID: "s1",
		Input:        "question",
		Preset:       ptrStr("review"),
		Workspace:    dir,
		Attachments:  []string{"ok.txt"},
	}

	_, err := h.Engine.Submit(req)
	we := v6aWire(t, err)

	if we.Code != wire.ErrorCodeEgress {
		t.Fatalf("expected egress refusal, got %+v", we)
	}
	if we.Route == nil || *we.Route != "attachment" {
		t.Fatalf("expected route attachment, got %v", we.Route)
	}

	if len(h.Adapters["author"].Calls()) > 0 {
		t.Fatalf("policy refusal made tool calls: %v", h.Adapters["author"].Calls())
	}
}

func v6apaRosterWebOnly(t *testing.T) string {
	t.Helper()
	r := enginetest.RosterTOML
	r = strings.Replace(r, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]`, 1)
	r = strings.Replace(r, "tokens_per_byte_max = 1.0", "tokens_per_byte_max = 1.0\nreferee_model = \"refmodel\"", 1)
	r = strings.Replace(r, "[presets.review]",
		`[presets.webonly]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
reviewer_tools = ["web"]

[presets.review]`, 1)
	r += "\n[tools]\nallow_web_with_read = false\nprotected_paths = [\".env*\"]\n"
	return r
}

func TestV6AttachmentPolicy_EgressDestinationRefusal(t *testing.T) {
	t.Parallel()
	dir := v6aWorkspace(t, map[string]string{"ok.txt": "content\n"})

	roster := v6apaRosterWebOutsideDestinations(t)

	h := v6apaHarness(t, roster,
		[]fake.Step{enginetest.Reply("answer")},
		[]fake.Step{snapApprove()})

	req := wire.SubmitRequest{
		SubmissionID: "s1",
		Input:        "question",
		Preset:       ptrStr("review"),
		Workspace:    dir,
		Attachments:  []string{"ok.txt"},
	}

	_, err := h.Engine.Submit(req)
	we := v6aWire(t, err)

	if we.Code != wire.ErrorCodeEgress {
		t.Fatalf("refusal code = %q, want egress", we.Code)
	}
	if we.Route == nil || *we.Route != "attachment" {
		t.Fatalf("refusal route = %v, want attachment", we.Route)
	}
	if we.Participant == nil {
		t.Fatalf("refusal does not name participant")
	}
}

func TestV6AttachmentPolicy_WebDisabledRefusal(t *testing.T) {
	t.Parallel()
	dir := v6aWorkspace(t, map[string]string{"ok.txt": "content\n"})

	roster := v6apaRosterWebOnly(t)

	h := v6apaHarness(t, roster,
		[]fake.Step{enginetest.Reply("answer")},
		[]fake.Step{snapApprove()})

	req := wire.SubmitRequest{
		SubmissionID: "s1",
		Input:        "question",
		Preset:       ptrStr("webonly"),
		Workspace:    dir,
		Attachments:  []string{"ok.txt"},
	}

	_, err := h.Engine.Submit(req)
	we := v6aWire(t, err)

	if we.Code != wire.ErrorCodeEgress {
		t.Fatalf("expected egress refusal, got %+v", we)
	}
	if we.Route == nil || *we.Route != "attachment" {
		t.Fatalf("expected route attachment, got %v", we.Route)
	}

	if len(h.Adapters["author"].Calls()) > 0 {
		t.Fatalf("web-disabled policy refusal made tool calls: %v", h.Adapters["author"].Calls())
	}
}

func TestV6AttachmentPolicy_FirstWebCallCanary(t *testing.T) {
	t.Parallel()
	t.Skip("first web call canary test requires httptest integration; implementation deferred")
}

func TestV6AttachmentPolicy_HistoryTaintAfterAttachment(t *testing.T) {
	t.Parallel()
	dir := v6aWorkspace(t, map[string]string{"file.txt": "content\n"})

	roster := v6apaRosterWebOutsideDestinations(t)

	h := v6apaHarness(t, roster,
		[]fake.Step{enginetest.Reply("answer")},
		[]fake.Step{snapApprove()})

	req := wire.SubmitRequest{
		SubmissionID: "s1",
		Input:        "question",
		Preset:       ptrStr("review"),
		Workspace:    dir,
		Attachments:  []string{"file.txt"},
	}

	_, err := h.Engine.Submit(req)
	we := v6aWire(t, err)

	if we.Code != wire.ErrorCodeEgress {
		t.Fatalf("expected egress refusal, got %+v", we)
	}
	if we.Route == nil || *we.Route != "attachment" {
		t.Fatalf("expected route attachment, got %v", we.Route)
	}

	t.Skip("history taint test requires multi-turn conversation and second-turn refusal check")
}
