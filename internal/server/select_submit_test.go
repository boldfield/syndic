package server_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const selectorRosterTOML = enginetest.RosterTOML + `
[selector]
model = "llama3"
endpoint = "local"
candidates = ["solo", "review"]
fallback = "review"
`

// A selected submit is answered with the selecting reply and nothing else, and
// the turn's record carries its selection once it has one.
func TestSelectedSubmitOverTheSocket(t *testing.T) {
	// The selector shares the adapter of the first participant on its
	// endpoint, so its answer is the first step of the author's script.
	scripts := map[string][]fake.Step{"author": {enginetest.Reply(`{"preset": "review", "reason": "a second look"}`), enginetest.Reply(authorText)}, "reviewer": {approve()}}
	h := enginetest.New(t, selectorRosterTOML, scripts)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	r.send("a", wire.RequestSubmit, wire.SubmitRequest{SubmissionID: "s1", Input: "q", Select: true})
	f := r.read()
	if f.Type != "reply" || f.ID != "a" {
		t.Fatalf("frame = %+v %s", f, f.Body)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(f.Body, &members); err != nil {
		t.Fatal(err)
	}
	var reply wire.SubmitReply
	if err := json.Unmarshal(f.Body, &reply); err != nil {
		t.Fatal(err)
	}
	if len(members) != 4 || reply.State != wire.StateSelecting || reply.TurnID == "" || reply.ConversationID == "" {
		t.Fatalf("reply = %s", f.Body)
	}
	if row := waitTerminal(t, h, reply.TurnID); row.TerminalState != engine.StateApproved {
		t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
	}

	r.send("t", wire.RequestTurn, wire.TurnRequest{TurnID: reply.TurnID})
	f = r.read()
	var turn wire.TurnReply
	if err := json.Unmarshal(f.Body, &turn); err != nil || f.Type != "reply" {
		t.Fatalf("turn frame = %s %s, %v", f.Type, f.Body, err)
	}
	sel := turn.Selection
	if sel == nil || sel.Preset != "review" || sel.By != "selector" || sel.Cause != "" || strings.Join(sel.Offered, ",") != "solo,review" || sel.ContextSent != "input" || turn.Preset != "review" {
		t.Fatalf("turn = %s", f.Body)
	}
}

func TestSelectedSubmitWithNoSelectorIsRefusedOverTheSocket(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	r.send("a", wire.RequestSubmit, wire.SubmitRequest{SubmissionID: "s1", Input: "q", Select: true})
	f := r.read()
	if f.Type != "error" || !strings.Contains(string(f.Body), `"preset_invalid"`) || !strings.Contains(string(f.Body), `"no_selector"`) {
		t.Fatalf("frame = %s %s", f.Type, f.Body)
	}
}
