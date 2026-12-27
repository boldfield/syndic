package engine_test

import (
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
	if len(calls) != 2 || calls[0].Result == nil || calls[0].Result.ErrorCode != tools.ErrCodeContextLimit {
		t.Fatalf("calls %+v, want a context_limit then a read", calls)
	}
	if reqs := requestsOf(h, "author"); len(reqs[len(reqs)-1].Tools) == 0 {
		t.Fatal("the last request offers no tools")
	}
	wantAllowanceFigure(t, h, reply.TurnID, journal.AuthorToolsLimitNotReached, journal.AuthorToolsAllowanceNotExhausted)
}
