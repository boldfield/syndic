package engine_test

import (
	"context"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// deliberateMCPRoster, run through mcpCallHarness, is a deliberate preset whose integrator has the docs
// server's tools and whose participants have its read tools in the proposal,
// critique and final review phases. alpha is the server's read tool, or its
// effect tool when class is "effect".
func deliberateMCPRoster(class string, reviewerTools bool) string {
	return `
[mcp]
max_argument_bytes = 64
max_calls = 20
max_effects = 4
max_reviewer_calls = 1

[mcp.docs]
transport = "http"
url = "https://mcp.example.com/mcp"
timeout_s = 1
[mcp.docs.tools]
alpha = "` + class + `"
fanout = "read"
loose = "read"

[presets.dmcp]
mode = "deliberate"
proposers = ["author", "reviewer"]
integrator = "author"
tools = ["mcp:docs"]
` + map[bool]string{true: "reviewer_tools = [\"mcp:docs\"]\n", false: ""}[reviewerTools] + `
[tools]
max_result_bytes = 1000
`
}

// The integrator's MCP read result in integration reaches the required
// reviewer verbatim, and changing it changes the candidate hash.
func TestDeliberateMCPIntegratorResultBindsCandidate(t *testing.T) {
	run := func(text string) (string, string) {
		c := mcpCallHarness{
			roster: deliberateMCPRoster("read", false),
			reply: func(_ context.Context, _ engine.MCPCallRequest) mcp.CallReply {
				return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: text}}
			},
			scripts: map[string][]fake.Step{
				"author": {enginetest.Reply("p1"), enginetest.Reply("c1"),
					toolStepWith(call("a1", "mcp_0_alpha", `{"q":"a"}`)), allowReply(), enginetest.Reply(deliberateEnvelope)},
				"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
			},
		}
		h, _ := c.start(t)
		name := "dmcp"
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?", Preset: &name, Workspace: workspaceDir(t)})
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		reqs := requestsOf(h, "reviewer")
		if len(reqs) != 3 {
			t.Fatalf("%d reviewer requests, want 3", len(reqs))
		}
		return reqs[2].Envelope.CandidateHash, requestText(reqs[2])
	}
	h1, text1 := run("MCP-RESULT-ONE")
	h2, _ := run("MCP-RESULT-TWO")
	if !strings.Contains(text1, "MCP-RESULT-ONE") {
		t.Fatalf("the reviewer's request lacks the integrator's MCP result:\n%s", text1)
	}
	if h1 == h2 {
		t.Fatal("changing the integrator's MCP result did not change the candidate hash")
	}
}

// With a read tool in reviewer_tools every participant is offered it in the
// proposal, critique and review phases, results stay with the caller, and the
// bound of one call is taken again in each phase.
func TestDeliberateMCPReviewerToolsByPhase(t *testing.T) {
	call1 := func(id string) fake.Step { return toolStepWith(call(id, "mcp_0_alpha", `{"q":"a"}`)) }
	c := mcpCallHarness{
		roster: deliberateMCPRoster("read", true),
		reply: func(_ context.Context, req engine.MCPCallRequest) mcp.CallReply {
			return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "PRIVATE-MCP"}}
		},
		scripts: map[string][]fake.Step{
			// The referee answers through the integrator's endpoint, so its
			// three decisions interleave with the author's three texts.
			"author": {integratorFunc(), integratorFunc(), integratorFunc(), integratorFunc(), integratorFunc(), integratorFunc()},
			"reviewer": {
				call1("r1"), enginetest.Reply("p2"),
				call1("r2"), enginetest.Reply("c2"),
				call1("r3"), approveStep(),
			},
		},
	}
	h, _ := c.start(t)
	name := "dmcp"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?", Preset: &name, Workspace: workspaceDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

	for id, calls := range h.Adapters {
		for i, cl := range calls.Calls() {
			req := cl.Request
			if req.Model == "refmodel" {
				continue
			}
			if !hasTool(req, "mcp_0_alpha") {
				t.Errorf("%s call %d (%s) offered %q, want the MCP read tool", id, i, req.Envelope.Phase, defNames(req))
			}
		}
	}
	// The author's requests never carry the reviewer's result.
	for i, cl := range h.Adapters["author"].Calls() {
		if strings.Contains(requestText(cl.Request), "PRIVATE-MCP") {
			t.Errorf("author request %d carries the reviewer's MCP result", i)
		}
	}
	// Three calls in three phases, each within the one-call bound.
	calls, err := h.Store.ToolCallsByTurn(reply.TurnID, "reviewer")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 {
		t.Fatalf("%d reviewer calls, want 3", len(calls))
	}
	for _, cl := range calls {
		if cl.Result == nil || cl.Result.ErrorCode != "" {
			t.Errorf("call %s: %+v", cl.ID, cl.Result)
		}
	}
	// The reviewer's own later requests do not carry its earlier result.
	reqs := requestsOf(h, "reviewer")
	last := reqs[len(reqs)-1]
	if n := strings.Count(requestText(last), "PRIVATE-MCP"); n != 1 {
		t.Errorf("the final review carries the result %d times, want 1 (its own continuation)", n)
	}
}

// An MCP effect staged by the integrator is in the candidate, reaches the
// required reviewer, and is sent only when the human applies it; the roster
// names no reviewer_tools, so no proposer or reviewer is offered the tool.
func TestDeliberateMCPEffectStagedInIntegration(t *testing.T) {
	c := mcpCallHarness{
		roster: deliberateMCPRoster("effect", false),
		scripts: map[string][]fake.Step{
			"author": {enginetest.Reply("p1"), enginetest.Reply("c1"),
				toolStepWith(call("a1", "mcp_0_alpha", `{"q":"a"}`)), enginetest.Reply(deliberateEnvelope)},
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

	for id, calls := range h.Adapters {
		for i, cl := range calls.Calls() {
			req := cl.Request
			if req.Model == "refmodel" {
				continue
			}
			want := id == "author" && req.Envelope.Phase == "author"
			if hasTool(req, "mcp_0_alpha") != want {
				t.Errorf("%s call %d (%s) offered %q, effect tool want %v", id, i, req.Envelope.Phase, defNames(req), want)
			}
		}
	}
	if !strings.Contains(requestText(requestsOf(h, "reviewer")[2]), `{"q":"a"}`) {
		t.Errorf("the reviewer's request lacks the staged effect:\n%s", requestText(requestsOf(h, "reviewer")[2]))
	}
	if seam.sent() != 0 {
		t.Fatalf("%d calls sent before apply", seam.sent())
	}
	set := effectSet(t, h, turn)
	wantStates(t, set, journal.EffectSetAppliable, "pending")
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	if seam.sent() != 1 {
		t.Fatalf("%d calls sent after apply, want 1", seam.sent())
	}
	// A deliberate preset has no author: the integrator staged the effect,
	// and it keys the apply instance's state.
	seam.mu.Lock()
	got := seam.calls[0]
	seam.mu.Unlock()
	if got.Participant != "apply" || got.Author != "author" {
		t.Fatalf("apply call participant %q author %q, want apply and the integrator", got.Participant, got.Author)
	}
	wantStates(t, effectSet(t, h, turn), journal.EffectSetApplied, "done")
}

// The integrator's proposal and critique are made as a reviewer: its second
// MCP call in either is refused under mcp.max_reviewer_calls, the bound is
// taken again in the next phase, and in integration it is under the author's
// mcp.max_calls, which allows two.
func TestDeliberateMCPIntegratorReviewerBoundInProposalAndCritique(t *testing.T) {
	two := func(a, b string) fake.Step {
		return toolStepWith(call(a, "mcp_0_alpha", `{"q":"a"}`), call(b, "mcp_0_alpha", `{"q":"b"}`))
	}
	one := func(a string) fake.Step { return toolStepWith(call(a, "mcp_0_alpha", `{"q":"a"}`)) }
	c := mcpCallHarness{
		roster: deliberateMCPRoster("read", true),
		scripts: map[string][]fake.Step{
			"author": {
				two("a1", "a2"), allowReply(), enginetest.Reply("p1"),
				two("a3", "a4"), allowReply(), enginetest.Reply("c1"),
				one("a5"), allowReply(), one("a6"), allowReply(), enginetest.Reply(deliberateEnvelope),
			},
			"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
		},
	}
	h, _ := c.start(t)
	name := "dmcp"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?", Preset: &name, Workspace: workspaceDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	calls, err := h.Store.ToolCallsByTurn(reply.TurnID, "author")
	if err != nil {
		t.Fatal(err)
	}
	wantCodes(t, calls, "", "mcp_call_limit", "", "mcp_call_limit", "", "")
	for _, i := range []int{1, 3} {
		if got := mcpResultText(t, h, calls[i]); !strings.Contains(got, "(mcp.max_reviewer_calls)") {
			t.Errorf("call %s refused with %q, want it to name mcp.max_reviewer_calls", calls[i].ID, got)
		}
	}
}

// The integrator's MCP read in a revision reaches the re-reviewing reviewer
// verbatim, and changing it changes the candidate hash.
func TestDeliberateMCPIntegratorResultInRevisionBindsCandidate(t *testing.T) {
	run := func(second string) (string, string) {
		c := mcpCallHarness{
			roster: deliberateMCPRoster("read", false),
			reply: func(_ context.Context, req engine.MCPCallRequest) mcp.CallReply {
				text := "MCP-ONE"
				if strings.Contains(string(req.Args), `"b"`) {
					text = second
				}
				return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: text}}
			},
			scripts: map[string][]fake.Step{
				"author": {
					enginetest.Reply("p1"), enginetest.Reply("c1"),
					toolStepWith(call("a1", "mcp_0_alpha", `{"q":"a"}`)), allowReply(), enginetest.Reply(deliberateEnvelope),
					toolStepWith(call("a2", "mcp_0_alpha", `{"q":"b"}`)), allowReply(),
					enginetest.Reply(strings.Replace(deliberateEnvelope, "the answer", "the revised answer", 1)),
				},
				"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), blockStep("b1"), v2Verdict("1", "approve", "", "b1 withdrawn")},
			},
		}
		h, _ := c.start(t)
		name := "dmcp"
		rounds := 2
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?", Preset: &name, Workspace: workspaceDir(t), MaxRounds: &rounds})
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		reqs := requestsOf(h, "reviewer")
		if len(reqs) != 4 {
			t.Fatalf("%d reviewer requests, want 4", len(reqs))
		}
		return reqs[3].Envelope.CandidateHash, requestText(reqs[3])
	}
	h1, text1 := run("MCP-TWO")
	h2, _ := run("MCP-OTHER")
	if !strings.Contains(text1, "MCP-TWO") {
		t.Fatalf("the review after the revision lacks the revision's MCP result:\n%s", text1)
	}
	if h1 == h2 {
		t.Fatal("changing the integrator's MCP result in the revision did not change the candidate hash")
	}
}
