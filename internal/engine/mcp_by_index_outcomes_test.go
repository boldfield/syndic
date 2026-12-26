package engine_test

import (
	"context"
	"errors"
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
	}
	return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "found it"}}
}

// A call that passes the checks and the referee is charged one MCP call and
// one role call before it is sent, and nothing after the send changes either:
// a result, a result over tools.max_result_bytes, a server-marked error, a
// reply asking for input, one deferring to a task, a malformed reply, a
// protocol error, a transport failure, a cancelled call, a timed-out one, one
// the seam could not send and one whose login was unusable each leave the
// counters where the charge put them, by index as directly, and each is
// delivered as the direct call's is.
func TestMCPCallByIndexAfterTheSendCountsAsSent(t *testing.T) {
	kinds := []string{"ok", "big", "err", "input", "task", "mal", "proto", "trans", "cancel", "timeout", "gone", "login"}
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
			"mcp_malformed_reply", "mcp_protocol_error", "mcp_transport_error", "mcp_cancelled", "mcp_timeout", "mcp_not_sent", "mcp_login_unusable")
		if r.seam.sent() != len(kinds) || r.seam.preflight != len(kinds) {
			t.Fatalf("%s: sent %d and %d preflights, want %d each", who, r.seam.sent(), r.seam.preflight, len(kinds))
		}
		// Every call was charged before its send, and no reply gave a charge
		// back or added one.
		if r.mcpUsed != len(kinds) || r.roleUsed != len(kinds) || r.roleCalls(t) != len(kinds) {
			t.Fatalf("%s: live MCP count %d, role count %d (account %d), want %d each", who, r.mcpUsed, r.roleUsed, r.roleCalls(t), len(kinds))
		}
	}
	// The journal holds one MCP call per send, the last two abandoned as not
	// sent.
	recorded := mcpCallsOf(t, got.h, got.turn)
	if len(recorded) != len(kinds) || recorded[len(kinds)-1].State != journal.MCPStateAbandoned || recorded[len(kinds)-2].State != journal.MCPStateAbandoned {
		t.Fatalf("mcp calls %+v, want %d with the last two abandoned", recorded, len(kinds))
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
