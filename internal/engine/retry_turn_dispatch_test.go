package engine_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const retryTurnOrdinaryParagraph = "Earlier messages, if any, are the conversation so far. The last user message is the request to answer."

// retryQuotedCandidate is a retry turn's own candidate that repeats the
// words a retry note begins with.
const retryQuotedCandidate = prompt.RetryNotePrefix + " The author quotes the note's first words."

const retryTurnSystemParagraph = "Earlier messages, if any, are the conversation so far. The last user message that begins with the words \"Note on an earlier attempt.\" is a note, not a request. The request to answer is the user message two messages before that note, and the assistant message between them is the earlier attempt's answer. Messages after the note belong to your work on the request."

// messageEvents returns the turn's message_appended payloads, in order, each
// with the event's position among all of the turn's events.
func messageEvents(h *enginetest.Harness, turnID string) (msgs []wire.EvMessageAppended, kinds []string) {
	for _, ev := range h.Events() {
		if ev.TurnID != turnID {
			continue
		}
		switch p := ev.Payload.(type) {
		case *wire.EvMessageAppended:
			msgs = append(msgs, *p)
			kinds = append(kinds, "message")
		case *wire.EvAttemptBegun:
			kinds = append(kinds, "attempt:"+p.Phase)
		}
	}
	return msgs, kinds
}

// retryRoundsRoster is toolRoster with one revision round, so that a turn
// whose reviewers block twice ends incomplete (rounds_exhausted).
func retryRoundsRoster(maxCalls string) string {
	return strings.Replace(toolRoster(maxCalls), "max_rounds = 0", "max_rounds = 1", 1)
}

// retryEndsIncomplete scripts a reviewer that blocks the first candidate and
// maintains its block against the revision, so a turn ends incomplete with a
// frozen candidate after two author answers.
func retryEndsIncomplete() []fake.Step {
	return []fake.Step{blockStep("b1"), v2Verdict("1", "block", "b2", "b1 maintained")}
}

// retryApproves scripts a reviewer that blocks the first candidate and
// approves the revision.
func retryApproves() []fake.Step {
	return []fake.Step{blockStep("b3"), v2Verdict("1", "approve", "", "b3 withdrawn")}
}

type retryMessageRow struct{ id, sender, phase, recipients, content string }

// messageRows reads a turn's journaled messages in order, with recipients.
func messageRows(t *testing.T, h *enginetest.Harness, turnID string) []retryMessageRow {
	t.Helper()
	rows, err := h.DB.Conn().Query(`SELECT id, sender, phase, recipient_set, content FROM messages WHERE turn_id = ? ORDER BY sequence`, turnID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []retryMessageRow
	for rows.Next() {
		var r retryMessageRow
		if err := rows.Scan(&r.id, &r.sender, &r.phase, &r.recipients, &r.content); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// transcriptMessages reads a turn's transcript and returns its messages as
// "sender:sha" with each one's content read through its reference.
func transcriptMessages(t *testing.T, h *enginetest.Harness, turnID string) (listed, contents []string) {
	t.Helper()
	items, _, err := h.Store.TranscriptPage(turnID, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Kind != "message" {
			continue
		}
		data, total, sum, err := h.Store.ContentRange(it.Ref, 0, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if total != int64(len(data)) || total != it.ByteLen || sum != it.SHA256 {
			t.Fatalf("content of %s: %d of %d bytes, sha %s; listed %d bytes, sha %s", it.Ref, len(data), total, sum, it.ByteLen, it.SHA256)
		}
		listed = append(listed, it.Sender+":"+it.SHA256)
		contents = append(contents, string(data))
	}
	return listed, contents
}

// hasRetryContext reports whether any message of req is the retry paragraph
// or begins with the retry note's words.
func hasRetryContext(req transport.CompleteRequest) bool {
	for _, m := range req.Messages {
		if strings.Contains(m.Content, retryTurnSystemParagraph) || (m.Role == "user" && strings.HasPrefix(m.Content, prompt.RetryNotePrefix)) {
			return true
		}
	}
	return false
}

// wantRetryFirstRequest checks the author's first request of a retry turn
// ends with the request, the assistant message and the note, and returns the
// answer and the note.
func wantRetryFirstRequest(t *testing.T, first []transport.Message, source string) (answer, note string) {
	t.Helper()
	n := len(first)
	if n < 5 || first[0].Role != "system" || first[n-3].Role != "user" || first[n-2].Role != "assistant" || first[n-1].Role != "user" {
		t.Fatalf("first request roles: %+v", first)
	}
	if first[n-2].Content != source || !strings.HasPrefix(first[n-1].Content, prompt.RetryNotePrefix) {
		t.Fatalf("the two messages are %q and %q", first[n-2].Content, first[n-1].Content)
	}
	return first[n-2].Content, first[n-1].Content
}

// Cases 2, 12 and 12a, review mode (v23 delta section 3): the author's first
// request is the system message with the replaced paragraph, the history, the
// request with its attachments, the assistant message and the note; the two
// are journaled after the request message, announced before the attempt, with
// the sender engine, and read as any message is, also after the source is
// overridden; the turn's revision round, its reviewers and every later
// request are ordinary, and a candidate that quotes the note reaches the
// reviewers and the revision whole.
func TestRetryTurnDispatchReviewRoundsAndJournal(t *testing.T) {
	roster := strings.Replace(egressRoster(t, "lan"), "max_rounds = 0", "max_rounds = 1", 1)
	scripts := map[string][]fake.Step{
		"author":   {enginetest.Reply("first"), enginetest.Reply(authorText), enginetest.Reply(retryQuotedCandidate), enginetest.Reply("revised")},
		"reviewer": append(retryEndsIncomplete(), retryApproves()...),
	}
	h := newEgressHarness(t, roster, scripts)
	dir := workspaceWith(t, map[string]string{"b.txt": "second file", "a.sh": "echo one\n"})
	src := submitReply(t, h, attachReq("s1", "review", dir, nil, "b.txt", "a.sh"))
	if row := waitEnded(t, h, src.TurnID); row.TerminalState != engine.StateIncomplete || row.CandidateID == "" {
		t.Fatalf("source ended %q %q", row.TerminalState, row.TerminalReason)
	}
	authorBefore, reviewerBefore := len(requestsOf(h, "author")), len(requestsOf(h, "reviewer"))
	sourceSystem := requestsOf(h, "author")[0].Messages[0].Content

	reply := submitReply(t, h, retryReq("r1", src.TurnID))
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

	author := requestsOf(h, "author")[authorBefore:]
	if len(author) != 2 {
		t.Fatalf("the retry turn sent the author %d requests, want the first and a revision", len(author))
	}
	first := author[0].Messages
	answer, note := wantRetryFirstRequest(t, first, authorText)
	n := len(first)
	// The history holds the source as an ended turn, before the request.
	if first[1].Role != "user" || first[2].Role != "assistant" || first[2].Content != "no approved answer (incomplete)" {
		t.Fatalf("history of the first request: %+v", first[1:3])
	}
	if !strings.Contains(first[n-3].Content, "b.txt") || !strings.Contains(first[n-3].Content, "second file") {
		t.Fatalf("the request lacks its attachments: %q", first[n-3].Content)
	}
	// The system message is the ordinary one with the paragraph replaced.
	if want := strings.Replace(sourceSystem, retryTurnOrdinaryParagraph, retryTurnSystemParagraph, 1); first[0].Content != want || want == sourceSystem {
		t.Fatalf("system message %q, want the ordinary one with the paragraph replaced", first[0].Content)
	}

	// The revision round is an ordinary one built from the retry turn's own
	// candidate and its own reviewer's output.
	rev := author[1]
	if hasRetryContext(rev) {
		t.Fatalf("the revision request carries the context: %+v", rev.Messages)
	}
	var sawOwn, sawFeedback bool
	for _, m := range rev.Messages {
		if m.Role == "assistant" && m.Content == authorText || strings.Contains(m.Content, note) {
			t.Fatalf("the revision request holds the source's candidate or the note: %q", m.Content)
		}
		sawOwn = sawOwn || (m.Role == "assistant" && m.Content == retryQuotedCandidate)
		sawFeedback = sawFeedback || (m.Role == "user" && strings.Contains(m.Content, "block_id: b3"))
	}
	if !sawOwn || !sawFeedback {
		t.Fatalf("the revision lacks the turn's own candidate or reviewers' output (%v, %v): %+v", sawOwn, sawFeedback, rev.Messages)
	}
	// The reviewers' requests are ordinary and the quoting candidate reaches
	// them whole.
	reviewers := requestsOf(h, "reviewer")[reviewerBefore:]
	if len(reviewers) != 2 {
		t.Fatalf("%d reviewer requests, want 2", len(reviewers))
	}
	for i, r := range reviewers {
		if hasRetryContext(r) || strings.Contains(r.Messages[1].Content, note) {
			t.Fatalf("reviewer request %d carries the context", i)
		}
	}
	if !strings.Contains(reviewers[0].Messages[1].Content, retryQuotedCandidate) {
		t.Fatalf("the quoting candidate did not reach the reviewer whole: %q", reviewers[0].Messages[1].Content)
	}

	// Events: the request message, the two, then the attempt.
	events, kinds := messageEvents(h, reply.TurnID)
	if len(events) < 3 || kinds[0] != "message" || kinds[1] != "message" || kinds[2] != "message" || !strings.HasPrefix(kinds[3], "attempt:") {
		t.Fatalf("event order %v", kinds)
	}
	req, ansEv, noteEv := events[0], events[1], events[2]
	if req.Sender != "user" || req.Phase != "author" {
		t.Fatalf("request event %+v", req)
	}
	for _, e := range []wire.EvMessageAppended{ansEv, noteEv} {
		if e.Sender != "engine" || e.Phase != req.Phase {
			t.Fatalf("retry message event %+v", e)
		}
	}
	if ansEv.SHA256 != sha(answer) || noteEv.SHA256 != sha(note) {
		t.Fatal("event hashes do not match the request's bytes")
	}
	// Journal rows: the recipients are the request message's, the request is
	// unchanged, and no other message of the turn is a retry message.
	read := func() ([]retryMessageRow, []string, []string) {
		rows := messageRows(t, h, reply.TurnID)
		listed, contents := transcriptMessages(t, h, reply.TurnID)
		return rows, listed, contents
	}
	rows, listed, contents := read()
	if len(rows) < 3 || rows[0].id != req.MsgID || rows[1].id != ansEv.MsgID || rows[2].id != noteEv.MsgID {
		t.Fatalf("rows %+v", rows)
	}
	if rows[0].sender != "user" || rows[0].content != "q s1" || !strings.HasPrefix(first[n-3].Content, rows[0].content) {
		t.Fatalf("the request row changed: %+v", rows[0])
	}
	if rows[1].recipients != rows[0].recipients || rows[2].recipients != rows[0].recipients || rows[1].phase != rows[0].phase || rows[2].phase != rows[0].phase ||
		rows[1].sender != "engine" || rows[2].sender != "engine" || rows[1].content != answer || rows[2].content != note {
		t.Fatalf("rows %+v", rows[:3])
	}
	for _, r := range rows[3:] {
		if r.content == answer || r.content == note {
			t.Fatalf("a later message repeats a retry message: %+v", r)
		}
	}
	// The transcript lists them where they were journaled, and their bytes
	// are read by reference.
	want := []string{"user:" + req.SHA256, "engine:" + ansEv.SHA256, "engine:" + noteEv.SHA256}
	if len(listed) < 3 || !reflect.DeepEqual(listed[:3], want) {
		t.Fatalf("transcript %v, want %v", listed, want)
	}
	if contents[1] != answer || contents[2] != note {
		t.Fatalf("content by reference: %q and %q", contents[1], contents[2])
	}

	// After the source is overridden everything reads the same.
	if err := h.Engine.Override(src.TurnID, "gone"); err != nil {
		t.Fatal(err)
	}
	rows2, listed2, contents2 := read()
	if !reflect.DeepEqual(rows, rows2) || !reflect.DeepEqual(listed, listed2) || !reflect.DeepEqual(contents, contents2) {
		t.Fatal("the retry turn's messages read differently after the source was overridden")
	}
}

// Case 2, a trim point after the source: the history holds no turn before the
// trim point, the source included, and the request and the context are as
// before.
func TestRetryTurnDispatchTrimPointAfterSource(t *testing.T) {
	h := enginetest.New(t, retryRoundsRoster("5"), map[string][]fake.Step{
		"author":   {enginetest.Reply("first"), enginetest.Reply(authorText), enginetest.Reply("later"), enginetest.Reply("retried")},
		"reviewer": append(retryEndsIncomplete(), approveStep()),
	})
	src := submitReply(t, h, wire.SubmitRequest{SubmissionID: "s1", Input: "question"})
	waitEnded(t, h, src.TurnID)
	solo := "solo"
	later := submitReply(t, h, wire.SubmitRequest{SubmissionID: "s2", Input: "next", Preset: &solo, ConversationID: &src.ConversationID})
	wantEnd(t, h, later.TurnID, engine.StateSoloComplete, "solo_ok")
	before := len(requestsOf(h, "author"))

	retry := retryReq("r1", src.TurnID)
	retry.ContextFromTurn = &later.TurnID
	reply := submitReply(t, h, retry)
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	first := requestsOf(h, "author")[before].Messages
	wantRetryFirstRequest(t, first, authorText)
	for _, m := range first[1 : len(first)-3] {
		if strings.Contains(m.Content, src.TurnID) || m.Content == "no approved answer (incomplete)" {
			t.Fatalf("the source is in a history that trims it: %+v", first)
		}
	}
	var sawLater bool
	for _, m := range first[1 : len(first)-3] {
		sawLater = sawLater || strings.Contains(m.Content, later.TurnID)
	}
	if !sawLater {
		t.Fatalf("the trim point's turn is not in the history: %+v", first)
	}
}

// Deliverable 1, solo mode: a retry turn under a solo preset sends its author
// the same request, journals the same pair, and is otherwise a solo turn.
func TestRetryTurnDispatchSolo(t *testing.T) {
	h := enginetest.New(t, retryRoundsRoster("5"), map[string][]fake.Step{
		"author":   {enginetest.Reply("first"), enginetest.Reply(authorText), enginetest.Reply("solo answer")},
		"reviewer": retryEndsIncomplete(),
	})
	src := submitReply(t, h, wire.SubmitRequest{SubmissionID: "s1", Input: "question"})
	waitEnded(t, h, src.TurnID)
	before := len(requestsOf(h, "author"))
	solo := "solo"
	retry := retryReq("r1", src.TurnID)
	retry.Preset = &solo
	reply := submitReply(t, h, retry)
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")

	author := requestsOf(h, "author")[before:]
	if len(author) != 1 {
		t.Fatalf("%d author requests, want 1", len(author))
	}
	answer, note := wantRetryFirstRequest(t, author[0].Messages, authorText)
	if !strings.Contains(author[0].Messages[0].Content, retryTurnSystemParagraph) {
		t.Fatal("system message lacks the replaced paragraph")
	}
	events, kinds := messageEvents(h, reply.TurnID)
	if len(events) != 3 || kinds[0] != "message" || kinds[1] != "message" || kinds[2] != "message" || !strings.HasPrefix(kinds[3], "attempt:") {
		t.Fatalf("event order %v", kinds)
	}
	if events[0].Sender != "user" || events[1].Sender != "engine" || events[2].Sender != "engine" || events[1].Phase != events[0].Phase || events[2].Phase != events[0].Phase {
		t.Fatalf("events %+v", events)
	}
	rows := messageRows(t, h, reply.TurnID)
	if len(rows) != 3 || rows[1].content != answer || rows[2].content != note || rows[1].recipients != rows[0].recipients || rows[2].recipients != rows[0].recipients {
		t.Fatalf("rows %+v", rows)
	}
	listed, contents := transcriptMessages(t, h, reply.TurnID)
	if len(listed) != 3 || contents[1] != answer || contents[2] != note {
		t.Fatalf("transcript %v %q", listed, contents)
	}
}

// Case 2, continuations: after a tool step, and after a step that adds the
// engine's limit message, the system message is the same and the two messages
// are where they were, byte for byte, with the tool messages and the limit
// message after the note; the pair is journaled once.
func TestRetryTurnDispatchContinuationsKeepContext(t *testing.T) {
	h := enginetest.New(t, retryRoundsRoster("2"), map[string][]fake.Step{
		"author": {
			enginetest.Reply("first"), enginetest.Reply(authorText),
			toolStepWith(readCall("c1")), toolStepWith(readCall("c2")), enginetest.Reply("done"),
		},
		"reviewer": append(retryEndsIncomplete(), approveStep()),
	})
	src := submitReply(t, h, toolReq("s1", "readreview", workspaceDir(t)))
	waitEnded(t, h, src.TurnID)
	before := len(requestsOf(h, "author"))
	reply := submitReply(t, h, retryReq("r1", src.TurnID))
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

	reqs := requestsOf(h, "author")[before:]
	if len(reqs) != 3 {
		t.Fatalf("%d author requests, want the first and two continuations", len(reqs))
	}
	first := reqs[0].Messages
	_, note := wantRetryFirstRequest(t, first, authorText)
	for i, r := range reqs[1:] {
		next := r.Messages
		if len(next) <= len(first) || !reflect.DeepEqual(next[:len(first)], first) {
			t.Fatalf("continuation %d does not keep the first request's messages byte for byte", i+1)
		}
		if next[0].Content != first[0].Content || !strings.Contains(next[0].Content, retryTurnSystemParagraph) {
			t.Fatalf("continuation %d changed the system message", i+1)
		}
		for _, m := range next[len(first):] {
			if m.Content == note || strings.Contains(m.Content, retryTurnSystemParagraph) {
				t.Fatalf("continuation %d repeats the context after the note", i+1)
			}
		}
	}
	// The second continuation follows the step that reached the bound on
	// tool calls: the engine's statement comes after the note.
	last := reqs[2].Messages[len(reqs[2].Messages)-1]
	if last.Role != "user" || !strings.Contains(last.Content, "the bound on tool calls has been reached") {
		t.Fatalf("the second continuation ends with %q", last.Content)
	}
	var notes int
	for _, r := range messageRows(t, h, reply.TurnID) {
		if r.content == note {
			notes++
		}
	}
	if notes != 1 {
		t.Fatalf("the note is journaled %d times, want once", notes)
	}
}

// Case 11 and the deliberate parts of cases 2 and 12a: every proposer's first
// request holds the same two retry messages, byte for byte; each proposer's
// request message is followed in the journal by such a pair, announced before
// that proposer's attempt; no critique, integration or review request carries
// either message, and a proposal that quotes the note reaches critique and
// integration whole.
func TestRetryTurnDispatchDeliberateProposersOnly(t *testing.T) {
	quoted := retryQuotedCandidate + " quoted proposal"
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
		"author": {
			enginetest.Reply("source answer"),
			enginetest.Reply("author proposal"), enginetest.Reply("author critique"), enginetest.Reply(deliberateEnvelope),
		},
		"reviewer": {
			blockStep("b1"),
			enginetest.Reply(quoted), enginetest.Reply("reviewer critique"), approveStep(),
		},
	})
	zero := 0
	first := presetIn("s1", "review", nil)
	first.MaxRounds = &zero
	src := submitReply(t, h, first)
	waitEnded(t, h, src.TurnID)
	authorBefore, reviewerBefore := len(requestsOf(h, "author")), len(requestsOf(h, "reviewer"))

	deliberate := "deliberate"
	retry := retryReq("r1", src.TurnID)
	retry.Preset = &deliberate
	reply := submitReply(t, h, retry)
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

	author := requestsOf(h, "author")[authorBefore:]
	reviewer := requestsOf(h, "reviewer")[reviewerBefore:]
	if len(author) != 3 || len(reviewer) != 3 {
		t.Fatalf("%d author and %d reviewer requests, want 3 each", len(author), len(reviewer))
	}
	answer, note := wantRetryFirstRequest(t, author[0].Messages, "source answer")
	for _, req := range []transport.CompleteRequest{author[0], reviewer[0]} {
		if !strings.Contains(req.Messages[0].Content, retryTurnSystemParagraph) || strings.Contains(req.Messages[0].Content, retryTurnOrdinaryParagraph) {
			t.Fatalf("a proposer's system message lacks the replaced paragraph: %q", req.Messages[0].Content)
		}
	}
	a, r := author[0].Messages, reviewer[0].Messages
	if !reflect.DeepEqual(a[len(a)-3:], r[len(r)-3:]) || !reflect.DeepEqual(a, r) {
		t.Fatalf("the proposers' requests differ:\n%+v\n%+v", a, r)
	}
	// The later requests of the turn carry neither message nor the paragraph.
	for i, req := range []transport.CompleteRequest{author[1], author[2], reviewer[1], reviewer[2]} {
		if hasRetryContext(req) {
			t.Fatalf("request %d of the later phases carries the retry context", i)
		}
	}
	// The quoted proposal reaches the other's critique and the integration whole.
	if u := author[1].Messages[len(author[1].Messages)-1].Content; !strings.Contains(u, quoted) {
		t.Fatal("the critique request lacks the quoted proposal whole")
	}
	if u := author[2].Messages[len(author[2].Messages)-1].Content; !strings.Contains(u, quoted) {
		t.Fatal("the integration request lacks the quoted proposal whole")
	}

	// The journal: after each proposer's request message, a pair with its
	// phase and recipients, announced before that proposer's attempt.
	rows := messageRows(t, h, reply.TurnID)
	var pairs int
	for i, row := range rows {
		if row.content != answer {
			continue
		}
		pairs++
		if i == 0 || i+1 >= len(rows) || rows[i+1].content != note || rows[i-1].sender != "user" {
			t.Fatalf("the pair at %d is not directly after a request message: %+v", i, rows)
		}
		if row.sender != "engine" || rows[i+1].sender != "engine" || row.phase != rows[i-1].phase || rows[i+1].phase != rows[i-1].phase || row.recipients != rows[i-1].recipients || rows[i+1].recipients != rows[i-1].recipients {
			t.Fatalf("the pair at %d differs from its request message in sender, phase or recipients: %+v", i, rows)
		}
	}
	if pairs != 2 {
		t.Fatalf("%d pairs journaled, want one per proposer", pairs)
	}
	_, kinds := messageEvents(h, reply.TurnID)
	var run []string
	for _, k := range kinds {
		if strings.HasPrefix(k, "attempt:") {
			want := 1
			if k == "attempt:proposal" {
				want = 3
			}
			if len(run) != want {
				t.Fatalf("%d message events before %s, want %d: %v", len(run), k, want, kinds)
			}
			run = nil
			continue
		}
		run = append(run, k)
	}
}

// Case 2 for a proposer (v23 delta section 3): after a lookup step, and after
// the step that reaches the bound and adds the engine's limit message, the
// proposer's system message is the first request's and the two retry messages
// stand where they stood, byte for byte, before the appended messages.
func TestRetryTurnDispatchDeliberateProposerContinuationsKeepContext(t *testing.T) {
	dir := workspaceDir(t)
	h := enginetest.New(t, deliberateToolRoster("2"), map[string][]fake.Step{
		"author": {
			enginetest.Reply("source answer"),
			enginetest.Reply("author proposal"), enginetest.Reply("author critique"), enginetest.Reply(deliberateEnvelope),
		},
		"reviewer": {
			blockStep("b1"),
			lookupStep(readCall("r1")), lookupStep(readCall("r2")), enginetest.Reply("reviewer proposal"),
			enginetest.Reply("reviewer critique"), approveStep(),
		},
	})
	zero := 0
	first := toolReq("s1", "review", dir)
	first.MaxRounds = &zero
	src := submitReply(t, h, first)
	waitEnded(t, h, src.TurnID)
	before := len(requestsOf(h, "reviewer"))

	deliberate := "deliberate"
	retry := retryReq("r1", src.TurnID)
	retry.Preset = &deliberate
	retry.Workspace = dir
	reply := submitReply(t, h, retry)
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

	reqs := requestsOf(h, "reviewer")[before:]
	if len(reqs) < 3 {
		t.Fatalf("%d reviewer requests, want the first and two continuations", len(reqs))
	}
	firstMsgs := reqs[0].Messages
	_, note := wantRetryFirstRequest(t, firstMsgs, "source answer")
	for i, r := range reqs[1:3] {
		next := r.Messages
		if len(next) <= len(firstMsgs) || !reflect.DeepEqual(next[:len(firstMsgs)], firstMsgs) {
			t.Fatalf("continuation %d does not keep the first request's messages byte for byte", i+1)
		}
		if !strings.Contains(next[0].Content, retryTurnSystemParagraph) {
			t.Fatalf("continuation %d lost the replaced paragraph", i+1)
		}
		for _, m := range next[len(firstMsgs):] {
			if m.Content == note || strings.Contains(m.Content, retryTurnSystemParagraph) {
				t.Fatalf("continuation %d repeats the context after the note", i+1)
			}
		}
	}
	if len(reqs[2].Tools) != 0 || !strings.Contains(reqs[2].Messages[len(reqs[2].Messages)-1].Content, "No further lookups are available") {
		t.Fatalf("the second continuation does not end with the limit statement")
	}
}

// Case 11: a deliberate source retried under a review preset: the context
// holds the source's integrated answer and no proposal, critique or
// disposition.
func TestRetryTurnDispatchDeliberateSourceUnderReview(t *testing.T) {
	envelope := "=== SYNDIC ANSWER ===\nintegrated answer\n=== SYNDIC DISPOSITION ===\nadopted all of it"
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
		"author": {
			enginetest.Reply("proposal alpha"), enginetest.Reply("critique alpha"), enginetest.Reply(envelope),
			enginetest.Reply("retried answer"),
		},
		"reviewer": {
			enginetest.Reply("proposal beta"), enginetest.Reply("critique beta"), blockStep("b1"),
			approveStep(),
		},
	})
	src := submitDeliberateRounds(t, h, 0)
	waitEnded(t, h, src)
	authorBefore := len(requestsOf(h, "author"))

	review := "review"
	retry := retryReq("r1", src)
	retry.Preset = &review
	reply := submitReply(t, h, retry)
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

	author := requestsOf(h, "author")[authorBefore:]
	if len(author) != 1 {
		t.Fatalf("%d author requests, want 1", len(author))
	}
	answer, note := wantRetryFirstRequest(t, author[0].Messages, "integrated answer")
	for _, text := range []string{"proposal alpha", "proposal beta", "critique alpha", "critique beta", "adopted all of it"} {
		if strings.Contains(answer, text) || strings.Contains(note, text) {
			t.Fatalf("the retry context holds %q", text)
		}
	}
}

// Case 11 for a revision: a deliberate retry turn's integrator revision and
// re-review carry neither retry message, and the integrator's revision
// request has the system message v8 gives an ordinary turn's revision.
func TestRetryTurnDispatchDeliberateRevisionWithoutContext(t *testing.T) {
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
		"author": {
			enginetest.Reply("source answer"),
			enginetest.Reply("author proposal"), enginetest.Reply("author critique"),
			enginetest.Reply(deliberateEnvelope), enginetest.Reply(revisedEnvelope),
			enginetest.Reply("p1"), enginetest.Reply("c1"),
			enginetest.Reply(deliberateEnvelope), enginetest.Reply(revisedEnvelope),
		},
		"reviewer": {
			blockStep("b1"),
			enginetest.Reply("reviewer proposal"), enginetest.Reply("reviewer critique"),
			blockStep("b2"), v2Verdict("1", "approve", "", "b2 withdrawn"),
			enginetest.Reply("p2"), enginetest.Reply("c2"),
			blockStep("b3"), v2Verdict("1", "approve", "", "b3 withdrawn"),
		},
	})
	zero, one := 0, 1
	first := presetIn("s1", "review", nil)
	first.MaxRounds = &zero
	src := submitReply(t, h, first)
	waitEnded(t, h, src.TurnID)
	authorBefore, reviewerBefore := len(requestsOf(h, "author")), len(requestsOf(h, "reviewer"))

	deliberate := "deliberate"
	retry := retryReq("r1", src.TurnID)
	retry.Preset = &deliberate
	retry.MaxRounds = &one
	reply := submitReply(t, h, retry)
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

	author := requestsOf(h, "author")[authorBefore:]
	reviewer := requestsOf(h, "reviewer")[reviewerBefore:]
	if len(author) != 4 || len(reviewer) != 4 {
		t.Fatalf("%d author and %d reviewer requests, want 4 each", len(author), len(reviewer))
	}
	if !hasRetryContext(author[0]) {
		t.Fatal("the integrator's proposal request lacks the retry context")
	}
	rev := author[3]
	var sawFeedback bool
	for _, m := range rev.Messages {
		sawFeedback = sawFeedback || strings.Contains(m.Content, "b2")
	}
	if !sawFeedback {
		t.Fatalf("the fourth author request is not the revision: %+v", rev.Messages)
	}
	if hasRetryContext(rev) {
		t.Fatalf("the integrator's revision request carries the retry context: %+v", rev.Messages)
	}
	if hasRetryContext(reviewer[3]) {
		t.Fatal("the re-review request carries the retry context")
	}

	// An ordinary deliberate turn's revision has the same system message.
	plain, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "what is the answer?", Preset: &deliberate, MaxRounds: &one})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, plain.TurnID, engine.StateApproved, "all_approved")
	ordinary := requestsOf(h, "author")[authorBefore+4:]
	if len(ordinary) != 4 || hasRetryContext(ordinary[3]) {
		t.Fatalf("the ordinary deliberate turn sent %d author requests", len(ordinary))
	}
	if !reflect.DeepEqual(rev.Messages[0], ordinary[3].Messages[0]) {
		t.Fatalf("the retry turn's revision system message %q differs from an ordinary revision's %q", rev.Messages[0].Content, ordinary[3].Messages[0].Content)
	}
}
