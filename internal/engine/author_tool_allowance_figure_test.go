package engine_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// Tests of the account's allowance figure (v18 delta, section 5).

func wantAllowanceFigure(t *testing.T, h *enginetest.Harness, turn, limit, allowance string) *journal.AuthorToolAccount {
	t.Helper()
	acct, ok := accountOf(t, h, turn, 0)
	if !ok || acct.Figures == nil {
		t.Fatalf("no completed account: %+v", acct)
	}
	if acct.Figures.Limit != limit || acct.Figures.Allowance != allowance {
		t.Errorf("figures %+v, want limit %s and allowance %s", *acct.Figures, limit, allowance)
	}
	return acct
}

// wantOneSuccessfulRead checks that the turn's loop made exactly one call, a
// read of a.txt that executed with no error and whose recorded result holds
// the file: the loop stopped right after a successful result.
func wantOneSuccessfulRead(t *testing.T, h *enginetest.Harness, turn string) {
	t.Helper()
	calls := toolCalls(t, h, turn)
	if len(calls) != 1 {
		t.Fatalf("calls %+v, want exactly one", calls)
	}
	c := calls[0]
	if c.Name != tools.NameReadFile || c.Status != journal.ToolCallExecuted || c.Result == nil ||
		c.Result.Status != journal.ToolCallExecuted || c.Result.ErrorCode != "" {
		t.Fatalf("call %+v result %+v, want a read executed with no error", c, c.Result)
	}
	result, err := h.Store.Content(c.Result.ResultSHA256)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(result), "hello from a") {
		t.Fatalf("the read's result is %q, want the file's contents", result)
	}
}

// An author limited by allowance with calls remaining, whose loop stopped right
// after a successful result: allowance exhausted, limit not-reached, and the
// lists are those of a round with definitions sent.
func TestAccountAllowanceExhaustedWithCallsRemaining(t *testing.T) {
	h := enginetest.New(t, toolRoster("10")+"result_floor_bytes = 65536\n", map[string][]fake.Step{"author": {
		toolStepWith(readCall("c1")),
		enginetest.Reply("done"),
	}}, enginetest.WithContextBound("author", 82366))
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	wantOneSuccessfulRead(t, h, reply.TurnID)
	wantFinalNoTool(t, requestsOf(h, "author")[1])
	acct := wantAllowanceFigure(t, h, reply.TurnID, journal.AuthorToolsLimitNotReached, journal.AuthorToolsAllowanceExhausted)
	found := false
	for _, o := range acct.Offered {
		found = found || o.Name == tools.NameReadFile
	}
	if !found || len(acct.Withdrawn) != 0 {
		t.Errorf("offered %+v withdrawn %+v, want the lists of a round with definitions sent", acct.Offered, acct.Withdrawn)
	}
}

// Call bound and allowance both exhausted: limit reached and allowance exhausted.
func TestAccountCallBoundAndAllowanceBothExhausted(t *testing.T) {
	h := enginetest.New(t, toolRoster("1")+"result_floor_bytes = 65536\n", map[string][]fake.Step{"author": {
		toolStepWith(readCall("c1")),
		enginetest.Reply("done"),
	}}, enginetest.WithContextBound("author", 82366))
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	wantAllowanceFigure(t, h, reply.TurnID, journal.AuthorToolsLimitReached, journal.AuthorToolsAllowanceExhausted)
}

// An oversized read answered context_limit that is then read by a range that
// fits, the author answering with tools still offered: not-exhausted.
func TestAccountContextLimitAloneIsNotExhausted(t *testing.T) {
	h := enginetest.New(t, toolRoster("10")+"result_floor_bytes = 512\n", map[string][]fake.Step{"author": {
		toolStepWith(call("c1", tools.NameReadFile, `{"path":"big.txt"}`)),
		toolStepWith(readRange("c2", 2000)),
		enginetest.Reply("done"),
	}}, enginetest.WithContextBound("author", 30000))
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", bigWorkspace(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, reply.TurnID)
	if len(calls) != 2 || calls[0].Result == nil || calls[0].Result.ErrorCode != tools.ErrCodeContextLimit ||
		calls[1].Status != journal.ToolCallExecuted {
		t.Fatalf("calls %+v, want a context_limit then a read", calls)
	}
	if reqs := requestsOf(h, "author"); len(reqs[len(reqs)-1].Tools) == 0 {
		t.Fatal("the last request offers no tools")
	}
	wantAllowanceFigure(t, h, reply.TurnID, journal.AuthorToolsLimitNotReached, journal.AuthorToolsAllowanceNotExhausted)
}

// reviewerBlockBody is the body of the one AUTHOR TOOLS block in the
// reviewer's first request.
func reviewerBlockBody(t *testing.T, h *enginetest.Harness) string {
	t.Helper()
	reqs := requestsOf(h, "reviewer")
	if len(reqs) == 0 {
		t.Fatal("the reviewer was sent no request")
	}
	bodies, opens := accountBodies(reqs[0])
	if len(bodies) != 1 || opens != 1 {
		t.Fatalf("%d blocks and %d openings in the reviewer's request, want one of each", len(bodies), opens)
	}
	return bodies[0]
}

// A reviewed turn whose author was limited by allowance with calls remaining:
// the reviewer's block says limit not-reached and allowance exhausted, and the
// loop stopped right after its one successful read, with no context_limit call.
func TestReviewerIsShownAllowanceExhaustedWithCallsRemaining(t *testing.T) {
	h := enginetest.New(t, toolRoster("10")+"result_floor_bytes = 65536\n", map[string][]fake.Step{
		"author": {
			toolStepWith(readCall("c1")),
			enginetest.Reply(authorText),
		},
		"reviewer": {approveStep()},
	}, enginetest.WithContextBound("author", 83984))
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	// One call, executed with no error, so no context_limit call.
	wantOneSuccessfulRead(t, h, reply.TurnID)
	wantFinalNoTool(t, requestsOf(h, "author")[1])
	body := reviewerBlockBody(t, h)
	if !strings.Contains(body, "limit not-reached\nallowance exhausted\n") {
		t.Errorf("the reviewer's block is\n%s\nwant limit not-reached and allowance exhausted", body)
	}
	wantAllowanceFigure(t, h, reply.TurnID, journal.AuthorToolsLimitNotReached, journal.AuthorToolsAllowanceExhausted)
}

// An oversized read answered context_limit, then read by a range that fits,
// the author answering with tools still offered: the reviewer is shown both
// calls and both results, and allowance not-exhausted.
func TestReviewerIsShownBothCallsOfAContextLimitThenARange(t *testing.T) {
	h := enginetest.New(t, toolRoster("10")+"result_floor_bytes = 512\n", map[string][]fake.Step{
		"author": {
			toolStepWith(call("c1", tools.NameReadFile, `{"path":"big.txt"}`)),
			toolStepWith(readRange("c2", 2000)),
			enginetest.Reply(authorText),
		},
		"reviewer": {approveStep()},
	}, enginetest.WithContextBound("author", 30000))
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", bigWorkspace(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	calls := toolCalls(t, h, reply.TurnID)
	if len(calls) != 2 || calls[0].Result == nil || calls[0].Result.ErrorCode != tools.ErrCodeContextLimit ||
		calls[1].Result == nil || calls[1].Status != journal.ToolCallExecuted {
		t.Fatalf("calls %+v, want a context_limit then an executed range read", calls)
	}
	body := reviewerBlockBody(t, h)
	if !strings.Contains(body, "limit not-reached\nallowance not-exhausted\n") {
		t.Errorf("the reviewer's block is\n%s\nwant allowance not-exhausted", body)
	}
	reqs := requestsOf(h, "reviewer")
	evidence := fenced(t, reqs[0].Messages[len(reqs[0].Messages)-1].Content, "AUTHOR EVIDENCE")
	// Each call's identity, arguments and full recorded result, verbatim.
	for i, c := range calls {
		args, err := h.Store.Content(c.ArgsSHA256)
		if err != nil {
			t.Fatal(err)
		}
		result, err := h.Store.Content(c.Result.ResultSHA256)
		if err != nil {
			t.Fatal(err)
		}
		if len(result) == 0 {
			t.Fatalf("call %d has no recorded result body", i+1)
		}
		head := fmt.Sprintf("call %d: %s (id %s)\narguments:\n%s\nresult (%s", i+1, c.Name, c.ID, args, c.Result.Status)
		if c.Result.ErrorCode != "" {
			head += ", " + c.Result.ErrorCode
		}
		// The fenced evidence ends without its final newline.
		want := strings.TrimRight(head+"):\n"+string(result), "\n")
		if !strings.Contains(evidence, want) {
			t.Errorf("the evidence lacks call %d as recorded, want\n%s\nin\n%s", i+1, want, evidence)
		}
	}
	wantAllowanceFigure(t, h, reply.TurnID, journal.AuthorToolsLimitNotReached, journal.AuthorToolsAllowanceNotExhausted)
}
