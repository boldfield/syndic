package acceptance

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Acceptance of the lines of section 6 of docs/design/v23-delta-retry.md that
// the socket tests own. Each runs the real engine behind its control socket
// against the fake adapter; none contacts a model endpoint.
//
//	Case  Clause                                                         Test
//	1     a retry of a rounds_exhausted turn creates a turn with the      TestV23RetryThroughTheSocket
//	      source's input, attachments and conversation, retry_of in the
//	      record, reply and event, the source unchanged
//	10    a retry turn that ends incomplete is retryable, and its         TestV23RetryChain
//	      context holds its own last candidate and reviewers
//	15    hello carries retry in features                                 TestV23RetryThroughTheSocket
//	      a client that does not know retry_of reads a retry turn as an   TestV23RetryTurnReadsAsAnOrdinaryTurn
//	      ordinary turn
//	      a retry of a turn in a hidden conversation shows it again       TestV23RetryShowsAHiddenConversation

const (
	v23Input      = "question for the retry"
	v23Attached   = "ATTACHED-BYTES\n"
	v23Live       = "LIVE-CHANGED-BYTES\n"
	v23Written    = "STAGED-BY-THE-SOURCE\n"
	v23WrittenRef = "staged.txt"
)

// v23Suite is an engine whose one-round review preset has read and write
// tools, an author that answers "answer n" to its nth author request (the
// first of all writes a file first), and a reviewer that follows plan, one
// verdict for each request of the review phase.
func v23Suite(t *testing.T, plan ...fake.Step) (*suite, *client.Client, string) {
	t.Helper()
	var mu sync.Mutex
	authored, reviewed := 0, 0
	author := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		if req.Envelope.Phase != "author" {
			return "ok"
		}
		mu.Lock()
		defer mu.Unlock()
		authored++
		return "answer " + string(rune('0'+authored))
	})
	reviewer := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		if req.Envelope.Phase != "review" {
			return "ok"
		}
		mu.Lock()
		step := plan[reviewed]
		reviewed++
		mu.Unlock()
		return step.Build(req)
	})
	authorSteps := []fake.Step{snapStep(nil, snapCall("w1", tools.NameWriteFile, "path", v23WrittenRef, "content", v23Written))}
	var reviewerSteps []fake.Step
	for i := 0; i < 24; i++ {
		authorSteps = append(authorSteps, author)
		reviewerSteps = append(reviewerSteps, reviewer)
	}
	s := newSuite(t, snapRoster(1), map[string][]fake.Step{"author": authorSteps, "reviewer": reviewerSteps})
	dir := v6aWorkspace(t, map[string]string{"doc.txt": v23Attached})
	return s, s.Dial(t), dir
}

// v23Exhausts is the reviewer's two verdicts of a turn that ends with its
// block maintained through its one round, the evidence naming the turn.
func v23Exhausts(evidence string) []fake.Step {
	return []fake.Step{revBlock0("b1", evidence), revV2(1, "block", "b2", evidence, "b1 maintained")}
}

// v23Source submits the source turn, with an attachment and a tool write, and
// waits for it to end.
func v23Source(t *testing.T, s *suite, c *client.Client, dir string) (string, wire.TurnReply) {
	t.Helper()
	preset := "review"
	reply, err := c.Submit(s.ctx(), wire.SubmitRequest{SubmissionID: "s1", Input: v23Input, Preset: &preset, Workspace: dir, Attachments: []string{"doc.txt"}})
	if err != nil {
		t.Fatalf("submit the source: %v", err)
	}
	s.WaitTerminal(reply.TurnID)
	turn := s.Turn(t, c, reply.TurnID)
	wantTurn(t, turn, engine.StateIncomplete, "rounds_exhausted")
	if turn.ChangeSet == nil || len(turn.Attachments) != 1 {
		t.Fatalf("the source has change set %+v and attachments %+v, want both", turn.ChangeSet, turn.Attachments)
	}
	return reply.TurnID, turn
}

// v23Retry sends a retry submit for source and waits for the retry turn to end.
func v23Retry(t *testing.T, s *suite, c *client.Client, id, source string) (wire.SubmitReply, wire.TurnReply) {
	t.Helper()
	reply, err := c.Submit(s.ctx(), wire.SubmitRequest{SubmissionID: id, RetryOf: source})
	if err != nil {
		t.Fatalf("retry submit %s: %v", id, err)
	}
	s.WaitTerminal(reply.TurnID)
	return reply, s.Turn(t, c, reply.TurnID)
}

// v23NoteRequests are the author-phase requests that carry the retry note.
func v23NoteRequests(s *suite) []transport.CompleteRequest {
	var out []transport.CompleteRequest
	for _, call := range s.Adapters["author"].Calls() {
		req := call.Request
		if req.Envelope.Phase != "author" {
			continue
		}
		for _, m := range req.Messages {
			if m.Role == "user" && strings.HasPrefix(m.Content, prompt.RetryNotePrefix) {
				out = append(out, req)
				break
			}
		}
	}
	return out
}

// v23WantRequest requires the author request to end with the request, the
// earlier answer and the note, and returns the request message and the note.
func v23WantRequest(t *testing.T, req transport.CompleteRequest, answer string) (request, note string) {
	t.Helper()
	n := len(req.Messages)
	if n < 3 {
		t.Fatalf("the author's request has %d messages", n)
	}
	got, earlier, last := req.Messages[n-3], req.Messages[n-2], req.Messages[n-1]
	if got.Role != "user" || earlier.Role != "assistant" || last.Role != "user" || !strings.HasPrefix(last.Content, prompt.RetryNotePrefix) {
		t.Fatalf("the author's request ends %s, %s, %s; the note is %q", got.Role, earlier.Role, last.Role, last.Content)
	}
	if earlier.Content != answer {
		t.Fatalf("the earlier answer = %q, want %q", earlier.Content, answer)
	}
	return got.Content, last.Content
}

func TestV23RetryThroughTheSocket(t *testing.T) {
	t.Parallel()
	s, c, dir := v23Suite(t, append(v23Exhausts("EVIDENCE-OF-THE-SOURCE"), revApprove0())...)
	if !c.HelloHasFeature(wire.FeatureRetry) {
		t.Fatalf("hello features %v lack %q", c.Hello().Features, wire.FeatureRetry)
	}
	sourceID, source := v23Source(t, s, c, dir)
	snapWrite(t, dir, "doc.txt", v23Live) // the live file changes before the retry

	reply, turn := v23Retry(t, s, c, "r1", sourceID)
	wantTurn(t, turn, engine.StateApproved, "all_approved")
	if reply.TurnID == sourceID || turn.RetryOf != sourceID {
		t.Fatalf("retry turn %s has retry_of %q, want %s", reply.TurnID, turn.RetryOf, sourceID)
	}
	if !reflect.DeepEqual(turn.Attachments, source.Attachments) {
		t.Fatalf("retry attachments %+v, want the source's %+v", turn.Attachments, source.Attachments)
	}
	if source.InputRef == nil || turn.InputRef == nil {
		t.Fatalf("input refs: source %v, retry %v, want both", source.InputRef, turn.InputRef)
	}
	sourceInput, err := c.Content(s.ctx(), *source.InputRef)
	if err != nil {
		t.Fatalf("read the source's input: %v", err)
	}
	retryInput, err := c.Content(s.ctx(), *turn.InputRef)
	if err != nil {
		t.Fatalf("read the retry's input: %v", err)
	}
	if string(sourceInput) != v23Input || !bytes.Equal(retryInput, sourceInput) {
		t.Fatalf("retry input %q, want the source's %q byte for byte", retryInput, sourceInput)
	}
	if reply.ConversationID == "" || reply.Preset != "review" {
		t.Fatalf("retry reply %+v, want the source's conversation and preset", reply)
	}
	// The source's terminal deliveries may still be finishing, so its
	// attempts are not compared; every member the retry must not touch is.
	again := s.Turn(t, c, sourceID)
	if again.State != source.State || !reflect.DeepEqual(again.TerminalReason, source.TerminalReason) ||
		!reflect.DeepEqual(again.CandidateID, source.CandidateID) || !reflect.DeepEqual(again.CandidateHash, source.CandidateHash) ||
		!reflect.DeepEqual(again.OpenBlocks, source.OpenBlocks) || !reflect.DeepEqual(again.ChangeSet, source.ChangeSet) ||
		again.Round != source.Round || again.RetryOf != "" {
		t.Fatalf("the source changed:\n%+v\n%+v", source, again)
	}

	// The events: turn_submitted carries retry_of and the source's
	// conversation; the two retry messages are announced from the engine.
	var submitted wire.EvTurnSubmitted
	engineMsgs := 0
	for _, ev := range s.Events() {
		if e, ok := body[wire.EvTurnSubmitted](ev, wire.EventKindTurnSubmitted); ok && e.TurnID == reply.TurnID {
			submitted = e
		}
		if e, ok := body[wire.EvMessageAppended](ev, wire.EventKindMessageAppended); ok && e.TurnID == reply.TurnID && e.Sender == "engine" && e.Phase == "author" {
			engineMsgs++
		}
	}
	sourceConv := ""
	for _, ev := range s.Events() {
		if e, ok := body[wire.EvTurnSubmitted](ev, wire.EventKindTurnSubmitted); ok && e.TurnID == sourceID {
			sourceConv = e.ConversationID
		}
	}
	if submitted.RetryOf != sourceID || submitted.ConversationID != sourceConv || sourceConv == "" || reply.ConversationID != sourceConv {
		t.Fatalf("turn_submitted %+v, want retry_of %s in conversation %q", submitted, sourceID, sourceConv)
	}
	if engineMsgs != 2 {
		t.Fatalf("%d author-phase messages from the engine were announced for the retry turn, want 2", engineMsgs)
	}

	// The author's request: the source's input and the bytes admitted at the
	// source's submit, then the source's last candidate, then the note.
	reqs := v23NoteRequests(s)
	if len(reqs) != 1 {
		t.Fatalf("%d author requests carry the retry note, want 1", len(reqs))
	}
	request, note := v23WantRequest(t, reqs[0], "answer 2")
	if !strings.Contains(request, v23Input) || !strings.Contains(request, strings.TrimSpace(v23Attached)) || strings.Contains(request, strings.TrimSpace(v23Live)) {
		t.Fatalf("the request message is not the source's input and stored bytes:\n%s", request)
	}
	for _, want := range []string{"EVIDENCE-OF-THE-SOURCE", "reviewer 1", v23WrittenRef} {
		if !strings.Contains(note, want) {
			t.Fatalf("the note lacks %q:\n%s", want, note)
		}
	}
}

func TestV23RetryChain(t *testing.T) {
	t.Parallel()
	plan := append(append(v23Exhausts("EVIDENCE-OF-THE-SOURCE"), v23Exhausts("EVIDENCE-OF-THE-FIRST-RETRY")...), revApprove0())
	s, c, dir := v23Suite(t, plan...)
	sourceID, _ := v23Source(t, s, c, dir)

	first, firstTurn := v23Retry(t, s, c, "r1", sourceID)
	wantTurn(t, firstTurn, engine.StateIncomplete, "rounds_exhausted")
	if firstTurn.RetryOf != sourceID {
		t.Fatalf("first retry has retry_of %q", firstTurn.RetryOf)
	}
	second, secondTurn := v23Retry(t, s, c, "r2", first.TurnID)
	wantTurn(t, secondTurn, engine.StateApproved, "all_approved")
	if secondTurn.RetryOf != first.TurnID {
		t.Fatalf("second retry has retry_of %q, want the first retry %s", secondTurn.RetryOf, first.TurnID)
	}
	if second.ConversationID != first.ConversationID {
		t.Fatalf("second retry is in conversation %s, want %s", second.ConversationID, first.ConversationID)
	}

	reqs := v23NoteRequests(s)
	if len(reqs) != 2 {
		t.Fatalf("%d author requests carry the retry note, want 2", len(reqs))
	}
	// Author requests in all: the source's two, then the first retry's two,
	// then the second retry's one. The first retry's last candidate is the
	// fourth answer.
	_, note := v23WantRequest(t, reqs[1], "answer 4")
	if !strings.Contains(note, "EVIDENCE-OF-THE-FIRST-RETRY") || strings.Contains(note, "EVIDENCE-OF-THE-SOURCE") {
		t.Fatalf("the second retry's note does not hold the first retry's reviewers alone:\n%s", note)
	}
	if strings.Contains(note, v23WrittenRef) {
		t.Fatalf("the second retry's note carries the source's change set:\n%s", note)
	}
}

func TestV23RetryTurnReadsAsAnOrdinaryTurn(t *testing.T) {
	t.Parallel()
	s, c, dir := v23Suite(t, append(v23Exhausts("EVIDENCE-OF-THE-SOURCE"), revApprove0())...)
	sourceID, _ := v23Source(t, s, c, dir)
	reply, turn := v23Retry(t, s, c, "r1", sourceID)

	raw, err := json.Marshal(turn)
	if err != nil {
		t.Fatal(err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		t.Fatal(err)
	}
	if _, ok := members["retry_of"]; !ok {
		t.Fatalf("a retry turn's record lacks retry_of: %s", raw)
	}
	delete(members, "retry_of")
	stripped, err := json.Marshal(members)
	if err != nil {
		t.Fatal(err)
	}
	var old wire.TurnReply
	if err := json.Unmarshal(stripped, &old); err != nil {
		t.Fatalf("the record without retry_of does not decode as a turn reply: %v", err)
	}
	want := turn
	want.RetryOf = ""
	if !reflect.DeepEqual(old, want) {
		t.Fatalf("the record without retry_of decodes differently in another member:\n%+v\n%+v", old, want)
	}
	if old.State != engine.StateApproved || len(old.Attachments) != 1 || reply.TurnID == "" {
		t.Fatalf("decoded record %+v", old)
	}
}

func TestV23RetryShowsAHiddenConversation(t *testing.T) {
	t.Parallel()
	s, c, dir := v23Suite(t, append(v23Exhausts("EVIDENCE-OF-THE-SOURCE"), revApprove0())...)
	sourceID, _ := v23Source(t, s, c, dir)
	reply := v23ConversationOf(t, s, c, sourceID)
	if _, err := c.SetConversationHidden(s.ctx(), reply, true); err != nil {
		t.Fatal(err)
	}
	if got, err := c.ConversationHidden(s.ctx(), reply); err != nil || !got.Hidden {
		t.Fatalf("the conversation is not hidden: %+v, %v", got, err)
	}
	v23Retry(t, s, c, "r1", sourceID)
	if got, err := c.ConversationHidden(s.ctx(), reply); err != nil || got.Hidden {
		t.Fatalf("after the retry the conversation is hidden: %+v, %v", got, err)
	}
}

// v23ConversationOf is the conversation of a turn, from its turn_submitted.
func v23ConversationOf(t *testing.T, s *suite, c *client.Client, turnID string) string {
	t.Helper()
	for _, ev := range s.Events() {
		if e, ok := body[wire.EvTurnSubmitted](ev, wire.EventKindTurnSubmitted); ok && e.TurnID == turnID {
			return e.ConversationID
		}
	}
	t.Fatalf("no turn_submitted for %s", turnID)
	return ""
}
