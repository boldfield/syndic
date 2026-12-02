package engine_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Discarding a set after one effect is done leaves that effect done in the
// changes reply (the turn reply) and in history, and the effects that were
// never sent are shown as not run.
func TestDiscardAfterAnEffectIsDoneKeepsItDoneInTheTurnReplyAndInHistory(t *testing.T) {
	calls := 0
	c := mcpCallHarness{reply: func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		calls++
		if calls == 2 {
			return mcp.CallReply{Kind: mcp.CallServerError, Sent: true, Rendered: mcp.Rendered{Text: "no"}}
		}
		return okReply(ctx, req)
	}}
	c.roster = strings.Replace(mcpEffectRoster, "max_calls = 4", "max_calls = 20\nmax_effects = 8", 1)
	c.scripts = mcpAuthorCalls(nil, "mcp_0_alpha|"+`{"q":"a"}`, "mcp_0_alpha|"+`{"q":"b"}`, "mcp_0_alpha|"+`{"q":"c"}`)
	c.scripts["reviewer"] = []fake.Step{approveStep()}
	c.scripts["author"] = append(c.scripts["author"], enginetest.Reply("a later answer"))
	h, _ := c.start(t)
	ws := workspaceDir(t)
	first, err := h.Engine.Submit(toolReq("s1", "mcpreview", ws))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, first.TurnID, engine.StateApproved, "all_approved")
	if _, err := h.Engine.Apply(first.TurnID); err != nil {
		t.Fatal(err)
	}
	if reply, err := h.Engine.Discard(first.TurnID); err != nil || reply.EffectsState != journal.EffectSetDiscarded {
		t.Fatalf("discard: %+v, %v", reply, err)
	}

	cl := mcpServe(t, h)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	turn, err := cl.Turn(ctx, first.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range turn.Effects {
		got = append(got, e.State)
	}
	if turn.EffectsState != journal.EffectSetDiscarded || strings.Join(got, ",") != "done,failed,pending" {
		t.Fatalf("turn reply: set %q, effects %v", turn.EffectsState, got)
	}

	preset := "solo"
	conv := first.ConversationID
	second, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "q2", Preset: &preset, ConversationID: &conv, Workspace: ws})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, second.TurnID, engine.StateSoloComplete, "solo_ok")
	ht, doc := parsedTurn(t, h, second.ContextHash, first.TurnID)
	var states []string
	for _, e := range ht.Effects {
		states = append(states, e.State)
	}
	want := []string{history.EffectDone, history.EffectFailed, history.EffectNotRun}
	if strings.Join(states, ",") != strings.Join(want, ",") {
		t.Fatalf("history effects %v, want %v:\n%s", states, want, doc)
	}
}

// The referee's request carries neither an earlier result nor the tool's
// description, while the model's own request does carry the description.
func TestMCPRefereeRequestsCarryNoResultOrToolDescription(t *testing.T) {
	const sentinel = "RESULT-SENTINEL-4471"
	c := mcpCallHarness{reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
		return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: sentinel}}
	}}
	h, seam, _, _ := mcpSolo(t, c, `mcp_0_alpha|{"q":"first"}`, `mcp_0_alpha|{"q":"second"}`)
	if seam.sent() != 2 {
		t.Fatalf("sent %d, want 2", seam.sent())
	}
	described := false
	for _, req := range requestsOf(h, "author") {
		for _, tool := range req.Tools {
			described = described || strings.Contains(tool.Function.Description, "searches")
		}
	}
	if !described {
		t.Fatal("the model's request does not carry the tool's description")
	}
	refs := refereeRequestsOf(h, "author")
	if len(refs) != 2 {
		t.Fatalf("%d referee requests, want 2", len(refs))
	}
	for i, req := range refs {
		for _, m := range req.Messages {
			if strings.Contains(m.Content, sentinel) || strings.Contains(m.Content, "searches") {
				t.Errorf("referee request %d carries a result or the description: %q", i, m.Content)
			}
		}
	}
}

// twoReviewers adds a second required reviewer and a preset that holds both.
func twoReviewers(roster string) string {
	return roster + `
[[participants]]
id = "reviewer2"
model = "llama3"
route = "api"
endpoint = "local"
eligible_roles = ["reviewer"]
pool = "default"
accept_unknown_truncation = true

[presets.mcptwo]
mode = "review"
author = "author"
required_reviewers = ["reviewer", "reviewer2"]
tools = ["mcp:docs"]
`
}

// reviewerRequests runs a two-reviewer turn and returns what each reviewer's
// one request carried.
func reviewerRequests(t *testing.T, c mcpCallHarness) map[string]string {
	t.Helper()
	c.scripts["reviewer"] = []fake.Step{approveStep()}
	c.scripts["reviewer2"] = []fake.Step{approveStep()}
	h, _ := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcptwo", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	out := map[string]string{}
	for _, who := range []string{"reviewer", "reviewer2"} {
		reviews := h.Adapters[who].Calls()
		if len(reviews) != 1 {
			t.Fatalf("%s: %d requests, want 1", who, len(reviews))
		}
		for _, m := range reviews[0].Request.Messages {
			out[who] += m.Content + "\n"
		}
	}
	return out
}

// With two required reviewers each reviewer's request carries the author's
// read result verbatim.
func TestMCPEveryReviewerSeesTheAuthorsResultVerbatim(t *testing.T) {
	c := mcpCallHarness{
		roster: twoReviewers(mcpCallRoster),
		reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
			return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "the docs say alpha"}}
		},
		scripts: mcpAuthorCalls([]fake.Step{allowReply()}, `mcp_0_alpha|{"q":"a"}`),
	}
	for who, seen := range reviewerRequests(t, c) {
		if !strings.Contains(seen, "result (executed):\nthe docs say alpha\n") {
			t.Errorf("%s's request lacks the result verbatim:\n%s", who, seen)
		}
	}
}

// With two required reviewers and two staged effects, each reviewer's request
// carries every effect with its arguments and pinned definition.
func TestMCPEveryReviewerSeesEveryEffect(t *testing.T) {
	c := mcpCallHarness{
		roster:  twoReviewers(strings.Replace(mcpEffectRoster, "max_calls = 4", "max_calls = 20", 1)),
		scripts: mcpAuthorCalls(nil, `mcp_0_alpha|{"q":"a"}`, `mcp_0_alpha|{"q":"b"}`),
	}
	def := string(mcpDef(t, mcpToolJSON("alpha", "searches")).Bytes)
	for who, seen := range reviewerRequests(t, c) {
		for _, want := range []string{"BEGIN EFFECT e1 =====", "BEGIN EFFECT e2 =====", `{"q":"a"}`, `{"q":"b"}`, def} {
			if !strings.Contains(seen, want) {
				t.Errorf("%s's request lacks %q", who, want)
			}
		}
	}
}

// A set whose last effect is being sent, after an earlier one is done, is in
// flight and not final from the dispatch until the outcome is journaled; the
// canary set exists throughout; a discard in that window is refused busy.
func TestApplyTheLastOfTwoEffectsInFlightIsNotFinal(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	n := 0
	c := mcpCallHarness{reply: func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		n++
		if n == 2 {
			close(started)
			<-release
		}
		return okReply(ctx, req)
	}}
	h, _, turn := effectApprovedTurn(t, c, `{"q":"a"}`, `{"q":"b"}`)
	done := make(chan error, 1)
	go func() { _, err := h.Engine.Apply(turn); done <- err }()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the second effect was never sent")
	}
	inFlight := effectSet(t, h, turn)
	_, discardErr := h.Engine.Discard(turn)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if inFlight.State() != journal.EffectSetInFlight || journal.EffectSetFinal(inFlight.State()) || len(inFlight.Canary) == 0 {
		t.Fatalf("state %s, canary %q while the last call was out", inFlight.State(), inFlight.Canary)
	}
	if got := effectStates(inFlight); got[0] != journal.EffectDone {
		t.Fatalf("effects %v while the last call was out", got)
	}
	_ = wantRefusalDetail(t, discardErr, wire.ErrorCodeBusy, "apply")
	wantStates(t, effectSet(t, h, turn), journal.EffectSetApplied, journal.EffectDone, journal.EffectDone)
}
