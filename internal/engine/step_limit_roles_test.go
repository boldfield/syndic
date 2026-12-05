package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

const (
	reviewerAllowanceStatementText = "No further lookups are available for this review: no allowance remains for another result. Give your verdict from what you have."
	proposalAllowanceStatementText = "No further lookups are available in this phase: no allowance remains for another result. Answer from what you have."
)

// lastContent is the content of the last message of req.
func lastContent(req transport.CompleteRequest) string {
	return req.Messages[len(req.Messages)-1].Content
}

// A call bound of 150 and results of 65,536 bytes, against an author the worst
// case exceeds: one step of three reads gets one result and two context_limit
// results, the next attempt is sent without definitions and with the allowance
// statement, the author answers, the reviewer reviews, and no request of the
// turn is refused.
func TestStepCallBound150AllowanceRunsOutThenAuthorAnswers(t *testing.T) {
	script := []fake.Step{
		toolStepWith(readRange("c1", 65536), readRange("c2", 65536), readRange("c3", 65536)),
		enginetest.Reply(authorText),
	}
	h := enginetest.New(t, toolRoster("150")+"result_floor_bytes = 65536\n", map[string][]fake.Step{
		"author":   script,
		"reviewer": {approveStep()},
	}, enginetest.WithContextBound("author", 200000))
	limited := observeAllowanceLimited(t, h)
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", bigWorkspace(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	if !limited() {
		t.Errorf("the candidate's author is not recorded as limited by allowance")
	}
	calls := toolCalls(t, h, reply.TurnID)
	if len(calls) != 3 || calls[0].Status != journal.ToolCallExecuted {
		t.Fatalf("calls: %+v", calls)
	}
	for _, c := range calls[1:] {
		if c.Result == nil || c.Result.ErrorCode != tools.ErrCodeContextLimit {
			t.Errorf("call %s: %+v, want context_limit", c.Name, c.Result)
		}
	}
	reqs := requestsOf(h, "author")
	if len(reqs) != 2 {
		t.Fatalf("%d author requests, want 2", len(reqs))
	}
	wantFinalNoTool(t, reqs[1])
	if got := lastContent(reqs[1]); got != authorAllowanceStatment {
		t.Errorf("the attempt ends with %q, want the allowance statement", got)
	}
	if n := len(allowanceLines(reqs[1])); n != 0 {
		t.Errorf("the attempt with the statement carries %d allowance lines", n)
	}
	if n := len(requestsOf(h, "reviewer")); n != 1 {
		t.Errorf("%d reviewer requests, want 1", n)
	}
}

// reviewerAllowanceRoster lets a reviewer read, with a floor its first result
// leaves it under.
func reviewerAllowanceRoster() string {
	return reviewerToolRoster("5", "0") + "result_floor_bytes = 20000\n"
}

// A reviewer whose allowance runs out is sent no definitions and the
// statement ahead of its attempt-id note; a plain reply is its verdict. With
// room, the line follows the note instead, and no statement is sent.
func TestStepReviewerAllowanceStatementAndLine(t *testing.T) {
	for _, c := range []struct {
		bound     int
		statement bool
	}{{38000, true}, {52000, false}} {
		dir := workspaceDir(t)
		h := enginetest.New(t, reviewerAllowanceRoster(), map[string][]fake.Step{
			"author":   {enginetest.Reply(authorText)},
			"reviewer": {lookupStep(readCall("r1")), approveStep()},
		}, enginetest.WithContextBound("reviewer", c.bound))
		reply, err := h.Engine.Submit(toolReq("s1", "readreview", dir))
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		reqs := requestsOf(h, "reviewer")
		if len(reqs) != 2 {
			t.Fatalf("%d reviewer requests, want 2", len(reqs))
		}
		note := reviewerNoteOf(reqs[1])
		if c.statement {
			if len(reqs[1].Tools) != 0 {
				t.Errorf("a limited reviewer is offered %d tools", len(reqs[1].Tools))
			}
			if want := reviewerAllowanceStatementText + "\n"; !strings.HasPrefix(note, want) || strings.Contains(note, allowanceLineMark) {
				t.Errorf("a limited reviewer's note is %q", note)
			}
			continue
		}
		if len(reqs[1].Tools) == 0 {
			t.Errorf("the reviewer with room is offered no tools")
		}
		if strings.Contains(note, reviewerAllowanceStatementText) || !strings.Contains(note, "\n"+allowanceLineMark) {
			t.Errorf("the reviewer's note is %q, want the attempt note then the line", note)
		}
		if !strings.HasSuffix(note, " bytes of further tool results in total") {
			t.Errorf("the line is not last in %q", note)
		}
		for _, m := range reqs[1].Messages {
			if m.Role == "tool" && strings.Contains(m.Content, allowanceLineMark) {
				t.Errorf("a tool message carries the line")
			}
		}
	}
}

// reviewerNoteOf is the last message of a reviewer's continuation, its note.
func reviewerNoteOf(req transport.CompleteRequest) string { return lastContent(req) }

// A reviewer limited by allowance that returns calls fails as at its call
// bound, and nothing of the step runs.
func TestStepReviewerLimitedByAllowanceCallsFailTheReviewer(t *testing.T) {
	dir := workspaceDir(t)
	h := enginetest.New(t, reviewerAllowanceRoster(), map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": {lookupStep(readCall("r1")), lookupStep(readCall("r2")), approveStep()},
	}, enginetest.WithContextBound("reviewer", 38000))
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "reviewer_failed:reviewer:tool_calls_when_limited")
	wantCalls(t, reviewerCallsOf(t, h, reply.TurnID, "reviewer"), [2]string{journal.ToolCallExecuted, ""})
	reqs := requestsOf(h, "reviewer")
	if len(reqs) != 2 || len(reqs[1].Tools) != 0 || !strings.HasPrefix(lastContent(reqs[1]), reviewerAllowanceStatementText) {
		t.Fatalf("%d reviewer requests; the second: %d tools, ends %q", len(reqs), len(reqs[1].Tools), lastContent(reqs[1]))
	}
}

// A proposer or a critic whose allowance runs out is sent no definitions and
// the statement, and fails under its phase's reason if it returns calls.
func TestStepProposerAndCriticLimitedByAllowance(t *testing.T) {
	big := func(id string) fake.Step { return lookupStep(readRange(id, 60000)) }
	for _, c := range []struct {
		name   string
		steps  []fake.Step
		reason string
		// request is the index of the reviewer's request sent the statement.
		request int
	}{
		{"proposer", []fake.Step{big("r1"), big("r2")}, "proposal_failed:reviewer", 1},
		{"critic", []fake.Step{enginetest.Reply("p2"), big("r1"), big("r2")}, "critique_failed:reviewer", 2},
	} {
		h := enginetest.New(t, deliberateToolRoster("5")+"result_floor_bytes = 20000\n", map[string][]fake.Step{
			"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope)},
			"reviewer": c.steps,
		}, enginetest.WithContextBound("reviewer", 90000))
		turnID := submitDeliberateTools(t, h, bigWorkspace(t))
		wantEnd(t, h, turnID, engine.StateIncomplete, c.reason)
		reqs := requestsOf(h, "reviewer")
		if len(reqs) != c.request+1 {
			t.Fatalf("%s: %d reviewer requests, want %d", c.name, len(reqs), c.request+1)
		}
		req := reqs[c.request]
		if len(req.Tools) != 0 || lastContent(req) != proposalAllowanceStatementText {
			t.Errorf("%s: the limited request offers %d tools and ends %q", c.name, len(req.Tools), lastContent(req))
		}
		if n := len(allowanceLines(req)); n != 0 {
			t.Errorf("%s: the limited request carries %d allowance lines", c.name, n)
		}
	}
}
