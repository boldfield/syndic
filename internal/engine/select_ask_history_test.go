package engine_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/history"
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

// selectorReducedRoster adds r1, a required reviewer on a second endpoint, and
// the preset mcpreduced, in which r1 may be excused, to an MCP roster.
const selectorReducedRoster = `
[retry]
max = 0

[[participants]]
id = "r1"
model = "llama3"
route = "api"
endpoint = "local2"
eligible_roles = ["reviewer"]
pool = "default"
accept_unknown_truncation = true

[[endpoints]]
name = "local2"
base_url = "http://localhost:11435/v1"
declared_location = "local"
declared_execution = "local"
declared_billing = "none"
network_dependency = "none"
dialect = "chat_completions_v1"
models = ["llama2", "llama3"]
tokens_per_byte_max = 1.0

[presets.mcpreduced]
mode = "review"
author = "author"
required_reviewers = ["reviewer", "r1"]
min_reviewers = 1
`

// sectionBetween returns the lines between the lines open and close of s,
// each with its line feed.
func sectionBetween(t *testing.T, s, open, close string) string {
	t.Helper()
	_, rest, ok := strings.Cut(s, open+"\n")
	if !ok {
		t.Fatalf("no line %q in %s", open, s)
	}
	body, _, ok := strings.Cut(rest, "\n"+close+"\n")
	if !ok {
		t.Fatalf("no line %q in %s", close, s)
	}
	return body + "\n"
}

var toolResultDelim = regexp.MustCompile(`===== ([0-9a-f]{32}) BEGIN TOOL RESULT =====`)

// With "history" and earlier turns of which one applied an effect and one was
// approved by a reduced review, the selector's request carries the same
// history bytes the turn's author receives, with the effect's lines, arguments
// and bounded result and the label reviewed by <n> of <m>, and those bytes hash
// to the turn's context_hash input.
func TestSelectorHistoryWithAnEffectAndAReducedReviewIsTheAuthorsDocument(t *testing.T) {
	const marker = "EFFECT-ARGUMENT-MARKER"
	c := mcpCallHarness{}
	c.roster = strings.Replace(mcpEffectRoster, "max_calls = 4", "max_calls = 20\nmax_effects = 8", 1) +
		selectorReducedRoster +
		strings.Replace(selectorOverReviewAndSolo, `fallback = "review"`, `fallback = "review"`+"\ncontext = \"history\"", 1)
	c.scripts = mcpAuthorCalls(nil, `mcp_0_alpha|{"q":"`+marker+`"}`)
	c.scripts["author"] = append(c.scripts["author"], enginetest.Reply(authorText), selectorAnswer("review", "ok"), enginetest.Reply(authorText))
	c.scripts["reviewer"] = []fake.Step{approveStep(), approveStep(), approveStep()}
	c.scripts["r1"] = []fake.Step{failStep(401)}
	h, _ := c.start(t)

	first, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, first.TurnID, engine.StateApproved, "all_approved")
	if _, err := h.Engine.Apply(first.TurnID); err != nil {
		t.Fatal(err)
	}
	conv := first.ConversationID
	reduced := "mcpreduced"
	second, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "REDUCED-INPUT-MARKER", Preset: &reduced, ConversationID: &conv})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, second.TurnID, engine.StateApproved, "approved_reduced:r1")
	third := selectReq("s3", "change the parser")
	third.ConversationID = &conv
	reply, err := h.Engine.Submit(third)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

	// The frozen document has both earlier turns, and its bytes are the
	// turn's context_hash input.
	var journaled string
	if err := h.DB.Conn().QueryRow(`SELECT context_hash FROM turns WHERE id = ?`, reply.TurnID).Scan(&journaled); err != nil {
		t.Fatal(err)
	}
	doc, err := h.Store.HistoryDocument(journaled)
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(doc); hex.EncodeToString(sum[:]) != journaled || journaled != reply.ContextHash {
		t.Fatalf("context_hash %s, reply %s, document hash %x", journaled, reply.ContextHash, sum)
	}
	parsed, err := history.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	turns := parsed.Included()
	if len(turns) != 2 || turns[0].ID != first.TurnID || turns[1].ID != second.TurnID {
		t.Fatalf("history turns = %+v", turns)
	}
	if es := turns[0].Effects; turns[0].EffectsState == "" || len(es) != 1 || es[0].State != history.EffectDone ||
		!strings.Contains(string(es[0].Arguments), marker) || string(es[0].Result) != "found it" {
		t.Fatalf("the effect turn's history = %+v", turns[0])
	}
	if want := history.ReducedLabel(1, 2); turns[1].Label != want || !strings.Contains(string(doc), "label 18\n"+want+"\n") {
		t.Fatalf("the reduced turn's label = %q, want %q in %s", turns[1].Label, want, doc)
	}

	// The selector's history section is those bytes exactly.
	sent := selectorRequests(h)
	if len(sent) != 1 {
		t.Fatalf("selector requests = %+v", sent)
	}
	body := sent[0].Messages[1].Content
	_, after, _ := strings.Cut(body, "delimiter: ")
	delim, _, _ := strings.Cut(after, "\n")
	if got := sectionBetween(t, body, delim+" history", delim+" end history"); got != string(doc) {
		t.Fatalf("the selector's history section\n%q\nis not the frozen document\n%q", got, doc)
	}

	// The author is given exactly the engine's rendering of the same document:
	// its turns as messages, the effect's result fenced by the delimiter drawn
	// for the request.
	author := lastParticipantRequest(t, h, "author")
	m := toolResultDelim.FindStringSubmatch(requestBytes(author))
	if m == nil {
		t.Fatalf("the author's request fences no effect result: %s", requestBytes(author))
	}
	rendered, err := parsed.RenderForAuthorDelim(m[1])
	if err != nil {
		t.Fatal(err)
	}
	if !containsMessages(author.Messages, rendered) {
		t.Fatalf("the author's request\n%+v\ndoes not carry the document's rendering\n%+v", author.Messages, rendered)
	}
}

// containsMessages reports whether want occurs in msgs as consecutive
// messages with the same roles and contents.
func containsMessages(msgs []transport.Message, want []history.Message) bool {
	for i := 0; i+len(want) <= len(msgs); i++ {
		match := true
		for j, w := range want {
			if msgs[i+j].Role != w.Role || msgs[i+j].Content != w.Content {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
