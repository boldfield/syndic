package server_test

import (
	"encoding/json"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// turnMembers is the turn reply for a turn, as raw members, over the wire.
func turnMembers(t *testing.T, s *serving, turnID string) map[string]json.RawMessage {
	t.Helper()
	r := s.raw()
	r.hello()
	r.send(turnID, wire.RequestTurn, wire.TurnRequest{TurnID: turnID})
	f := r.read()
	var members map[string]json.RawMessage
	if err := json.Unmarshal(f.Body, &members); err != nil || f.Type != "reply" {
		t.Fatalf("%s: frame = %s %s, %v", turnID, f.Type, f.Body, err)
	}
	return members
}

// wantTurnSandbox asserts the turn reply's sandbox member: absent for "".
func wantTurnSandbox(t *testing.T, s *serving, turnID, want string) {
	t.Helper()
	members := turnMembers(t, s, turnID)
	raw, present := members["sandbox"]
	if (want == "") == present || (present && string(raw) != `"`+want+`"`) {
		t.Errorf("turn %s: sandbox = %s (present %v), want %q", turnID, raw, present, want)
	}
}

// Line 10 of section 10, through the turn reply a client reads: a turn
// submitted sandboxed whose conversation is then given the opt-out still
// reads required, and the next turn reads none; the other way round likewise.
func TestTurnReplyKeepsItsStateWhenTheOptOutChanges(t *testing.T) {
	scripts := map[string][]fake.Step{"author": {enginetest.Reply(authorText), enginetest.Reply(authorText), enginetest.Reply(authorText)}}
	h := enginetest.New(t, enginetest.RosterTOML+optOutRoster, scripts)
	s := serveWith(t, h.Engine, h.Store, h.Hub, nil)
	c := s.dial()
	ctx := ctxT(t)

	first, err := c.Submit(ctx, soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitTurnEnd(t, h, first.TurnID)
	conv := first.ConversationID
	wantTurnSandbox(t, s, first.TurnID, "")

	if _, err := c.SetConversationSandbox(ctx, conv, true); err != nil {
		t.Fatal(err)
	}
	wantTurnSandbox(t, s, first.TurnID, "")
	req := soloReq("s2")
	req.ConversationID = &conv
	second, err := c.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if second.Sandbox != "none" {
		t.Fatalf("second reply = %+v", second)
	}
	awaitTurnEnd(t, h, second.TurnID)
	wantTurnSandbox(t, s, second.TurnID, "none")

	if _, err := c.SetConversationSandbox(ctx, conv, false); err != nil {
		t.Fatal(err)
	}
	wantTurnSandbox(t, s, second.TurnID, "none")
	req = soloReq("s3")
	req.ConversationID = &conv
	third, err := c.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	awaitTurnEnd(t, h, third.TurnID)
	wantTurnSandbox(t, s, third.TurnID, "")
	wantTurnSandbox(t, s, first.TurnID, "")
	wantTurnSandbox(t, s, second.TurnID, "none")
}

// Line 9b: a turn admitted before the migration under sandbox = "none"
// replays with no sandbox member, while its turn reply carries "none".
func TestReplayOfATurnFromBeforeTheMigrationOnTheWire(t *testing.T) {
	scripts := map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}
	h := enginetest.New(t, enginetest.RosterTOML+"\n[tools.exec]\nsandbox = \"none\"\n", scripts)
	s := serveWith(t, h.Engine, h.Store, h.Hub, nil)
	c := s.dial()
	ctx := ctxT(t)

	reply, err := c.Submit(ctx, soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	if reply.Sandbox != "none" {
		t.Fatalf("reply = %+v", reply)
	}
	awaitTurnEnd(t, h, reply.TurnID)
	conn := h.DB.Conn()
	for _, trigger := range []string{"turns_sandbox_state_immutable", "turns_opt_out_not_applied_immutable", "runs_manifest_immutable"} {
		if _, err := conn.Exec(`DROP TRIGGER ` + trigger); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.Exec(`UPDATE turns SET sandbox_state = NULL, opt_out_not_applied = NULL WHERE id = ?`, reply.TurnID); err != nil {
		t.Fatal(err)
	}
	const manifest = `{"exec_sandbox":{"backend":"none","config":{},"presets":{},"proxy":false,"notice":"n"}}`
	if _, err := conn.Exec(`UPDATE runs SET manifest = ? WHERE id = (SELECT run_id FROM turns WHERE id = ?)`, manifest, reply.TurnID); err != nil {
		t.Fatal(err)
	}

	r := s.raw()
	r.hello()
	r.send("replay", wire.RequestSubmit, soloReq("s1"))
	f := r.read()
	var members map[string]json.RawMessage
	if err := json.Unmarshal(f.Body, &members); err != nil || f.Type != "reply" {
		t.Fatalf("replay frame = %s %s, %v", f.Type, f.Body, err)
	}
	for _, k := range []string{"sandbox", "opt_out_not_applied"} {
		if _, ok := members[k]; ok {
			t.Errorf("replay %s has %s", f.Body, k)
		}
	}
	wantTurnSandbox(t, s, reply.TurnID, "none")
	// A turn from before the migration adds nothing else to its reply.
	members = turnMembers(t, s, reply.TurnID)
	for _, k := range []string{"sandbox_derived", "check_rule", "effects"} {
		if _, ok := members[k]; ok {
			t.Errorf("turn reply has %s", k)
		}
	}
}
