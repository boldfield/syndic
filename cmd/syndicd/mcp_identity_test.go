package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// identityTurns are the states of the turns run by the identity tests, in
// order: sandboxed, none, sandboxed, none.
var identityTurns = []bool{false, true, false, true}

// identityHarness is the daemon's seam of the identity tests. delivered has a
// channel for each participant, given the id of each turn whose terminal
// delivery that participant is sent.
type identityHarness struct {
	*enginetest.Harness
	delivered map[string]chan string
}

// startIdentityHarness starts the daemon's seam under sandbox = "required"
// with the opt-out permitted, the docs server's instance set to instance and
// steps, followed by an answer to the terminal delivery, repeated once for
// each of identityTurns.
func startIdentityHarness(t *testing.T, instance string, roster func(string) string, steps map[string][]fake.Step) *identityHarness {
	t.Helper()
	srv := effectServer(mcptest.TextResult("found it"))
	deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
	hold := sandbox.FakeScript{Runtime: time.Hour}
	var holds []sandbox.FakeScript
	for range 4 * len(identityTurns) {
		holds = append(holds, hold)
	}
	b.Fake = sandbox.NewFake(sandbox.Required(false), holds...)
	deps.Exec.Unconfined = &bridgeBackend{Fake: sandbox.NewFakeUnconfined(holds...), srv: srv, t: t}
	delivered := map[string]chan string{}
	all := map[string][]fake.Step{}
	for p := range steps {
		ch := make(chan string, len(identityTurns))
		delivered[p] = ch
		answer := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
			ch <- req.Envelope.TurnID
			return "noted"
		})
		for range identityTurns {
			all[p] = append(all[p], steps[p]...)
			all[p] = append(all[p], answer)
		}
	}
	r := roster(localCallRoster(5, `instance = "`+instance+`"`)) +
		"\n[tools.exec]\nsandbox = \"required\"\nconversation_opt_out = true\n"
	return &identityHarness{Harness: startLocal(t, srv, deps, r, all), delivered: delivered}
}

// runIdentityTurns submits one turn of preset for each of identityTurns, a
// turn recorded none in a conversation that opted out, and returns their ids
// once each has ended in want and been delivered to every participant.
func runIdentityTurns(t *testing.T, h *identityHarness, preset, want string) []string {
	t.Helper()
	sub, _, err := h.Hub.Subscribe(0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	var turns []string
	for i, none := range identityTurns {
		ws := t.TempDir()
		if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		req := wire.SubmitRequest{SubmissionID: fmt.Sprintf("s%d", i), Input: "question", Preset: &preset, Workspace: ws}
		if none {
			conv, err := h.Engine.CreateConversation(engine.ConversationCreation{CreationID: fmt.Sprintf("c%d", i)})
			if err != nil {
				t.Fatal(err)
			}
			if err := h.Store.Tx(func(tx *journal.Tx) error {
				_, err := tx.ChangeConversationSandbox(conv.ConversationID, true)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			req.ConversationID = &conv.ConversationID
		}
		reply, err := h.Engine.Submit(req)
		if err != nil {
			t.Fatalf("turn %d refused: %v", i, err)
		}
		if (reply.Sandbox == "none") != none {
			t.Fatalf("turn %d admitted %q, recorded none = %v", i, reply.Sandbox, none)
		}
		if row := nextTerminal(t, h, sub, reply.TurnID); row.TerminalState != want {
			t.Fatalf("turn %d ended %q %q", i, row.TerminalState, row.TerminalReason)
		}
		// The terminal delivery follows the commit of the terminal state.
		// Once each participant has been sent it, the next steps either is
		// given are the next turn's.
		for p, ch := range h.delivered {
			if got := <-ch; got != reply.TurnID {
				t.Fatalf("turn %d: %s was sent the delivery of turn %s", i, p, got)
			}
		}
		turns = append(turns, reply.TurnID)
	}
	return turns
}

// nextTerminal reads sub's events until a turn_state event of turn finds the
// turn's row terminal, and returns the row.
func nextTerminal(t *testing.T, h *identityHarness, sub *hub.Subscription, turn string) *journal.TurnRow {
	t.Helper()
	for {
		ev, err := sub.Next(t.Context())
		if err != nil {
			t.Fatalf("turn %s: %v", turn, err)
		}
		if ev.Kind != wire.EventKindTurnState {
			continue
		}
		var p wire.EvTurnState
		if err := json.Unmarshal(ev.Data, &p); err != nil || p.TurnID != turn {
			continue
		}
		row, err := h.Store.GetTurn(turn)
		if err != nil {
			t.Fatal(err)
		}
		if row.TerminalState != "" {
			return row
		}
	}
}

// checkIdentities asserts what line 19 states of the identities ids, one per
// turn of identityTurns: for an instance = "turn" server they differ between
// a sandboxed turn and a turn recorded none and are the same across two turns
// of one state; for an instance = "run" server they are all the same.
func checkIdentities(t *testing.T, instance string, ids []string) {
	t.Helper()
	sandboxed1, none1, sandboxed2, none2 := ids[0], ids[1], ids[2], ids[3]
	if sandboxed1 == "" || none1 == "" || sandboxed1 != sandboxed2 || none1 != none2 {
		t.Fatalf("identities %q: not stable within a state", ids)
	}
	if differ := sandboxed1 != none1; differ != (instance == "turn") {
		t.Fatalf("instance = %q: identities %q, sandboxed and none differ = %v", instance, ids, differ)
	}
}

// CS-11 line 19 and deliverable 5, as the journal records them: the
// server_identity journaled on a call is that of the process that served it.
// For an instance = "turn" server it differs between a sandboxed turn and a
// turn recorded none and is the same across two turns of one state; for an
// instance = "run" server it is the same for calls from turns of both states.
// The turns are review turns: a solo preset that grants an instance = "turn"
// server is refused for a turn recorded none (line 13a).
func TestDaemonJournaledCallIdentityFollowsTheServingProcess(t *testing.T) {
	for _, instance := range []string{"turn", "run"} {
		t.Run(instance, func(t *testing.T) {
			h := startIdentityHarness(t, instance, func(r string) string { return r }, map[string][]fake.Step{
				"author":   {callStep(toolCall("c1", "mcp_0_alpha", `{"q":"a"}`)), allowStep(), enginetest.Reply(callAuthorText)},
				"reviewer": {approveVerdict()},
			})
			var ids []string
			for i, turn := range runIdentityTurns(t, h, "mcpreview", engine.StateApproved) {
				rows := journaledMCPCalls(t, h.Harness, turn)
				if len(rows) != 1 || rows[0].State != journal.MCPStateResult {
					t.Fatalf("turn %d journaled %+v", i, rows)
				}
				ids = append(ids, rows[0].ServerIdentity)
			}
			checkIdentities(t, instance, ids)
		})
	}
}

// CS-11 deliverable 5 and line 19, for the effects staged here: the
// server_identity of a staged effect is that of the process that served the
// turn's listing, by the same rule as a call's.
func TestDaemonStagedEffectIdentityFollowsTheServingProcess(t *testing.T) {
	for _, instance := range []string{"turn", "run"} {
		t.Run(instance, func(t *testing.T) {
			h := startIdentityHarness(t, instance, effectRoster, stagedAuthor(`{"q":"a"}`))
			var ids []string
			for i, turn := range runIdentityTurns(t, h, "mcpreview", engine.StateApproved) {
				var set journal.EffectSet
				if err := h.Store.Tx(func(tx *journal.Tx) error {
					var err error
					set, err = tx.EffectSet(turn)
					return err
				}); err != nil {
					t.Fatalf("turn %d: %v", i, err)
				}
				if len(set.Effects) != 1 {
					t.Fatalf("turn %d staged %+v", i, set.Effects)
				}
				ids = append(ids, set.Effects[0].ServerIdentity)
			}
			checkIdentities(t, instance, ids)
		})
	}
}
