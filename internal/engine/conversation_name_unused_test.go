package engine_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// A conversation's stored name is no input of the engine: two runs that differ
// only in the name have the same history document, the same context_hash and
// the same request rendered for every participant.
func TestConversationNameIsNotReadForHistory(t *testing.T) {
	type outcome struct {
		doc, contextHash, requests string
	}
	run := func(name *string) outcome {
		h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
			"author":   {enginetest.Reply(authorText), enginetest.Reply(authorText)},
			"reviewer": {approveStep(), approveStep()},
		}, enginetest.WithRand(constReader(0)))
		first, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"})
		if err != nil {
			t.Fatal(err)
		}
		waitEnded(t, h, first.TurnID)
		conv := first.ConversationID
		if name != nil {
			if _, err := h.Store.ChangeConversationName(conv, name, nil); err != nil {
				t.Fatal(err)
			}
		}
		second, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "what is the answer again?", ConversationID: &conv})
		if err != nil {
			t.Fatal(err)
		}
		waitEnded(t, h, second.TurnID)
		row, err := h.Store.GetTurn(second.TurnID)
		if err != nil {
			t.Fatal(err)
		}
		if row.ContextHash == nil {
			t.Fatal("the second turn has no context_hash")
		}
		raw, err := h.Store.HistoryDocument(*row.ContextHash)
		if err != nil {
			t.Fatal(err)
		}
		if sha256Hex(string(raw)) != *row.ContextHash {
			t.Fatalf("context_hash %s is not the hash of the document", *row.ContextHash)
		}
		var requests strings.Builder
		for _, id := range []string{"author", "reviewer"} {
			for i, call := range h.Adapters[id].Calls() {
				fmt.Fprintf(&requests, "%s #%d model=%s tools=%v\n", id, i, call.Request.Model, call.Request.Tools)
				for _, m := range call.Request.Messages {
					fmt.Fprintf(&requests, "%s|%s|%s\n", m.Role, m.Content, m.ToolCallID)
				}
			}
		}
		// Turn ids are random per run, and the hash covers them: they are the
		// one thing that may differ, so they are replaced before comparing,
		// and the hash is taken again of the document that results.
		normalize := func(s string) string {
			s = strings.ReplaceAll(s, first.TurnID, "TURN-1")
			return strings.ReplaceAll(s, second.TurnID, "TURN-2")
		}
		// A reviewer's request carries the candidate hash (which covers the turn ids) and a random attempt id.
		hashes := regexp.MustCompile(`[0-9a-f]{32,64}`)
		doc := normalize(string(raw))
		return outcome{doc, sha256Hex(doc), hashes.ReplaceAllString(normalize(requests.String()), "HASH")}
	}
	name := "a \"name\" with \\ and  "
	plain := run(nil)
	named := run(&name)
	if !strings.Contains(plain.requests, "author #1") || !strings.Contains(plain.requests, "reviewer #1") {
		t.Fatalf("a request was not rendered for every participant:\n%s", plain.requests)
	}
	if plain.doc != named.doc || plain.contextHash != named.contextHash {
		t.Fatalf("naming the conversation changed the history:\n%s\n---\n%s", plain.doc, named.doc)
	}
	if plain.requests != named.requests {
		t.Fatalf("naming the conversation changed a request:\n%s\n---\n%s", plain.requests, named.requests)
	}
}
