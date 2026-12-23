package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// The check added at apply for an effect of a local server (v26 delta,
// section 6, "At apply: one more check"): the present run must be able to
// serve it in the state its turn had.

const (
	applySandboxExecGrant = `
[presets.execreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "exec"]
`
	applySandboxRequired      = ""
	applySandboxRequiredOptIn = applySandboxExecGrant + "\n[tools.exec]\nconversation_opt_out = true\n"
	applySandboxNone          = applySandboxExecGrant + "\n[tools.exec]\nsandbox = \"none\"\n"
)

// localEffectRoster is mcpEffectRoster with its server local, `instance` as
// given ("turn" or "run"), followed by extra roster text.
func localEffectRoster(instance, extra string) string {
	r := strings.Replace(mcpEffectRoster, "transport = \"http\"\nurl = \"https://mcp.example.com/mcp\"",
		"transport = \"stdio\"\ncommand = \"docs-server\"\ninstance = \""+instance+"\"", 1)
	r = strings.Replace(r, "max_calls = 4", "max_calls = 20\nmax_effects = 8", 1)
	r = strings.Replace(r, "max_result_bytes = 1000", "max_result_bytes = 100000", 1)
	return r + extra
}

// setTurnState writes the turn's state column as the old schema or a recorded
// state would have it (NULL when state is empty), which the journal's own
// trigger forbids a running engine to do.
func setTurnState(t *testing.T, h *enginetest.Harness, turn, state string) {
	t.Helper()
	var st any
	if state != "" {
		st = state
	}
	conn := h.DB.Conn()
	if _, err := conn.Exec(`DROP TRIGGER IF EXISTS turns_sandbox_state_immutable`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE turns SET sandbox_state = ? WHERE id = ?`, st, turn); err != nil {
		t.Fatal(err)
	}
}

// mixedEffectRoster is localEffectRoster("turn", extra) with a remote server,
// web, after docs, whose alpha tool is an effect tool too.
func mixedEffectRoster(extra string) string {
	r := localEffectRoster("turn", extra)
	r = strings.Replace(r, "[presets.mcpreview]", "[mcp.web]\ntransport = \"http\"\nurl = \"https://mcp.example.com/mcp\"\ntimeout_s = 1\n[mcp.web.tools]\nalpha = \"effect\"\n\n[presets.mcpreview]", 1)
	r = strings.Replace(r, "fanout = \"read\"\nloose = \"read\"\n", "", 1)
	return strings.Replace(r, `tools = ["mcp:docs"]`, `tools = ["mcp:docs", "mcp:web", "write"]`, 1)
}

// applied is one apply of a turn's effects: the harness restarted under the
// applying roster, its seam, the turn, and how many listings of a local
// server the seam had seen before the apply began.
type applied struct {
	h      *enginetest.Harness
	seam   *mcpSeam
	turn   string
	before int
}

// stageLocal stages one effect of the local server per argument under the
// staging roster, then sets the turn's recorded state (a NULL column when
// state is "") and the admitting run's manifest (left as it is when empty).
func stageLocal(t *testing.T, c mcpCallHarness, state, manifest string, effects int) (*enginetest.Harness, string) {
	t.Helper()
	args := make([]string, effects)
	for i := range args {
		args[i] = `{"q":"` + string(rune('a'+i)) + `"}`
	}
	h, _, turn := effectApprovedTurn(t, c, args...)
	setTurnState(t, h, turn, state)
	if manifest != "" {
		conn := h.DB.Conn()
		if _, err := conn.Exec(`DROP TRIGGER IF EXISTS runs_manifest_immutable`); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(`UPDATE runs SET manifest = ? WHERE id = (SELECT run_id FROM turns WHERE id = ?)`, manifest, turn); err != nil {
			t.Fatal(err)
		}
	}
	return h, turn
}

// applyOn restarts the engine on h's journal under the applying roster and
// applies the turn.
func applyOn(t *testing.T, h *enginetest.Harness, c mcpCallHarness, turn string) applied {
	t.Helper()
	c.prev = h
	h2, seam := c.start(t)
	a := applied{h: h2, seam: seam, turn: turn, before: seam.listed()}
	if _, err := h2.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	return a
}

// applyUnder stages two effects of the local server under the staging roster
// and applies them under the applying one, the apply's listings carrying a
// policy identity when policy is set.
func applyUnder(t *testing.T, instance, stagingExtra, applyExtra, state, manifest string, policy bool) applied {
	t.Helper()
	h, turn := stageLocal(t, mcpCallHarness{roster: localEffectRoster(instance, stagingExtra), policyIdentity: policy}, state, manifest, 2)
	return applyOn(t, h, mcpCallHarness{roster: localEffectRoster(instance, applyExtra), policyIdentity: policy}, turn)
}

// wantSkippedBefore asserts the first effect was skipped with rule, the set is
// stopped, the second effect is still pending, and nothing was sent; for
// every rule of the added check, which is made before the listing, also that
// no listing of the server was made.
func (a applied) wantSkippedBefore(t *testing.T, rule string, noListing bool) {
	t.Helper()
	set := effectSet(t, a.h, a.turn)
	wantStates(t, set, journal.EffectSetStopped, journal.EffectSkipped, journal.EffectPending)
	if got := set.Effects[0].SkippedRule; got != rule || a.seam.sent() != 0 {
		t.Fatalf("rule %q, sent %d; want %q and none", got, a.seam.sent(), rule)
	}
	if n := a.seam.listed() - a.before; noListing && n != 0 {
		t.Fatalf("%d listings of the server before the check failed", n)
	}
}

// wantSent asserts both effects were sent and are done, each through a
// listing and a call made in state, to a server of the given instance.
func (a applied) wantSent(t *testing.T, state, instance string) {
	t.Helper()
	wantStates(t, effectSet(t, a.h, a.turn), journal.EffectSetApplied, journal.EffectDone, journal.EffectDone)
	a.seam.mu.Lock()
	defer a.seam.mu.Unlock()
	if len(a.seam.calls) != 2 || len(a.seam.listings)-a.before != 2 {
		t.Fatalf("%d calls, %d listings; want two of each", len(a.seam.calls), len(a.seam.listings)-a.before)
	}
	for _, c := range a.seam.calls {
		if c.SandboxState != state || string(c.Config.Instance) != instance {
			t.Fatalf("call in state %q to an instance %q, want %q and %q", c.SandboxState, c.Config.Instance, state, instance)
		}
	}
	for _, l := range a.seam.listings[a.before:] {
		// The listing names no turn: it runs no turn self-test of its own.
		if l.SandboxState != state || l.TurnID != "" {
			t.Fatalf("apply listing of turn %q in state %q, want no turn and %q", l.TurnID, l.SandboxState, state)
		}
	}
}

// wantStateColumnEmpty asserts the turn's state column was not written.
func (a applied) wantStateColumnEmpty(t *testing.T) {
	t.Helper()
	var n int
	if err := a.h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM turns WHERE id = ? AND sandbox_state IS NULL`, a.turn).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the turn's state column was written (%d, %v)", n, err)
	}
}

// Lines 21 and 21b (the table): an effect of a server whose instance is
// "turn" is checked by the turn's state and the present roster; where it
// passes, its listing and its call are in the turn's state; where it fails,
// no listing is made and nothing is sent, the set is stopped and the later
// effect is pending.
func TestApplyOfALocalTurnInstanceServerChecksTheTurnsStateAgainstThePresentRoster(t *testing.T) {
	for _, tc := range []struct {
		name, state, roster, rule string
		sent                      string
	}{
		{"none under none", "none", applySandboxNone, "", "none"},
		{"none under required with the key", "none", applySandboxRequiredOptIn, "", "none"},
		{"none under required without the key", "none", applySandboxRequired, "sandbox_opt_out_not_permitted", ""},
		{"required under required", "required", applySandboxRequired, "", "required"},
		{"required under required with the key", "required", applySandboxRequiredOptIn, "", "required"},
		{"required under none", "required", applySandboxNone, "sandbox_not_available", ""},
		{"unknown under required", "", applySandboxRequired, "sandbox_state_unknown", ""},
		{"unknown under none", "", applySandboxNone, "sandbox_state_unknown", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := applyUnder(t, "turn", applySandboxRequired, tc.roster, tc.state, "", false)
			if tc.rule == "" {
				a.wantSent(t, tc.sent, "turn")
				return
			}
			a.wantSkippedBefore(t, tc.rule, true)
		})
	}
}

// Line 21: a turn recorded none, admitted under the conversation's opt-out,
// has its effects applied unconfined (its listing and its call are in state
// none) under a roster with the key although the opt-out has since been
// removed: the present opt-out is never read.
func TestApplyOfATurnRecordedNoneIsServedUnconfinedAfterTheOptOutIsRemoved(t *testing.T) {
	roster := localEffectRoster("turn", applySandboxRequiredOptIn)
	c := mcpCallHarness{roster: roster, scripts: map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText), toolStepWith(call("c0", "mcp_0_alpha", `{"q":"a"}`), call("c1", "mcp_0_alpha", `{"q":"b"}`)), enginetest.Reply(authorText)},
		"reviewer": {approveStep(), approveStep()},
	}}
	h, _ := c.start(t)
	ws := workspaceDir(t)
	first, err := h.Engine.Submit(toolReq("s1", "mcpreview", ws))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, first.TurnID, engine.StateApproved, "all_approved")
	conv := first.ConversationID
	if _, err := h.Engine.ConversationSandbox(sandboxSet(conv, true)); err != nil {
		t.Fatal(err)
	}
	req := toolReq("s2", "mcpreview", ws)
	req.ConversationID = &conv
	second, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	if second.Sandbox != journal.TurnSandboxNone {
		t.Fatalf("second turn admitted as %q, want none", second.Sandbox)
	}
	wantEnd(t, h, second.TurnID, engine.StateApproved, "all_approved")
	if _, err := h.Engine.ConversationSandbox(sandboxSet(conv, false)); err != nil {
		t.Fatal(err)
	}
	a := applyOn(t, h, mcpCallHarness{roster: roster}, second.TurnID)
	a.wantSent(t, journal.TurnSandboxNone, "turn")
}

// Line 21a: a failed check does what any failed check does and nothing else.
// A set of a local server's effect, a remote server's and a local server's
// again: the change set is applied first; the first effect is skipped, the
// set is stopped, the other two are pending and nothing is sent; continue_after
// naming the first sends the remote one, and the third is skipped with the
// same rule and stops the set again.
func TestApplyFailedSandboxCheckStopsTheSetAndLeavesLaterEffects(t *testing.T) {
	roster := mixedEffectRoster(applySandboxRequired)
	write := toolStepWith(writeCall("w1", "n1.txt", "one\n"),
		call("e1", "mcp_0_alpha", `{"q":"a"}`), call("e2", "mcp_1_alpha", `{"q":"b"}`), call("e3", "mcp_0_alpha", `{"q":"c"}`))
	h, _ := (mcpCallHarness{roster: roster, pin: []string{"docs", "web"}, scripts: map[string][]fake.Step{
		"author": {write, enginetest.Reply(authorText)}, "reviewer": {approveStep()},
	}}).start(t)
	dir := workspaceDir(t)
	staged, err := h.Engine.Submit(toolReq("s1", "mcpreview", dir))
	if err != nil {
		t.Fatal(err)
	}
	turn := staged.TurnID
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	setTurnState(t, h, turn, "none")
	h2, seam := (mcpCallHarness{roster: roster, pin: []string{"docs", "web"}, prev: h}).start(t)
	before := seam.listed()
	if _, err := h2.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	fileIs(t, dir, "n1.txt", "one\n")
	set := effectSet(t, h2, turn)
	wantStates(t, set, journal.EffectSetStopped, journal.EffectSkipped, journal.EffectPending, journal.EffectPending)
	if set.Effects[0].SkippedRule != "sandbox_opt_out_not_permitted" || seam.sent() != 0 || seam.listed() != before {
		t.Fatalf("rule %q, sent %d, %d listings", set.Effects[0].SkippedRule, seam.sent(), seam.listed()-before)
	}
	if _, err := h2.Engine.ApplyAfter(turn, set.Effects[0].ID); err != nil {
		t.Fatal(err)
	}
	set = effectSet(t, h2, turn)
	wantStates(t, set, journal.EffectSetStopped, journal.EffectSkipped, journal.EffectDone, journal.EffectSkipped)
	if set.Effects[2].SkippedRule != "sandbox_opt_out_not_permitted" || !set.Effects[0].Acknowledged() {
		t.Fatalf("third effect %q, first acknowledged %v", set.Effects[2].SkippedRule, set.Effects[0].Acknowledged())
	}
	if seam.sent() != 1 || seam.calls[0].Server != "web" || seam.listed() != before {
		t.Fatalf("sent %+v, %d listings", seam.calls, seam.listed()-before)
	}
}

// Line 21c (and line 18, in part): for an instance = "run" server and a turn
// with a recorded state no test is added: an effect of a turn of either state
// reaches the one run instance when v9's identity check passes, also after the
// key is withdrawn, and the identity check refuses when the run instance's
// policy is not the one the effect was staged under.
func TestApplyOfALocalRunInstanceServerAddsNoTestForARecordedState(t *testing.T) {
	for _, tc := range []struct {
		name, state, staged, applying, rule string
	}{
		{"none, staged confined, applied under required", "none", applySandboxRequiredOptIn, applySandboxRequired, ""},
		{"none, staged confined, applied under required with the key", "none", applySandboxRequiredOptIn, applySandboxRequiredOptIn, ""},
		{"required, staged confined, applied under required", "required", applySandboxRequired, applySandboxRequired, ""},
		{"required, staged confined, applied under none", "required", applySandboxRequired, applySandboxNone, "server_identity_changed"},
		{"none, staged confined, applied under none", "none", applySandboxRequired, applySandboxNone, "server_identity_changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := applyUnder(t, "run", tc.staged, tc.applying, tc.state, "", true)
			if tc.rule == "" {
				a.wantSent(t, tc.state, "run")
				return
			}
			a.wantSkippedBefore(t, tc.rule, false)
		})
	}
}

// Line 21d: for a turn from before the migration, an instance = "run" server
// is checked by the derived state against the present roster's sandbox; a
// pass is followed by v9's checks, the identity among them (the confined and
// the unconfined policy have hashes of their own, and the effect was staged
// under the policy of the roster it was staged under). Every skipped case
// stops the set with a later effect pending, and the state column stays empty.
func TestApplyOfALocalRunInstanceServerForATurnFromBeforeTheMigration(t *testing.T) {
	for _, tc := range []struct {
		name, manifest, staged, applying, rule string
		noListing                              bool
	}{
		{"required and required", manifestExecSandboxRequired, applySandboxRequired, applySandboxRequired, "", false},
		{"none and none", manifestExecSandboxNone, applySandboxNone, applySandboxNone, "server_identity_changed", false},
		{"required and none", manifestExecSandboxRequired, applySandboxRequired, applySandboxNone, "sandbox_policy_changed", true},
		{"none and required", manifestExecSandboxNone, applySandboxNone, applySandboxRequired, "sandbox_policy_changed", true},
		{"unknown and required", manifestWithoutExecSandbox, applySandboxRequired, applySandboxRequired, "sandbox_state_unknown", true},
		{"unknown and none", manifestWithoutExecSandbox, applySandboxNone, applySandboxNone, "sandbox_state_unknown", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// What the effect was staged under before the migration is the
			// policy of the staging roster, as the identity of a listing
			// that carried no state; a roster with none staged an identity
			// the unconfined policy has no longer.
			h, turn := stageLocal(t, mcpCallHarness{roster: localEffectRoster("run", tc.staged), policyIdentity: tc.staged == applySandboxRequired}, "", tc.manifest, 2)
			a := applyOn(t, h, mcpCallHarness{roster: localEffectRoster("run", tc.applying), policyIdentity: true}, turn)
			a.wantStateColumnEmpty(t)
			if tc.rule == "" {
				a.wantSent(t, derivedState(tc.manifest), "run")
				return
			}
			a.wantSkippedBefore(t, tc.rule, tc.noListing)
		})
	}
}

// Line 27a: a turn from before the migration under an unchanged roster with
// sandbox = "required", local servers and no preset granting exec has an
// unknown state and its first effect is skipped; with a preset granting exec
// in the admitting run's roster its state is derived and the effect is sent.
// Its column stays empty after the apply in both cases.
func TestApplyOfATurnFromBeforeTheMigrationUnderAnUnchangedRoster(t *testing.T) {
	a := applyUnder(t, "turn", applySandboxRequired, applySandboxRequired, "", manifestWithoutExecSandbox, false)
	a.wantSkippedBefore(t, "sandbox_state_unknown", true)
	a.wantStateColumnEmpty(t)
	a = applyUnder(t, "turn", applySandboxExecGrant, applySandboxExecGrant, "", manifestExecSandboxRequired, false)
	a.wantSent(t, "required", "turn")
	a.wantStateColumnEmpty(t)
}

// An effect of a remote server is not checked: a turn whose state is unknown
// has it applied, in no state.
func TestApplyOfARemoteServerEffectIsNotCheckedForTheSandbox(t *testing.T) {
	h, _, turn := effectApprovedTurn(t, mcpCallHarness{}, `{"q":"a"}`)
	setTurnState(t, h, turn, "")
	h2, seam := (mcpCallHarness{prev: h}).start(t)
	if _, err := h2.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	wantStates(t, effectSet(t, h2, turn), journal.EffectSetApplied, journal.EffectDone)
	if seam.sent() != 1 || seam.calls[0].SandboxState != "" {
		t.Fatalf("calls %+v", seam.calls)
	}
}

// derivedState is the state the manifest of a test gives the turn.
func derivedState(manifest string) string {
	switch manifest {
	case manifestExecSandboxNone:
		return "none"
	case manifestExecSandboxRequired:
		return "required"
	}
	return ""
}

// Section 9, "A roster with sandbox = "none", whatever the key": an effect
// staged through a local server before the delta and applied after it under
// the same roster is skipped once, for either instance kind. Where the turn's
// state is none the added check passes and v9's identity check fails (the
// unconfined policy has a hash of its own); where it is unknown the added
// check fails first and no listing is made.
func TestApplyUnderASandboxNoneRosterOfAnEffectStagedBeforeTheDelta(t *testing.T) {
	for _, instance := range []string{"turn", "run"} {
		for _, tc := range []struct {
			name, manifest, rule string
			noListing            bool
		}{
			{"none", manifestExecSandboxNone, "server_identity_changed", false},
			{"unknown", manifestWithoutExecSandbox, "sandbox_state_unknown", true},
		} {
			t.Run(instance+" "+tc.name, func(t *testing.T) {
				// Staged before the delta: the identity of the one policy there was.
				h, turn := stageLocal(t, mcpCallHarness{roster: localEffectRoster(instance, applySandboxNone)}, "", tc.manifest, 2)
				a := applyOn(t, h, mcpCallHarness{roster: localEffectRoster(instance, applySandboxNone), policyIdentity: true}, turn)
				a.wantSkippedBefore(t, tc.rule, tc.noListing)
				a.wantStateColumnEmpty(t)
			})
		}
	}
}

// effectCheckRulesOn is the turn's pending effects as the turn reply would
// carry them under the roster h2 runs, with CheckRule set by the engine.
func effectCheckRulesOn(t *testing.T, h *enginetest.Harness, c mcpCallHarness, turn string) []wire.EffectResult {
	t.Helper()
	c.prev = h
	h2, _ := c.start(t)
	var recs []wire.EffectResult
	if err := h2.Store.Tx(func(tx *journal.Tx) error {
		set, err := tx.EffectSet(turn)
		if err != nil {
			return err
		}
		recs, err = engine.EffectRecords(tx, set)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	h2.Engine.EffectCheckRules(turn, recs)
	return recs
}

// The rule the turn reply carries with a pending effect is the rule the apply
// would stop with, for a turn from before the migration under either roster
// change and for a turn with a recorded state (v26 delta, sections 6 and 7).
func TestEffectCheckRulesAreTheRulesTheApplyChecksWith(t *testing.T) {
	for _, tc := range []struct {
		name, instance, state, manifest, staged, applying, rule string
	}{
		{"run, none to required", "run", "", manifestExecSandboxNone, applySandboxNone, applySandboxRequired, "sandbox_policy_changed"},
		{"run, required to none", "run", "", manifestExecSandboxRequired, applySandboxRequired, applySandboxNone, "sandbox_policy_changed"},
		{"run, unknown", "run", "", manifestWithoutExecSandbox, applySandboxRequired, applySandboxRequired, "sandbox_state_unknown"},
		{"run, unchanged", "run", "", manifestExecSandboxRequired, applySandboxRequired, applySandboxRequired, ""},
		{"run, recorded required under none", "run", "required", "", applySandboxRequired, applySandboxNone, ""},
		{"run, recorded none under required", "run", "none", "", applySandboxNone, applySandboxRequired, ""},
		{"turn, none without the key", "turn", "none", "", applySandboxNone, applySandboxRequired, "sandbox_opt_out_not_permitted"},
		{"turn, required under none", "turn", "required", "", applySandboxRequired, applySandboxNone, "sandbox_not_available"},
		{"turn, unknown", "turn", "", manifestWithoutExecSandbox, applySandboxRequired, applySandboxRequired, "sandbox_state_unknown"},
		{"turn, passes", "turn", "required", "", applySandboxRequired, applySandboxRequired, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, turn := stageLocal(t, mcpCallHarness{roster: localEffectRoster(tc.instance, tc.staged), policyIdentity: true}, tc.state, tc.manifest, 2)
			for _, r := range effectCheckRulesOn(t, h, mcpCallHarness{roster: localEffectRoster(tc.instance, tc.applying), policyIdentity: true}, turn) {
				if r.CheckRule != tc.rule {
					t.Errorf("effect %s: check_rule %q, want %q", r.EffectID, r.CheckRule, tc.rule)
				}
			}
		})
	}
}
