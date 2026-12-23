package engine_test

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/sandbox"
)

// memberPaths lists every member of a JSON document by its path of names,
// arrays contributing no name of their own.
func memberPaths(prefix string, v any, out map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			p := prefix + "/" + k
			out[p] = true
			memberPaths(p, child, out)
		}
	case []any:
		for _, child := range x {
			memberPaths(prefix, child, out)
		}
	}
}

// manifestMembers is the members of the manifest of the harness's run.
func manifestMembers(t *testing.T, h *enginetest.Harness) (members []string, raw []byte) {
	t.Helper()
	run, err := h.Store.GetRun(h.Engine.Hello().RunID)
	if err != nil || run == nil {
		t.Fatalf("run of the harness: %v, %v", run, err)
	}
	var doc any
	if err := json.Unmarshal(run.Manifest, &doc); err != nil {
		t.Fatalf("manifest %q: %v", run.Manifest, err)
	}
	set := map[string]bool{}
	memberPaths("", doc, set)
	for p := range set {
		members = append(members, p)
	}
	sort.Strings(members)
	return members, run.Manifest
}

// v26 delta, section 10, line 27a, first sentence, and section 4's last
// sentence: no manifest has a member for a turn's state, for a turn of any
// state. Runs of one roster admit a turn recorded required and a turn recorded
// none; the same roster under sandbox = "none" admits one recorded none; a run
// whose manifest gives no setting has a turn from before the migration whose
// state reads unknown. Each run's manifest is the same bytes before and after
// its turns, and the runs of one roster have the same members whatever state
// they admitted.
func TestNoManifestHasAMemberForATurnsState(t *testing.T) {
	const keyOn = "\n[tools.exec]\nsandbox = \"required\"\nconversation_opt_out = true\n"
	requiredRoster := execRoster(keyOn)
	requiredOpts := func() []enginetest.Option {
		return execOpts(t, passingBackend(allCaps), fakeShell(t, "bash"))
	}
	noneOpts := func() []enginetest.Option {
		return append(refereeOpts(), enginetest.WithExecFakes(engine.ExecOptions{Shells: []string{fakeShell(t, "bash")}, SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()}}, passingBackend(allCaps), sandbox.NewFakeUnconfined(sandbox.FakeScript{})))
	}

	type run struct {
		name    string
		members []string
		raw     []byte
		state   string
	}
	var runs []run
	// admit starts an engine on roster after prev, checks its manifest does
	// not move while turn runs, and records the manifest.
	admit := func(name string, prev *enginetest.Harness, roster string, opts []enginetest.Option, turn func(h *enginetest.Harness) string) *enginetest.Harness {
		t.Helper()
		if prev != nil {
			prev.Crash()
			opts = append(opts, enginetest.OnJournalOf(prev))
		}
		h := enginetest.New(t, roster, soloScriptN("a1", "a2"), opts...)
		before, rawBefore := manifestMembers(t, h)
		state := turn(h)
		after, rawAfter := manifestMembers(t, h)
		if string(rawBefore) != string(rawAfter) || !slices.Equal(before, after) {
			t.Fatalf("%s: the manifest changed while a turn was admitted:\n%s\n%s", name, rawBefore, rawAfter)
		}
		runs = append(runs, run{name, after, rawAfter, state})
		return h
	}
	submit := func(id, creation string, optOut bool) func(h *enginetest.Harness) string {
		return func(h *enginetest.Harness) string {
			conv := newConv(t, h.Engine, creation)
			if optOut {
				if _, err := h.Engine.ConversationSandbox(sandboxSet(conv, true)); err != nil {
					t.Fatal(err)
				}
			}
			reply, err := h.Engine.Submit(soloIn(id, "q", &conv))
			if err != nil {
				t.Fatal(err)
			}
			endsAs(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
			state, _ := turnSandboxColumns(t, h, reply.TurnID)
			return state
		}
	}

	h1 := admit("required, key true: a turn recorded required", nil, requiredRoster, requiredOpts(), submit("s1", "c1", false))
	h2 := admit("required, key true: a turn recorded none", h1, requiredRoster, requiredOpts(), submit("s2", "c2", true))
	h3 := admit("none: a turn recorded none", h2, noneExecRoster, noneOpts(), submit("s3", "c3", false))
	// A run whose manifest gives no setting admits a turn from before the
	// migration, whose state is unknown.
	admit("no exec grant: a turn from before the migration", h3, refereeRoster(""), refereeOpts(), func(h *enginetest.Harness) string {
		oldTurnOfRun(t, h, "t-old")
		row, err := h.Store.GetTurn("t-old")
		if err != nil {
			t.Fatal(err)
		}
		if got := engine.SandboxStateOfTurn(h.Store, row); got != "unknown" {
			t.Fatalf("the old turn reads %q, want unknown", got)
		}
		return "unknown"
	})

	wantStates := []string{"required", "none", "none", "unknown"}
	for i, r := range runs {
		if r.state != wantStates[i] {
			t.Errorf("%s: admitted a turn of state %q, want %q", r.name, r.state, wantStates[i])
		}
		for _, m := range r.members {
			for _, banned := range []string{"sandbox", "sandbox_state", "turn_state", "turn_sandbox", "opt_out_not_applied", "turns"} {
				if strings.HasSuffix(m, "/"+banned) {
					t.Errorf("%s: the manifest has the member %s", r.name, m)
				}
			}
		}
	}
	if !slices.Equal(runs[0].members, runs[1].members) {
		t.Errorf("a run that admitted a turn recorded none has other members than one that admitted a turn recorded required:\n%v\n%v", runs[0].members, runs[1].members)
	}
}
