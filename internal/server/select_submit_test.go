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

// The turn reply carries sandbox "none" or "unknown" and omits it for
// "required", for a recorded state and for one derived from the admitting
// run's manifest (v26 delta, section 4; acceptance lines 24 and 27a).
func TestTurnReplyCarriesTheSandboxState(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	conn := h.DB.Conn()
	if _, err := conn.Exec(`INSERT INTO conversations (id, workspace) VALUES ('c1', '/ws')`); err != nil {
		t.Fatal(err)
	}
	runs := map[string]string{
		"old-none":     `{"exec_sandbox":{"backend":"none","config":{},"presets":{},"proxy":false}}`,
		"old-required": `{"exec_sandbox":{"backend":"bwrap","config":{},"presets":{},"proxy":false}}`,
		"old-unknown":  `{"roster":{}}`,
	}
	for id, m := range runs {
		for _, stmt := range [][]any{
			{`INSERT INTO runs (id, manifest, manifest_hash) VALUES (?, ?, 'mh')`, "r-" + id, m},
			{`INSERT INTO turns (id, run_id, mode, conversation_id) VALUES (?, ?, 'solo', 'c1')`, id, "r-" + id},
		} {
			if _, err := conn.Exec(stmt[0].(string), stmt[1:]...); err != nil {
				t.Fatal(err)
			}
		}
	}
	for id, state := range map[string]string{"new-none": "none", "new-required": "required"} {
		if _, err := conn.Exec(`INSERT INTO turns (id, run_id, mode, conversation_id, sandbox_state) VALUES (?, ?, 'solo', 'c1', ?)`, id, "r-old-unknown", state); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]string{
		"old-none": "none", "old-required": "", "old-unknown": "unknown",
		"new-none": "none", "new-required": "",
	} {
		r.send(id, wire.RequestTurn, wire.TurnRequest{TurnID: id})
		f := r.read()
		var members map[string]json.RawMessage
		if err := json.Unmarshal(f.Body, &members); err != nil || f.Type != "reply" {
			t.Fatalf("%s: frame = %s %s, %v", id, f.Type, f.Body, err)
		}
		raw, present := members["sandbox"]
		if (want == "") == present || (present && string(raw) != `"`+want+`"`) {
			t.Errorf("%s: sandbox = %s (present %v); want %q", id, raw, present, want)
		}
		if _, ok := members["opt_out_not_applied"]; ok {
			t.Errorf("%s: the turn reply carries opt_out_not_applied", id)
		}
	}
}
