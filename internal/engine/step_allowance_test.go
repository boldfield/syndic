package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// A step of five calls, one malformed, one with invalid arguments and three
// to run: the first two have their errors, the others run under the
// configured limit and are entered.
func TestStepFiveCallsErrorsAndRuns(t *testing.T) {
	dir := workspaceDir(t)
	malformed := transport.ToolCall{ID: "c1", Type: "other", Function: transport.ToolCallFunction{Name: tools.NameReadFile, Arguments: `{}`}}
	h := enginetest.New(t, toolRoster("10"), map[string][]fake.Step{"author": {
		toolStepWith(
			malformed,
			call("c2", tools.NameReadFile, `{"path":"a.txt","limit":"many"}`),
			call("c3", tools.NameReadFile, `{"path":"a.txt"}`),
			call("c4", tools.NameListDir, `{"path":"."}`),
			call("c5", tools.NameReadFile, `{"path":"a.txt"}`),
		),
		enginetest.Reply("done"),
	}})
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, reply.TurnID)
	wantCalls(t, calls,
		[2]string{journal.ToolCallError, "malformed_call"},
		[2]string{journal.ToolCallError, tools.ErrCodeBadArguments},
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallExecuted, ""},
	)
	for i, c := range calls {
		wantEntered := i >= 2
		if c.Result.Entered == nil || *c.Result.Entered != wantEntered {
			t.Errorf("call %d entered = %v, want %v", i, c.Result.Entered, wantEntered)
		}
	}
	if got := *calls[2].Result.LimitSource; got != journal.LimitSourceConfigured {
		t.Errorf("limit source %q, want configured", got)
	}
}

// With the floor above every allowance the author's context can give, a call
// is answered context_limit without being entered or counted, with the
// allowance it was refused recorded.
func TestStepBelowFloorRefusesCall(t *testing.T) {
	dir := workspaceDir(t)
	roster := toolRoster("10") + "result_floor_bytes = 65536\n"
	h := enginetest.New(t, roster, map[string][]fake.Step{"author": {
		toolStepWith(readCall("c1"), readCall("c2")),
		enginetest.Reply("done"),
	}}, enginetest.WithContextBound("author", 30000))
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, reply.TurnID)
	wantCalls(t, calls,
		[2]string{journal.ToolCallError, tools.ErrCodeContextLimit},
		[2]string{journal.ToolCallError, tools.ErrCodeContextLimit},
	)
	for i, c := range calls {
		r := c.Result
		if r.Entered == nil || *r.Entered {
			t.Errorf("call %d entered = %v, want false", i, r.Entered)
		}
		if r.ResultLimit == nil || r.LimitSource == nil || *r.LimitSource != journal.LimitSourceAllowance {
			t.Errorf("call %d records limit %v source %v, want the refused allowance", i, r.ResultLimit, r.LimitSource)
		}
	}
	m := toolMessages(h)["c1"]
	if !strings.Contains(m, "no allowance remains for a tool result; answer from what you have") {
		t.Errorf("tool message = %q", m)
	}
}

// A reviewer's speculative request, with its reserve, that no longer fits
// limits the author without ending the turn: no call of the step runs, each is
// context_limit and not entered, the author's next request has no definitions,
// and the turn completes.
func TestStepSpeculativeReviewerCarrierLimitsAuthor(t *testing.T) {
	dir := workspaceDir(t)
	h := enginetest.New(t, reviewerToolRoster("3", "0"), map[string][]fake.Step{
		"author": {
			toolStepWith(readCall("c1")),
			enginetest.Reply(authorText),
		},
		"reviewer": {approveStep()},
	}, enginetest.WithContextBound("reviewer", 60000))
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	calls := toolCalls(t, h, reply.TurnID)
	wantCalls(t, calls, [2]string{journal.ToolCallError, tools.ErrCodeContextLimit})
	if e := calls[0].Result.Entered; e == nil || *e {
		t.Errorf("entered = %v, want false", e)
	}
	reqs := requestsOf(h, "author")
	if len(reqs) != 2 {
		t.Fatalf("%d author requests, want 2", len(reqs))
	}
	wantFinalNoTool(t, reqs[1])
}

// Once a call falls below the floor, every further call to run in the step is
// refused too, though the shorter answers would leave the next one room.
func TestStepBelowFloorStaysRefusedForRestOfStep(t *testing.T) {
	dir := workspaceDir(t)
	roster := toolRoster("10") + "result_floor_bytes = 65536\n"
	h := enginetest.New(t, roster, map[string][]fake.Step{"author": {
		toolStepWith(readCall("c1"), readCall("c2")),
		enginetest.Reply("done"),
	}}, enginetest.WithContextBound("author", 82366))
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, reply.TurnID)
	for i, c := range calls {
		if c.Result.Entered == nil || *c.Result.Entered {
			t.Errorf("call %d entered = %v, want false", i, c.Result.Entered)
		}
	}
	wantCalls(t, calls,
		[2]string{journal.ToolCallError, tools.ErrCodeContextLimit},
		[2]string{journal.ToolCallError, tools.ErrCodeContextLimit},
	)
}

// With no allowance, a call owed an earlier refusal keeps it: invalid
// arguments are reported as such, a call past the bound gets call_limit, and
// the refused calls do not count against the bound.
func TestStepNoAllowanceKeepsEarlierRefusals(t *testing.T) {
	dir := workspaceDir(t)
	roster := toolRoster("1") + "result_floor_bytes = 65536\n"
	h := enginetest.New(t, roster, map[string][]fake.Step{"author": {
		toolStepWith(
			call("c1", tools.NameReadFile, `{"path":"a.txt","limit":"many"}`),
			call("c2", "nosuchtool", `{}`),
			readCall("c3"),
			readCall("c4"),
		),
		toolStepWith(readCall("c5")),
		enginetest.Reply("done"),
	}}, enginetest.WithContextBound("author", 30000))
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	wantCalls(t, toolCalls(t, h, reply.TurnID),
		[2]string{journal.ToolCallError, tools.ErrCodeBadArguments},
		[2]string{journal.ToolCallError, "not_offered"},
		[2]string{journal.ToolCallError, tools.ErrCodeContextLimit},
		[2]string{journal.ToolCallError, tools.ErrCodeContextLimit},
		[2]string{journal.ToolCallError, tools.ErrCodeContextLimit},
	)
}

// A file read over an allowance-set limit is context_limit, recorded with the
// allowance as its source; a read of a range that fits then succeeds.
func TestStepReadOverAllowanceThenRangeFits(t *testing.T) {
	dir := workspaceDir(t)
	big := strings.Repeat("0123456789abcdef\n", 4000)
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	roster := toolRoster("10") + "result_floor_bytes = 512\n"
	h := enginetest.New(t, roster, map[string][]fake.Step{"author": {
		toolStepWith(call("c1", tools.NameReadFile, `{"path":"big.txt"}`)),
		toolStepWith(call("c2", tools.NameReadFile, `{"path":"big.txt","offset":1,"limit":20}`)),
		enginetest.Reply("done"),
	}}, enginetest.WithContextBound("author", 30000))
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, reply.TurnID)
	wantCalls(t, calls,
		[2]string{journal.ToolCallError, tools.ErrCodeContextLimit},
		[2]string{journal.ToolCallExecuted, ""},
	)
	for i, c := range calls {
		if c.Result.LimitSource == nil || *c.Result.LimitSource != journal.LimitSourceAllowance {
			t.Errorf("call %d limit source %v, want allowance", i, c.Result.LimitSource)
		}
	}
	if m := toolMessages(h)["c1"]; !strings.Contains(m, "the result is 68000 bytes") {
		t.Errorf("first result = %q, want its measured size", m)
	}
}
