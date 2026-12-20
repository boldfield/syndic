package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// identityTurns are the states of the turns run by the identity tests, in
// order: sandboxed, none, sandboxed, none.
var identityTurns = []bool{false, true, false, true}

// startIdentityHarness starts the daemon's seam under sandbox = "required"
// with the opt-out permitted, the docs server's instance set to instance and
// steps repeated once for each of identityTurns.
func startIdentityHarness(t *testing.T, instance string, roster func(string) string, steps map[string][]fake.Step) *enginetest.Harness {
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
	all := map[string][]fake.Step{}
	for range identityTurns {
		for p, s := range steps {
			all[p] = append(all[p], s...)
		}
	}
	r := roster(localCallRoster(5, `instance = "`+instance+`"`)) +
		"\n[tools.exec]\nsandbox = \"required\"\nconversation_opt_out = true\n"
	return startLocal(t, srv, deps, r, all)
}

// delivered answers a participant's terminal delivery.
func delivered() fake.Step { return enginetest.Reply("noted") }

// runIdentityTurns submits one turn of preset for each of identityTurns, a
// turn recorded none in a conversation that opted out, and returns their ids
// once each has ended in want.
func runIdentityTurns(t *testing.T, h *enginetest.Harness, preset, want string) []string {
	t.Helper()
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
		if row := waitTerminal(t, h, reply.TurnID); row.TerminalState != want {
			t.Fatalf("turn %d ended %q %q", i, row.TerminalState, row.TerminalReason)
		}
		waitDelivered(t, h, reply.TurnID)
		turns = append(turns, reply.TurnID)
	}
	return turns
}

// waitDelivered waits until the author and the reviewer have each been sent
// the terminal delivery of turn, so the next turn's steps are the next ones
// either is given.
func waitDelivered(t *testing.T, h *enginetest.Harness, turn string) {
	t.Helper()
	delivered := func(p string) bool {
		for _, c := range h.Adapters[p].Calls() {
			if c.Request.Envelope.TurnID == turn && c.Request.Envelope.Phase == "terminal_delivery" {
				return true
			}
		}
		return false
	}
	deadline := time.Now().Add(15 * time.Second)
	for !delivered("author") || !delivered("reviewer") {
		if time.Now().After(deadline) {
			t.Fatalf("turn %s was not delivered to both participants", turn)
		}
		time.Sleep(5 * time.Millisecond)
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
				"author":   {callStep(toolCall("c1", "mcp_0_alpha", `{"q":"a"}`)), allowStep(), enginetest.Reply(callAuthorText), delivered()},
				"reviewer": {approveVerdict(), delivered()},
			})
			var ids []string
			for i, turn := range runIdentityTurns(t, h, "mcpreview", engine.StateApproved) {
				rows := journaledMCPCalls(t, h, turn)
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
			steps := stagedAuthor(`{"q":"a"}`)
			for p := range steps {
				steps[p] = append(steps[p], delivered())
			}
			h := startIdentityHarness(t, instance, effectRoster, steps)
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
