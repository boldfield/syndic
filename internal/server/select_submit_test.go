package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/mcp"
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

// localMCPTOML is a configured local (stdio) MCP server and a preset granting
// its tool: the rosters of the test below are rosters with local servers.
const localMCPTOML = `
[mcp.loc]
transport = "stdio"
command = "loc-server"
[mcp.loc.tools]
alpha = "read"

[presets.locsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:loc"]
`

const localMCPTool = `{"name":"alpha","description":"searches","inputSchema":{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}}`

// startSandboxRun starts an engine under the roster and its local server,
// listed by a fake and pinned, on the journal of prev when there is one, and
// seeds a turn of its run as the old schema had it.
func startSandboxRun(t *testing.T, prev *enginetest.Harness, roster, oldTurn string) *enginetest.Harness {
	t.Helper()
	opts := append(sandboxExecOpts(t), enginetest.WithMCP(engine.MCPOptions{
		List: func(_ context.Context, _ string, _ config.MCPServer, o mcp.ListOptions) (engine.MCPListed, error) {
			l, err := mcp.ListTools(func(string) (json.RawMessage, error) {
				return json.RawMessage(`{"tools":[` + localMCPTool + `]}`), nil
			}, o)
			return engine.MCPListed{Listing: l, Revision: "2026-01-01"}, err
		},
	}), enginetest.NoStart())
	if prev != nil {
		prev.Crash()
		opts = append(opts, enginetest.OnJournalOf(prev))
	}
	h := enginetest.New(t, roster+localMCPTOML, nil, opts...)
	pins := filepath.Join(filepath.Dir(h.RosterPath), mcp.PinFileName)
	snap, _, err := mcp.Load(pins)
	if err != nil {
		t.Fatal(err)
	}
	def, err := mcp.BuildDefinition([]byte(localMCPTool), 0)
	if err != nil {
		t.Fatal(err)
	}
	if snap, err = snap.Set("loc", def); err != nil {
		t.Fatal(err)
	}
	if err := snap.Save(pins); err != nil {
		t.Fatal(err)
	}
	if err := h.Engine.Start(); err != nil {
		t.Fatal(err)
	}
	run, err := h.Store.GetRun(h.Engine.Hello().RunID)
	if err != nil || run == nil {
		t.Fatalf("run of the harness: %v, %v", run, err)
	}
	var m struct {
		MCP struct {
			Servers map[string]json.RawMessage `json:"servers"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal(run.Manifest, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.MCP.Servers["loc"]; !ok {
		t.Fatalf("the manifest admitting %s does not record the local server: %s", oldTurn, run.Manifest)
	}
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
// run's manifest, which here is the one the engine wrote under each roster,
// every one with a local server (v26 delta, section 4; acceptance lines 24
// and 27a). Each reply is read under the roster that admitted the turn, which
// is unchanged: "required" with a preset granting exec omits the member, and
// "required" with the local server and no preset granting exec reads
// "unknown".
func TestTurnReplyCarriesTheSandboxState(t *testing.T) {
	want := map[string]string{}
	var h *enginetest.Harness
	for _, c := range []struct{ turn, state, roster string }{
		{"old-none", "none", sandboxRoster(sandboxReviewPresetTOML + fmt.Sprintf(sandboxTOML, "none"))},
		{"old-required", "", sandboxRoster(sandboxReviewPresetTOML + fmt.Sprintf(sandboxTOML, "required"))},
		// No preset grants exec here, so this run's manifest has no exec_sandbox.
		{"old-unknown", "unknown", sandboxRoster(fmt.Sprintf(sandboxTOML, "required"))},
	} {
		h = startSandboxRun(t, h, c.roster, c.turn)
		want[c.turn] = c.state
		for id, state := range map[string]string{"new-none": "none", "new-required": "required"} {
			if _, err := h.DB.Conn().Exec(`INSERT OR IGNORE INTO turns (id, run_id, mode, conversation_id, sandbox_state) VALUES (?, ?, 'solo', 'c1', ?)`, id, h.Engine.Hello().RunID, state); err != nil {
				t.Fatal(err)
			}
		}
		want["new-none"], want["new-required"] = "none", ""
		s := serve(t, h.Engine, h.Store, h.Hub)
		r := s.raw()
		r.hello()
		for id, w := range want {
			if strings.HasPrefix(id, "old-") && !oldStateColumnIsEmpty(t, h, id) {
				t.Errorf("%s: the state column was written before the read", id)
			}
			r.send(id, wire.RequestTurn, wire.TurnRequest{TurnID: id})
			f := r.read()
			var members map[string]json.RawMessage
			if err := json.Unmarshal(f.Body, &members); err != nil || f.Type != "reply" {
				t.Fatalf("%s: frame = %s %s, %v", id, f.Type, f.Body, err)
			}
			raw, present := members["sandbox"]
			if (w == "") == present || (present && string(raw) != `"`+w+`"`) {
				t.Errorf("under the roster of %s: %s: sandbox = %s (present %v); want %q", c.turn, id, raw, present, w)
			}
			if _, ok := members["opt_out_not_applied"]; ok {
				t.Errorf("%s: the turn reply carries opt_out_not_applied", id)
			}
			if strings.HasPrefix(id, "old-") && !oldStateColumnIsEmpty(t, h, id) {
				t.Errorf("%s: the state column was written by the read", id)
			}
		}
	}
}

// oldStateColumnIsEmpty reports whether the turn's sandbox_state column is
// NULL, as a turn from before the migration has it.
func oldStateColumnIsEmpty(t *testing.T, h *enginetest.Harness, turnID string) bool {
	t.Helper()
	var n int
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM turns WHERE id = ? AND sandbox_state IS NULL`, turnID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}
