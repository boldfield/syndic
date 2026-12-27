package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// The reviewer's actual request, which holds no reserve, fails admission with a
// candidate longer than the author's output bound: the step's calls run, as
// the speculative request stands in for a candidate of the bound and fits, and
// the request is refused at dispatch with budget:context naming the reviewer.
// The bound is the least the submission's projection passes, and the
// reviewer's adapter is never called. Since v5 addendum 1, section 6, the
// projection carries the stand-in account, so a request refused at dispatch
// at that bound is one whose candidate is over the bound.
func TestStepReviewerActualRequestRefusedAtDispatchWithTheAuthorsBoundCandidate(t *testing.T) {
	roster := strings.Replace(reviewerToolRoster("3", "0"), `reviewer_tools = ["read"]`, "", 1)
	roster = strings.Replace(roster, "[tools]\n", "[presets.readreview.budgets]\nreviewer_max_output_tokens = 16\n\n[tools]\nresult_floor_bytes = 512\n", 1)
	// The projection holds the stand-in account of the author's tools (v5
	// addendum 1, section 6), which the actual request's own account never
	// exceeds; the fake author's answer is longer than its output bound by
	// more than that, so the actual request is still the larger.
	candidate := strings.Repeat("c", 4096*3+2048)
	f := stepFixture{
		roster: roster,
		preset: "readreview",
		dir:    bigWorkspace,
		scripts: func() map[string][]fake.Step {
			return map[string][]fake.Step{
				"author":   {toolStepWith(readCall("c1"), readCall("c2")), enginetest.Reply(candidate)},
				"reviewer": {approveStep()},
			}
		},
		options: func(bound int) []enginetest.Option {
			return []enginetest.Option{enginetest.WithContextBound("reviewer", bound)}
		},
	}
	// The speculative request holds the round's account as well, so at the
	// least bound the projection passes the reads may have no allowance: the
	// bound is the least at which both reads run.
	ran := func(r stepRun) bool {
		return r.row != nil && bothReadsRan(r.calls(t))
	}
	bound := firstBound(t, 6000, 40000, func(b int) bool { return ran(f.run(t, b)) })
	r := f.run(t, bound)
	if r.row == nil {
		t.Fatal("the submission was refused at the least bound that passes the projection")
	}
	if r.row.TerminalState != engine.StateIncomplete || r.row.TerminalReason != "budget:context:reviewer" {
		t.Fatalf("turn ended %q %q, want incomplete budget:context:reviewer", r.row.TerminalState, r.row.TerminalReason)
	}
	// The speculative request stands in for the candidate at the author's
	// bound and admitted both reads' results; the calls run.
	calls := r.calls(t)
	wantCalls(t, calls,
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallExecuted, ""},
	)
	if !bothReadsRan(calls) {
		t.Errorf("calls %+v, want c1 and c2 executed", calls)
	}
	if n := len(requestsOf(r.h, "reviewer")); n != 0 {
		t.Errorf("the reviewer was sent %d requests, want none: its request was refused at dispatch", n)
	}
}

// bothReadsRan reports whether calls are the author's two reads, c1 and c2,
// both executed.
func bothReadsRan(calls []journal.ToolCall) bool {
	if len(calls) != 2 {
		return false
	}
	for i, id := range []string{"c1", "c2"} {
		c := calls[i]
		if c.ProviderCallID != id || c.Name != tools.NameReadFile || c.Status != journal.ToolCallExecuted {
			return false
		}
	}
	return true
}

// A step of write_file then read_file whose skeleton fits, where the write
// replaces a large file with empty content and its diff overflows a reviewer's
// speculative request: the write stages and its acknowledgement is delivered;
// the read is not run, is answered with the fixed text, is not entered and not
// counted; the author's next request has no definitions and carries the
// allowance statement.
func TestStepEmptyingWriteOverflowsTheReviewersSpeculativeRequest(t *testing.T) {
	f := stepFixture{
		roster: strings.Replace(reviewerToolRoster("3", "0"), "max_calls_per_turn = 5", "max_calls_per_turn = 10", 1) + "result_floor_bytes = 512\n",
		preset: "readreview",
		dir:    bigWorkspace,
		scripts: func() map[string][]fake.Step {
			return map[string][]fake.Step{
				"author": {
					toolStepWith(call("c1", "write_file", `{"path":"big.txt","content":""}`), readCall("c2")),
					enginetest.Reply(authorText),
				},
				"reviewer": {approveStep()},
			}
		},
		options: func(bound int) []enginetest.Option {
			return []enginetest.Option{enginetest.WithContextBound("reviewer", bound)}
		},
	}
	wrote := func(r stepRun) bool {
		if r.row == nil {
			return false
		}
		calls := r.calls(t)
		return len(calls) > 0 && calls[0].Status == journal.ToolCallExecuted
	}
	bound := firstBound(t, 1000, 400000, func(b int) bool { return wrote(f.run(t, b)) })
	r := f.run(t, bound)
	if r.row.TerminalState != engine.StateApproved || r.row.TerminalReason != "all_approved" {
		t.Fatalf("turn ended %q %q", r.row.TerminalState, r.row.TerminalReason)
	}
	calls := r.calls(t)
	wantCalls(t, calls,
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallError, tools.ErrCodeContextLimit},
	)
	if e := calls[0].Result.Entered; e == nil || !*e {
		t.Errorf("the write entered = %v, want true", e)
	}
	wantRefusedUnentered(t, calls[1], false)
	if m := toolMessages(r.h)["c2"]; !strings.Contains(m, noAllowanceText) {
		t.Errorf("the read was answered %q, want the fixed text", m)
	}
	reqs := requestsOf(r.h, "author")
	if len(reqs) != 2 {
		t.Fatalf("%d author requests, want 2", len(reqs))
	}
	wantFinalNoTool(t, reqs[1])
	if last := reqs[1].Messages[len(reqs[1].Messages)-1]; !strings.HasPrefix(last.Content, "No further tool calls are available in this turn: no allowance remains") {
		t.Errorf("the next request ends with %q, want the allowance statement", last.Content)
	}
}
