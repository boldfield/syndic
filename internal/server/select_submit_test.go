package server_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport"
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

const (
	sandboxReviewPresetTOML = `
[presets.execreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "exec"]
`
	sandboxTOML = `
[tools.exec]
sandbox = "%s"
`
)

// sandboxRoster is the harness roster with a referee model, so that a preset
// may grant exec, followed by extra.
func sandboxRoster(extra string) string {
	return strings.Replace(enginetest.RosterTOML, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1) + extra
}

func sandboxExecOpts(t *testing.T) []enginetest.Option {
	t.Helper()
	caps := sandbox.Caps(sandbox.F, sandbox.N1, sandbox.N2, sandbox.P, sandbox.D)
	sh := filepath.Join(t.TempDir(), "bash")
	if err := os.WriteFile(sh, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return []enginetest.Option{
		enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
		enginetest.WithExecFakes(engine.ExecOptions{Shells: []string{sh}, SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()}},
			sandbox.NewFake(caps, sandbox.FakeSelfTestScripts("", false)...), sandbox.NewFakeUnconfined(sandbox.FakeScript{})),
	}
}

// startSandboxRun starts an engine under the roster, on the journal of prev
// when there is one, and seeds a turn of its run as the old schema had it.
func startSandboxRun(t *testing.T, prev *enginetest.Harness, roster, oldTurn string) *enginetest.Harness {
	t.Helper()
	opts := sandboxExecOpts(t)
	if prev != nil {
		prev.Crash()
		opts = append(opts, enginetest.OnJournalOf(prev))
	}
	h := enginetest.New(t, roster, nil, opts...)
	conn := h.DB.Conn()
	if _, err := conn.Exec(`INSERT OR IGNORE INTO conversations (id, workspace) VALUES ('c1', '/ws')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO turns (id, run_id, mode, conversation_id, terminal_state) VALUES (?, ?, 'solo', 'c1', 'solo_complete')`, oldTurn, h.Engine.Hello().RunID); err != nil {
		t.Fatal(err)
	}
	return h
}

// The turn reply carries sandbox "none" or "unknown" and omits it for
// "required", for a recorded state and for one derived from the admitting
// run's manifest, which here is the one the engine wrote under each roster
// (v26 delta, section 4; acceptance lines 24 and 27a). The reply is the same
// under a present roster of "required" with no preset granting exec.
func TestTurnReplyCarriesTheSandboxState(t *testing.T) {
	h := startSandboxRun(t, nil, sandboxRoster(sandboxReviewPresetTOML+fmt.Sprintf(sandboxTOML, "none")), "old-none")
	h = startSandboxRun(t, h, sandboxRoster(sandboxReviewPresetTOML+fmt.Sprintf(sandboxTOML, "required")), "old-required")
	// No preset grants exec here, so this run's manifest has no exec_sandbox.
	h = startSandboxRun(t, h, sandboxRoster(fmt.Sprintf(sandboxTOML, "required")), "old-unknown")
	conn := h.DB.Conn()
	for id, state := range map[string]string{"new-none": "none", "new-required": "required"} {
		if _, err := conn.Exec(`INSERT INTO turns (id, run_id, mode, conversation_id, sandbox_state) VALUES (?, ?, 'solo', 'c1', ?)`, id, h.Engine.Hello().RunID, state); err != nil {
			t.Fatal(err)
		}
	}
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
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
		var n int
		if err := conn.QueryRow(`SELECT COUNT(*) FROM turns WHERE id = ? AND sandbox_state IS NULL`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(id, "old-") && n != 1 {
			t.Errorf("%s: the state column was written", id)
		}
	}
}
