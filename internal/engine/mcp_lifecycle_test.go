package engine_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// A local server that cannot be confirmed gone closes the run's gate (v9
// delta, section 6, "Containment unverified").

const mcpGateRoster = `
[mcp]
max_argument_bytes = 64
max_calls = 20
max_effects = 8
max_reviewer_calls = 1

[mcp.docs]
transport = "http"
url = "https://mcp.example.com/mcp"
timeout_s = 1
[mcp.docs.tools]
alpha = "effect"

[mcp.loc]
transport = "stdio"
command = "loc-server"
timeout_s = 1
[mcp.loc.tools]
alpha = "effect"

[presets.mcpreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["mcp:docs", "mcp:loc"]

[tools]
max_result_bytes = 100
`

func TestApplyContainmentUnverifiedStopsAndTheGateSkipsLaterLocalEffects(t *testing.T) {
	reply := func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		if req.Server == "loc" {
			// The fake backend never confirms: the instance's end fails.
			return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "ok"},
				Err: errors.Join(errors.New("end"), mcp.ErrContainmentUnverified)}
		}
		return okReply(ctx, req)
	}
	c := mcpCallHarness{reply: reply, pin: []string{"docs", "loc"}, roster: mcpGateRoster}
	// Provider names are numbered by server in name order: docs is 0, loc 1.
	c.scripts = mcpAuthorCalls(nil, `mcp_1_alpha|{"q":"a"}`, `mcp_1_alpha|{"q":"b"}`, `mcp_0_alpha|{"q":"c"}`)
	c.scripts["reviewer"] = []fake.Step{approveStep()}
	h, seam := c.start(t)
	sub, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn := sub.TurnID
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	set := effectSet(t, h, turn)
	wantStates(t, set, journal.EffectSetStopped, journal.EffectUncertain, journal.EffectPending, journal.EffectPending)
	if seam.sent() != 1 {
		t.Fatalf("sent %d, want 1", seam.sent())
	}
	if reason := h.Engine.ExecOffReason(); !strings.Contains(reason, "containment_unverified") || !strings.Contains(reason, "loc") {
		t.Fatalf("gate reason %q", reason)
	}
	// The participants reply says why the local tool is not offered.
	if got := authorOff(t, h)["loc/alpha"]; !strings.HasPrefix(got, "containment_unverified") {
		t.Fatalf("participants reply off %q", got)
	}

	if _, err := h.Engine.ApplyAfter(turn, set.Effects[0].ID); err != nil {
		t.Fatal(err)
	}
	set = effectSet(t, h, turn)
	wantStates(t, set, journal.EffectSetStopped, journal.EffectUncertain, journal.EffectSkipped, journal.EffectPending)
	if set.Effects[1].SkippedRule != "execution_gate_closed" || seam.sent() != 1 {
		t.Fatalf("skip rule %q, sent %d", set.Effects[1].SkippedRule, seam.sent())
	}
	if _, err := h.Engine.ApplyAfter(turn, set.Effects[1].ID); err != nil {
		t.Fatal(err)
	}
	wantStates(t, effectSet(t, h, turn), journal.EffectSetClosed, journal.EffectUncertain, journal.EffectSkipped, journal.EffectDone)
	if seam.sent() != 2 {
		t.Fatalf("sent %d, want the remote effect sent", seam.sent())
	}
}

func TestStartResolvesUnresolvedInstances(t *testing.T) {
	for _, confirm := range []bool{true, false} {
		var id string
		dir := t.TempDir()
		var asked []string
		c := mcpCallHarness{roster: mcpGateRoster, pin: []string{"docs", "loc"},
			marks: func(tx *journal.Tx) error {
				in, err := tx.RecordMCPInstanceStarted(journal.MCPInstanceInput{Server: "loc", Kind: journal.MCPInstanceTurn, Owner: "t/author", TempDir: dir})
				id = in.ID
				return err
			},
			recover: func(_ context.Context, in journal.MCPInstance) bool {
				asked = append(asked, in.ID)
				return confirm
			}}
		h, _ := c.start(t)
		var open []journal.MCPInstance
		if err := h.Store.Tx(func(tx *journal.Tx) (err error) {
			open, err = tx.UnresolvedMCPInstances("")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		_, statErr := os.Stat(dir)
		reason, closed := h.Engine.ExecGate().Closed()
		if len(asked) != 1 || asked[0] != id {
			t.Fatalf("asked %v", asked)
		}
		if confirm {
			if len(open) != 0 || !os.IsNotExist(statErr) || closed {
				t.Fatalf("confirmed: open %v, dir err %v, gate %q", open, statErr, reason)
			}
			continue
		}
		if len(open) != 1 || !open[0].ContainmentUnverified() || statErr != nil || !closed || !strings.Contains(reason, "loc") {
			t.Fatalf("unconfirmed: open %v, dir err %v, gate %q", open, statErr, reason)
		}
		if got := authorOff(t, h)["loc/alpha"]; !strings.HasPrefix(got, "containment_unverified") {
			t.Fatalf("participants reply off %q", got)
		}
	}
}
