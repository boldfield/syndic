package engine_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

var attDelimRE = regexp.MustCompile(`BEGIN ([0-9a-f]{32}) attachment `)

// attBlock returns the attachment block of a request's messages with its
// delimiter replaced by D, so blocks of different requests compare byte for
// byte. It fails the test when no message carries one.
func attBlock(t *testing.T, msgs []transport.Message) string {
	t.Helper()
	for _, m := range msgs {
		i := strings.Index(m.Content, prompt.AttachmentNote)
		if i < 0 {
			continue
		}
		rest := m.Content[i:]
		d := attDelimRE.FindStringSubmatch(rest)
		if d == nil {
			t.Fatalf("attachment note without a fence: %q", rest)
		}
		end := strings.LastIndex(rest, "END "+d[1]+" attachment ")
		if end < 0 {
			t.Fatalf("attachment block without an END: %q", rest)
		}
		if nl := strings.Index(rest[end:], "\n"); nl >= 0 {
			rest = rest[:end+nl+1]
		}
		return strings.ReplaceAll(rest, d[1], "D")
	}
	t.Fatalf("no message carries an attachment block: %+v", msgs)
	return ""
}

func hasAttBlock(msgs []transport.Message) bool {
	for _, m := range msgs {
		if strings.Contains(m.Content, prompt.AttachmentNote) {
			return true
		}
	}
	return false
}

func attReviewReq(id, dir string, paths ...string) wire.SubmitRequest {
	return wire.SubmitRequest{SubmissionID: id, Input: "what is the answer?", Workspace: dir, Attachments: paths}
}

// Reversed submitted lists give the same attachment order and bytes in the
// author's and the reviewer's requests, and every request is tool-free.
func TestAttachmentBlockSortedAndIdenticalForReversedLists(t *testing.T) {
	var authorBlocks, reviewerBlocks [2]string
	for i, paths := range [][]string{{"a.txt", "b.txt"}, {"b.txt", "a.txt"}} {
		h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
			"author":   {enginetest.Reply(authorText)},
			"reviewer": {approveStep()},
		})
		dir := workspaceWith(t, map[string]string{"a.txt": "AAA content", "b.txt": "BBB content"})
		reply, err := h.Engine.Submit(attReviewReq("s1", dir, paths...))
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		ac, rc := h.Adapters["author"].Calls(), h.Adapters["reviewer"].Calls()
		if len(ac) != 1 || len(rc) != 1 {
			t.Fatalf("calls = %d author, %d reviewer", len(ac), len(rc))
		}
		if len(ac[0].Request.Tools) != 0 || len(rc[0].Request.Tools) != 0 {
			t.Fatal("a tool-free role was offered tools")
		}
		authorBlocks[i], reviewerBlocks[i] = attBlock(t, ac[0].Request.Messages), attBlock(t, rc[0].Request.Messages)
		if authorBlocks[i] != reviewerBlocks[i] {
			t.Fatalf("author and reviewer blocks differ:\n%s\n---\n%s", authorBlocks[i], reviewerBlocks[i])
		}
		a, b := strings.Index(authorBlocks[i], "attachment a.txt"), strings.Index(authorBlocks[i], "attachment b.txt")
		if a < 0 || b < 0 || a > b {
			t.Fatalf("attachments not in path order: %q", authorBlocks[i])
		}
		// The block follows the input in the author's request.
		last := ac[0].Request.Messages[len(ac[0].Request.Messages)-1].Content
		if !strings.HasPrefix(last, "what is the answer?"+prompt.AttachmentSeparator+prompt.AttachmentNote) {
			t.Fatalf("author input message = %q", last)
		}
	}
	if authorBlocks[0] != authorBlocks[1] || reviewerBlocks[0] != reviewerBlocks[1] {
		t.Fatalf("reversed lists give different requests:\n%s\n---\n%s", authorBlocks[0], authorBlocks[1])
	}
}

// Every round carries the stored content: the files are rewritten while the
// first review is in flight, and the revision, the re-review and the repair
// of the re-review still carry the bytes admitted at submit. The repair
// carries the re-review's block, and nothing of the new files.
func TestAttachmentsRetainedAcrossRoundsAfterLiveChange(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"a.txt": "STORED-A", "b.txt": "STORED-B"})
	firstBlock := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		for name, body := range map[string]string{"a.txt": "LIVE-A", "b.txt": "LIVE-B"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
				t.Error(err)
			}
		}
		return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high", "e", "r", "r")
	})
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), enginetest.Reply(revisedText)},
		"reviewer": {
			firstBlock,
			enginetest.Reply("not a verdict"),
			v2Verdict("1", "approve", "", "b1 withdrawn"),
		},
	}
	h := enginetest.New(t, revisionRoster("2"), scripts)
	reply, err := h.Engine.Submit(attReviewReq("s1", dir, "b.txt", "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	if revisionDispatches(h, reply.TurnID) != 1 {
		t.Fatalf("turn states = %v", h.TurnStates(reply.TurnID))
	}

	ac, rc := h.Adapters["author"].Calls(), h.Adapters["reviewer"].Calls()
	if len(ac) != 2 || len(rc) != 3 {
		t.Fatalf("calls = %d author, %d reviewer", len(ac), len(rc))
	}
	want := attBlock(t, ac[0].Request.Messages)
	if !strings.Contains(want, "STORED-A") || !strings.Contains(want, "STORED-B") {
		t.Fatalf("first request lacks the stored bytes: %q", want)
	}
	reqs := map[string][]transport.Message{
		"first review": rc[0].Request.Messages,
		"revision":     ac[1].Request.Messages,
		"re-review":    rc[1].Request.Messages,
		"repair":       rc[2].Request.Messages,
	}
	for name, msgs := range reqs {
		if got := attBlock(t, msgs); got != want {
			t.Fatalf("%s block differs from the first request's:\n%s\n---\n%s", name, got, want)
		}
		for _, m := range msgs {
			if strings.Contains(m.Content, "LIVE-A") || strings.Contains(m.Content, "LIVE-B") {
				t.Fatalf("%s carries live file content", name)
			}
		}
	}
	// Repair isolation: the repair is the re-review's request, the reviewer's
	// own output and the repair instruction, with the block once.
	repair := rc[2].Request.Messages
	if len(repair) != 4 || repair[1].Content != rc[1].Request.Messages[1].Content {
		t.Fatalf("repair is not the original request plus the repair turn: %d messages", len(repair))
	}
	if n := strings.Count(repair[1].Content, prompt.AttachmentNote); n != 1 {
		t.Fatalf("repair carries the block %d times", n)
	}
	if hasAttBlock(repair[2:]) {
		t.Fatal("repair turns carry an attachment block beyond the original request")
	}
}

// A later turn's author history omits the attachment block and the attached
// content, and keeps the quoted answer text.
func TestAttachmentOmittedFromLaterTurnHistory(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
		"author":   {enginetest.Reply("the file says SECRET-LINE"), enginetest.Reply(revisedText)},
		"reviewer": {approveStep(), approveStep()},
	})
	dir := workspaceWith(t, map[string]string{"a.txt": "SECRET-LINE\nmore"})
	first, err := h.Engine.Submit(attReviewReq("s1", dir, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, first.TurnID, engine.StateApproved, "all_approved")
	conv := first.ConversationID
	second, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "and then?", ConversationID: &conv})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, second.TurnID, engine.StateApproved, "all_approved")

	ac := h.Adapters["author"].Calls()
	if len(ac) != 2 {
		t.Fatalf("author called %d times", len(ac))
	}
	msgs := ac[1].Request.Messages
	var sawAnswer bool
	for _, m := range msgs {
		if strings.Contains(m.Content, prompt.AttachmentNote) || strings.Contains(m.Content, "more") || strings.Contains(m.Content, "attachment a.txt") {
			t.Fatalf("later turn carries the attachment: %q", m.Content)
		}
		sawAnswer = sawAnswer || (m.Role == "assistant" && strings.Contains(m.Content, "SECRET-LINE"))
	}
	if !sawAnswer {
		t.Fatalf("later turn's history lacks the earlier answer: %+v", msgs)
	}
	for _, c := range h.Adapters["reviewer"].Calls()[1:] {
		if hasAttBlock(c.Request.Messages) {
			t.Fatal("a later turn's reviewer request carries the attachment")
		}
	}
}

// Every participant of an active deliberate turn receives the stored block in
// its proposal and its critique; the turn then stops at the integration phase
// the engine does not yet run.
func TestAttachmentsInDeliberateProposalAndCritique(t *testing.T) {
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1")},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2")},
	})
	dir := workspaceWith(t, map[string]string{"a.txt": "DELIB-A"})
	name := "deliberate"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?", Preset: &name, Workspace: dir, Attachments: []string{"a.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "integration_failed:author")
	var first string
	for _, id := range []string{"author", "reviewer"} {
		calls := h.Adapters[id].Calls()
		want := 2
		if id == "author" {
			want = 3 // and the integration
		}
		if len(calls) != want {
			t.Fatalf("%s called %d times, want %d", id, len(calls), want)
		}
		for i, c := range calls {
			b := attBlock(t, c.Request.Messages)
			if !strings.Contains(b, "DELIB-A") {
				t.Fatalf("%s request %d lacks the stored bytes", id, i)
			}
			if first == "" {
				first = b
			} else if b != first {
				t.Fatalf("%s request %d block differs:\n%s\n---\n%s", id, i, b, first)
			}
		}
	}
}

// The request grows by exactly what admission counts for the block.
func TestAttachmentBlockBytesMatchRequestGrowth(t *testing.T) {
	run := func(withFile bool) (author, reviewer int, counted int) {
		h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
			"author":   {enginetest.Reply(authorText)},
			"reviewer": {approveStep()},
		})
		req := wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"}
		if withFile {
			req.Workspace = workspaceWith(t, map[string]string{"a.txt": "alpha", "b.txt": "beta beta"})
			req.Attachments = []string{"a.txt", "b.txt"}
		}
		reply, err := h.Engine.Submit(req)
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		size := func(msgs []transport.Message) int {
			n := 0
			for _, m := range msgs {
				n += len(m.Content)
			}
			return n
		}
		if withFile {
			counted = engine.AttachmentBlockBytesForTest(map[string]string{"a.txt": "alpha", "b.txt": "beta beta"})
		}
		return size(h.Adapters["author"].Calls()[0].Request.Messages), size(h.Adapters["reviewer"].Calls()[0].Request.Messages), counted
	}
	a0, r0, _ := run(false)
	a1, r1, counted := run(true)
	if a1-a0 != counted {
		t.Fatalf("author request grew %d bytes, admission counts %d", a1-a0, counted)
	}
	if r1-r0 != counted {
		t.Fatalf("reviewer request grew %d bytes, admission counts %d", r1-r0, counted)
	}
}
