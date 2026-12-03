package engine_test

import (
	"context"
	"slices"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// Tests of the author's tool account in dispatch: the withdrawal causes, a
// forced failure, and deliberate integration and its repair.

// bash is withdrawn, with the self-test's reason, when the turn's self-test
// fails between two requests of the round.
func TestAuthorAccountWithdrawsBashOnAFailedTurnSelfTest(t *testing.T) {
	be := passingBackend(allCaps)
	be.Push(sandbox.FakeSelfTestScripts(sandbox.CheckDetach, false)...)
	var h *enginetest.Harness
	opts := execOpts(t, be, fakeShell(t, "bash"), enginetest.WithBeforeToolEffect(func(turnID, _, _ string) {
		h.Engine.ExecBeforeCommand(context.Background(), turnID)
	}))
	h = enginetest.New(t, execRoster("\n[tools]\nmax_calls_per_turn = 5\n"), map[string][]fake.Step{
		"author": {toolStepWith(call("c1", tools.NameListDir, `{"path":"."}`)), enginetest.Reply(authorText)},
	}, opts...)
	turn := submitAccountSolo(t, h, "s1", "exec", workspaceDir(t))
	acct, _ := accountOf(t, h, turn, 0)
	if got := reasonMap(acct.Withdrawn); !mapsEqualStr(got, map[string]string{tools.NameBash: "self_test_failed"}) {
		t.Errorf("withdrawn %v, want bash with the self-test's reason", got)
	}
	if slices.Contains(offeredNames(acct), tools.NameBash) || !slices.Contains(offeredNames(acct), tools.NameReadFile) || len(acct.Withheld) != 0 {
		t.Errorf("offered %v withheld %v", offeredNames(acct), acct.Withheld)
	}
	reqs := h.Adapters["author"].Calls()
	if len(reqs) != 2 || !hasTool(reqs[0].Request, tools.NameBash) || hasTool(reqs[1].Request, tools.NameBash) {
		t.Fatalf("want bash in the first request only")
	}
}

// The gate closes at the continuation that is also sent with the calls spent:
// the spent calls are not the reason, and bash is withdrawn for the gate.
func TestAuthorAccountWithdrawsBashWhenTheGateClosesAndTheCallsAreSpent(t *testing.T) {
	var h *enginetest.Harness
	step := toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`))
	step.Build = func(transport.CompleteRequest) string {
		h.Engine.ExecGate().Close("another call: containment not confirmed empty")
		return toolStepText
	}
	be := passingBackend(allCaps)
	h = enginetest.New(t, execRoster("\n[tools]\nmax_calls_per_turn = 1\n"), map[string][]fake.Step{
		"author": {step, enginetest.Reply(authorText)},
	}, execOpts(t, be, fakeShell(t, "bash"))...)
	turn := submitAccountSolo(t, h, "s1", "exec", workspaceDir(t))
	reqs := h.Adapters["author"].Calls()
	if len(reqs) != 2 || len(reqs[1].Request.Tools) != 0 {
		t.Fatalf("%d requests: want the second sent with the calls spent", len(reqs))
	}
	acct, _ := accountOf(t, h, turn, 0)
	if got := reasonMap(acct.Withdrawn); !mapsEqualStr(got, map[string]string{tools.NameBash: "containment_unverified"}) {
		t.Errorf("withdrawn %v", got)
	}
	if want := []string{"read_file", "list_dir", "search_files"}; !slices.Equal(offeredNames(acct), want) {
		t.Errorf("offered %v, want %v", offeredNames(acct), want)
	}
}

// A request that fails the account's checks ends the turn as an engine error
// ends a turn, and no row is written.
func TestAuthorAccountToolWithNoReasonFailsTheDispatch(t *testing.T) {
	for name, tc := range map[string]struct {
		force     func(*engine.Engine)
		workspace string
	}{
		"an empty reason":   {func(e *engine.Engine) { e.BlankAccountReasons() }, ""},
		"a tool in no list": {func(e *engine.Engine) { e.DropAccountTool(tools.NameReadFile) }, workspaceDir(t)},
	} {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t, toolRoster("5"), map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}, refereeOpts()...)
			tc.force(h.Engine)
			reply, err := h.Engine.Submit(toolReq("s1", "readsolo", tc.workspace))
			if err != nil {
				t.Fatal(err)
			}
			row := waitEnded(t, h, reply.TurnID)
			if row.TerminalState != engine.StateIncomplete || row.TerminalReason != "author_failed:error" {
				t.Fatalf("turn ended %q %q, want an engine error", row.TerminalState, row.TerminalReason)
			}
			if _, ok := accountOf(t, h, reply.TurnID, 0); ok {
				t.Error("a row was written")
			}
			if n := len(h.Adapters["author"].Calls()); n != 0 {
				t.Errorf("%d author requests were sent", n)
			}
		})
	}
}

// deliberateAccountRoster gives the integrator read and write, and adds solo
// presets for the predecessor tests.
func deliberateAccountRoster() string {
	return deliberateRoster(`tools = ["read", "write"]
reviewer_tools = ["read"]

[presets.readsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["read"]

[tools]
max_calls_per_turn = 5
max_reviewer_calls = 5
`)
}

var deliberateAccountTools = []string{"read_file", "list_dir", "search_files", "write_file", "edit_file", "unstage"}

// The integration request of a deliberate turn, and each revision's, has an
// account; the proposal, critique and review requests leave none.
func TestAuthorAccountOfDeliberateIntegrationAndRevision(t *testing.T) {
	h := enginetest.New(t, deliberateAccountRoster(), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope), enginetest.Reply(revisedEnvelope)},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), blockStep("b1"), v2Verdict("1", "approve", "", "b1 withdrawn")},
	})
	turn := submitDeliberateTools(t, h, workspaceDir(t))
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	for round := 0; round < 2; round++ {
		acct, ok := accountOf(t, h, turn, round)
		if !ok {
			t.Fatalf("no account for integration round %d", round)
		}
		if !slices.Equal(offeredNames(acct), deliberateAccountTools) || len(acct.Withdrawn) != 0 || len(acct.Withheld) != 0 || acct.Participant != "author" {
			t.Errorf("round %d account %+v", round, acct)
		}
	}
	if _, ok := accountOf(t, h, turn, 2); ok {
		t.Error("an account for a round that never began")
	}
}

// The integration repair carries no definitions and changes no list, and
// withdraws nothing.
func TestAuthorAccountIntegrationRepairChangesNothing(t *testing.T) {
	h := enginetest.New(t, deliberateAccountRoster(), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply("no markers here"), enginetest.Reply(deliberateEnvelope)},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
	})
	turn := submitDeliberateTools(t, h, workspaceDir(t))
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	calls := h.Adapters["author"].Calls()
	if len(calls) != 4 || len(calls[2].Request.Tools) == 0 || len(calls[3].Request.Tools) != 0 {
		t.Fatalf("%d author requests: want the repair last and carrying no definitions", len(calls))
	}
	acct, ok := accountOf(t, h, turn, 0)
	if !ok || !slices.Equal(offeredNames(acct), deliberateAccountTools) || len(acct.Withdrawn) != 0 || len(acct.Withheld) != 0 {
		t.Fatalf("account %+v, ok %v: want the lists as the integration request left them", acct, ok)
	}
	if _, ok := accountOf(t, h, turn, 1); ok {
		t.Error("the repair began a round")
	}
}
