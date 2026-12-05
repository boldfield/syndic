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
// candidate as long as the author's output bound: the author, limited because
// every call of its step was refused, answers at that length and the request is
// refused at dispatch with budget:context naming the reviewer, as before the
// allowance. The reviewer has no tools, so its speculative request has no
// reserve either; that the speculative request failed is not what the test
// takes to show this, which it establishes for the actual request: the bound is
// the least the submission's projection passes, and the reviewer's adapter is
// never called.
func TestStepReviewerActualRequestRefusedAtDispatchWithTheAuthorsBoundCandidate(t *testing.T) {
	roster := strings.Replace(reviewerToolRoster("3", "0"), `reviewer_tools = ["read"]`, "", 1)
	roster = strings.Replace(roster, "[tools]\n", "[presets.readreview.budgets]\nreviewer_max_output_tokens = 16\n\n[tools]\nresult_floor_bytes = 512\n", 1)
	candidate := strings.Repeat("c", 4096*3)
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
	bound := firstBound(t, 6000, 40000, func(b int) bool { return f.run(t, b).row != nil })
	r := f.run(t, bound)
	if r.row == nil {
		t.Fatal("the submission was refused at the least bound that passes the projection")
	}
	if r.row.TerminalState != engine.StateIncomplete || r.row.TerminalReason != "budget:context:reviewer" {
		t.Fatalf("turn ended %q %q, want incomplete budget:context:reviewer", r.row.TerminalState, r.row.TerminalReason)
	}
	for _, c := range r.calls(t) {
		wantRefusedUnentered(t, c, false)
	}
	reqs := requestsOf(r.h, "author")
	if len(reqs) != 2 {
		t.Fatalf("%d author requests, want 2", len(reqs))
	}
	wantFinalNoTool(t, reqs[1])
	if n := len(requestsOf(r.h, "reviewer")); n != 0 {
		t.Errorf("the reviewer was sent %d requests, want none: its request was refused at dispatch", n)
	}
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
