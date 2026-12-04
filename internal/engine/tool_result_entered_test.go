package engine_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// Tests of the record of a tool result (v18 delta, section 7): entered,
// result_limit and limit_source.

// wantEntered checks that the call's result records that the tool was entered,
// the limit it ran under and that limit's source.
func wantEntered(t *testing.T, c journal.ToolCall, limit int64) {
	t.Helper()
	wantConfiguredLimit(t, c, limit)
}

// wantNotEntered checks that the call's result records entered false and
// neither of the other two members.
func wantNotEntered(t *testing.T, c journal.ToolCall) {
	t.Helper()
	r := c.Result
	if r == nil || r.Entered == nil || *r.Entered || r.ResultLimit != nil || r.LimitSource != nil {
		t.Fatalf("call %s result members = %+v, want entered false and no limit", c.Name, r)
	}
}

// wantEveryResultEvent checks every tool_result event of the journal: each
// carries entered; one that entered carries result_limit and limit_source,
// one that did not carries neither. It returns how many there were.
func wantEveryResultEvent(t *testing.T, h *enginetest.Harness) int {
	t.Helper()
	events, err := h.Store.EventsSince(0, 100000)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ev := range events {
		if ev.Kind != "tool_result" {
			continue
		}
		n++
		var p map[string]any
		if err := json.Unmarshal(ev.Data, &p); err != nil {
			t.Fatal(err)
		}
		entered, ok := p["entered"].(bool)
		if !ok {
			t.Errorf("tool_result %v: entered absent", p)
			continue
		}
		_, hasLimit := p["result_limit"]
		source, hasSource := p["limit_source"]
		switch {
		case entered && (!hasLimit || !hasSource):
			t.Errorf("tool_result %v: entered without result_limit and limit_source", p)
		case entered && source != journal.LimitSourceConfigured:
			t.Errorf("tool_result %v: limit_source %v, want configured", p, source)
		case !entered && (hasLimit || hasSource):
			t.Errorf("tool_result %v: not entered but carries a limit member", p)
		}
	}
	return n
}

// waitOrFail waits for ch to close, failing the test after ten seconds.
func waitOrFail(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Errorf("timed out waiting for %s", what)
	}
}

// One step with a call of every kind the step can hold: a file read, an MCP
// read, a staged effect and its removal, a bash command, and the engine's own
// answers (a malformed call, a tool not offered, invalid arguments, a call
// past the bound). Every tool_result event carries entered, and the members
// that go with it.
func TestEveryToolResultOfAStepRecordsEntered(t *testing.T) {
	area := t.TempDir()
	scripts := append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)
	scripts = append(scripts, sandbox.FakeScript{Chunks: []sandbox.FakeChunk{{Data: []byte("out\n")}}})
	be := &probeBackend{Fake: sandbox.NewFake(allCaps, scripts...), area: area}
	roster := strings.Replace(mcpEffectRoster, "\n[tools]\nmax_result_bytes = 1000\n", "", 1) + `
[presets.every]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "mcp:docs", "exec"]

[tools]
max_calls_per_turn = 5
`
	malformed := call("c5", tools.NameReadFile, `{"path":"a.txt"}`)
	malformed.Type = "custom"
	c := mcpCallHarness{
		roster: roster,
		scripts: map[string][]fake.Step{
			"author": {
				toolStepWith(
					readCall("c0"),
					call("c1", "mcp_1_fanout", `{"v":[1]}`),
					call("c2", "mcp_0_alpha", `{"q":"a"}`),
					call("c3", tools.NameUnstageEffect, `{"effect_id":"e1"}`),
					call("c4", tools.NameBash, `{"command":"ls"}`),
					malformed,
					call("c6", "no_such_tool", `{}`),
					call("c7", tools.NameReadFile, `{}`),
					readCall("c8")),
				allowReply(),
				enginetest.Reply(commandAllow),
				enginetest.Reply(authorText),
			},
			"reviewer": {approveStep()},
		},
		opts: []enginetest.Option{enginetest.WithExec(engine.ExecOptions{
			Backend:  be,
			Shells:   []string{fakeShell(t, "bash")},
			SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
			TempDir:  area,
		})},
	}
	h, seam := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "every", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	calls := toolCalls(t, h, reply.TurnID)
	wantCodes(t, calls, "", "", "", "", "", "malformed_call", "not_offered", "bad_arguments", "call_limit")
	for _, c := range calls[:5] {
		wantEntered(t, c, tools.DefaultMaxResultBytes)
	}
	for _, c := range calls[5:] {
		wantNotEntered(t, c)
	}
	if seam.sent() != 1 {
		t.Fatalf("sent %d, want 1: only the read is sent", seam.sent())
	}
	if n := wantEveryResultEvent(t, h); n != len(calls) {
		t.Fatalf("%d tool_result events, want %d", n, len(calls))
	}
}

// An MCP read records entered and its limit for a result, for a result over
// the limit, for a check inside the tool (a schema refusal) and for a call
// that could not be sent.
func TestMCPCallResultsRecordTheCallLimit(t *testing.T) {
	reply := func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		switch {
		case strings.Contains(string(req.Args), `"big"`):
			return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: strings.Repeat("r", 101)}}
		case strings.Contains(string(req.Args), `"gone"`):
			return mcp.CallReply{Kind: mcp.CallNotSent, Err: context.DeadlineExceeded}
		}
		return okReply(ctx, req)
	}
	h, seam, _, calls := mcpSolo(t, mcpCallHarness{reply: reply, referee: []fake.Step{allowReply(), allowReply(), allowReply()}},
		`mcp_0_alpha|{"q":"a"}`, `mcp_0_alpha|{"q":"big"}`, `mcp_0_alpha|{"q":1}`, `mcp_0_alpha|{"q":"gone"}`)
	wantCodes(t, calls, "", "mcp_result_too_large", "mcp_arguments_invalid", "mcp_not_sent")
	for _, c := range calls {
		wantEntered(t, c, 100)
	}
	if seam.sent() != 3 {
		t.Fatalf("sent %d, want 3: the schema refusal is not sent", seam.sent())
	}
	wantEveryResultEvent(t, h)
}

// An MCP schema refusal is a check inside the call: it is entered, takes one
// call from the call bound and none from the MCP bound. With two MCP calls
// and three calls in all allowed, the refusal and two reads run and the next
// call is past the call bound: had the refusal taken an MCP call, the second
// read would be refused by the MCP bound; had it taken no call, the last call
// would reach the MCP bound instead of the call bound.
func TestMCPSchemaRefusalTakesACallAndNoMCPCall(t *testing.T) {
	roster := strings.Replace(mcpCallRoster, "max_calls = 4", "max_calls = 2", 1) + "max_calls_per_turn = 3\n"
	h, seam, _, calls := mcpSolo(t, mcpCallHarness{roster: roster, referee: []fake.Step{allowReply(), allowReply()}},
		`mcp_0_alpha|{"q":1}`, `mcp_0_alpha|{"q":"a"}`, `mcp_0_alpha|{"q":"b"}`, `mcp_0_alpha|{"q":"c"}`)
	wantCodes(t, calls, "mcp_arguments_invalid", "", "", "call_limit")
	for _, c := range calls[:3] {
		wantEntered(t, c, 100)
	}
	wantNotEntered(t, calls[3])
	if seam.sent() != 2 {
		t.Fatalf("sent %d, want 2", seam.sent())
	}
	wantEveryResultEvent(t, h)
}

// An MCP read is held to the limit passed with its call, not to the limit in
// force when it finishes, and one call's limit does not change another's
// running at the same time in another participant's loop. The first
// reviewer's call is waiting on the server when the configured limit drops
// from 1000 to 500; the second reviewer's step begins after that, and its call
// is sent while the first is still waiting. Each reply is 800 bytes: the first
// is within the 1000 it was given, the second over its 500.
func TestMCPCallKeepsItsOwnLimitWhileAnotherRuns(t *testing.T) {
	roster := twoReviewers(strings.Replace(strings.Replace(mcpCallRoster, "timeout_s = 1", "timeout_s = 60", 1), "max_result_bytes = 100\n", "max_result_bytes = 1000\n", 1)) + "reviewer_tools = [\"mcp:docs\"]\n\n[pools.default]\nconcurrency = 2\n"
	changed := make(chan struct{})
	secondSent := make(chan struct{})
	var h *enginetest.Harness
	reply := func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		switch req.Participant {
		case "reviewer":
			h.Engine.SetMaxResultBytes(500)
			close(changed)
			waitOrFail(t, secondSent, "the second reviewer's call")
		case "reviewer2":
			close(secondSent)
		}
		return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: strings.Repeat("r", 800)}}
	}
	gated := toolStepWith(call("r2", "mcp_0_alpha", `{"q":"two"}`))
	gated.Build = func(transport.CompleteRequest) string {
		waitOrFail(t, changed, "the limit to change")
		return toolStepText
	}
	c := mcpCallHarness{
		roster: roster,
		reply:  reply,
		scripts: map[string][]fake.Step{
			"author":    {enginetest.Reply(authorText), allowReply(), allowReply()},
			"reviewer":  {toolStepWith(call("r1", "mcp_0_alpha", `{"q":"one"}`)), approveStep()},
			"reviewer2": {gated, approveStep()},
		},
		opts: []enginetest.Option{enginetest.WithToolCalls("reviewer2", transport.TriYes)},
	}
	h, _ = c.start(t)
	submitted, err := h.Engine.Submit(toolReq("s1", "mcptwo", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, submitted.TurnID, engine.StateApproved, "all_approved")
	for who, want := range map[string]struct {
		code  string
		limit int64
	}{"reviewer": {"", 1000}, "reviewer2": {"mcp_result_too_large", 500}} {
		calls, err := h.Store.ToolCallsByTurn(submitted.TurnID, who)
		if err != nil {
			t.Fatal(err)
		}
		if len(calls) != 1 {
			t.Fatalf("%s: %d calls, want 1", who, len(calls))
		}
		wantCodes(t, calls, want.code)
		wantEntered(t, calls[0], want.limit)
	}
	wantEveryResultEvent(t, h)
}

// A staged effect, its removal and a refusal of either record entered and the
// limit.
func TestMCPStagedEffectResultsRecordTheCallLimit(t *testing.T) {
	roster := strings.Replace(mcpEffectRoster, "max_calls = 4", "max_calls = 20\nmax_effects = 1", 1)
	c := mcpCallHarness{roster: roster, scripts: map[string][]fake.Step{
		"author": {
			toolStepWith(
				call("a1", "mcp_0_alpha", `{"q":"a"}`),
				call("a2", "mcp_0_alpha", `{"q":"b"}`),
				call("u1", "unstage_effect", `{"effect_id":"e1"}`),
				call("u2", "unstage_effect", `{"effect_id":"e1"}`)),
			enginetest.Reply(authorText),
		},
		"reviewer": {approveStep()},
	}}
	h, _ := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	calls := toolCalls(t, h, reply.TurnID)
	wantCodes(t, calls, "", "mcp_effect_limit", "", "mcp_no_such_effect")
	for _, c := range calls {
		wantEntered(t, c, 1000)
	}
	wantEveryResultEvent(t, h)
}

// A bash result and an error from a check inside bash record entered and the
// limit the call ran under.
func TestBashResultsRecordTheCallLimit(t *testing.T) {
	run := runBashTurn(t, []string{"ls", strings.Repeat("x", 4097)}, 1, "")
	wantCalls(t, run.calls, [2]string{journal.ToolCallExecuted, ""}, [2]string{journal.ToolCallError, "command_too_long"})
	for _, c := range run.calls {
		wantEntered(t, c, tools.DefaultMaxResultBytes)
	}
	wantEveryResultEvent(t, run.h)
}

// An MCP call cancelled while it waits on its referee is abandoned, not
// refused: it entered and records its limit. A later call of the same step,
// skipped, is abandoned with entered false.
func TestCallCancelledOnItsRefereeRecordsEnteredAndLaterCallsDoNot(t *testing.T) {
	var h *enginetest.Harness
	var turn string
	var once sync.Once
	late := enginetest.ReplyFunc(func(transport.CompleteRequest) string {
		once.Do(func() {
			if err := h.Engine.Cancel(turn); err != nil {
				t.Errorf("cancel: %v", err)
			}
		})
		return "allow it is fine"
	})
	c := mcpCallHarness{scripts: map[string][]fake.Step{
		"author": {toolStepWith(call("c0", "mcp_0_alpha", `{"q":"a"}`), call("c1", "mcp_0_alpha", `{"q":"b"}`)), late, enginetest.Reply("never")},
	}}
	var seam *mcpSeam
	h, seam = c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpsolo", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn = reply.TurnID
	wantEnd(t, h, turn, engine.StateCancelled, "cancelled")
	calls := toolCalls(t, h, turn)
	wantCalls(t, calls, [2]string{journal.ToolCallAbandoned, ""}, [2]string{journal.ToolCallAbandoned, ""})
	wantEntered(t, calls[0], 100)
	wantNotEntered(t, calls[1])
	if seam.sent() != 0 {
		t.Fatalf("sent %d, want 0", seam.sent())
	}
	wantEveryResultEvent(t, h)
}

// A bash call cancelled while it waits on its referee is abandoned, not
// refused: it entered and records its limit. The next, skipped, did not.
func TestBashCancelledOnItsRefereeRecordsEntered(t *testing.T) {
	var run *bashRun
	var once sync.Once
	late := enginetest.ReplyFunc(func(transport.CompleteRequest) string {
		once.Do(func() {
			if err := run.h.Engine.Cancel(run.turn); err != nil {
				t.Errorf("cancel: %v", err)
			}
		})
		return commandAllow
	})
	scripts := []sandbox.FakeScript{{Chunks: []sandbox.FakeChunk{{Data: []byte("out\n")}}}}
	step := fake.Step(late)
	run = startBashScripts(t, []string{"ls", "ls"}, scripts, "", nil, &step)
	wantEnd(t, run.h, run.turn, engine.StateCancelled, "cancelled")
	calls := toolCalls(t, run.h, run.turn)
	wantCalls(t, calls, [2]string{journal.ToolCallAbandoned, ""}, [2]string{journal.ToolCallAbandoned, ""})
	wantEntered(t, calls[0], tools.DefaultMaxResultBytes)
	wantNotEntered(t, calls[1])
	wantEveryResultEvent(t, run.h)
}

// An MCP call whose turn ends while it is being sent is abandoned after its
// effect was invoked: entered true and its limit. The call after it, skipped,
// is entered false.
func TestMCPCallAbandonedAfterTheSendRecordsEntered(t *testing.T) {
	var h *enginetest.Harness
	var turn string
	reply := func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		if err := h.Engine.Cancel(turn); err != nil {
			t.Errorf("cancel: %v", err)
		}
		return okReply(ctx, req)
	}
	c := mcpCallHarness{reply: reply, scripts: mcpAuthorCalls([]fake.Step{allowReply(), allowReply()}, `mcp_0_alpha|{"q":"a"}`, `mcp_0_alpha|{"q":"b"}`)}
	var seam *mcpSeam
	h, seam = c.start(t)
	reply0, err := h.Engine.Submit(toolReq("s1", "mcpsolo", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn = reply0.TurnID
	wantEnd(t, h, turn, engine.StateCancelled, "cancelled")
	calls := toolCalls(t, h, turn)
	wantCalls(t, calls, [2]string{journal.ToolCallAbandoned, ""}, [2]string{journal.ToolCallAbandoned, ""})
	wantEntered(t, calls[0], 100)
	wantNotEntered(t, calls[1])
	if seam.sent() != 1 {
		t.Fatalf("sent %d, want 1", seam.sent())
	}
	wantEveryResultEvent(t, h)
}

// A staged effect whose acknowledgement is over the configured limit stages
// nothing: the result is the fixed too_large text, entered is true, and the
// turn has no effect set (v18 delta section 3, rule 3).
func TestMCPStagedEffectOverTheLimitStagesNothing(t *testing.T) {
	roster := strings.Replace(mcpEffectRoster, "max_result_bytes = 1000", "max_result_bytes = 16", 1)
	c := mcpCallHarness{roster: roster, scripts: map[string][]fake.Step{
		"author": {
			toolStepWith(call("a1", "mcp_0_alpha", `{"q":"a"}`)),
			enginetest.Reply(authorText),
		},
		"reviewer": {approveStep()},
	}}
	h, _ := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	calls := toolCalls(t, h, reply.TurnID)
	wantCodes(t, calls, "too_large")
	wantEntered(t, calls[0], 16)
	if got := mcpResultText(t, h, calls[0]); got != tools.TooLargeText(16) {
		t.Fatalf("result %q", got)
	}
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		if _, err := tx.EffectSet(reply.TurnID); err == nil {
			t.Error("an effect set exists; the effect was staged")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A staged write, an edit and an unstage whose acknowledgement is over the
// configured limit stage nothing: each result is the fixed too_large text and
// records entered and the limit (v18 delta section 3, rule 3).
func TestFileStagingOverTheConfiguredLimitStagesNothing(t *testing.T) {
	roster := toolRoster("10") + "max_result_bytes = 16\n"
	h := enginetest.New(t, roster, map[string][]fake.Step{
		"author": {
			toolStepWith(
				call("w1", tools.NameWriteFile, `{"path":"b.txt","content":"new"}`),
				call("e1", tools.NameEditFile, `{"path":"a.txt","old":"hello","new":"howdy"}`),
				call("u1", tools.NameUnstage, `{"path":"a.txt"}`)),
			enginetest.Reply(authorText),
		},
		"reviewer": {approveStep()},
	})
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	calls := toolCalls(t, h, reply.TurnID)
	wantCodes(t, calls, "too_large", "too_large", "too_large")
	for _, c := range calls {
		wantEntered(t, c, 16)
		if got := mcpResultText(t, h, c); got != tools.TooLargeText(16) {
			t.Errorf("result %q", got)
		}
	}
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		if _, err := tx.EffectSet(reply.TurnID); err == nil {
			t.Error("an effect set exists; something was staged")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
