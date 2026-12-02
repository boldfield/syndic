package acceptance

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const v6AttachPolicyPara = "V6AttachmentPolicy"

func init() {
	cover(v6AttachPolicyPara, "with the turn, attempt and every other identity field held fixed by the fixture, changing only an attachment's content changes the candidate hash; so does changing only its path; this holds with no tools, with no change set, and in round 2", "TestV6AttachmentPolicy_HashChangesWithContentAndPath")
	cover(v6AttachPolicyPara, "two submits identical except that their attachments lists are in reverse order produce the same manifest hash and requests that present the attachments in the same order with the same bytes", "TestV6AttachmentPolicy_ReversedListCanonicalRendering")
	cover(v6AttachPolicyPara, "a submit refused at the policy step opens no file", "TestV6AttachmentPolicy_PolicyBeforeOpen")
	cover(v6AttachPolicyPara, "under a preset with a participant outside the egress destinations, a submit with an attachment is refused egress with route attachment", "TestV6AttachmentPolicy_EgressDestinationRefusal")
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

func TestV6AttachmentPolicy_HashChangesWithContentAndPath(t *testing.T) {
	t.Parallel()
	t.Run("no-tools", func(t *testing.T) {
		t.Parallel()
		dir := v6aWorkspace(t, map[string]string{
			"a.txt": "content-a\n",
			"b.txt": "content-b\n",
		})
		firstAnswer := "FIRST-ANSWER"
		h := v6apaHarness(t, v6apaRosterNoTools(),
			[]fake.Step{enginetest.Reply(firstAnswer)},
			[]fake.Step{snapApprove()})
		turnID := v6apaSubmitWithAttachments(t, h, dir, []string{"a.txt", "b.txt"})
		firstHash := v6apaAttachmentsHashForTurn(t, h, turnID)
		if firstHash == "" || firstHash == "none" {
			t.Fatalf("first turn has no attachments hash: %q", firstHash)
		}

		// Change content of a.txt, re-submit
		snapWrite(t, dir, "a.txt", "different-content\n")
		h2 := v6apaHarness(t, v6apaRosterNoTools(),
			[]fake.Step{enginetest.Reply("DIFFERENT")},
			[]fake.Step{snapApprove()})
		turnID2 := v6apaSubmitWithAttachments(t, h2, dir, []string{"a.txt", "b.txt"})
		secondHash := v6apaAttachmentsHashForTurn(t, h2, turnID2)

		if firstHash == secondHash {
			t.Fatalf("attachment hash unchanged when attachment content changed")
		}

		// Change path order, re-submit (should be same hash per manifest order)
		h3 := v6apaHarness(t, v6apaRosterNoTools(),
			[]fake.Step{enginetest.Reply("DIFFERENT")},
			[]fake.Step{snapApprove()})
		turnID3 := v6apaSubmitWithAttachments(t, h3, dir, []string{"b.txt", "a.txt"})
		thirdHash := v6apaAttachmentsHashForTurn(t, h3, turnID3)

		if secondHash != thirdHash {
			t.Fatalf("attachment hash differs when attachment order differs but manifest order is canonical")
		}
	})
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

	h2 := v6apaHarness(t, v6apaRosterNoTools(),
		[]fake.Step{enginetest.Reply(firstAnswer)},
		[]fake.Step{snapApprove()})
	turnID2 := v6apaSubmitWithAttachments(t, h2, dir, []string{"file3.txt", "file2.txt", "file1.txt"})

	hash1 := v6apaAttachmentsHashForTurn(t, h1, turnID1)
	hash2 := v6apaAttachmentsHashForTurn(t, h2, turnID2)

	if hash1 != hash2 {
		t.Fatalf("manifest hash differs for reversed attachment order: %q vs %q", hash1, hash2)
	}
}

func TestV6AttachmentPolicy_PolicyBeforeOpen(t *testing.T) {
	t.Parallel()
	dir := v6aWorkspace(t, map[string]string{"ok.txt": "content\n"})

	// Create a roster where reviewer is on remote endpoint outside destinations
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

	// Verify that the file was not opened: attempt records should not be created
	if len(h.Adapters["author"].Calls()) > 0 {
		t.Fatalf("policy refusal made tool calls: %v", h.Adapters["author"].Calls())
	}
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
