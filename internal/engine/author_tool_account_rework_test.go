package engine_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// More tests of the author's tool account: the withdrawal causes, deliberate
// integration and its repair, a forced failure, and the stored display state.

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

// The display state across the conversation of seven turns, each stored
// against the preceding turn: the same set three times, a different set, a
// grant with nothing withheld, a grant of nothing, and the first set again.
func TestAuthorAccountLineAcrossSevenTurns(t *testing.T) {
	roster := mcpCallRoster + `
[presets.readsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["read"]

[presets.mcpalpha]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:docs/alpha"]

[presets.mcpfanout]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:docs/fanout"]
`
	var steps []fake.Step
	for i := 0; i < 7; i++ {
		steps = append(steps, enginetest.Reply(authorText))
	}
	// Nothing is pinned, so each MCP tool is withheld by its listing; the
	// conversation's workspace is the same for every turn.
	c := mcpCallHarness{roster: roster, pin: []string{}, scripts: map[string][]fake.Step{"author": steps}}
	h, _ := c.start(t)
	ws := workspaceDir(t)
	var conv *string
	for i, w := range []struct{ preset, workspace, line string }{
		{"mcpalpha", ws, journal.AuthorToolsLineWithheld},
		{"mcpalpha", ws, journal.AuthorToolsLineNone},
		{"mcpalpha", ws, journal.AuthorToolsLineNone},
		{"mcpfanout", ws, journal.AuthorToolsLineWithheld},
		{"readsolo", ws, journal.AuthorToolsLineNothingWithheld},
		{"solo", ws, journal.AuthorToolsLineNone},
		{"mcpalpha", ws, journal.AuthorToolsLineWithheld},
	} {
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s" + string(rune('a'+i)), Input: "question", Preset: &w.preset, Workspace: w.workspace, ConversationID: conv})
		if err != nil {
			t.Fatalf("turn %d: %v", i+1, err)
		}
		conv = &reply.ConversationID
		wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
		acct, ok := accountOf(t, h, reply.TurnID, 0)
		if !ok || acct.Line != w.line {
			t.Fatalf("turn %d (%s): line %q, ok %v, want %q", i+1, w.preset, acct.Line, ok, w.line)
		}
	}
}

// A change of author alone gives withheld when the list is non-empty and none
// when both lists are empty; a change of preset with the same author and set
// gives none.
func TestAuthorAccountLineOnAChangeOfAuthorAndOfPreset(t *testing.T) {
	roster := strings.ReplaceAll(toolRoster("5"), `eligible_roles = ["reviewer"]`, `eligible_roles = ["author", "reviewer"]`) + `
[presets.readsolo2]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["read"]

[presets.readbyreviewer]
mode = "solo"
author = "reviewer"
required_reviewers = []
tools = ["read"]
`
	for name, tc := range map[string]struct {
		workspace string
		second    string
		line      string
	}{
		"author alone, non-empty list": {"", "readbyreviewer", journal.AuthorToolsLineWithheld},
		"author alone, both empty":     {workspaceDir(t), "readbyreviewer", journal.AuthorToolsLineNone},
		"preset alone":                 {"", "readsolo2", journal.AuthorToolsLineNone},
	} {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t, roster, map[string][]fake.Step{
				"author":   {enginetest.Reply(authorText), enginetest.Reply(authorText)},
				"reviewer": {enginetest.Reply(authorText)},
			}, refereeOpts()...)
			first := "readsolo"
			r1, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "a", Input: "q", Preset: &first, Workspace: tc.workspace})
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, r1.TurnID, engine.StateSoloComplete, "solo_ok")
			r2, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "b", Input: "q", Preset: &tc.second, Workspace: tc.workspace, ConversationID: &r1.ConversationID})
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, r2.TurnID, engine.StateSoloComplete, "solo_ok")
			acct, ok := accountOf(t, h, r2.TurnID, 0)
			if !ok || acct.Line != tc.line {
				t.Fatalf("line %q, ok %v, want %q", acct.Line, ok, tc.line)
			}
		})
	}
}

// The predecessor cases of section 5, as stored lines. A predecessor with no
// account (journaled before the addendum, or ended before an author request,
// or a deliberate turn ended in the proposal phase) breaks the chain, so the
// turn after it draws withheld again; a trimmed predecessor does not.
func TestAuthorAccountLineAfterAPredecessorWithNoAccount(t *testing.T) {
	steps := func(n int) []fake.Step {
		var out []fake.Step
		for i := 0; i < n; i++ {
			out = append(out, enginetest.Reply(authorText))
		}
		return out
	}
	submit := func(t *testing.T, h *enginetest.Harness, id, preset string, conv *string, from *string) wire.SubmitReply {
		t.Helper()
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: id, Input: "question", Preset: &preset, ConversationID: conv, ContextFromTurn: from})
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	lineOf := func(t *testing.T, h *enginetest.Harness, turn string) string {
		t.Helper()
		acct, ok := accountOf(t, h, turn, 0)
		if !ok {
			t.Fatalf("no account for turn %s", turn)
		}
		return acct.Line
	}

	t.Run("a deliberate turn ended in the proposal phase", func(t *testing.T) {
		h := enginetest.New(t, deliberateAccountRoster(), map[string][]fake.Step{
			"author":   append(steps(1), enginetest.Reply("fine"), enginetest.Reply(authorText)),
			"reviewer": {toolStep()},
		})
		first := submit(t, h, "a", "readsolo", nil, nil)
		wantEnd(t, h, first.TurnID, engine.StateSoloComplete, "solo_ok")
		if got := lineOf(t, h, first.TurnID); got != journal.AuthorToolsLineWithheld {
			t.Fatalf("first line %q", got)
		}
		mid := submit(t, h, "b", "deliberate", &first.ConversationID, nil)
		wantEnd(t, h, mid.TurnID, engine.StateIncomplete, "proposal_failed:reviewer")
		if _, ok := accountOf(t, h, mid.TurnID, 0); ok {
			t.Fatal("a turn that ended in the proposal phase has an account")
		}
		last := submit(t, h, "c", "readsolo", &first.ConversationID, nil)
		wantEnd(t, h, last.TurnID, engine.StateSoloComplete, "solo_ok")
		if got := lineOf(t, h, last.TurnID); got != journal.AuthorToolsLineWithheld {
			t.Errorf("line %q after the proposal-phase turn, want withheld: the chain is broken", got)
		}
	})

	t.Run("a turn that ended before an author request or was journaled before the addendum", func(t *testing.T) {
		h := enginetest.New(t, deliberateAccountRoster(), map[string][]fake.Step{"author": steps(2)})
		first := submit(t, h, "a", "readsolo", nil, nil)
		wantEnd(t, h, first.TurnID, engine.StateSoloComplete, "solo_ok")
		err := h.Store.Tx(func(tx *journal.Tx) error {
			run, _, err := tx.CreateRun([]byte(`{}`))
			if err != nil {
				return err
			}
			id, err := tx.CreateTurnWithConversation(run, "solo", nil, first.ConversationID)
			if err != nil {
				return err
			}
			return tx.EndTurn(id, engine.StateIncomplete, "cancelled")
		})
		if err != nil {
			t.Fatal(err)
		}
		last := submit(t, h, "c", "readsolo", &first.ConversationID, nil)
		wantEnd(t, h, last.TurnID, engine.StateSoloComplete, "solo_ok")
		if got := lineOf(t, h, last.TurnID); got != journal.AuthorToolsLineWithheld {
			t.Errorf("line %q after a turn with no account, want withheld", got)
		}
	})

	t.Run("a trimmed predecessor", func(t *testing.T) {
		h := enginetest.New(t, deliberateAccountRoster(), map[string][]fake.Step{"author": steps(3)})
		first := submit(t, h, "a", "readsolo", nil, nil)
		wantEnd(t, h, first.TurnID, engine.StateSoloComplete, "solo_ok")
		second := submit(t, h, "b", "readsolo", &first.ConversationID, nil)
		wantEnd(t, h, second.TurnID, engine.StateSoloComplete, "solo_ok")
		// The third turn's context starts after the first: the predecessor of
		// the third is the second, and the first is trimmed from its history.
		// The wire cannot exclude the immediate predecessor, so this is as near
		// as a test can get to telling journal order from history order.
		third := submit(t, h, "c", "readsolo", &first.ConversationID, &second.TurnID)
		wantEnd(t, h, third.TurnID, engine.StateSoloComplete, "solo_ok")
		if got := lineOf(t, h, third.TurnID); got != journal.AuthorToolsLineNone {
			t.Errorf("line %q, want none: trimming does not break the chain", got)
		}
	})
}
