package engine_test

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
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
	// The author's live counts are read as its answer is requested, after
	// the step and every charge it could have made.
	var h *enginetest.Harness
	live := make(chan liveCounts, 1)
	c := mcpCallHarness{roster: deferredEffectRoster, scripts: map[string][]fake.Step{
		"author": {
			toolStepWith(
				call("a1", "mcp_call", byIndexOrDirectArgs("mcp_call")),
				call("u1", "unstage_effect", `{"effect_id":"e1"}`),
				call("a2", "mcp_call", byIndexOrDirectArgs("mcp_call"))),
			authorCountsAt(enginetest.Reply(authorText), &h, live),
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
	// As the model received them: the staging, the unstaging and the second
	// staging, each the journaled call's under its own call's id.
	wantDeliveredAsJournaled(t, h, "the author's next request", requestsOf(h, "author")[1], calls)
	if seam.sent() != 0 {
		t.Fatalf("%d calls sent before apply", seam.sent())
	}
	// Each staging took one MCP call, charged before the effect was staged;
	// the two stagings and the unstaging took one of the role's calls each.
	if n := <-live; n.mcp != 2 || n.role != 3 {
		t.Fatalf("the author's live counts are %d MCP calls and %d role calls, want 2 and 3", n.mcp, n.role)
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
// as for the same effect staged directly with those arguments, and carries
// the effect's pinned definition byte for byte.
func TestMCPCallByIndexEffectListMatchesDirect(t *testing.T) {
	direct := reviewerEffectBlock(t, mcpEffectRoster, "mcp_0_alpha")
	indexed := reviewerEffectBlock(t, deferredEffectRoster, "mcp_call")
	if direct != indexed {
		t.Fatalf("effect list differs:\ndirect:\n%s\nby index:\n%s", direct, indexed)
	}
	// The block, between its delimiter lines, is exactly the effect's id,
	// server and tool, the pinned definition byte for byte and the arguments
	// the effect was staged with, as v9 has a reviewer shown an effect.
	pinned := strings.TrimSuffix(string(mcpDef(t, mcpToolJSON("alpha", "searches")).Bytes), "\n")
	want := "Effect: e1\nServer: docs\nTool: alpha\nPinned definition:\n" + pinned + "\nArguments:\n" + `{"q":"a"}`
	if indexed != want {
		t.Fatalf("the effect staged by index is shown as\n%s\nwant exactly\n%s", indexed, want)
	}
}

// deliberateDeferredRoster: the integrator holds the deferred effect alpha in
// tools and the deferred read fanout in reviewer_tools, so the proposal and
// critique requests, which carry the reviewer set, have no line for alpha.
// The integrator has one MCP call in integration and two role calls in each
// proposal and critique.
var deliberateDeferredRoster = strings.Replace(strings.Replace(deliberateMCPRoster("effect", false),
	`tools = ["mcp:docs"]`, `tools = ["mcp:docs/alpha"]`+"\n"+`reviewer_tools = ["mcp:docs/fanout"]`+"\n"+`mcp_deferred = ["docs"]`, 1),
	"max_calls = 20", "max_calls = 1", 1) + "max_reviewer_calls = 2\n"

// integratorCounts collects a deliberate integrator's live counts as each
// phase's answer is requested: after the phase's step and every charge it
// could have made, and before the reset that starts the next phase's counts
// from zero (startCritiques, startIntegration), so that a charge the reset
// would clear is seen. The MCP count is the integrator's; the role count is
// read in the scope the phase counts it in, through asReviewer in a proposal
// and a critique and asAuthor in integration and its revision.
type integratorCounts struct {
	h    **enginetest.Harness
	mu   sync.Mutex
	live []liveCounts
}

// at is step s that, as it is answered, records the integrator's live counts,
// its role count read through role.
func (c *integratorCounts) at(s fake.Step, role func(*engine.Engine) int) fake.Step {
	return probed(s, func(transport.CompleteRequest) {
		c.mu.Lock()
		defer c.mu.Unlock()
		e := (*c.h).Engine
		c.live = append(c.live, liveCounts{mcp: e.MCPCallsUsed("author"), role: role(e)})
	})
}

// asReviewer is the integrator's role count in the reviewer's scope of the
// current proposal or critique; asAuthor its count in the author's per-turn
// scope.
func asReviewer(e *engine.Engine) int { return e.ReviewerCallsUsed("author") }
func asAuthor(e *engine.Engine) int   { return e.AuthorCallsUsed() }

// want asserts the counts recorded, phase by phase.
func (c *integratorCounts) want(t *testing.T, want ...liveCounts) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.live) != len(want) {
		t.Fatalf("live counts %+v at %d phase ends, want %d: %+v", c.live, len(c.live), len(want), want)
	}
	for i, w := range want {
		if c.live[i] != w {
			t.Fatalf("phase %d: live counts %+v, want %+v", i, c.live[i], w)
		}
	}
}

// The integrator is the turn's author in every phase, so the author check
// alone would let it stage while proposing. Resolution against the set of the
// request does not: in a proposal and a critique the call is mcp_not_offered
// and stages nothing; in the integration request it resolves and stages.
func TestDeliberateMCPCallByIndexEffectOnlyInIntegration(t *testing.T) {
	alpha := byIndexOrDirectArgs("mcp_call")
	fanout := `{"server":"docs","tool":"fanout","arguments":{"v":[1]}}`
	// In a proposal and a critique: the effect, then the deferred read the
	// request does grant.
	refuseThenRead := func(a, b string) fake.Step {
		return toolStepWith(call(a, "mcp_call", alpha), call(b, "mcp_call", fanout))
	}
	// The integrator's live counts are read as each phase's answer is
	// requested, inside the phase and before the reset that clears them.
	var h *enginetest.Harness
	counts := integratorCounts{h: &h}
	c := mcpCallHarness{
		roster: deliberateDeferredRoster,
		scripts: map[string][]fake.Step{
			"author": {refuseThenRead("a1", "a2"), allowReply(), counts.at(enginetest.Reply("p1"), asReviewer), refuseThenRead("a3", "a4"), allowReply(), counts.at(enginetest.Reply("c1"), asReviewer),
				toolStepWith(call("a5", "mcp_call", alpha), call("a6", "mcp_call", alpha)), counts.at(enginetest.Reply(deliberateEnvelope), asAuthor)},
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
	// A call that resolves to nothing takes no MCP call: the read after it in
	// the same phase is the phase's one mcp.max_reviewer_calls, and succeeds.
	// In integration the first call stages and takes mcp.max_calls, so the
	// second finds it used.
	wantCodes(t, calls, "mcp_not_offered", "", "mcp_not_offered", "", "", "mcp_call_limit")
	if got := mcpResultText(t, h, calls[4]); !strings.Contains(got, "Staged as e1") {
		t.Fatalf("integration result %q, want e1 staged", got)
	}
	if got := mcpResultText(t, h, calls[5]); !strings.Contains(got, "(mcp.max_calls)") {
		t.Fatalf("second integration call %q, want it to name mcp.max_calls", got)
	}
	// A call that resolves to nothing takes one of the role's tool calls in
	// the phase's own scope: with the refusal and the read, the two
	// tools.max_reviewer_calls of a proposal are spent and its continuation
	// is the phase's tool-limit request, which carries neither the index, as
	// its block or as a bare line, nor either built-in tool; the critique
	// starts with a fresh allowance, and its continuation at the bound is the
	// same. The referee's requests carry neither.
	var phases, referees []transport.CompleteRequest
	for _, r := range requestsOf(h, "author") {
		if r.Envelope.Phase != "referee" {
			phases = append(phases, r)
		} else {
			referees = append(referees, r)
		}
	}
	if len(phases) != 6 {
		t.Fatalf("%d author requests besides the referee's, want 6", len(phases))
	}
	_, _, lines, ok := indexOf(t, phases[0])
	if !ok || strings.Join(lines, "\n") != "docs/fanout read: deep" {
		t.Fatalf("the proposal's index lines are %q (%v)", lines, ok)
	}
	for i, r := range referees {
		wantNeither(t, fmt.Sprintf("the referee's request %d", i), r, lines)
	}
	for i, want := range []bool{true, false, true, false, true} {
		if got := hasTool(phases[i], "mcp_call"); got != want {
			t.Errorf("author request %d (%s) offers mcp_call %v, want %v: %v", i, phases[i].Envelope.Phase, got, want, defNames(phases[i]))
		}
		if _, _, _, ok := indexOf(t, phases[i]); ok != want {
			t.Errorf("author request %d (%s) carries the index %v, want %v", i, phases[i].Envelope.Phase, ok, want)
		}
	}
	for _, i := range []int{1, 3} {
		what := fmt.Sprintf("the %s's continuation at the bound", phases[i].Envelope.Phase)
		wantNeither(t, what, phases[i], lines)
		if len(phases[i].Tools) != 0 || !strings.Contains(requestText(phases[i]), "No further lookups are available in this phase") {
			t.Fatalf("%s is not the tool-limit request: %v %q", what, indexToolNames(phases[i]), requestText(phases[i]))
		}
	}
	// As the model received them, in the continuation that followed each
	// phase's step: the proposal's carries a1 and a2, the critique's a3 and
	// a4, the integration's a5 and a6, each the journaled call's under its
	// own call's id, status, code and body alike. The proposal's and the
	// critique's refusals, a1 and a3, are the fixed text under code
	// mcp_not_offered through mcp_call.
	wantDeliveredAsJournaled(t, h, "the proposal's continuation", phases[1], calls[:2])
	wantDeliveredAsJournaled(t, h, "the critique's continuation", phases[3], calls[2:4])
	wantDeliveredAsJournaled(t, h, "the integration's continuation", phases[5], calls[4:])
	for _, tc := range []struct {
		phase int
		id    string
	}{{1, "a1"}, {3, "a3"}} {
		want := deliveredResult{id: tc.id, call: "mcp_call", status: "error", code: "mcp_not_offered", body: mcpNotOfferedText}
		if d := deliveredResults(t, phases[tc.phase]); len(d) != 2 || d[0] != want {
			t.Fatalf("the %s delivered %+v, want the refusal %+v first", phases[tc.phase].Envelope.Phase, d, want)
		}
	}
	set := effectSet(t, h, turn)
	if len(set.Effects) != 1 {
		t.Fatalf("%d effects staged, want 1", len(set.Effects))
	}
	// Only the two reads were sent; the effect was not.
	if seam.sent() != 2 || seam.calls[0].Tool != "fanout" || seam.calls[1].Tool != "fanout" {
		t.Fatalf("sent %d before apply: %+v", seam.sent(), seam.calls)
	}
	// The live counts at the end of each phase, each phase counted in its own
	// scope: in the proposal and the critique the read alone took an MCP call
	// and the refusal and the read took the two role calls; in integration
	// the staged effect alone took an MCP call, the second call at the
	// allowance took none and left the counter there, and both took a role
	// call.
	counts.want(t, liveCounts{mcp: 1, role: 2}, liveCounts{mcp: 1, role: 2}, liveCounts{mcp: 1, role: 2})
	// The effect's line is the integrator's alone: across the other
	// proposer's proposal, critique and review, neither it nor alpha's
	// pinned definition appears anywhere but as the staged effect's pinned
	// definition in the review's effect block.
	wantNoCrossEgress(t, h, map[string][]string{"author>reviewer": {"docs/alpha effect: searches"}, "reviewer>author": nil})
}

// A deferred effect tool resolved by index and refused against its schema
// carries the direct call's diagnostic and the sentence naming mcp_describe.
func TestMCPCallByIndexEffectSchemaRefusalNamesDescribe(t *testing.T) {
	run := func(roster, name, args string) (string, deliveredResult) {
		c := mcpCallHarness{roster: roster, scripts: map[string][]fake.Step{
			"author":   {toolStepWith(call("a1", name, args)), enginetest.Reply(authorText)},
			"reviewer": {approveStep()},
		}}
		h, seam := c.start(t)
		reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		calls, err := h.Store.ToolCallsByTurn(reply.TurnID, "author")
		if err != nil {
			t.Fatal(err)
		}
		wantCodes(t, calls, "mcp_arguments_invalid")
		if seam.sent() != 0 {
			t.Fatalf("%d sent", seam.sent())
		}
		// As the model received it: the refusal as journaled, under a1.
		next := requestsOf(h, "author")[1]
		wantDeliveredAsJournaled(t, h, "the author's next request", next, calls)
		return mcpResultText(t, h, calls[0]), deliveredResults(t, next)[0]
	}
	direct, directDelivered := run(mcpEffectRoster, "mcp_0_alpha", `{"q":17}`)
	indexed, indexedDelivered := run(deferredEffectRoster, "mcp_call", `{"server":"docs","tool":"alpha","arguments":{"q":17}}`)
	if want := direct + " The tool mcp_describe returns the definition of the tool."; indexed != want {
		t.Fatalf("by index %q, want %q", indexed, want)
	}
	// Delivered as the direct refusal is, id, status and code alike, with
	// the built-in's name and the one sentence added.
	want := asByIndex(directDelivered)
	want.body += " The tool mcp_describe returns the definition of the tool."
	if indexedDelivered != want {
		t.Fatalf("delivered by index %+v, want %+v", indexedDelivered, want)
	}
}

// A reviewer is offered mcp_call for its own deferred tool and cannot stage
// the author's deferred effect through it: the call is mcp_not_offered, takes
// a role call and no mcp.max_reviewer_calls, and nothing is staged or sent.
func TestMCPCallByIndexReviewerCannotStageAnEffect(t *testing.T) {
	roster := strings.Replace(mcpEffectRoster, "tools = [\"mcp:docs\"]\n",
		"tools = [\"mcp:docs/alpha\"]\nreviewer_tools = [\"mcp:docs/fanout\"]\nmcp_deferred = [\"docs\"]\n", 1)
	alpha := `{"server":"docs","tool":"alpha","arguments":{"q":"a"}}`
	fanout := `{"server":"docs","tool":"fanout","arguments":{"v":[1]}}`
	// The reviewer's live counts are read as its verdict is requested, after
	// the step and every charge it could have made.
	var h *enginetest.Harness
	live := make(chan liveCounts, 1)
	c := mcpCallHarness{roster: roster, scripts: map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), allowReply()},
		"reviewer": {toolStepWith(call("r1", "mcp_call", alpha), call("r2", "mcp_call", alpha),
			call("r3", "mcp_call", fanout), call("r4", "mcp_call", fanout)), reviewerCountsAt(approveStep(), &h, live)},
	}}
	h, seam := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	calls, err := h.Store.ToolCallsByTurn(reply.TurnID, "reviewer")
	if err != nil {
		t.Fatal(err)
	}
	// The two refusals took no reviewer MCP call: the first fanout is the
	// reviewer's one, the second finds it used.
	wantCodes(t, calls, "mcp_not_offered", "mcp_not_offered", "", "mcp_call_limit")
	if got := mcpResultText(t, h, calls[3]); !strings.Contains(got, "(mcp.max_reviewer_calls)") {
		t.Fatalf("call %q, want it to name mcp.max_reviewer_calls", got)
	}
	// As the reviewer received them: its next request carries the four
	// results, each the journaled call's under its own call's id; the two
	// refusals are the fixed text under code mcp_not_offered.
	next := requestsOf(h, "reviewer")[1]
	wantDeliveredAsJournaled(t, h, "the reviewer's next request", next, calls)
	delivered := deliveredResults(t, next)
	for i, id := range []string{"r1", "r2"} {
		if want := (deliveredResult{id: id, call: "mcp_call", status: "error", code: "mcp_not_offered", body: mcpNotOfferedText}); delivered[i] != want {
			t.Fatalf("the reviewer was delivered %+v, want the refusal %+v", delivered[i], want)
		}
	}
	// A turn that staged nothing has no effect set.
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		set, err := tx.EffectSet(reply.TurnID)
		if err == nil && len(set.Effects) != 0 {
			t.Fatalf("%d effects staged by a reviewer", len(set.Effects))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if seam.sent() != 1 || seam.calls[0].Tool != "fanout" {
		t.Fatalf("sent %d: %+v", seam.sent(), seam.calls)
	}
	// The sent read alone took the reviewer's one MCP call; the two refusals
	// took none and the call at the allowance left the counter there. All
	// four took one of the reviewer's role calls.
	if n := <-live; n.mcp != 1 || n.role != 4 {
		t.Fatalf("the reviewer's live counts are %d MCP calls and %d role calls, want 1 and 4", n.mcp, n.role)
	}
	// Each participant holds a deferred tool the other lacks: the author's
	// effect line and alpha's pinned definition reach no reviewer request,
	// and the reviewer's read line and fanout's pinned definition reach no
	// author request, the referee's included.
	wantNoCrossEgress(t, h, map[string][]string{"author>reviewer": {"docs/alpha effect: searches"}, "reviewer>author": {"docs/fanout read: deep"}})
}

// The next turn's history document carries an effect staged by index as it
// carries the same effect staged directly.
func TestMCPCallByIndexEffectHistoryMatchesDirect(t *testing.T) {
	history := func(roster, name, args string) string {
		c := mcpCallHarness{roster: roster, scripts: map[string][]fake.Step{
			"author":   {toolStepWith(call("a1", name, args)), enginetest.Reply(authorText), enginetest.Reply(authorText)},
			"reviewer": {approveStep(), approveStep()},
		}}
		h, _ := c.start(t)
		ws := workspaceDir(t)
		r1, err := h.Engine.Submit(toolReq("s1", "mcpreview", ws))
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, r1.TurnID, engine.StateApproved, "all_approved")
		first, err := h.Store.GetTurn(r1.TurnID)
		if err != nil {
			t.Fatal(err)
		}
		conv := first.ConversationID
		preset := "mcpreview"
		r2, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "again", Preset: &preset, Workspace: ws, ConversationID: &conv})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := h.Store.HistoryDocument(r2.ContextHash)
		if err != nil {
			t.Fatal(err)
		}
		// The second turn ends before the harness closes its journal.
		wantEnd(t, h, r2.TurnID, engine.StateApproved, "all_approved")
		// The effect's id is derived from the turn; the rest must match.
		doc := strings.ReplaceAll(string(raw), r1.TurnID, "TURN")
		return regexp.MustCompile(`id 32\n[0-9a-f]{32}`).ReplaceAllString(doc, "id 32\nEFFECT")
	}
	got := history(deferredEffectRoster, "mcp_call", `{"server":"docs","tool":"alpha","arguments":{"q":"a"}}`)
	want := history(mcpEffectRoster, "mcp_0_alpha", `{"q":"a"}`)
	if got != want {
		t.Fatalf("history differs:\nby index %s\ndirect   %s", got, want)
	}
	if !strings.Contains(got, "alpha") {
		t.Fatalf("history does not carry the staged effect: %s", got)
	}
}
