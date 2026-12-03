package engine_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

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

// An MCP read records entered and its limit for a result, for a result over
// the limit, for a check inside the tool (a schema refusal) and for a call
// that could not be sent. The schema refusal takes one call from the call
// bound and none from the MCP bound: the call is not sent and no referee
// decides it.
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
	_ = h
	wantCodes(t, calls, "", "mcp_result_too_large", "mcp_arguments_invalid", "mcp_not_sent")
	for _, c := range calls {
		wantEntered(t, c, 100)
	}
	if seam.sent() != 3 {
		t.Fatalf("sent %d, want 3: the schema refusal is not sent", seam.sent())
	}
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
		wantEntered(t, c, 100)
	}
}

// A bash result and an error from a check inside bash record entered and the
// limit the call ran under.
func TestBashResultsRecordTheCallLimit(t *testing.T) {
	run := runBashTurn(t, []string{"ls", strings.Repeat("x", 4097)}, 1, "")
	wantCalls(t, run.calls, [2]string{journal.ToolCallExecuted, ""}, [2]string{journal.ToolCallError, "command_too_long"})
	for _, c := range run.calls {
		wantEntered(t, c, tools.DefaultMaxResultBytes)
	}
}

// A call cancelled while it waits on its referee entered and records its limit;
// a later call of the same step, skipped, is abandoned with entered false.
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
	h, _ = c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpsolo", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn = reply.TurnID
	wantEnd(t, h, turn, engine.StateCancelled, "cancelled")
	calls := toolCalls(t, h, turn)
	wantCalls(t, calls, [2]string{journal.ToolCallError, "mcp_referee_denied"}, [2]string{journal.ToolCallAbandoned, ""})
	wantEntered(t, calls[0], 100)
	wantNotEntered(t, calls[1])
}

// A bash call cancelled while it waits on its referee entered; the next did
// not.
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
	wantCalls(t, calls, [2]string{journal.ToolCallError, "referee_denied"}, [2]string{journal.ToolCallAbandoned, ""})
	wantEntered(t, calls[0], tools.DefaultMaxResultBytes)
	wantNotEntered(t, calls[1])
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
}
