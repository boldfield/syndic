package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const selectorOverReviewAndSolo = `
[selector]
model = "llama3"
endpoint = "local"
candidates = ["solo", "review"]
fallback = "review"
`

// requestBytes is every message of a request, joined.
func requestBytes(req transport.CompleteRequest) string {
	var parts []string
	for _, m := range req.Messages {
		parts = append(parts, m.Content)
	}
	return strings.Join(parts, "\n")
}

// lastParticipantRequest is the last request of a participant that is not the
// selector's.
func lastParticipantRequest(t *testing.T, h *enginetest.Harness, id string) transport.CompleteRequest {
	t.Helper()
	var last *transport.CompleteRequest
	for _, c := range h.Adapters[id].Calls() {
		if c.Request.Envelope.Phase != "selector" {
			r := c.Request
			last = &r
		}
	}
	if last == nil {
		t.Fatalf("participant %s made no request", id)
	}
	return *last
}

// With "history" and an earlier turn that was approved by a reduced review, the
// selector's request carries the same history bytes as the turn's author,
// with the label reviewed by <n> of <m>.
func TestSelectorHistoryCarriesTheAuthorsBytesWithAReducedReviewLabel(t *testing.T) {
	scripts := roundScripts([]fake.Step{failStep(401), approveStep()})
	scripts["author"] = []fake.Step{enginetest.Reply(authorText), selectorAnswer("review", "ok"), enginetest.Reply(authorText)}
	scripts["r2"] = []fake.Step{approveStep(), approveStep()}
	roster := excusalRoster("1") + "\n[retry]\nmax = 0\n" + strings.Replace(selectorOverReviewAndSolo, `fallback = "review"`, `fallback = "review"`+"\ncontext = \"history\"", 1)
	h := enginetest.New(t, roster, scripts)
	first := submitExcusal(t, h)
	wantEnd(t, h, first, engine.StateApproved, "approved_reduced:r1")
	var conv string
	if err := h.DB.Conn().QueryRow(`SELECT conversation_id FROM turns WHERE id = ?`, first).Scan(&conv); err != nil {
		t.Fatal(err)
	}
	req := selectReq("s2", "and again")
	req.ConversationID = &conv
	reply, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	if row := waitEnded(t, h, reply.TurnID); row.TerminalState != engine.StateApproved {
		t.Fatalf("ended %q %q", row.TerminalState, row.TerminalReason)
	}
	doc, err := h.Store.HistoryDocument(reply.ContextHash)
	if err != nil || !strings.Contains(string(doc), "reviewed by 1 of 2") {
		t.Fatalf("history document %q, %v", doc, err)
	}
	sent := selectorRequests(h)
	if len(sent) != 1 || !strings.Contains(sent[0].Messages[1].Content, "\n"+string(doc)) {
		t.Fatalf("the selector's request lacks the history bytes %q: %+v", doc, sent)
	}
	// The author is given the same frozen document, whose hash is the turn's
	// context_hash input, as the conversation it is rendered into.
	if author := requestBytes(lastParticipantRequest(t, h, "author")); !strings.Contains(author, "reviewed by 1 of 2") {
		t.Fatalf("the author's request lacks the label of %q: %s", doc, author)
	}
}

// With "history" and earlier turns of which one applied an effect, the
// selector's request carries the same history bytes as the turn's author,
// including the effect's arguments and bounded result, and those bytes are
// the turn's context_hash input. A request for "input" or "previous_mode" holds
// none of the earlier attachment, tool transcript or effect.
func TestSelectorRequestHoldsNothingOfEarlierEffectsAttachmentsAndTools(t *testing.T) {
	const marker = "EFFECT-ARGUMENT-MARKER"
	const secret = "ATTACHMENT-CONTENT-MARKER"
	for _, ctx := range []string{"input", "previous_mode", "history"} {
		t.Run(ctx, func(t *testing.T) {
			c := mcpCallHarness{}
			c.roster = strings.Replace(mcpEffectRoster, "max_calls = 4", "max_calls = 20\nmax_effects = 8", 1) +
				strings.Replace(selectorOverReviewAndSolo, `fallback = "review"`, `fallback = "review"`+"\ncontext = \""+ctx+"\"", 1)
			c.scripts = mcpAuthorCalls(nil, `mcp_0_alpha|{"q":"`+marker+`"}`)
			c.scripts["author"] = append(c.scripts["author"], selectorAnswer("review", "ok"), enginetest.Reply(authorText))
			c.scripts["reviewer"] = []fake.Step{approveStep(), approveStep()}
			h, _ := c.start(t)
			dir := workspaceDir(t)
			if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte(secret), 0o600); err != nil {
				t.Fatal(err)
			}
			req := toolReq("s1", "mcpreview", dir)
			req.Attachments = []string{"notes.txt"}
			first, err := h.Engine.Submit(req)
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, first.TurnID, engine.StateApproved, "all_approved")
			if _, err := h.Engine.Apply(first.TurnID); err != nil {
				t.Fatal(err)
			}
			conv := first.ConversationID
			second := selectReq("s2", "change the parser")
			second.ConversationID = &conv
			reply, err := h.Engine.Submit(second)
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
			sent := selectorRequests(h)
			if len(sent) != 1 || len(sent[0].Tools) != 0 {
				t.Fatalf("selector requests = %+v", sent)
			}
			got := requestBytes(sent[0])
			if ctx != "history" {
				for _, m := range []string{marker, secret, "notes.txt", "mcp_0_alpha", "found it"} {
					if strings.Contains(got, m) {
						t.Fatalf("a request for context %s carries %q: %s", ctx, m, got)
					}
				}
				return
			}
			doc, err := h.Store.HistoryDocument(reply.ContextHash)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range []string{marker, "found it"} {
				if !strings.Contains(string(doc), m) {
					t.Fatalf("the history document lacks %q: %s", m, doc)
				}
			}
			if strings.Contains(got, secret) {
				t.Fatalf("the selector's request carries attachment content: %s", got)
			}
			if !strings.Contains(sent[0].Messages[1].Content, "\n"+string(doc)) {
				t.Fatalf("the selector's request lacks the turn's history bytes %q: %s", doc, got)
			}
			author := requestBytes(lastParticipantRequest(t, h, "author"))
			for _, m := range []string{marker, "found it"} {
				if !strings.Contains(author, m) {
					t.Fatalf("the author's request lacks %q of %q: %s", m, doc, author)
				}
			}
		})
	}
}

// With "history" under the user's context_from_turn trim, the selector's
// request carries the trimmed document the turn's author receives, byte for
// byte, and nothing of the turns before the trim.
func TestSelectorHistoryUnderTheUsersTrim(t *testing.T) {
	scripts := map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText), enginetest.Reply(authorText), enginetest.Reply(authorText), selectorAnswer("solo", "ok"), enginetest.Reply(authorText)},
		"reviewer": {approveStep(), approveStep(), approveStep(), approveStep()},
	}
	h := enginetest.New(t, selectorRoster("context = \"history\"\n", ""), scripts)
	solo := "solo"
	var conv *string
	var ids []string
	for i, in := range []string{"BEFORE-TRIM-MARKER", "AT-TRIM-MARKER", "AFTER-TRIM-MARKER"} {
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "p" + itoa(i), Input: in, Preset: &solo, ConversationID: conv})
		if err != nil {
			t.Fatal(err)
		}
		waitEnded(t, h, reply.TurnID)
		conv = &reply.ConversationID
		ids = append(ids, reply.TurnID)
	}
	req := selectReq("s", "next")
	req.ConversationID = conv
	req.ContextFromTurn = &ids[1]
	reply, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, h, reply.TurnID)
	doc, err := h.Store.HistoryDocument(reply.ContextHash)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(doc), "BEFORE-TRIM-MARKER") || !strings.Contains(string(doc), "AT-TRIM-MARKER") || !strings.Contains(string(doc), "AFTER-TRIM-MARKER") {
		t.Fatalf("trimmed document = %s", doc)
	}
	sent := selectorRequests(h)
	if len(sent) != 1 || !strings.Contains(sent[0].Messages[1].Content, "\n"+string(doc)) {
		t.Fatalf("the selector's request lacks the trimmed bytes %q: %+v", doc, sent)
	}
	if strings.Contains(requestBytes(sent[0]), "BEFORE-TRIM-MARKER") {
		t.Fatal("the selector's request carries a turn before the trim")
	}
	// The author is given the same trimmed document, rendered as messages.
	author := requestBytes(lastParticipantRequest(t, h, "author"))
	if strings.Contains(author, "BEFORE-TRIM-MARKER") || !strings.Contains(author, "AT-TRIM-MARKER") || !strings.Contains(author, "AFTER-TRIM-MARKER") {
		t.Fatalf("the author's request does not carry the trimmed history: %s", author)
	}
}
