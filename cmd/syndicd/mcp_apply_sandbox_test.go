package main

// Daemon-level tests of v26 delta, section 6, "At apply: one more check",
// and of section 10, lines 18 (its apply part), 21 to 21d and 27a, and
// section 9's bullet on a roster with sandbox = "none": the daemon's real
// newMCPOptions under the engine, the fake adapter, a confined and an
// unconfined fake sandbox backend that record each start, and fixture stdio
// servers. Effects are staged by real turns; an apply under another roster is
// made by a later engine on the same journal. Nothing sleeps.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// The rosters of these tests: turnStateRoster's servers and presets under
// each setting of the roster's sandbox and the key, with or without a preset
// that grants exec (which puts the roster's sandbox in the run's manifest).
const (
	requiredWithKey = "required with the key"
	requiredNoKey   = "required without the key"
	sandboxNone     = "none"
)

func applyRoster(setting string, execPreset bool) string {
	r := turnStateRoster()
	switch setting {
	case requiredNoKey:
		r = strings.Replace(r, "conversation_opt_out = true", "conversation_opt_out = false", 1)
	case sandboxNone:
		r = strings.Replace(r, "[tools.exec]\n", "[tools.exec]\nsandbox = \"none\"\n", 1)
	}
	if execPreset {
		r = strings.Replace(r, "[tools.exec]\n", `[presets.execreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "exec"]

[tools.exec]
`, 1)
	}
	return r
}

// Effect tool calls of turnStateRoster's mcpreview preset.
func docsEffect(id, q string) transport.ToolCall {
	return toolCall(id, "mcp_1_omega", `{"q":"`+q+`"}`)
}

func sharedEffect(id, q string) transport.ToolCall {
	return toolCall(id, "mcp_3_omega", `{"q":"`+q+`"}`)
}

// stagingScripts is one review turn per element of turns, in which the
// author stages that element's effects in one step and the reviewer
// approves.
func stagingScripts(turns ...[]transport.ToolCall) map[string][]fake.Step {
	scripts := map[string][]fake.Step{}
	for _, effects := range turns {
		scripts["author"] = append(scripts["author"], callStep(effects...), enginetest.Reply(callAuthorText), enginetest.Reply("noted"))
		scripts["reviewer"] = append(scripts["reviewer"], approveVerdict(), enginetest.Reply("noted"))
	}
	return scripts
}

// stageIn runs an approved review turn in ts that stages effects, in a
// conversation that has the opt-out when optOut, and returns the turn, which
// is to be admitted with the sandbox member want.
func stageIn(t *testing.T, ts *turnStateHarness, submission string, optOut bool, want string) string {
	t.Helper()
	ws := newWorkspace(t)
	var conv *string
	if optOut {
		id := optedOutConversation(t, ts.h, "c-"+submission, ws)
		conv = &id
	}
	reply := submitIn(t, ts.h, submission, "mcpreview", ws, conv)
	if reply.Sandbox != want {
		t.Fatalf("submit %s admitted as %q, want %q", submission, reply.Sandbox, want)
	}
	if row := awaitTerminal(t, ts.h, reply.TurnID); row.TerminalState != engine.StateApproved {
		t.Fatalf("turn %s ended %q %q", reply.TurnID, row.TerminalState, row.TerminalReason)
	}
	return reply.TurnID
}

// staged is a turn whose effects were staged under one roster.
type staged struct {
	ts   *turnStateHarness
	turn string
	// identity is the server_identity journaled on its effects, by server.
	identity map[string]string
	// rewrites change the journal as an earlier engine would have left it;
	// they run once the staging engine has stopped.
	rewrites []func(t *testing.T)
}

// stage runs one engine under staging and stages effects in one turn, in a
// conversation that has the opt-out when none.
func stage(t *testing.T, staging string, execPreset, none bool, effects ...transport.ToolCall) staged {
	t.Helper()
	ts := startTurnStateUnder(t, applyRoster(staging, execPreset), stagingScripts(effects))
	want := ""
	if none || staging == sandboxNone {
		want = journal.TurnSandboxNone
	}
	turn := stageIn(t, ts, "s1", none, want)
	return staged{ts: ts, turn: turn, identity: effectIdentities(t, ts.h, turn)}
}

// effectIdentities is the server_identity of the turn's effects, by server.
func effectIdentities(t *testing.T, h *enginetest.Harness, turn string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, e := range effectSetOf(t, h, turn).Effects {
		out[e.Server] = e.ServerIdentity
	}
	return out
}

func effectSetOf(t *testing.T, h *enginetest.Harness, turn string) journal.EffectSet {
	t.Helper()
	var set journal.EffectSet
	if err := h.Store.Tx(func(tx *journal.Tx) (err error) {
		set, err = tx.EffectSet(turn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return set
}

// fromBeforeTheMigration empties the turn's state column, as a turn admitted
// before the migration has it; its run's manifest is the one the staging run
// really wrote. The journal's trigger forbids a running engine this write.
func (s staged) fromBeforeTheMigration() staged {
	s.rewrites = append(s.rewrites, func(t *testing.T) {
		conn := s.ts.h.DB.Conn()
		if _, err := conn.Exec(`DROP TRIGGER IF EXISTS turns_sandbox_state_immutable`); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(`UPDATE turns SET sandbox_state = NULL WHERE id = ?`, s.turn); err != nil {
			t.Fatal(err)
		}
	})
	return s
}

// stagedBeforeTheDelta gives the turn's effects of server the identity the
// engine gave them before this delta, when every local server's policy had
// the confined document's hash: the identity the server's confined policy
// has under the same table with sandbox = "required".
func (s staged) stagedBeforeTheDelta(t *testing.T, server string) staged {
	t.Helper()
	old := confinedIdentity(t, s.ts, server)
	if old == s.identity[server] {
		t.Fatalf("%s: the identity staged under this roster is already the confined one", server)
	}
	s.rewrites = append(s.rewrites, func(t *testing.T) {
		conn := s.ts.h.DB.Conn()
		if _, err := conn.Exec(`DROP TRIGGER IF EXISTS effects_state_transition`); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(`UPDATE effects SET server_identity = ? WHERE turn_id = ? AND server = ?`, old, s.turn, server); err != nil {
			t.Fatal(err)
		}
	})
	return s
}

// confinedIdentity is the identity of server's confined policy under ts's
// roster set to sandbox = "required".
func confinedIdentity(t *testing.T, ts *turnStateHarness, server string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "roster.toml")
	if err := os.WriteFile(path, []byte(applyRoster(requiredWithKey, false)), 0o600); err != nil {
		t.Fatal(err)
	}
	roster, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := roster.MCP.Servers[server]
	loc := &localLister{secrets: noSecrets{}, deps: &localDeps{Exec: ts.deps.Exec, Store: ts.h.Store, StateDir: t.TempDir(), SelfTest: passingSelfTest}, scrub: mcp.NewScrubList()}
	lister, err := loc.build(t.Context(), roster)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := lister.PolicyHashFor(cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	id, err := (&identities{secrets: noSecrets{}, scrub: mcp.NewScrubList()}).local(cfg, hash)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// applied is the apply of a staged turn by a later engine on its journal.
type applied struct {
	ts   *turnStateHarness
	turn string
	// starts, lists and sent are what the backends and the fixture servers
	// had recorded once the applying engine had started: the processes
	// started, and the tools/list and tools/call each server received.
	starts      int
	lists, sent map[string]int
}

// applyUnder starts an engine under applying on s's journal and applies the
// turn.
func (s staged) applyUnder(t *testing.T, applying string, execPreset bool) applied {
	t.Helper()
	// The staging run is stopped, which ends its instances: a later run finds
	// none of them unaccounted for, and its gate open.
	if err := s.ts.h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.ts.h.Crash()
	for _, rewrite := range s.rewrites {
		rewrite(t)
	}
	ts := startTurnStateUnder(t, applyRoster(applying, execPreset), map[string][]fake.Step{}, enginetest.OnJournalOf(s.ts.h))
	a := applied{ts: ts, turn: s.turn, starts: len(sandbox.StartsConfined(ts.conf, ts.unconf)), lists: map[string]int{}, sent: map[string]int{}}
	for cmd, srv := range ts.srvs {
		a.lists[cmd], a.sent[cmd] = srv.Count("tools/list"), srv.Count("tools/call")
	}
	if _, err := ts.h.Engine.Apply(s.turn); err != nil {
		t.Fatal(err)
	}
	return a
}

// newStarts are the processes started since the applying engine started.
func (a applied) newStarts() []sandbox.FakeStart {
	return sandbox.StartsConfined(a.ts.conf, a.ts.unconf)[a.starts:]
}

// sentSince is how many tools/call cmd's server received since the applying
// engine started.
func (a applied) sentSince(cmd string) int { return a.ts.srvs[cmd].Count("tools/call") - a.sent[cmd] }

// wantSkippedFirst asserts the first effect was skipped with rule, the set
// is stopped and the second effect is pending.
func (a applied) wantSkippedFirst(t *testing.T, rule string) journal.EffectSet {
	t.Helper()
	set := effectSetOf(t, a.ts.h, a.turn)
	if set.State() != journal.EffectSetStopped || len(set.Effects) != 2 ||
		set.Effects[0].State != journal.EffectSkipped || set.Effects[0].SkippedRule != rule ||
		set.Effects[1].State != journal.EffectPending {
		t.Fatalf("set %s, effects %+v; want stopped, the first skipped %q and the second pending", set.State(), set.Effects, rule)
	}
	return set
}

// wantNothingStarted asserts the apply started no process, listed nothing
// and sent nothing: the added check is made before all of it.
func (a applied) wantNothingStarted(t *testing.T) {
	t.Helper()
	if starts := a.newStarts(); len(starts) != 0 {
		t.Fatalf("the apply started %+v", starts)
	}
	for cmd, srv := range a.ts.srvs {
		if n, m := srv.Count("tools/list")-a.lists[cmd], a.sentSince(cmd); n != 0 || m != 0 {
			t.Fatalf("%s received %d tools/list and %d tools/call at the apply", cmd, n, m)
		}
	}
}

// wantDone asserts every effect of the turn was sent and is done.
func (a applied) wantDone(t *testing.T) {
	t.Helper()
	set := effectSetOf(t, a.ts.h, a.turn)
	if set.State() != journal.EffectSetApplied {
		t.Fatalf("set %s, effects %+v; want applied", set.State(), set.Effects)
	}
	for _, e := range set.Effects {
		if e.State != journal.EffectDone {
			t.Fatalf("effect %+v, want done", e)
		}
	}
}

// wantStateColumnEmpty asserts the turn's state column is empty after the
// apply.
func (a applied) wantStateColumnEmpty(t *testing.T) {
	t.Helper()
	var n int
	if err := a.ts.h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM turns WHERE id = ? AND sandbox_state IS NULL`, a.turn).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the turn's state column was written (%d, %v)", n, err)
	}
}

// wantRunInstanceServed asserts the run server's effects went to the one run
// instance of the applying engine, started once, confined exactly when the
// roster's sandbox is "required".
func (a applied) wantRunInstanceServed(t *testing.T, sent int, confined bool) {
	t.Helper()
	if n := a.sentSince("shared-srv"); n != sent {
		t.Fatalf("the run instance received %d tools/call at the apply, want %d", n, sent)
	}
	for _, s := range a.newStarts() {
		if s.Spec.Argv[0] == "shared-srv" {
			t.Fatalf("the apply started a process of the run server: %+v", s)
		}
	}
	if run := startsOf(a.ts, "shared-srv"); len(run) != 1 || run[0].Confined != confined {
		t.Fatalf("shared starts = %+v, want one run instance, confined %v", run, confined)
	}
}

// Line 21, and line 18 for effects: the apply of a turn recorded none, made
// under a roster that still has the key after the conversation's opt-out was
// removed, lists the instance = "turn" server and starts its apply instance
// unconfined; the apply of a sandboxed turn of the same run starts both
// confined. The effects of both turns for the instance = "run" server go to
// the one run instance, started once, confined. Every effect passes v9's
// identity check against the identity it was staged under.
func TestDaemonApplyOfATurnRecordedNoneAfterTheOptOutIsRemovedIsUnconfined(t *testing.T) {
	ts := startTurnStateUnder(t, turnStateRoster(), stagingScripts(
		[]transport.ToolCall{docsEffect("e1", "a"), sharedEffect("e2", "a")},
		[]transport.ToolCall{docsEffect("e1", "b"), sharedEffect("e2", "b")},
	))
	h := ts.h
	ws := newWorkspace(t)
	conv := optedOutConversation(t, h, "c1", ws)
	reply := submitIn(t, h, "s1", "mcpreview", ws, &conv)
	if reply.Sandbox != journal.TurnSandboxNone {
		t.Fatalf("the turn was admitted as %q, want none", reply.Sandbox)
	}
	none := reply.TurnID
	if row := awaitTerminal(t, h, none); row.TerminalState != engine.StateApproved {
		t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
	}
	sandboxed := stageIn(t, ts, "s2", false, "")
	optOut := false
	if _, err := h.Engine.ConversationSandbox(engine.ConversationSandboxChange{ID: conv, OptOut: &optOut}); err != nil {
		t.Fatal(err)
	}

	sharedSent := ts.srvs["shared-srv"].Count("tools/call")
	for _, tc := range []struct {
		turn     string
		confined bool
	}{{none, false}, {sandboxed, true}} {
		before := len(startsOf(ts, "docs-srv"))
		if _, err := h.Engine.Apply(tc.turn); err != nil {
			t.Fatal(err)
		}
		set := effectSetOf(t, h, tc.turn)
		if set.State() != journal.EffectSetApplied || set.Effects[0].State != journal.EffectDone || set.Effects[1].State != journal.EffectDone {
			t.Fatalf("apply of %s: set %s, effects %+v", tc.turn, set.State(), set.Effects)
		}
		// The apply's listing instance and its apply instance.
		docs := startsOf(ts, "docs-srv")[before:]
		if len(docs) != 2 || docs[0].Confined != tc.confined || docs[1].Confined != tc.confined {
			t.Fatalf("apply of %s started docs %+v, want two processes confined %v", tc.turn, docs, tc.confined)
		}
	}
	if run := startsOf(ts, "shared-srv"); len(run) != 1 || !run[0].Confined {
		t.Fatalf("shared starts = %+v, want one confined run instance", run)
	}
	if n := ts.srvs["shared-srv"].Count("tools/call") - sharedSent; n != 2 {
		t.Fatalf("the run instance received %d tools/call at the applies, want 2", n)
	}
}

// Lines 21a, 21b, 21d and 27a, the refusals of the added check: the first
// effect is skipped with the rule, the set is stopped, the later effect is
// pending, and no process is started, nothing is listed and nothing is sent
// to the run instance. A turn from before the migration keeps an empty state
// column.
func TestDaemonApplyRefusedBySandboxCheckStartsNothing(t *testing.T) {
	two := func(effect func(id, q string) transport.ToolCall) []transport.ToolCall {
		return []transport.ToolCall{effect("e1", "a"), effect("e2", "b")}
	}
	for _, tc := range []struct {
		name string
		// staging, its exec preset and the conversation's opt-out at staging.
		staging          string
		stagingExec, out bool
		// old makes the turn one from before the migration.
		old      bool
		applying string
		effects  []transport.ToolCall
		rule     string
	}{
		{"21a: none, the key withdrawn", requiredWithKey, false, true, false, requiredNoKey, two(docsEffect), "sandbox_opt_out_not_permitted"},
		{"21b: required under none", requiredWithKey, false, false, false, sandboxNone, two(docsEffect), "sandbox_not_available"},
		{"21b, 27a: unknown, turn server, unchanged roster", requiredWithKey, false, false, true, requiredWithKey, two(docsEffect), "sandbox_state_unknown"},
		{"21b: unknown, turn server, under none", requiredWithKey, false, false, true, sandboxNone, two(docsEffect), "sandbox_state_unknown"},
		{"21d: unknown, run server, under required", requiredWithKey, false, false, true, requiredWithKey, two(sharedEffect), "sandbox_state_unknown"},
		{"21d: unknown, run server, under none", sandboxNone, false, false, true, sandboxNone, two(sharedEffect), "sandbox_state_unknown"},
		{"21d: none under required, run server", sandboxNone, true, false, true, requiredWithKey, two(sharedEffect), "sandbox_policy_changed"},
		{"21d: required under none, run server", requiredWithKey, true, false, true, sandboxNone, two(sharedEffect), "sandbox_policy_changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := stage(t, tc.staging, tc.stagingExec, tc.out, tc.effects...)
			if tc.old {
				s = s.fromBeforeTheMigration()
			}
			a := s.applyUnder(t, tc.applying, tc.stagingExec)
			a.wantSkippedFirst(t, tc.rule)
			a.wantNothingStarted(t)
			if tc.old {
				a.wantStateColumnEmpty(t)
			}
		})
	}
}

// Line 21a's continuation, for local servers: after continue_after naming
// the skipped effect, the next local effect meets the same check, is skipped
// with the same rule and stops the set again, still starting nothing.
func TestDaemonApplyContinuedPastASandboxSkipChecksTheNextEffect(t *testing.T) {
	s := stage(t, requiredWithKey, false, true, docsEffect("e1", "a"), docsEffect("e2", "b"))
	a := s.applyUnder(t, requiredNoKey, false)
	set := a.wantSkippedFirst(t, "sandbox_opt_out_not_permitted")
	if _, err := a.ts.h.Engine.ApplyAfter(a.turn, set.Effects[0].ID); err != nil {
		t.Fatal(err)
	}
	set = effectSetOf(t, a.ts.h, a.turn)
	if set.State() != journal.EffectSetStopped || !set.Effects[0].Acknowledged() ||
		set.Effects[1].State != journal.EffectSkipped || set.Effects[1].SkippedRule != "sandbox_opt_out_not_permitted" {
		t.Fatalf("set %s, effects %+v", set.State(), set.Effects)
	}
	a.wantNothingStarted(t)
}

// Lines 21c, 21d and 27a, and section 9's bullet on a roster with sandbox =
// "none": where the added check passes or adds no test, v9's identity check
// decides on the identity the effect was really staged under. An effect it
// passes is sent to the process the turn's state and the roster give.
func TestDaemonApplyIdentityDecidesWhereTheSandboxCheckPasses(t *testing.T) {
	for _, tc := range []struct {
		name             string
		staging          string
		stagingExec, out bool
		// old makes the turn one from before the migration; beforeDelta
		// gives its effects the identity staged before this delta.
		old, beforeDelta bool
		applying         string
		server           string
		// rule is the identity check's, or "" for effects sent.
		rule string
	}{
		{"21c: required, staged confined, applied under none", requiredWithKey, false, false, false, false, sandboxNone, "shared", "server_identity_changed"},
		{"21c: required, applied under required", requiredWithKey, false, false, false, false, requiredWithKey, "shared", ""},
		{"21c: none, applied under required with the key", requiredWithKey, false, true, false, false, requiredWithKey, "shared", ""},
		{"21c: none, applied after the key is withdrawn", requiredWithKey, false, true, false, false, requiredNoKey, "shared", ""},
		{"21d: required and required, run server", requiredWithKey, true, false, true, false, requiredWithKey, "shared", ""},
		{"21d, section 9: none and none, run server", sandboxNone, true, false, true, true, sandboxNone, "shared", "server_identity_changed"},
		{"section 9: none and none, turn server", sandboxNone, true, false, true, true, sandboxNone, "docs", "server_identity_changed"},
		{"27a: required, turn server, unchanged roster granting exec", requiredWithKey, true, false, true, false, requiredWithKey, "docs", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			effect := sharedEffect
			cmd := "shared-srv"
			if tc.server == "docs" {
				effect, cmd = docsEffect, "docs-srv"
			}
			s := stage(t, tc.staging, tc.stagingExec, tc.out, effect("e1", "a"), effect("e2", "b"))
			if tc.old {
				s = s.fromBeforeTheMigration()
			}
			if tc.beforeDelta {
				s = s.stagedBeforeTheDelta(t, tc.server)
			}
			a := s.applyUnder(t, tc.applying, tc.stagingExec)
			if tc.old {
				a.wantStateColumnEmpty(t)
			}
			if tc.rule != "" {
				a.wantSkippedFirst(t, tc.rule)
				if n := a.sentSince(cmd); n != 0 {
					t.Fatalf("%s received %d tools/call", cmd, n)
				}
				return
			}
			a.wantDone(t)
			if tc.server == "shared" {
				a.wantRunInstanceServed(t, 2, tc.applying != sandboxNone)
				return
			}
			// A turn server's effects of a sandboxed turn: a listing
			// instance for each effect and the one apply instance they
			// share, all confined.
			if n := a.sentSince(cmd); n != 2 {
				t.Fatalf("%s received %d tools/call, want 2", cmd, n)
			}
			starts := a.newStarts()
			if len(starts) != 3 {
				t.Fatalf("the apply started %+v, want two listings and an apply instance", starts)
			}
			for _, st := range starts {
				if st.Spec.Argv[0] != cmd || !st.Confined {
					t.Fatalf("the apply started %+v, want %s confined", st, cmd)
				}
			}
		})
	}
}
