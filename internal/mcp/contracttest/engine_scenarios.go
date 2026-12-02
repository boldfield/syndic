package contracttest

// The end-to-end scenarios of milestone H on the backend under test (v9
// delta, section 11): a read call in a review turn, and an effect staged,
// approved and applied, each through the real engine, whose seam is the run's
// real lister and caller of local servers over the backend, against the
// fixture server. Only the models are fake. Where the daemon wires the same
// seam, cmd/syndicd's tests cover it against the fake sandbox; these are the
// runs on the real backend.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	engwire "github.com/boldfield/syndic/internal/wire"
)

// runEngineScenarios runs the subtests of these scenarios.
func (h *harness) runEngineScenarios(t *testing.T) {
	t.Run("engine_read_call_in_review_turn", h.engineReadCall)
	t.Run("engine_effect_staged_approved_applied", h.engineEffectApplied)
}

// scenarioTools are the fixture's tools the scenarios pin, as it lists them.
var scenarioTools = []string{"echo", "store"}

// scenarioRoster is the engine roster with echo a read tool and store an
// effect tool, and the fixture's revision named.
func (h *harness) scenarioRoster() string {
	r := h.engineRoster()
	r = strings.Replace(r, "[mcp."+serverName+".tools]", "protocol = \"2025-11-25\"\ntimeout_s = 20\n[mcp."+serverName+".tools]", 1)
	return strings.Replace(r, `echo = "read"`, "echo = \"read\"\nstore = \"effect\"", 1)
}

// scenarioEngine starts an engine over the backend whose MCP seam is a rig's
// lister and caller, with the fixture's tools pinned and the author and
// reviewer scripted. It returns the engine and the rig.
func (h *harness) scenarioEngine(t *testing.T, scripts map[string][]fake.Step) (*enginetest.Harness, *rig) {
	t.Helper()
	var mu sync.Mutex
	var r *rig
	rg := func() *rig {
		mu.Lock()
		defer mu.Unlock()
		return r
	}
	opts := engine.MCPOptions{
		List: func(ctx context.Context, name string, cfg config.MCPServer, o mcp.ListOptions) (engine.MCPListed, error) {
			got, err := rg().lister.List(ctx, name, cfg, o)
			if err != nil {
				return engine.MCPListed{}, err
			}
			return engine.MCPListed{Listing: got.Listing, Revision: got.Revision, Identity: "contract-identity"}, nil
		},
		Call: func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
			return rg().caller.Call(ctx, local.CallRequest{
				Server: req.Server, Config: req.Config, Tool: req.Tool, Args: req.Args, Revision: req.Revision,
				TurnID: req.TurnID, Participant: req.Participant, Owner: req.Owner,
				WorkspaceRoot: req.WorkspaceRoot, Author: req.Author, Workspace: req.Workspace,
			})
		},
		EndTurn:  func(turnID string) { rg().caller.EndTurn(turnID) },
		EndApply: func(turnID string) { rg().caller.EndApply(turnID) },
		Stop:     func(context.Context) { _ = rg().caller.Stop() },
	}
	eh := enginetest.New(t, h.scenarioRoster(), scripts, enginetest.NoStart(),
		enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
		enginetest.WithExec(engine.ExecOptions{Backend: h.backend, TempDir: t.TempDir()}),
		enginetest.WithMCP(opts))
	rig := h.newRigWith(t, rigOptions{store: eh.Store, gate: eh.Engine.ExecGate()})
	mu.Lock()
	r = rig
	mu.Unlock()

	path := filepath.Join(filepath.Dir(eh.RosterPath), mcp.PinFileName)
	snap, _, err := mcp.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range scenarioTools {
		def, err := mcp.BuildDefinition([]byte(`{"name":"`+name+`","description":"fixture tool `+name+`","inputSchema":{"type":"object"}}`), 0)
		if err != nil {
			t.Fatal(err)
		}
		if snap, err = snap.Set(serverName, def); err != nil {
			t.Fatal(err)
		}
	}
	if err := snap.Save(path); err != nil {
		t.Fatal(err)
	}
	if err := eh.Engine.Start(); err != nil {
		t.Fatal(err)
	}
	return eh, rig
}

// scenarioScripts scripts an author that calls the tools, each written
// "name|arguments", in one step and answers, and a reviewer that approves
// and records what it was sent.
func scenarioScripts(seen *string, specs ...string) map[string][]fake.Step {
	var calls []transport.ToolCall
	for i, s := range specs {
		name, args, _ := strings.Cut(s, "|")
		calls = append(calls, transport.ToolCall{ID: "c" + string(rune('0'+i)), Type: "function",
			Function: transport.ToolCallFunction{Name: name, Arguments: args}})
	}
	toolStep := fake.Step{Kind: fake.StepKindReply, Text: "calling tools", Status: transport.StatusToolCalls,
		TransportStatus: transport.TransportStatusOK, ToolCalls: calls}
	return map[string][]fake.Step{
		// The referee runs through the author's adapter: its one allow, for the
		// read call, sits between the tool step and the answer.
		"author": {toolStep, enginetest.Reply("allow the server may be asked"), enginetest.Reply("the answer is 42")},
		"reviewer": {enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
			var sb strings.Builder
			for _, m := range req.Messages {
				sb.WriteString(m.Content + "\n")
			}
			*seen = sb.String()
			return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
		})},
	}
}

// reviewTurn submits the review turn and waits for it to be approved.
func reviewTurn(t *testing.T, eh *enginetest.Harness) string {
	t.Helper()
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	preset := "mcpreview"
	reply, err := eh.Engine.Submit(engwire.SubmitRequest{SubmissionID: "s1", Input: "question", Preset: &preset, Workspace: ws})
	if err != nil {
		t.Fatal(err)
	}
	eh.WaitTurnState(reply.TurnID, engine.StateApproved)
	return reply.TurnID
}

// instanceKinds counts the instances the rig started by kind, and says
// whether each has been ended.
func (r *rig) instanceKinds(t *testing.T) (started map[string]int, allEnded bool) {
	t.Helper()
	started = map[string]int{}
	open := map[string]bool{}
	for _, e := range r.instances(t) {
		switch e.Event {
		case "mcp_instance_started":
			started[e.Kind]++
			open[e.InstanceID] = true
		case "mcp_instance_ended":
			delete(open, e.InstanceID)
		}
	}
	return started, len(open) == 0
}

// engineReadCall: an author's read call in a review turn is offered,
// checked, refereed, journaled and sent to the fixture running under the
// backend, and its result reaches the reviewer.
func (h *harness) engineReadCall(t *testing.T) {
	var seen string
	eh, r := h.scenarioEngine(t, scenarioScripts(&seen, `mcp_0_echo|{"text":"hello from the fixture"}`))
	turn := reviewTurn(t, eh)

	var calls []journal.MCPCall
	if err := eh.Store.Tx(func(tx *journal.Tx) (err error) {
		calls, err = tx.MCPCallsByTurn(turn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].State != journal.MCPStateResult || calls[0].Tool != "echo" {
		t.Fatalf("journaled calls %+v", calls)
	}
	body, err := eh.Store.Content(calls[0].ResultSHA256)
	if err != nil || !strings.Contains(string(body), "hello from the fixture") {
		t.Fatalf("result %q, %v", body, err)
	}
	if !strings.Contains(seen, "hello from the fixture") {
		t.Fatalf("the result did not reach the reviewer:\n%s", seen)
	}
	waitFor(t, "the turn's instance to end", func() bool {
		started, ended := r.instanceKinds(t)
		return started[mcp.TurnInstance] == 1 && ended
	})
}

// engineEffectApplied: an effect staged in a review turn is sent to nothing
// until apply; the apply starts an apply instance of the fixture under the
// backend, sends the effect once and ends the instance.
func (h *harness) engineEffectApplied(t *testing.T) {
	var seen string
	eh, r := h.scenarioEngine(t, scenarioScripts(&seen, `mcp_1_store|{"value":"staged-value"}`))
	turn := reviewTurn(t, eh)
	if started, _ := r.instanceKinds(t); started[mcp.ApplyInstance] != 0 || r.backend.written() != "" && strings.Contains(r.backend.written(), "staged-value") {
		t.Fatalf("the effect was sent before apply: %v", started)
	}

	reply, err := eh.Engine.Apply(turn)
	if err != nil {
		t.Fatal(err)
	}
	if reply.EffectsState != journal.EffectSetApplied || len(reply.Effects) != 1 || reply.Effects[0].State != journal.EffectDone {
		t.Fatalf("apply reply %+v", reply)
	}
	if res := reply.Effects[0].Result; res == nil || !strings.Contains(res.Text, "ok") {
		t.Fatalf("the effect's stored reply %+v", res)
	}
	if n := strings.Count(r.backend.written(), "staged-value"); n != 1 {
		t.Fatalf("the fixture was sent the effect %d times, want once", n)
	}
	waitFor(t, "the apply instance to end", func() bool {
		started, ended := r.instanceKinds(t)
		return started[mcp.ApplyInstance] == 1 && ended
	})
	// A second apply on the applied set sends nothing.
	if again, err := eh.Engine.Apply(turn); err != nil || again.EffectsState != journal.EffectSetApplied || strings.Count(r.backend.written(), "staged-value") != 1 {
		t.Fatalf("second apply: %+v, %v", again, err)
	}
}
