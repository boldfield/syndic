package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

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

// Cases 2 and 12, review mode (v23 delta section 3): the author's first
// request is the system message with the replaced paragraph, the history, the
// request, the assistant message and the note; the two are journaled after the
// request message, announced before the attempt, with the sender engine, and
// read as any message is; no other request carries either.
func TestRetryTurnDispatchReviewFirstRequestAndJournal(t *testing.T) {
	h, _, src := retrySource(t)
	authorBefore := len(requestsOf(h, "author"))
	reviewerBefore := len(requestsOf(h, "reviewer"))
	reply := submitReply(t, h, retryReq("r1", src.TurnID))
	waitEnded(t, h, reply.TurnID)

	author := requestsOf(h, "author")[authorBefore:]
	if len(author) == 0 {
		t.Fatal("the retry turn sent the author nothing")
	}
	first := author[0].Messages
	n := len(first)
	if n < 4 || first[0].Role != "system" || first[n-2].Role != "assistant" || first[n-1].Role != "user" {
		t.Fatalf("first request roles: %+v", first)
	}
	if first[n-2].Content != authorText || !strings.HasPrefix(first[n-1].Content, prompt.RetryNotePrefix) {
		t.Fatalf("the two messages are %q and %q", first[n-2].Content, first[n-1].Content)
	}
	if !strings.Contains(first[0].Content, retryTurnSystemParagraph) {
		t.Fatalf("system message lacks the replaced paragraph: %q", first[0].Content)
	}
	// Every later request of the author in this turn (a revision round) is
	// an ordinary one: no retry paragraph, no note.
	for _, r := range author[1:] {
		for _, m := range r.Messages {
			if strings.Contains(m.Content, retryTurnSystemParagraph) || (m.Role == "user" && strings.HasPrefix(m.Content, prompt.RetryNotePrefix)) {
				t.Fatalf("a later author request carries the context: %q", m.Content)
			}
		}
	}
	// No reviewer's request carries the note or the paragraph.
	for _, r := range requestsOf(h, "reviewer")[reviewerBefore:] {
		for _, m := range r.Messages {
			if strings.Contains(m.Content, retryTurnSystemParagraph) || strings.Contains(m.Content, prompt.RetryNotePrefix+" An earlier") {
				t.Fatalf("a reviewer request carries the context: %q", m.Content)
			}
		}
	}

	// Events: the request message, the two, then the attempt.
	events, kinds := messageEvents(h, reply.TurnID)
	if len(events) < 3 || kinds[0] != "message" || kinds[1] != "message" || kinds[2] != "message" || !strings.HasPrefix(kinds[3], "attempt:") {
		t.Fatalf("event order %v", kinds)
	}
	req, answer, note := events[0], events[1], events[2]
	if req.Sender != "user" || req.Phase != "author" {
		t.Fatalf("request event %+v", req)
	}
	for _, e := range []wire.EvMessageAppended{answer, note} {
		if e.Sender != "engine" || e.Phase != req.Phase {
			t.Fatalf("retry message event %+v", e)
		}
	}
	if answer.SHA256 != sha(first[n-2].Content) || note.SHA256 != sha(first[n-1].Content) {
		t.Fatal("event hashes do not match the request's bytes")
	}

	// Rows: the recipients are the request message's.
	rows, err := h.DB.Conn().Query(`SELECT id, sender, phase, recipient_set, content FROM messages WHERE turn_id = ? ORDER BY sequence`, reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rows.Close() })
	type row struct{ id, sender, phase, recipients, content string }
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.sender, &r.phase, &r.recipients, &r.content); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if len(got) < 3 || got[0].id != req.MsgID || got[1].id != answer.MsgID || got[2].id != note.MsgID {
		t.Fatalf("rows %+v", got)
	}
	if got[1].recipients != got[0].recipients || got[2].recipients != got[0].recipients || got[1].sender != "engine" || got[2].sender != "engine" {
		t.Fatalf("rows %+v", got[:3])
	}
	if got[1].content != first[n-2].Content || got[2].content != first[n-1].Content {
		t.Fatal("journaled bytes differ from the request's")
	}

	// The transcript lists them where they were journaled; after an override
	// of the source they read the same.
	read := func() []string {
		items, _, err := h.Store.TranscriptPage(reply.TurnID, "", 200)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, it := range items {
			if it.Kind == "message" {
				out = append(out, it.Sender+":"+it.SHA256)
			}
		}
		return out
	}
	want := []string{"user:" + req.SHA256, "engine:" + answer.SHA256, "engine:" + note.SHA256}
	if g := read(); len(g) < 3 || strings.Join(g[:3], ",") != strings.Join(want, ",") {
		t.Fatalf("transcript %v, want %v", g, want)
	}
}

// With a tool loop: the continuation of the author's first-candidate loop
// keeps the system message and the two messages where they were.
func TestRetryTurnDispatchContinuationKeepsContext(t *testing.T) {
	h := enginetest.New(t, toolRoster("5"), map[string][]fake.Step{
		"author": {
			enginetest.Reply(authorText),
			toolStepWith(call("c1", tools.NameListDir, `{"path":"."}`)), enginetest.Reply(authorText),
		},
		"reviewer": {blockStep("b1"), blockStep("b2")},
	})
	src := submitReply(t, h, toolReq("s1", "readreview", workspaceDir(t)))
	row := waitEnded(t, h, src.TurnID)
	if row.CandidateID == "" {
		t.Fatalf("source ended %q %q without a candidate", row.TerminalState, row.TerminalReason)
	}
	before := len(requestsOf(h, "author"))
	reply := submitReply(t, h, retryReq("r1", src.TurnID))
	end := waitEnded(t, h, reply.TurnID)
	reqs := requestsOf(h, "author")[before:]
	if len(reqs) < 2 {
		t.Fatalf("%d requests; ended %q %q", len(reqs), end.TerminalState, end.TerminalReason)
	}
	first, next := reqs[0].Messages, reqs[1].Messages
	if len(next) <= len(first) {
		t.Fatalf("continuation has %d messages after %d", len(next), len(first))
	}
	for i := range first {
		if first[i].Role != next[i].Role || first[i].Content != next[i].Content {
			t.Fatalf("message %d changed in the continuation", i)
		}
	}
	if !strings.Contains(next[0].Content, retryTurnSystemParagraph) {
		t.Fatal("continuation lost the paragraph")
	}
}
