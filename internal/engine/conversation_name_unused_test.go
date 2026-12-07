package engine_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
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
	rosterDir := t.TempDir()
	run := func(name *string) outcome {
		defer journal.SetIDReaderForTest(&counterReader{})()
		h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
			"author":   {enginetest.Reply(authorText), enginetest.Reply(authorText)},
			"reviewer": {approveStep(), approveStep()},
		}, enginetest.WithRand(constReader(0)), enginetest.WithRosterDir(rosterDir))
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
				r := call.Request
				fmt.Fprintf(&requests, "%s #%d %#v %q %#v %d %#v %v\n", id, i, r.Envelope, r.Model, r.Messages, r.MaxOutputTokens, r.Tools, r.Deadline)
			}
		}
		return outcome{string(raw), *row.ContextHash, requests.String()}
	}
	name := "a \"name\" with \\ and  "
	// Identifiers are drawn from the same stream in both runs, so the two
	// fixtures are the same bytes in every input but the name.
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

// counterReader yields the same bytes every time it is made: a count in each byte.
type counterReader struct{ n byte }

func (c *counterReader) Read(p []byte) (int, error) {
	for i := range p {
		c.n++
		p[i] = c.n
	}
	return len(p), nil
}
