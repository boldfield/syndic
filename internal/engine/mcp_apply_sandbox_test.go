package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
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

// applyUnder stages one effect of the local server under the staging roster,
// sets the turn's recorded state (a NULL column when state is "") and the
// admitting run's manifest, restarts the engine under the applying roster,
// and applies. It returns the restarted harness, its seam and the turn.
func applyUnder(t *testing.T, instance, stagingExtra, applyExtra, state, manifest string) (*enginetest.Harness, *mcpSeam, string) {
	t.Helper()
	h, _, turn := effectApprovedTurn(t, mcpCallHarness{roster: localEffectRoster(instance, stagingExtra)}, `{"q":"a"}`)
	setTurnState(t, h, turn, state)
	conn := h.DB.Conn()
	if manifest != "" {
		if _, err := conn.Exec(`DROP TRIGGER IF EXISTS runs_manifest_immutable`); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(`UPDATE runs SET manifest = ? WHERE id = (SELECT run_id FROM turns WHERE id = ?)`, manifest, turn); err != nil {
			t.Fatal(err)
		}
	}
	h2, seam2 := (mcpCallHarness{roster: localEffectRoster(instance, applyExtra), prev: h}).start(t)
	if _, err := h2.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	return h2, seam2, turn
}

// wantApplyRule asserts the effect was skipped with rule and nothing was
// sent, or, for an empty rule, that it was sent in state (the apply instance's
// state) and is done.
func wantApplyRule(t *testing.T, h *enginetest.Harness, seam *mcpSeam, turn, rule, state string) {
	t.Helper()
	set := effectSet(t, h, turn)
	if rule == "" {
		wantStates(t, set, journal.EffectSetApplied, journal.EffectDone)
		seam.mu.Lock()
		defer seam.mu.Unlock()
		if len(seam.calls) != 1 || seam.calls[0].SandboxState != state {
			t.Fatalf("calls %+v, want one in state %q", seam.calls, state)
		}
		return
	}
	wantStates(t, set, journal.EffectSetStopped, journal.EffectSkipped)
	if got := set.Effects[0].SkippedRule; got != rule || seam.sent() != 0 {
		t.Fatalf("rule %q, sent %d; want %q and none", got, seam.sent(), rule)
	}
}

// Lines 21 and 21a: an effect of a server whose instance is "turn" is checked
// by the turn's state and the present roster, and the apply instance is
// started in the turn's state.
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
			h, seam, turn := applyUnder(t, "turn", applySandboxRequired, tc.roster, tc.state, "")
			wantApplyRule(t, h, seam, turn, tc.rule, tc.sent)
		})
	}
}

// Line 21b: for an instance = "run" server and a turn with a recorded state no
// test is added: the turn's state alone refuses nothing, also after the key is
// withdrawn.
func TestApplyOfALocalRunInstanceServerAddsNoTestForARecordedState(t *testing.T) {
	for _, state := range []string{"none", "required"} {
		for _, roster := range []string{applySandboxRequired, applySandboxRequiredOptIn} {
			h, seam, turn := applyUnder(t, "run", applySandboxRequiredOptIn, roster, state, "")
			wantApplyRule(t, h, seam, turn, "", state)
		}
	}
}

// Line 21c: for a turn from before the migration, an instance = "run" server
// is checked by the derived state against the present roster's sandbox.
func TestApplyOfALocalRunInstanceServerForATurnFromBeforeTheMigration(t *testing.T) {
	for _, tc := range []struct {
		name, manifest, roster, rule string
	}{
		{"required and required", manifestExecSandboxRequired, applySandboxRequired, ""},
		{"none and none", manifestExecSandboxNone, applySandboxNone, ""},
		{"required and none", manifestExecSandboxRequired, applySandboxNone, "sandbox_policy_changed"},
		{"none and required", manifestExecSandboxNone, applySandboxRequired, "sandbox_policy_changed"},
		{"unknown and required", manifestWithoutExecSandbox, applySandboxRequired, "sandbox_state_unknown"},
		{"unknown and none", manifestWithoutExecSandbox, applySandboxNone, "sandbox_state_unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, seam, turn := applyUnder(t, "run", applySandboxRequired, tc.roster, "", tc.manifest)
			wantApplyRule(t, h, seam, turn, tc.rule, derivedState(tc.manifest))
			var n int
			if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM turns WHERE id = ? AND sandbox_state IS NULL`, turn).Scan(&n); err != nil || n != 1 {
				t.Fatalf("the turn's state column was written (%d, %v)", n, err)
			}
		})
	}
}

// Line 21d: a failed check does what any failed check does and nothing else:
// the later effects keep their states and are not reached.
func TestApplyFailedSandboxCheckStopsTheSetAndLeavesLaterEffects(t *testing.T) {
	h, _, turn := effectApprovedTurn(t, mcpCallHarness{roster: localEffectRoster("turn", "")}, `{"q":"a"}`, `{"q":"b"}`)
	setTurnState(t, h, turn, "none")
	h2, seam := (mcpCallHarness{roster: localEffectRoster("turn", ""), prev: h}).start(t)
	reply, err := h2.Engine.Apply(turn)
	if err != nil {
		t.Fatal(err)
	}
	wantStates(t, effectSet(t, h2, turn), journal.EffectSetStopped, journal.EffectSkipped, journal.EffectPending)
	if seam.sent() != 0 || reply.Effects[0].Rule != "sandbox_opt_out_not_permitted" {
		t.Fatalf("sent %d, reply %+v", seam.sent(), reply)
	}
}

// Line 27a: a turn from before the migration under an unchanged roster with
// sandbox = "required", local servers and no preset granting exec has an
// unknown state and its effect is skipped; with a preset granting exec in the
// admitting run's roster its state is derived and the effect is sent. Its
// column stays empty.
func TestApplyOfATurnFromBeforeTheMigrationUnderAnUnchangedRoster(t *testing.T) {
	h, seam, turn := applyUnder(t, "turn", applySandboxRequired, applySandboxRequired, "", "")
	wantApplyRule(t, h, seam, turn, "sandbox_state_unknown", "")
	h, seam, turn = applyUnder(t, "turn", applySandboxExecGrant, applySandboxExecGrant, "", manifestExecSandboxRequired)
	wantApplyRule(t, h, seam, turn, "", "required")
	var n int
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM turns WHERE id = ? AND sandbox_state IS NULL`, turn).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the turn's state column was written (%d, %v)", n, err)
	}
}

// An effect of a remote server is not checked: a turn whose state is unknown
// has it applied.
func TestApplyOfARemoteServerEffectIsNotCheckedForTheSandbox(t *testing.T) {
	h, _, turn := effectApprovedTurn(t, mcpCallHarness{}, `{"q":"a"}`)
	setTurnState(t, h, turn, "")
	h2, seam := (mcpCallHarness{prev: h}).start(t)
	if _, err := h2.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	wantApplyRule(t, h2, seam, turn, "", "")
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
// the same roster is skipped once. Where the turn's state is none the added
// check passes and v9's identity check fails (the unconfined policy has a
// hash of its own); where it is unknown the added check fails first.
func TestApplyUnderASandboxNoneRosterOfAnEffectStagedBeforeTheDelta(t *testing.T) {
	for _, tc := range []struct{ name, manifest, rule string }{
		{"none", manifestExecSandboxNone, "server_identity_changed"},
		{"unknown", manifestWithoutExecSandbox, "sandbox_state_unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, turn := effectApprovedTurn(t, mcpCallHarness{roster: localEffectRoster("turn", applySandboxNone)}, `{"q":"a"}`)
			setTurnState(t, h, turn, "")
			conn := h.DB.Conn()
			if _, err := conn.Exec(`DROP TRIGGER IF EXISTS runs_manifest_immutable`); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Exec(`UPDATE runs SET manifest = ? WHERE id = (SELECT run_id FROM turns WHERE id = ?)`, tc.manifest, turn); err != nil {
				t.Fatal(err)
			}
			h2, seam := (mcpCallHarness{
				roster: localEffectRoster("turn", applySandboxNone), prev: h,
				listed: func(l engine.MCPListed) engine.MCPListed { l.Identity = "unconfined-policy-identity"; return l },
			}).start(t)
			if _, err := h2.Engine.Apply(turn); err != nil {
				t.Fatal(err)
			}
			wantApplyRule(t, h2, seam, turn, tc.rule, "")
		})
	}
}
