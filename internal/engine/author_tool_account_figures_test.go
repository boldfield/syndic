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

// Tests of the account's figures (v5 addendum 1, section 2, "The figures"):
// written in the transaction that freezes a candidate or accepts a solo answer.

func wantFigures(t *testing.T, h *enginetest.Harness, turn string, round, calls, bound int, limit string) {
	t.Helper()
	acct, ok := accountOf(t, h, turn, round)
	if !ok {
		t.Fatalf("no account for round %d", round)
	}
	want := journal.AuthorToolFigures{Calls: calls, Bound: bound, Limit: limit, Allowance: journal.AuthorToolsAllowanceNotExhausted}
	if acct.Figures == nil || *acct.Figures != want {
		t.Errorf("round %d figures %+v, want %+v", round, acct.Figures, want)
	}
}

func TestAuthorFiguresSoloLimitNotReached(t *testing.T) {
	scripts := map[string][]fake.Step{"author": {
		toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`)),
		enginetest.Reply(authorText),
	}}
	h := enginetest.New(t, toolRoster("5"), scripts, refereeOpts()...)
	turn := submitAccountSolo(t, h, "s1", "readsolo", workspaceDir(t))
	wantFigures(t, h, turn, 0, 1, 5, journal.AuthorToolsLimitNotReached)
}

func TestAuthorFiguresSoloLimitReached(t *testing.T) {
	scripts := map[string][]fake.Step{"author": {
		toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`)),
		enginetest.Reply(authorText),
	}}
	h := enginetest.New(t, toolRoster("1"), scripts, refereeOpts()...)
	turn := submitAccountSolo(t, h, "s1", "readsolo", workspaceDir(t))
	wantFigures(t, h, turn, 0, 1, 1, journal.AuthorToolsLimitReached)
}

// The counter at each round's freeze: round 0 made one call, and round 1 is
// read at its own freeze, cumulative with the calls it made itself.
func TestAuthorFiguresAcrossRounds(t *testing.T) {
	roster := strings.Replace(toolRoster("5"), "max_rounds = 0", "max_rounds = 2", 1)
	scripts := map[string][]fake.Step{
		"author": {
			toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`)),
			enginetest.Reply(authorText),
			toolStepWith(call("c2", tools.NameReadFile, `{"path":"a.txt"}`), call("c3", tools.NameListDir, `{"path":"."}`)),
			enginetest.Reply(revisedText),
		},
		"reviewer": {blockStep("b1"), v2Verdict("1", "approve", "", "b1 withdrawn")},
	}
	h := enginetest.New(t, roster, scripts, refereeOpts()...)
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	wantFigures(t, h, reply.TurnID, 0, 1, 5, journal.AuthorToolsLimitNotReached)
	wantFigures(t, h, reply.TurnID, 1, 3, 5, journal.AuthorToolsLimitNotReached)
}

// A round whose request goes out with no definitions because the calls are
// spent reads limit reached.
func TestAuthorFiguresReachedWhenRoundStartsSpent(t *testing.T) {
	roster := strings.Replace(toolRoster("1"), "max_rounds = 0", "max_rounds = 2", 1)
	scripts := map[string][]fake.Step{
		"author": {
			toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`)),
			enginetest.Reply(authorText),
			enginetest.Reply(revisedText),
		},
		"reviewer": {blockStep("b1"), v2Verdict("1", "approve", "", "b1 withdrawn")},
	}
	h := enginetest.New(t, roster, scripts, refereeOpts()...)
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	wantFigures(t, h, reply.TurnID, 0, 1, 1, journal.AuthorToolsLimitReached)
	wantFigures(t, h, reply.TurnID, 1, 1, 1, journal.AuthorToolsLimitReached)
}

// The integrator's proposal and critique lookups are against the reviewer
// bound and are not in the author's counter.
func TestAuthorFiguresExcludeIntegratorProposalAndCritiqueCalls(t *testing.T) {
	h := enginetest.New(t, deliberateToolRoster("5"), map[string][]fake.Step{
		"author": {
			lookupStep(readCall("a1")), enginetest.Reply("p1"),
			lookupStep(readCall("a2")), enginetest.Reply("c1"),
			enginetest.Reply(deliberateEnvelope),
		},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
	}, refereeOpts()...)
	turnID := submitDeliberateTools(t, h, workspaceDir(t))
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
	wantFigures(t, h, turnID, 0, 0, 20, journal.AuthorToolsLimitNotReached)
}

// wantAllowanceFigure checks the call figures and the allowance figure of a
// completed account (v18 delta, change C6).
func wantAllowanceFigure(t *testing.T, h *enginetest.Harness, turn string, calls, bound int, limit, allowance string) {
	t.Helper()
	acct, ok := accountOf(t, h, turn, 0)
	if !ok {
		t.Fatal("no account for round 0")
	}
	want := journal.AuthorToolFigures{Calls: calls, Bound: bound, Limit: limit, Allowance: allowance}
	if acct.Figures == nil || *acct.Figures != want {
		t.Errorf("figures %+v, want %+v", acct.Figures, want)
	}
}
