package engine_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of mcp_call of an effect tool (v13 delta, section 4): a resolved call
// is staged as a direct call is, and only from a request whose set grants it.

// deferredEffectRoster is mcpEffectRoster with the docs server deferred, so
// docs/alpha is an effect tool the model reaches only by index.
var deferredEffectRoster = strings.Replace(mcpEffectRoster, "tools = [\"mcp:docs\"]\n", "tools = [\"mcp:docs\"]\nmcp_deferred = [\"docs\"]\n", 1)

var effectBlock = regexp.MustCompile(`(?s)BEGIN EFFECT e1 =+\n(.*?)\n=+ [0-9a-f]+ END EFFECT e1`)

func reviewerEffectBlock(t *testing.T, roster, stage string) string {
	t.Helper()
	c := mcpCallHarness{roster: roster, scripts: map[string][]fake.Step{
		"author":   {toolStepWith(call("a1", stage, byIndexOrDirectArgs(stage))), enginetest.Reply(authorText)},
		"reviewer": {approveStep()},
	}}
	h, _ := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	var user string
	for _, m := range h.Adapters["reviewer"].Calls()[0].Request.Messages {
		if m.Role == "user" {
			user = m.Content
		}
	}
	// The delimiters carry a per-request token; the bytes between them are
	// what must match.
	var block string
	if m := effectBlock.FindStringSubmatch(user); m != nil {
		block = m[1]
	}
	if block == "" {
		t.Fatalf("reviewer request has no effect e1:\n%s", user)
	}
	return block
}

func byIndexOrDirectArgs(name string) string {
	if name == "mcp_call" {
		return `{"server":"docs","tool":"alpha","arguments":{"q":"a"}}`
	}
	return `{"q":"a"}`
}

// An effect called by index is staged, nothing is sent, the reviewer's list
// carries it in the same bytes as the effect staged directly, unstage_effect
// (offered because the only effect tool is deferred) removes one, and apply
// sends the call once.
func TestMCPCallByIndexStagesAnEffect(t *testing.T) {
	c := mcpCallHarness{roster: deferredEffectRoster, scripts: map[string][]fake.Step{
		"author": {
			toolStepWith(
				call("a1", "mcp_call", byIndexOrDirectArgs("mcp_call")),
				call("u1", "unstage_effect", `{"effect_id":"e1"}`),
				call("a2", "mcp_call", byIndexOrDirectArgs("mcp_call"))),
			enginetest.Reply(authorText),
		},
		"reviewer": {approveStep()},
	}}
	h, seam := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn := reply.TurnID
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")

	if !hasTool(requestsOf(h, "author")[0], "unstage_effect") {
		t.Fatalf("the author's request lacks unstage_effect: %v", defNames(requestsOf(h, "author")[0]))
	}
	calls, err := h.Store.ToolCallsByTurn(turn, "author")
	if err != nil {
		t.Fatal(err)
	}
	wantCodes(t, calls, "", "", "")
	for i, want := range []string{"Staged as e1", "e1 is removed", "Staged as e2"} {
		if got := mcpResultText(t, h, calls[i]); !strings.Contains(got, want) {
			t.Fatalf("call %d result %q, want %q", i, got, want)
		}
	}
	if seam.sent() != 0 {
		t.Fatalf("%d calls sent before apply", seam.sent())
	}
	if !strings.Contains(requestText(h.Adapters["reviewer"].Calls()[0].Request), "BEGIN EFFECT e2") {
		t.Fatal("the reviewer's request lacks the staged effect")
	}
	wantStates(t, effectSet(t, h, turn), journal.EffectSetAppliable, "pending")
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	if seam.sent() != 1 || seam.calls[0].Tool != "alpha" {
		t.Fatalf("sent %d after apply: %+v", seam.sent(), seam.calls)
	}
}

// The reviewers' effect list is the same bytes for an effect staged by index
// as for the same effect staged directly with those arguments.
func TestMCPCallByIndexEffectListMatchesDirect(t *testing.T) {
	direct := reviewerEffectBlock(t, mcpEffectRoster, "mcp_0_alpha")
	indexed := reviewerEffectBlock(t, deferredEffectRoster, "mcp_call")
	if direct != indexed {
		t.Fatalf("effect list differs:\ndirect:\n%s\nby index:\n%s", direct, indexed)
	}
}

// deliberateDeferredRoster: the integrator holds the deferred effect alpha in
// tools and the deferred read fanout in reviewer_tools, so the proposal and
// critique requests, which carry the reviewer set, have no line for alpha.
var deliberateDeferredRoster = strings.Replace(strings.Replace(deliberateMCPRoster("effect", false),
	`tools = ["mcp:docs"]`, `tools = ["mcp:docs/alpha"]`+"\n"+`reviewer_tools = ["mcp:docs/fanout"]`+"\n"+`mcp_deferred = ["docs"]`, 1),
	"max_calls = 20", "max_calls = 20", 1)

// The integrator is the turn's author in every phase, so the author check
// alone would let it stage while proposing. Resolution against the set of the
// request does not: in a proposal and a critique the call is mcp_not_offered
// and stages nothing; in the integration request it resolves and stages.
func TestDeliberateMCPCallByIndexEffectOnlyInIntegration(t *testing.T) {
	stage := func(id string) fake.Step {
		return toolStepWith(call(id, "mcp_call", byIndexOrDirectArgs("mcp_call")))
	}
	c := mcpCallHarness{
		roster: deliberateDeferredRoster,
		scripts: map[string][]fake.Step{
			"author": {stage("a1"), enginetest.Reply("p1"), stage("a2"), enginetest.Reply("c1"),
				stage("a3"), enginetest.Reply(deliberateEnvelope)},
			"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
		},
	}
	h, seam := c.start(t)
	name := "dmcp"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?", Preset: &name, Workspace: workspaceDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	turn := reply.TurnID
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")

	calls, err := h.Store.ToolCallsByTurn(turn, "author")
	if err != nil {
		t.Fatal(err)
	}
	wantCodes(t, calls, "mcp_not_offered", "mcp_not_offered", "")
	if got := mcpResultText(t, h, calls[2]); !strings.Contains(got, "Staged as e1") {
		t.Fatalf("integration result %q, want e1 staged", got)
	}
	set := effectSet(t, h, turn)
	if len(set.Effects) != 1 {
		t.Fatalf("%d effects staged, want 1", len(set.Effects))
	}
	if seam.sent() != 0 {
		t.Fatalf("%d calls sent before apply", seam.sent())
	}
}
