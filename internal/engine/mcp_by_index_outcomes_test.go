package engine_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/auth"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// Every outcome a call by index can end in, and what each counts (v13 delta,
// section 4, "Counting"). The role's call is charged in the tool step, as the
// call enters its tool; the MCP call is charged in the deterministic checks,
// once they pass and the allowance has room. Each test here reads both live
// counters as the caller's answer is requested, after the step and every
// charge it could have made, and asserts the exact figures for an outcome
// that the other tests of this milestone reach without reading them: a call
// refused for want of room, a sent call whatever its reply, a preflight
// refusal, a closed local gate, a server without an identity, and
// the outcomes of staging an effect.

// authorCountsAt is the author's step s that, as it is answered, sends the
// author's live MCP count and role call count on ch.
func authorCountsAt(s fake.Step, h **enginetest.Harness, ch chan<- liveCounts) fake.Step {
	return probed(s, func(transport.CompleteRequest) {
		ch <- liveCounts{mcp: (*h).Engine.MCPCallsUsed("author"), role: (*h).Engine.AuthorCallsUsed()}
	})
}

// reviewRun is a review turn whose author made the calls of one step and
// answered, with the author's live counts read as it answered.
type reviewRun struct {
	h     *enginetest.Harness
	seam  *mcpSeam
	turn  string
	calls []journal.ToolCall
	live  liveCounts
}

// runReviewCalls runs the review preset mcpreview of c's roster with the
// author's calls specs in one step, c's referee replies after it, and the
// reviewer approving.
func runReviewCalls(t *testing.T, c mcpCallHarness, specs ...string) reviewRun {
	t.Helper()
	var h *enginetest.Harness
	live := make(chan liveCounts, 1)
	c.scripts = mcpAuthorCalls(c.referee, specs...)
	author := c.scripts["author"]
	author[len(author)-1] = authorCountsAt(author[len(author)-1], &h, live)
	c.scripts["reviewer"] = []fake.Step{approveStep()}
	h, seam := c.start(t)
	turn := submitIndexed(t, h, "mcpreview")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	run := reviewRun{h: h, seam: seam, turn: turn, calls: toolCalls(t, h, turn), live: liveCounts{mcp: -1, role: -1}}
	select {
	case run.live = <-live:
	default:
	}
	return run
}

// wantNothingStaged fails if the turn has an effect set with any effect: a
// turn that staged nothing has none.
func wantNothingStaged(t *testing.T, who string, h *enginetest.Harness, turn string) {
	t.Helper()
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		if set, err := tx.EffectSet(turn); err == nil && len(set.Effects) != 0 {
			t.Fatalf("%s: %d effects staged, want none", who, len(set.Effects))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// wantLive fails unless the live counts read as the answer was requested are
// exactly mcp and role.
func wantLive(t *testing.T, who string, got liveCounts, mcp, role int) {
	t.Helper()
	if got.mcp != mcp || got.role != role {
		t.Fatalf("%s: live MCP count %d and role count %d, want %d and %d", who, got.mcp, got.role, mcp, role)
	}
}

// A call refused for want of room, before it enters its tool, counts nothing:
// with the floor above every allowance the author's context can give, a
// describe and a valid call by index are each answered context_limit, not
// entered, contacting no server and asking no referee, and the live counters
// read as the author's answer is requested hold no role call and no MCP call.
func TestMCPByIndexRefusedForWantOfRoomCountsNothing(t *testing.T) {
	c := mcpCallHarness{
		roster:  strings.Replace(mcpIndexRoster, "max_result_bytes = 1000", "max_result_bytes = 65536\nresult_floor_bytes = 65536", 1),
		referee: []fake.Step{},
		options: []enginetest.Option{enginetest.WithContextBound("author", 30000)},
	}
	r := runInnerCallsWith(t, c, "mcpsolo", `mcp_describe|{"server":"docs","tool":"alpha"}`, byIndexSpec(`{"q":"a"}`))
	wantCodes(t, r.calls, tools.ErrCodeContextLimit, tools.ErrCodeContextLimit)
	for i, c := range r.calls {
		if res := c.Result; res.Entered == nil || *res.Entered || res.ResultLimit == nil || res.LimitSource == nil || *res.LimitSource != journal.LimitSourceAllowance {
			t.Fatalf("call %d: %+v, want not entered, refused the allowance", i, res)
		}
	}
	if r.seam.sent() != 0 || r.seam.preflight != 0 {
		t.Fatalf("%d sent and %d preflights, want none", r.seam.sent(), r.seam.preflight)
	}
	// As the model received them: the fixed answer under each call's id,
	// through the built-in that made it.
	wantDeliveredAsJournaled(t, r.h, "the next request", lastRequestOf(r.h, "author"), r.calls)
	for i, d := range r.delivered(t) {
		if d.code != tools.ErrCodeContextLimit || d.body != noAllowanceText {
			t.Fatalf("call %d was delivered as %+v, want the fixed no-allowance answer", i, d)
		}
	}
	// Neither call entered its tool: no role call and no MCP call, in the
	// live counters and in the account.
	if r.mcpUsed != 0 || r.roleUsed != 0 {
		t.Fatalf("live MCP count %d and role count %d, want 0 and 0", r.mcpUsed, r.roleUsed)
	}
	if acct, ok := accountOf(t, r.h, r.turn, 0); !ok || acct.Figures == nil || acct.Figures.Calls != 0 {
		t.Fatalf("account %+v, want figures with 0 role calls", acct)
	}
}

// postSendRoster allows the calls of TestMCPCallByIndexAfterTheSendCountsAsSent.
func postSendRoster(roster string) string {
	roster = strings.Replace(roster, "max_calls = 4\n", "max_calls = 20\n", 1)
	return strings.Replace(roster, "[tools]\n", "[tools]\nmax_calls_per_turn = 20\n", 1)
}

// postSendReply answers each call by the kind its argument names, so that one
// script ends in every outcome a sent call has after the send.
func postSendReply(_ context.Context, req engine.MCPCallRequest) mcp.CallReply {
	args := string(req.Args)
	switch {
	case strings.Contains(args, `"big"`):
		return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: strings.Repeat("r", 1001)}}
	case strings.Contains(args, `"err"`):
		return mcp.CallReply{Kind: mcp.CallServerError, Sent: true, Rendered: mcp.Rendered{Text: mcp.ErrorLine + "\nnope"}}
	case strings.Contains(args, `"input"`):
		return mcp.CallReply{Kind: mcp.CallInputRequired, Sent: true}
	case strings.Contains(args, `"task"`):
		return mcp.CallReply{Kind: mcp.CallTask, Sent: true}
	case strings.Contains(args, `"mal"`):
		return mcp.CallReply{Kind: mcp.CallMalformed, Sent: true, Err: errors.New("unexpected end of JSON input")}
	case strings.Contains(args, `"proto"`):
		return mcp.CallReply{Kind: mcp.CallProtocolError, Sent: true, Error: &mcp.AnswerError{Code: -32602, Message: "no"}}
	case strings.Contains(args, `"trans"`):
		return mcp.CallReply{Kind: mcp.CallTransport, Sent: true, Err: errors.New("connection reset")}
	case strings.Contains(args, `"cancel"`):
		return mcp.CallReply{Kind: mcp.CallCancelled, Sent: true, Err: context.Canceled}
	case strings.Contains(args, `"timeout"`):
		return mcp.CallReply{Kind: mcp.CallCancelled, Sent: true, Err: context.DeadlineExceeded}
	case strings.Contains(args, `"gone"`):
		return mcp.CallReply{Kind: mcp.CallNotSent, Err: errors.New("token refresh failed")}
	case strings.Contains(args, `"login"`):
		return mcp.CallReply{Kind: mcp.CallNotSent, Err: auth.ErrLoginUnusable}
	case strings.Contains(args, `"scope"`):
		return mcp.CallReply{Kind: mcp.CallNotSent, Err: &auth.MissingScopeError{Scope: "read"}}
	}
	return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "found it"}}
}

// A call that passes the checks and the referee is charged one MCP call and
// one role call before it is sent, and nothing after the send changes either:
// a result, a result over tools.max_result_bytes, a server-marked error, a
// reply asking for input, one deferring to a task, a malformed reply, a
// protocol error, a transport failure, a cancelled call, a timed-out one, one
// the seam could not send, one whose login was unusable and one whose token
// lacked a scope each leave the counters where the charge put them, by index
// as directly, and each is delivered as the direct call's is.
func TestMCPCallByIndexAfterTheSendCountsAsSent(t *testing.T) {
	kinds := []string{"ok", "big", "err", "input", "task", "mal", "proto", "trans", "cancel", "timeout", "gone", "login", "scope"}
	var byIndex, direct []string
	var referee []fake.Step
	for _, k := range kinds {
		byIndex = append(byIndex, byIndexSpec(`{"q":"`+k+`"}`))
		direct = append(direct, directSpec(`{"q":"`+k+`"}`))
		referee = append(referee, allowReply())
	}
	got := runInnerCallsWith(t, mcpCallHarness{roster: postSendRoster(mcpIndexRoster), reply: postSendReply, referee: referee}, "mcpsolo", byIndex...)
	want := runInnerCallsWith(t, mcpCallHarness{roster: postSendRoster(directRoster), reply: postSendReply, referee: referee}, "mcpsolo", direct...)
	for who, r := range map[string]innerRun{"by index": got, "direct": want} {
		wantCodes(t, r.calls, "", "mcp_result_too_large", "mcp_server_error", "mcp_input_required", "mcp_task_deferred",
			"mcp_malformed_reply", "mcp_protocol_error", "mcp_transport_error", "mcp_cancelled", "mcp_timeout", "mcp_not_sent", "mcp_login_unusable", "mcp_missing_scope")
		if r.seam.sent() != len(kinds) || r.seam.preflight != len(kinds) {
			t.Fatalf("%s: sent %d and %d preflights, want %d each", who, r.seam.sent(), r.seam.preflight, len(kinds))
		}
		// Every call was charged before its send, and no reply gave a charge
		// back or added one.
		if r.mcpUsed != len(kinds) || r.roleUsed != len(kinds) || r.roleCalls(t) != len(kinds) {
			t.Fatalf("%s: live MCP count %d, role count %d (account %d), want %d each", who, r.mcpUsed, r.roleUsed, r.roleCalls(t), len(kinds))
		}
	}
	// The journal holds one MCP call per send, the last three abandoned as
	// not sent.
	recorded := mcpCallsOf(t, got.h, got.turn)
	if len(recorded) != len(kinds) {
		t.Fatalf("%d mcp calls, want %d", len(recorded), len(kinds))
	}
	for _, rec := range recorded[len(kinds)-3:] {
		if rec.State != journal.MCPStateAbandoned {
			t.Fatalf("mcp calls %+v, want the last three abandoned", recorded)
		}
	}
	// As the model received them: each the journaled call's and the direct
	// run's, the built-in's name apart.
	wantDeliveredAsDirect(t, got, want)
}

// A call the preflight refuses was charged before it: one MCP call and one
// role call, by index as directly, and nothing is sent or put to the referee.
func TestMCPCallByIndexPreflightRefusalTakesTheMCPCall(t *testing.T) {
	refuse := func(_ context.Context, req engine.MCPCallRequest) error {
		if strings.Contains(string(req.Args), `"no"`) {
			return errors.New("the server's login is not usable")
		}
		return nil
	}
	got := runInnerCallsWith(t, mcpCallHarness{roster: mcpIndexRoster, preflight: refuse, referee: []fake.Step{allowReply()}}, "mcpsolo",
		byIndexSpec(`{"q":"no"}`), byIndexSpec(`{"q":"ok"}`))
	want := runInnerCallsWith(t, mcpCallHarness{roster: directRoster, preflight: refuse, referee: []fake.Step{allowReply()}}, "mcpsolo",
		directSpec(`{"q":"no"}`), directSpec(`{"q":"ok"}`))
	for who, r := range map[string]innerRun{"by index": got, "direct": want} {
		wantCodes(t, r.calls, "mcp_refused", "")
		if body := mcpResultText(t, r.h, r.calls[0]); !strings.Contains(body, "the call was refused: the server's login is not usable") {
			t.Fatalf("%s: refusal %q", who, body)
		}
		// Both preflights ran; the refused call was not sent and the referee
		// decided the second alone.
		if r.seam.preflight != 2 || r.seam.sent() != 1 || len(r.payloads) != 1 {
			t.Fatalf("%s: %d preflights, %d sent, %d referee payloads, want 2, 1 and 1", who, r.seam.preflight, r.seam.sent(), len(r.payloads))
		}
		// The refusal came after the charge: two MCP calls and two role calls.
		if r.mcpUsed != 2 || r.roleUsed != 2 || r.roleCalls(t) != 2 {
			t.Fatalf("%s: live MCP count %d, role count %d (account %d), want 2 each", who, r.mcpUsed, r.roleUsed, r.roleCalls(t))
		}
	}
	wantDeliveredAsDirect(t, got, want)
}

// localIndexRoster adds a local server, deferred in a preset of its own, to
// mcpIndexRoster.
var localIndexRoster = mcpIndexRoster + `
[mcp.loc]
transport = "stdio"
command = "loc-server"
timeout_s = 1
[mcp.loc.tools]
alpha = "read"

[presets.locidx]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:loc"]
mcp_deferred = ["loc"]
`

// A call by index to a local server whose gate closed is not sent, after the
// charge: one MCP call and one role call, no preflight and nothing sent.
func TestMCPCallByIndexOfAClosedLocalGateTakesTheMCPCall(t *testing.T) {
	var h *enginetest.Harness
	live := make(chan liveCounts, 1)
	step := toolStepWith(call("c0", "mcp_call", `{"server":"loc","tool":"alpha","arguments":{"q":"a"}}`))
	step.Build = func(transport.CompleteRequest) string {
		h.Engine.ExecGate().Close("another call: containment not confirmed empty")
		return toolStepText
	}
	c := mcpCallHarness{roster: localIndexRoster, pin: []string{"docs", "loc"},
		scripts: map[string][]fake.Step{"author": {step, authorCountsAt(enginetest.Reply(authorText), &h, live)}}}
	h, seam := c.start(t)
	turn := submitIndexed(t, h, "locidx")
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, turn)
	wantCodes(t, calls, "mcp_not_sent")
	if body := mcpResultText(t, h, calls[0]); !strings.Contains(body, "the call was not sent: containment_unverified:") {
		t.Fatalf("refusal %q", body)
	}
	if seam.preflight != 0 || seam.sent() != 0 {
		t.Fatalf("%d preflights and %d sent, want none", seam.preflight, seam.sent())
	}
	wantDeliveredAsJournaled(t, h, "the next request", lastRequestOf(h, "author"), calls)
	// The gate is read after the charge: one MCP call and one role call.
	wantLive(t, "closed gate", <-live, 1, 1)
	if acct, ok := accountOf(t, h, turn, 0); !ok || acct.Figures == nil || acct.Figures.Calls != 1 {
		t.Fatalf("account %+v, want 1 role call", acct)
	}
}

// noIdentity is a listing that records no identity for its server.
func noIdentity(l engine.MCPListed) engine.MCPListed {
	l.Identity = ""
	return l
}

// A call by index to a server with no recorded identity for the turn is
// refused after the charge, a read and an effect alike: one MCP call and one
// role call, no preflight, nothing sent and nothing staged.
func TestMCPCallByIndexWithoutAServerIdentityTakesTheMCPCall(t *testing.T) {
	t.Run("read", func(t *testing.T) {
		got := runInnerCallsWith(t, mcpCallHarness{roster: mcpIndexRoster, listed: noIdentity, referee: []fake.Step{}}, "mcpsolo", byIndexSpec(`{"q":"a"}`))
		want := runInnerCallsWith(t, mcpCallHarness{roster: directRoster, listed: noIdentity, referee: []fake.Step{}}, "mcpsolo", directSpec(`{"q":"a"}`))
		for who, r := range map[string]innerRun{"by index": got, "direct": want} {
			wantCodes(t, r.calls, "mcp_no_server_identity")
			if r.seam.preflight != 0 || r.seam.sent() != 0 {
				t.Fatalf("%s: %d preflights and %d sent, want none", who, r.seam.preflight, r.seam.sent())
			}
			if r.mcpUsed != 1 || r.roleUsed != 1 || r.roleCalls(t) != 1 {
				t.Fatalf("%s: live MCP count %d, role count %d (account %d), want 1 each", who, r.mcpUsed, r.roleUsed, r.roleCalls(t))
			}
		}
		wantDeliveredAsDirect(t, got, want)
	})
	t.Run("effect", func(t *testing.T) {
		got := runReviewCalls(t, mcpCallHarness{roster: deferredEffectRoster, listed: noIdentity}, `mcp_call|`+byIndexOrDirectArgs("mcp_call"))
		want := runReviewCalls(t, mcpCallHarness{roster: mcpEffectRoster, listed: noIdentity}, `mcp_0_alpha|`+byIndexOrDirectArgs("mcp_0_alpha"))
		for who, r := range map[string]reviewRun{"by index": got, "direct": want} {
			wantCodes(t, r.calls, "mcp_no_server_identity")
			if r.seam.preflight != 0 || r.seam.sent() != 0 {
				t.Fatalf("%s: %d preflights and %d sent, want none", who, r.seam.preflight, r.seam.sent())
			}
			wantNothingStaged(t, who, r.h, r.turn)
			wantLive(t, who, r.live, 1, 1)
		}
		if g, w := mcpResultText(t, got.h, got.calls[0]), mcpResultText(t, want.h, want.calls[0]); g != w {
			t.Fatalf("refusal by index %q, direct %q", g, w)
		}
	})
}

// stagingRoster bounds the staged effects to one and strings to ten bytes.
func stagingRoster(roster string) string {
	return strings.Replace(roster, "max_calls = 4\n", "max_calls = 4\nmax_effects = 1\nmax_string_bytes = 10\n", 1)
}

// Every outcome of mcp_call of an effect tool counts as the direct call's: a
// staging and a staging refused at mcp.max_effects take one MCP call and one
// role call each, as does one a pre-send check refuses; inner arguments the
// schema refuses, that have no canonical form or that are over
// mcp.max_argument_bytes take one role call and no MCP call; a staging when
// the allowance is used up is refused and the counter does not advance. The
// live counters, read as the author's answer is requested, hold the same
// figures by index as directly.
func TestMCPCallByIndexEffectOutcomesCountAsDirect(t *testing.T) {
	inner := []string{
		`{"q":"a"}`,                // staged as e1: one MCP call
		`{"q":"b"}`,                // refused at mcp.max_effects: one MCP call
		`{"q":1}`,                  // refused by the schema: none
		`{"q":"0123456789abcdef"}`, // refused by a pre-send check: one MCP call
		`null`,                     // no canonical form: none
		`{"q":"` + strings.Repeat("x", 70) + `"}`, // over mcp.max_argument_bytes: none
		`{"q":"c"}`, // refused at mcp.max_effects: the fourth and last MCP call
		`{"q":"d"}`, // the allowance is used up: refused, none
	}
	var byIndex, direct []string
	for _, in := range inner {
		byIndex = append(byIndex, `mcp_call|{"server":"docs","tool":"alpha","arguments":`+in+`}`)
		direct = append(direct, "mcp_0_alpha|"+in)
	}
	got := runReviewCalls(t, mcpCallHarness{roster: stagingRoster(deferredEffectRoster)}, byIndex...)
	want := runReviewCalls(t, mcpCallHarness{roster: stagingRoster(mcpEffectRoster)}, direct...)
	for who, r := range map[string]reviewRun{"by index": got, "direct": want} {
		wantCodes(t, r.calls, "", "mcp_effect_limit", "mcp_arguments_invalid", "mcp_refused", "mcp_arguments_malformed",
			"mcp_arguments_too_large", "mcp_effect_limit", "mcp_call_limit")
		if r.seam.sent() != 0 || r.seam.preflight != 0 {
			t.Fatalf("%s: %d sent and %d preflights before apply, want none", who, r.seam.sent(), r.seam.preflight)
		}
		if set := effectSet(t, r.h, r.turn); len(set.Effects) != 1 {
			t.Fatalf("%s: %d effects staged, want e1 alone", who, len(set.Effects))
		}
		// The staging, both refusals at the effect bound and the pre-send
		// refusal took the four MCP calls; the refusal at the allowance left
		// the counter there; every call took one of the role's.
		wantLive(t, who, r.live, 4, 8)
		if acct, ok := accountOf(t, r.h, r.turn, 0); !ok || acct.Figures == nil || acct.Figures.Calls != 8 {
			t.Fatalf("%s: account %+v, want 8 role calls", who, acct)
		}
	}
	// Each refusal is the direct call's, the schema refusal with the one
	// sentence about mcp_describe added.
	for i := range inner {
		g, w := mcpResultText(t, got.h, got.calls[i]), mcpResultText(t, want.h, want.calls[i])
		if i == 2 {
			w += mcpSchemaHint
		}
		if g != w {
			t.Fatalf("call %d: result by index %q, direct %q", i, g, w)
		}
	}
	wantDeliveredAsJournaled(t, got.h, "the author's next request", requestsOf(got.h, "author")[1], got.calls)
}

// mcpSchemaHint is the one sentence a schema refusal by index adds.
const mcpSchemaHint = " The tool mcp_describe returns the definition of the tool."

// A staging whose acknowledgement is over tools.max_result_bytes stages
// nothing and is refused after the charge: one MCP call and one role call, by
// index as directly.
func TestMCPCallByIndexStagingAcknowledgementOverTheBoundTakesTheMCPCall(t *testing.T) {
	small := func(roster string) string {
		return strings.Replace(roster, "max_result_bytes = 1000", "max_result_bytes = 60", 1)
	}
	got := runReviewCalls(t, mcpCallHarness{roster: small(deferredEffectRoster)}, `mcp_call|`+byIndexOrDirectArgs("mcp_call"))
	want := runReviewCalls(t, mcpCallHarness{roster: small(mcpEffectRoster)}, `mcp_0_alpha|`+byIndexOrDirectArgs("mcp_0_alpha"))
	for who, r := range map[string]reviewRun{"by index": got, "direct": want} {
		wantCodes(t, r.calls, tools.ErrCodeTooLarge)
		if body := mcpResultText(t, r.h, r.calls[0]); body != tools.TooLargeText(60) {
			t.Fatalf("%s: refusal %q, want the size error", who, body)
		}
		wantNothingStaged(t, who, r.h, r.turn)
		if strings.Contains(requestText(requestsOf(r.h, "reviewer")[0]), "BEGIN EFFECT") {
			t.Fatalf("%s: the reviewer's request carries an effect", who)
		}
		wantLive(t, who, r.live, 1, 1)
	}
}

// bigAlpha is docs/alpha with a description of 15,000 bytes: a definition
// within tools.max_result_bytes of the allowance fixture and over the
// allowance it gives.
func bigAlpha() string { return mcpToolJSON("alpha", strings.Repeat("d", 15000)) }

// allowanceHarness is roster under the fixture in which the allowance, and not
// the configured limit, sets each call's result limit: tools.max_result_bytes
// 65536, the floor 512 and the author's context bound 30000, which leaves an
// allowance of a few thousand bytes for a call of the step.
func allowanceHarness(roster string) mcpCallHarness {
	return mcpCallHarness{
		roster:  strings.Replace(roster, "max_result_bytes = 1000", "max_result_bytes = 65536\nresult_floor_bytes = 512", 1),
		pin:     []string{"docs", "wiki"},
		referee: []fake.Step{},
		options: []enginetest.Option{enginetest.WithContextBound("author", 30000)},
	}
}

// wantEnteredUnder fails unless the call's result records that the call
// entered its tool under a limit of the given source, and returns that limit.
func wantEnteredUnder(t *testing.T, who string, c journal.ToolCall, source string) int {
	t.Helper()
	r := c.Result
	if r == nil || r.Entered == nil || !*r.Entered || r.ResultLimit == nil || r.LimitSource == nil || *r.LimitSource != source {
		t.Fatalf("%s: call %s result %+v, want entered under a limit the %s set", who, c.ProviderCallID, r, source)
	}
	return int(*r.ResultLimit)
}

// contextLimitBody parses the fixed text of a result over an allowance-set
// limit into the size it states and the allowance.
var contextLimitBody = regexp.MustCompile(`\Athe result is (\d+) bytes and the allowance is (\d+) bytes\z`)

// wantContextLimitOf fails unless the delivered result d is the fixed
// context_limit text under the call's id, stating a size over the limit and
// the limit itself; size, when not zero, is the size it must state.
func wantContextLimitOf(t *testing.T, who string, d deliveredResult, c journal.ToolCall, limit, size int) {
	t.Helper()
	if d.id != c.ProviderCallID || d.status != "error" || d.code != tools.ErrCodeContextLimit {
		t.Fatalf("%s: delivered %+v, want context_limit under %s", who, d, c.ProviderCallID)
	}
	m := contextLimitBody.FindStringSubmatch(d.body)
	if m == nil {
		t.Fatalf("%s: delivered body %q, want the fixed context-limit text", who, d.body)
	}
	stated, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatal(err)
	}
	allowance, err := strconv.Atoi(m[2])
	if err != nil {
		t.Fatal(err)
	}
	if allowance != limit || stated <= limit || (size != 0 && stated != size) {
		t.Fatalf("%s: delivered %q states %d bytes against %d, want %d bytes over the limit %d", who, d.body, stated, allowance, size, limit)
	}
}

// A resolved mcp_describe whose pinned definition is over the limit the
// allowance set, within tools.max_result_bytes, is the context_limit error:
// entered, under a limit the allowance set, delivered as the fixed text
// stating the definition's size and the allowance, with no byte of the
// definition in the request, and it counts as any resolved describe does:
// one of the role's calls and no MCP call, in the live counters read as the
// author's answer is requested.
func TestMCPDescribeOverTheAllowanceIsContextLimit(t *testing.T) {
	c := allowanceHarness(mcpIndexRoster)
	c.alpha = bigAlpha()
	r := runInnerCallsWith(t, c, "mcpsolo", `mcp_describe|{"server":"docs","tool":"alpha"}`)
	wantCodes(t, r.calls, tools.ErrCodeContextLimit)
	limit := wantEnteredUnder(t, "describe", r.calls[0], journal.LimitSourceAllowance)
	pinned := string(mcpDef(t, bigAlpha()).Bytes)
	if limit < 512 || limit >= len(pinned) {
		t.Fatalf("the allowance set a limit of %d, want one from the floor up to below the %d-byte definition", limit, len(pinned))
	}
	// Nothing left the engine and no referee was asked.
	if r.seam.sent() != 0 || r.seam.preflight != 0 {
		t.Fatalf("%d sent and %d preflights, want none", r.seam.sent(), r.seam.preflight)
	}
	// As the model received it: the one tool result is the fixed text under
	// the describe's id, stating the definition's size and the allowance.
	req := lastRequestOf(r.h, "author")
	wantDeliveredAsJournaled(t, r.h, "the next request", req, r.calls)
	delivered := deliveredResults(t, req)
	if len(delivered) != 1 {
		t.Fatalf("the next request carries %d tool results, want 1", len(delivered))
	}
	wantContextLimitOf(t, "describe", delivered[0], r.calls[0], limit, len(pinned))
	// The index line carries the description's first 160 bytes as its
	// summary by design; a longer run of it could come from the definition
	// alone.
	text := requestText(req)
	for _, leak := range []string{`"inputSchema"`, `"name":"alpha"`, `"description"`, `"properties"`, strings.Repeat("d", 200)} {
		if strings.Contains(text, leak) {
			t.Fatalf("the next request carries %q of the definition", leak)
		}
	}
	// The live counters, read as the author's answer is requested: one of
	// the role's calls, no MCP call, as for any resolved describe.
	if r.mcpUsed != 0 || r.roleUsed != 1 || r.roleCalls(t) != 1 {
		t.Fatalf("live MCP count %d and role count %d (account %d), want 0 and 1", r.mcpUsed, r.roleUsed, r.roleCalls(t))
	}
}

// overLimitReply answers a call by the kind its argument names: a rendered
// result of 60,000 bytes, a reply that asks for input, or a token lacking a
// scope whose name is 60,000 bytes, so that the text the engine answers with
// is over any allowance a context bound of 30000 tokens can give.
func overLimitReply(_ context.Context, req engine.MCPCallRequest) mcp.CallReply {
	args := string(req.Args)
	switch {
	case strings.Contains(args, `"big"`):
		return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: strings.Repeat("r", 60000)}}
	case strings.Contains(args, `"input"`):
		return mcp.CallReply{Kind: mcp.CallInputRequired, Sent: true}
	case strings.Contains(args, `"scope"`):
		return mcp.CallReply{Kind: mcp.CallNotSent, Err: &auth.MissingScopeError{Scope: strings.Repeat("s", 60000)}}
	}
	return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "found it"}}
}

// longRefusal refuses a call whose argument is "no" with a reason of the
// given length.
func longRefusal(n int) func(context.Context, engine.MCPCallRequest) error {
	return func(_ context.Context, req engine.MCPCallRequest) error {
		if strings.Contains(string(req.Args), `"no"`) {
			return errors.New(strings.Repeat("n", n))
		}
		return nil
	}
}

// openAlpha is docs/alpha with a schema that validates every member the
// arguments hold, so that a diagnostic names a member of the model's choosing.
const openAlpha = `{"name":"alpha","description":"searches","inputSchema":{"type":"object","properties":{"q":{"type":"string"}},"required":["q"],"additionalProperties":{"type":"integer"}}}`

// A resolved mcp_call whose answer is over the limit the allowance set is the
// context_limit error, entered, under a limit the allowance set, delivered as
// the fixed text stating the answer's size and the allowance, and it counts
// as the outcome it replaces. After the charge, one and one: a rendered result
// over the allowance (in place of mcp_result_too_large), the preflight's
// refusal whose reason is over it (in place of mcp_refused) and the reply of
// a token lacking a scope whose name is over it (in place of
// mcp_missing_scope). Before the charge, one and none: a schema refusal whose
// diagnostic names a member of 12,000 bytes, which sits in the step's own
// request and leaves the step an allowance of a few thousand bytes (in place
// of mcp_arguments_invalid). A result within the allowance is delivered under
// the allowance-set limit as executed. The live counters read as the author's
// answer is requested hold four MCP calls and five role calls, by index as
// directly. The direct run's allowance is a few hundred bytes larger, since
// the index and the two built-in definitions take room from the author's
// request by design, so the texts are compared in the size each states.
func TestMCPCallByIndexOverTheAllowanceIsContextLimit(t *testing.T) {
	member := strings.Repeat("m", 12000)
	run := func(roster string, specs ...string) innerRun {
		c := allowanceHarness(strings.Replace(roster, "max_argument_bytes = 64", "max_argument_bytes = 65536", 1))
		c.alpha = openAlpha
		c.reply, c.preflight, c.referee = overLimitReply, longRefusal(60000), []fake.Step{allowReply(), allowReply(), allowReply()}
		return runInnerCallsWith(t, c, "mcpsolo", specs...)
	}
	inner := []string{`{"q":"big"}`, `{"q":"no"}`, `{"q":"scope"}`, `{"q":"a","` + member + `":"s"}`, `{"q":"ok"}`}
	var byIndex, direct []string
	for _, in := range inner {
		byIndex, direct = append(byIndex, byIndexSpec(in)), append(direct, directSpec(in))
	}
	got := run(mcpIndexRoster, byIndex...)
	want := run(directRoster, direct...)
	for who, r := range map[string]innerRun{"by index": got, "direct": want} {
		wantCodes(t, r.calls, tools.ErrCodeContextLimit, tools.ErrCodeContextLimit, tools.ErrCodeContextLimit, tools.ErrCodeContextLimit, "")
		delivered := r.delivered(t)
		if len(delivered) != len(inner) {
			t.Fatalf("%s: %d results delivered, want %d", who, len(delivered), len(inner))
		}
		for i, c := range r.calls {
			limit := wantEnteredUnder(t, who, c, journal.LimitSourceAllowance)
			size := 0
			switch i {
			case 0:
				size = 60000
			case 1:
				size = len("the call was refused: ") + 60000
			case 4:
				if d := delivered[i]; d.status != "executed" || d.body != "found it" {
					t.Fatalf("%s: the result within the allowance was delivered as %+v", who, d)
				}
				continue
			}
			wantContextLimitOf(t, who, delivered[i], c, limit, size)
		}
		// The rendered result, the scope reply and the result were handed to
		// the seam after their preflights and the referee's decisions; the
		// preflight's refusal was not sent and asked no referee; the schema
		// refusal reached neither.
		if r.seam.preflight != 4 || r.seam.sent() != 3 || len(r.payloads) != 3 {
			t.Fatalf("%s: %d preflights, %d sent, %d referee payloads, want 4, 3 and 3", who, r.seam.preflight, r.seam.sent(), len(r.payloads))
		}
		// The journal: the result over the limit as an error, the unsent
		// reply abandoned, the result; no record of the two refusals.
		recorded := mcpCallsOf(t, r.h, r.turn)
		if len(recorded) != 3 || recorded[0].State != journal.MCPStateError || recorded[1].State != journal.MCPStateAbandoned || recorded[2].State != journal.MCPStateResult {
			t.Fatalf("%s: mcp calls %+v, want the result's error, the unsent reply abandoned and the result", who, recorded)
		}
		// Each was counted before its answer was fitted: four MCP calls, the
		// schema refusal taking none, and five role calls.
		if r.mcpUsed != 4 || r.roleUsed != 5 || r.roleCalls(t) != 5 {
			t.Fatalf("%s: live MCP count %d, role count %d (account %d), want 4 and 5", who, r.mcpUsed, r.roleUsed, r.roleCalls(t))
		}
		wantDeliveredAsJournaled(t, r.h, who+": the next request", lastRequestOf(r.h, "author"), r.calls)
	}
	// By index as directly: the same id, status and code, the same size
	// stated by each fixed text (the schema refusal's larger by the one
	// sentence about mcp_describe), and the same result, the built-in's name
	// in place of the provider tool's.
	gd, wd := got.delivered(t), want.delivered(t)
	for i := range gd {
		g, w := gd[i], asByIndex(wd[i])
		gm, wm := contextLimitBody.FindStringSubmatch(g.body), contextLimitBody.FindStringSubmatch(w.body)
		same := g.body == w.body
		if gm != nil && wm != nil {
			gs, gerr := strconv.Atoi(gm[1])
			ws, werr := strconv.Atoi(wm[1])
			if gerr != nil || werr != nil {
				t.Fatal(gerr, werr)
			}
			if i == 3 {
				ws += len(mcpSchemaHint)
			}
			same = gs == ws
		}
		if g.id != w.id || g.status != w.status || g.code != w.code || g.call != w.call || !same {
			t.Fatalf("call %d: delivered by index %+v, direct %+v", i, g, wd[i])
		}
	}
}

// A resolved mcp_call whose answer is over tools.max_result_bytes, where the
// configured limit is the limit in force, is the too_large error, delivered
// as the fixed size error, entered under the configured limit, and it counts
// as the outcome it replaces. After the charge, one and one: the preflight's
// refusal whose reason is over the limit (in place of mcp_refused) and the
// reply asking for input, whose fixed text is over it (in place of
// mcp_input_required). Before the charge, one and none: a schema refusal
// whose diagnostic is over it (in place of mcp_arguments_invalid). The live
// counters read as the author's answer is requested hold two MCP calls and
// three role calls, by index as directly.
func TestMCPCallByIndexOverTheConfiguredLimitIsTooLarge(t *testing.T) {
	const limit = 60
	run := func(roster string, specs ...string) innerRun {
		c := mcpCallHarness{
			roster: strings.Replace(roster, "max_result_bytes = 1000", fmt.Sprintf("max_result_bytes = %d", limit), 1),
			reply:  overLimitReply, preflight: longRefusal(limit), referee: []fake.Step{allowReply()},
		}
		return runInnerCallsWith(t, c, "mcpsolo", specs...)
	}
	got := run(mcpIndexRoster, byIndexSpec(`{"q":"no"}`), byIndexSpec(`{"q":"input"}`), byIndexSpec(`{"q":1}`))
	want := run(directRoster, directSpec(`{"q":"no"}`), directSpec(`{"q":"input"}`), directSpec(`{"q":1}`))
	for who, r := range map[string]innerRun{"by index": got, "direct": want} {
		wantCodes(t, r.calls, tools.ErrCodeTooLarge, tools.ErrCodeTooLarge, tools.ErrCodeTooLarge)
		delivered := r.delivered(t)
		if len(delivered) != 3 {
			t.Fatalf("%s: %d results delivered, want 3", who, len(delivered))
		}
		for i, c := range r.calls {
			if l := wantEnteredUnder(t, who, c, journal.LimitSourceConfigured); l != limit {
				t.Fatalf("%s: call %d entered under %d, want %d", who, i, l, limit)
			}
			if d := delivered[i]; d.id != c.ProviderCallID || d.status != "error" || d.code != tools.ErrCodeTooLarge || d.body != tools.TooLargeText(limit) {
				t.Fatalf("%s: call %d delivered as %+v, want the size error under %s", who, i, d, c.ProviderCallID)
			}
		}
		// The preflight ran for the two calls that passed the checks; the
		// reply was sent after the referee's one decision.
		if r.seam.preflight != 2 || r.seam.sent() != 1 || len(r.payloads) != 1 {
			t.Fatalf("%s: %d preflights, %d sent, %d referee payloads, want 2, 1 and 1", who, r.seam.preflight, r.seam.sent(), len(r.payloads))
		}
		// Two MCP calls, the schema refusal taking none, and three role calls.
		if r.mcpUsed != 2 || r.roleUsed != 3 || r.roleCalls(t) != 3 {
			t.Fatalf("%s: live MCP count %d, role count %d (account %d), want 2 and 3", who, r.mcpUsed, r.roleUsed, r.roleCalls(t))
		}
	}
	wantDeliveredAsDirect(t, got, want)
}

// An effect staged under a limit the allowance set is staged as under the
// configured limit: the acknowledgement, under 200 bytes, fits any allowance
// a call enters with, which is at least the floor of 512; the result is
// executed, recorded under the allowance-set limit, and the call takes one
// MCP call and one role call, by index as directly.
func TestMCPCallByIndexStagesAnEffectUnderAnAllowance(t *testing.T) {
	stage := func(roster, spec string) reviewRun {
		c := allowanceHarness(roster)
		c.referee = nil
		return runReviewCalls(t, c, spec)
	}
	got := stage(deferredEffectRoster, `mcp_call|`+byIndexOrDirectArgs("mcp_call"))
	want := stage(mcpEffectRoster, `mcp_0_alpha|`+byIndexOrDirectArgs("mcp_0_alpha"))
	for who, r := range map[string]reviewRun{"by index": got, "direct": want} {
		wantCodes(t, r.calls, "")
		if limit := wantEnteredUnder(t, who, r.calls[0], journal.LimitSourceAllowance); limit < 512 {
			t.Fatalf("%s: the allowance set a limit of %d, below the floor", who, limit)
		}
		if set := effectSet(t, r.h, r.turn); len(set.Effects) != 1 {
			t.Fatalf("%s: %d effects staged, want e1", who, len(set.Effects))
		}
		if r.seam.sent() != 0 || r.seam.preflight != 0 {
			t.Fatalf("%s: %d sent and %d preflights before apply, want none", who, r.seam.sent(), r.seam.preflight)
		}
		wantLive(t, who, r.live, 1, 1)
	}
	if g, w := mcpResultText(t, got.h, got.calls[0]), mcpResultText(t, want.h, want.calls[0]); g != w || !strings.HasPrefix(g, "Staged as e1.") {
		t.Fatalf("acknowledgement by index %q, direct %q", g, w)
	}
}

// The step's own refusals of a call of a built-in tool, decided before the
// tool is looked at, count nothing through either built-in: a call that is
// not a function call (malformed_call), and a call of a built-in the request
// does not carry, in a preset that defers nothing (not_offered). Each
// resolves to nothing, contacts no server, asks no referee and leaves no
// resolved record; with one tool call allowed for the turn, the call that
// follows the refusals still runs, and the live counters read as the
// author's answer is requested hold that one call alone.
func TestMCPByIndexStepRefusalsCountNothing(t *testing.T) {
	oneCall := strings.Replace(mcpIndexRoster, "[tools]\n", "[tools]\nmax_calls_per_turn = 1\n", 1)
	t.Run("malformed", func(t *testing.T) {
		describe := call("c0", tools.NameMCPDescribe, `{"server":"docs","tool":"alpha"}`)
		describe.Type = "custom"
		mcpCall := call("c1", tools.NameMCPCall, `{"server":"docs","tool":"alpha","arguments":{"q":"a"}}`)
		mcpCall.Type = "custom"
		c := mcpCallHarness{roster: oneCall, referee: []fake.Step{}, scripts: map[string][]fake.Step{
			"author": {toolStepWith(describe, mcpCall, call("c2", tools.NameMCPDescribe, `{"server":"docs","tool":"alpha"}`)), enginetest.Reply(authorText)},
		}}
		r := runInnerCallsWith(t, c, "mcpsolo")
		wantCodes(t, r.calls, "malformed_call", "malformed_call", "")
		wantStepRefusalsCountNothing(t, r, 0, 1)
		wantDeliveredAsJournaled(t, r.h, "the next request", lastRequestOf(r.h, "author"), r.calls)
		for i, d := range r.delivered(t)[:2] {
			if d.code != "malformed_call" || !strings.Contains(d.body, `malformed tool call: type "custom"`) {
				t.Fatalf("call %d delivered as %+v, want the malformed-call error", i, d)
			}
		}
	})
	t.Run("not offered", func(t *testing.T) {
		c := mcpCallHarness{roster: oneCall, referee: []fake.Step{allowReply()}}
		r := runInnerCallsWith(t, c, "mcpplain",
			`mcp_describe|{"server":"docs","tool":"alpha"}`,
			`mcp_call|{"server":"docs","tool":"alpha","arguments":{"q":"a"}}`,
			directSpec(`{"q":"a"}`))
		wantCodes(t, r.calls, "not_offered", "not_offered", "")
		wantStepRefusalsCountNothing(t, r, 1, 1)
		wantDeliveredAsJournaled(t, r.h, "the next request", lastRequestOf(r.h, "author"), r.calls)
		for i, d := range r.delivered(t)[:2] {
			if d.code != "not_offered" || !strings.Contains(d.body, `is not available to you`) {
				t.Fatalf("call %d delivered as %+v, want the not-offered error", i, d)
			}
		}
	})
}

// wantStepRefusalsCountNothing fails unless the two refused calls of r are
// not entered and have no resolved record, nothing but the third call reached
// the seam, and the live counters hold mcp and role, the third call's alone.
func wantStepRefusalsCountNothing(t *testing.T, r innerRun, mcp, role int) {
	t.Helper()
	for i, c := range r.calls[:2] {
		if c.Result == nil || c.Result.Entered == nil || *c.Result.Entered || c.Result.ResultLimit != nil {
			t.Fatalf("call %d: result %+v, want not entered and no limit", i, c.Result)
		}
		if _, ok := r.resolved(t, c); ok {
			t.Fatalf("call %d has a resolved record", i)
		}
	}
	if r.seam.sent() != mcp || r.seam.preflight != mcp {
		t.Fatalf("%d sent and %d preflights, want %d each", r.seam.sent(), r.seam.preflight, mcp)
	}
	if r.mcpUsed != mcp || r.roleUsed != role || r.roleCalls(t) != role {
		t.Fatalf("live MCP count %d and role count %d (account %d), want %d and %d", r.mcpUsed, r.roleUsed, r.roleCalls(t), mcp, role)
	}
}

// skeletonFixture is a step of two calls by index, a describe and a read,
// under a context bound for one participant, with the author's live counts
// read as the request after the step is answered.
type skeletonFixture struct{ preset, participant string }

// run runs the fixture under bound. A bound the projection at submission
// refuses gives a run with no turn.
func (f skeletonFixture) run(t *testing.T, bound int) (stepRun, *mcpSeam, liveCounts) {
	t.Helper()
	var h *enginetest.Harness
	live := make(chan liveCounts, 1)
	// The referee's reply sits after the step for a run in which the read
	// runs; in one in which it does not, that text is the author's answer.
	c := mcpCallHarness{roster: mcpIndexRoster, pin: []string{"docs", "wiki"},
		options: []enginetest.Option{enginetest.WithContextBound(f.participant, bound)},
		scripts: map[string][]fake.Step{
			"author": {
				toolStepWith(call("c0", tools.NameMCPDescribe, `{"server":"docs","tool":"alpha"}`), call("c1", tools.NameMCPCall, `{"server":"docs","tool":"alpha","arguments":{"q":"a"}}`)),
				authorCountsAt(allowReply(), &h, live), enginetest.Reply(authorText),
			},
			"reviewer": {approveStep()},
		}}
	h, seam := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", f.preset, workspaceDir(t)))
	if err != nil {
		if strings.Contains(err.Error(), "budget") {
			return stepRun{}, seam, liveCounts{mcp: -1, role: -1}
		}
		t.Fatal(err)
	}
	run := stepRun{h: h, turn: reply.TurnID, row: waitEnded(t, h, reply.TurnID)}
	counts := liveCounts{mcp: -1, role: -1}
	select {
	case counts = <-live:
	default:
	}
	return run, seam, counts
}

// admitted reports whether, at bound, the fixture's submission is admitted
// by the projection and the author's first request by the dispatch, so that
// the step is reached. Each probe runs in a subtest of its own, so that its
// engine is stopped and its journal closed as the probe ends rather than
// held until the test does.
func (f skeletonFixture) admitted(t *testing.T) func(bound int) bool {
	return func(bound int) bool {
		var ok bool
		if !t.Run(fmt.Sprintf("probe at %d", bound), func(t *testing.T) {
			r, _, _ := f.run(t, bound)
			ok = r.turn != "" && len(requestsOf(r.h, "author")) > 0
		}) {
			t.Fatalf("the probe at %d failed", bound)
		}
		return ok
	}
}

// wantNoMCPCalls fails if the turn journaled an MCP call or anything reached
// the seam.
func wantNoMCPCalls(t *testing.T, who string, h *enginetest.Harness, seam *mcpSeam, turn string) {
	t.Helper()
	if n := len(mcpCallsOf(t, h, turn)); n != 0 || seam.sent() != 0 || seam.preflight != 0 {
		t.Fatalf("%s: %d mcp calls journaled, %d sent, %d preflights, want none", who, n, seam.sent(), seam.preflight)
	}
}

// A step whose skeleton does not fit, at the least context bound under which
// the submission is admitted and the author's first request dispatched, is
// refused before any call enters its tool, through either built-in. When a reviewer's speculative request is
// what does not fit, each call is answered context_limit with no limit
// recorded, not entered, the author's next request carries no tools, and the
// live counters read as it is answered hold no role call and no MCP call;
// the turn goes on to approval. When the author's own request does not fit,
// every call is abandoned, not entered, no request follows and the turn
// ends budget:context naming the author.
func TestMCPByIndexRefusedAtTheSkeletonCountsNothing(t *testing.T) {
	t.Run("the reviewer's speculative request", func(t *testing.T) {
		f := skeletonFixture{preset: "mcpreview", participant: "reviewer"}
		r, seam, live := f.run(t, firstBound(t, 2000, 200000, f.admitted(t)))
		if r.row.TerminalState != engine.StateApproved || r.row.TerminalReason != "all_approved" {
			t.Fatalf("turn ended %q %q, want approved", r.row.TerminalState, r.row.TerminalReason)
		}
		calls := r.calls(t)
		wantCodes(t, calls, tools.ErrCodeContextLimit, tools.ErrCodeContextLimit)
		for _, c := range calls {
			wantRefusedUnentered(t, c, false)
		}
		wantNoMCPCalls(t, "skeleton", r.h, seam, r.turn)
		// As the model received them: the fixed no-allowance answer under
		// each call's id through the built-in that made it, in a request
		// that carries no tools.
		next := requestsOf(r.h, "author")[1]
		wantDeliveredAsJournaled(t, r.h, "the next request", next, calls)
		for i, d := range deliveredResults(t, next) {
			if d.code != tools.ErrCodeContextLimit || d.body != noAllowanceText {
				t.Fatalf("call %d was delivered as %+v, want the fixed no-allowance answer", i, d)
			}
		}
		if len(next.Tools) != 0 {
			t.Fatalf("the next request carries %d tools, want none", len(next.Tools))
		}
		wantLive(t, "skeleton", live, 0, 0)
		if acct, ok := accountOf(t, r.h, r.turn, 0); !ok || acct.Figures == nil || acct.Figures.Calls != 0 {
			t.Fatalf("account %+v, want figures with 0 role calls", acct)
		}
	})
	t.Run("the author's own request", func(t *testing.T) {
		f := skeletonFixture{preset: "mcpsolo", participant: "author"}
		r, seam, _ := f.run(t, firstBound(t, 2000, 200000, f.admitted(t)))
		if r.row.TerminalState != engine.StateIncomplete || r.row.TerminalReason != "budget:context:author" {
			t.Fatalf("turn ended %q %q, want incomplete budget:context:author", r.row.TerminalState, r.row.TerminalReason)
		}
		calls := r.calls(t)
		if len(calls) != 2 {
			t.Fatalf("%d calls journaled, want 2", len(calls))
		}
		for i, c := range calls {
			if c.Status != journal.ToolCallAbandoned || c.Result == nil || c.Result.Entered == nil || *c.Result.Entered || c.Result.ResultLimit != nil {
				t.Fatalf("call %d: status %q result %+v, want abandoned, not entered, no limit", i, c.Status, c.Result)
			}
		}
		wantNoMCPCalls(t, "skeleton", r.h, seam, r.turn)
		if n := len(requestsOf(r.h, "author")); n != 1 {
			t.Fatalf("%d author requests, want the step alone: no request follows", n)
		}
	})
}

// A call by index when no transport reaches any server (MCPOptions.Call
// unset, as the engine's own check has it) is refused after the charge, as a
// direct call is: one MCP call and one role call, no preflight, nothing sent
// and no referee asked. The refusal names the server.
func TestMCPCallByIndexWithoutATransportTakesTheMCPCall(t *testing.T) {
	got := runInnerCallsWith(t, mcpCallHarness{roster: mcpIndexRoster, noTransport: true, referee: []fake.Step{}}, "mcpsolo", byIndexSpec(`{"q":"a"}`))
	want := runInnerCallsWith(t, mcpCallHarness{roster: directRoster, noTransport: true, referee: []fake.Step{}}, "mcpsolo", directSpec(`{"q":"a"}`))
	for who, r := range map[string]innerRun{"by index": got, "direct": want} {
		wantCodes(t, r.calls, "mcp_no_transport")
		if body := mcpResultText(t, r.h, r.calls[0]); !strings.Contains(body, "no transport reaches server docs") {
			t.Fatalf("%s: refusal %q, want it to say no transport reaches server docs", who, body)
		}
		wantNoMCPCalls(t, who, r.h, r.seam, r.turn)
		if len(r.payloads) != 0 {
			t.Fatalf("%s: %d requests between the step and the answer, want none: no referee was asked", who, len(r.payloads))
		}
		if r.mcpUsed != 1 || r.roleUsed != 1 || r.roleCalls(t) != 1 {
			t.Fatalf("%s: live MCP count %d, role count %d (account %d), want 1 each", who, r.mcpUsed, r.roleUsed, r.roleCalls(t))
		}
	}
	wantDeliveredAsDirect(t, got, want)
}

// A call by index on an endpoint with no usable referee (its referee model
// unprobed, so that no referee decides the call) is refused after the charge
// and after the preflight, as a direct call is: one MCP call and one role
// call, one preflight, nothing sent and no referee request made. The refusal
// is mcp_referee_denied with the fixed text that no referee decides it.
func TestMCPCallByIndexWithoutAUsableRefereeTakesTheMCPCall(t *testing.T) {
	got := runInnerCallsWith(t, mcpCallHarness{roster: mcpIndexRoster, unprobedReferee: true, referee: []fake.Step{}}, "mcpsolo", byIndexSpec(`{"q":"a"}`))
	want := runInnerCallsWith(t, mcpCallHarness{roster: directRoster, unprobedReferee: true, referee: []fake.Step{}}, "mcpsolo", directSpec(`{"q":"a"}`))
	for who, r := range map[string]innerRun{"by index": got, "direct": want} {
		wantCodes(t, r.calls, "mcp_referee_denied")
		if body := mcpResultText(t, r.h, r.calls[0]); !strings.Contains(body, "the call was not sent: no referee decides it") {
			t.Fatalf("%s: refusal %q, want the fixed text that no referee decides it", who, body)
		}
		if n := len(mcpCallsOf(t, r.h, r.turn)); n != 0 || r.seam.sent() != 0 || r.seam.preflight != 1 {
			t.Fatalf("%s: %d mcp calls journaled, %d sent, %d preflights, want 0, 0 and 1", who, n, r.seam.sent(), r.seam.preflight)
		}
		if len(r.payloads) != 0 {
			t.Fatalf("%s: %d requests between the step and the answer, want none: no referee request was made", who, len(r.payloads))
		}
		if r.mcpUsed != 1 || r.roleUsed != 1 || r.roleCalls(t) != 1 {
			t.Fatalf("%s: live MCP count %d, role count %d (account %d), want 1 each", who, r.mcpUsed, r.roleUsed, r.roleCalls(t))
		}
	}
	wantDeliveredAsDirect(t, got, want)
}
