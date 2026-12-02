package engine_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of the author's tool account (v5 addendum 1, section 2): built in the
// transaction of a round's first author request, and its withdrawals.

func accountOf(t *testing.T, h *enginetest.Harness, turn string, round int) (*journal.AuthorToolAccount, bool) {
	t.Helper()
	var acct *journal.AuthorToolAccount
	var ok bool
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		acct, ok, err = tx.AuthorToolAccount(turn, round)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return acct, ok
}

func offeredNames(a *journal.AuthorToolAccount) []string {
	var out []string
	for _, o := range a.Offered {
		out = append(out, o.Name)
	}
	return out
}

func reasonMap(rs []journal.AuthorToolReason) map[string]string {
	m := map[string]string{}
	for _, r := range rs {
		m[r.Name] = r.Reason
	}
	return m
}

func submitAccountSolo(t *testing.T, h *enginetest.Harness, id, preset, workspace string) string {
	t.Helper()
	reply, err := h.Engine.Submit(toolReq(id, preset, workspace))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	return reply.TurnID
}

func TestAuthorAccountBuiltAtTheFirstRequest(t *testing.T) {
	h := enginetest.New(t, toolRoster("5"), map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}, refereeOpts()...)
	turn := submitAccountSolo(t, h, "s1", "readsolo", workspaceDir(t))
	acct, ok := accountOf(t, h, turn, 0)
	if !ok {
		t.Fatal("no account for round 0")
	}
	if want := []string{"read_file", "list_dir", "search_files"}; !slices.Equal(offeredNames(acct), want) {
		t.Errorf("offered %v, want %v", offeredNames(acct), want)
	}
	if len(acct.Withdrawn) != 0 || len(acct.Withheld) != 0 || acct.Line != journal.AuthorToolsLineNone || acct.Participant != "author" {
		t.Errorf("account %+v: want nothing withdrawn or withheld, line none", acct)
	}
	if acct.Figures != nil {
		t.Errorf("figures %+v written by this task", acct.Figures)
	}
	if _, ok := accountOf(t, h, turn, 1); ok {
		t.Error("an account for round 1 of a solo turn")
	}
}

func TestAuthorAccountNoWorkspaceWithholdsFileTools(t *testing.T) {
	h := enginetest.New(t, toolRoster("5"), map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}, refereeOpts()...)
	turn := submitAccountSolo(t, h, "s1", "readsolo", "")
	acct, _ := accountOf(t, h, turn, 0)
	want := map[string]string{"read_file": "no_workspace", "list_dir": "no_workspace", "search_files": "no_workspace"}
	if got := reasonMap(acct.Withheld); !mapsEqualStr(got, want) || len(acct.Offered) != 0 {
		t.Fatalf("withheld %v offered %v, want %v", got, offeredNames(acct), want)
	}
	if acct.Line != journal.AuthorToolsLineWithheld {
		t.Errorf("line %q", acct.Line)
	}
}

func mapsEqualStr(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestAuthorAccountOfAPresetGrantingNothing(t *testing.T) {
	h := enginetest.New(t, toolRoster("5"), map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}, refereeOpts()...)
	turn := submitAccountSolo(t, h, "s1", "solo", "")
	acct, ok := accountOf(t, h, turn, 0)
	if !ok || len(acct.Offered) != 0 || len(acct.Withdrawn) != 0 || len(acct.Withheld) != 0 || acct.Line != journal.AuthorToolsLineNone {
		t.Fatalf("account %+v, ok %v: want every list empty and line none", acct, ok)
	}
}

// Each revision round has its own account, built at its first author request.
func TestAuthorAccountBuiltForEachRevisionRound(t *testing.T) {
	roster := strings.Replace(toolRoster("5"), "max_rounds = 0", "max_rounds = 2", 1)
	scripts := map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText), enginetest.Reply(revisedText)},
		"reviewer": {blockStep("b1"), v2Verdict("1", "approve", "", "b1 withdrawn")},
	}
	h := enginetest.New(t, roster, scripts, refereeOpts()...)
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	for round := 0; round < 2; round++ {
		acct, ok := accountOf(t, h, reply.TurnID, round)
		if !ok {
			t.Fatalf("no account for round %d", round)
		}
		if want := []string{"read_file", "list_dir", "search_files", "write_file", "edit_file", "unstage"}; !slices.Equal(offeredNames(acct), want) {
			t.Errorf("round %d offered %v, want %v", round, offeredNames(acct), want)
		}
	}
	if _, ok := accountOf(t, h, reply.TurnID, 2); ok {
		t.Error("an account for a round that never began")
	}
}

// A request sent with no definitions because the calls are spent leaves the
// lists as they were, and the dispatch proceeds.
func TestAuthorAccountUnchangedWhenCallsAreSpent(t *testing.T) {
	scripts := map[string][]fake.Step{"author": {
		toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`)),
		enginetest.Reply(authorText),
	}}
	h := enginetest.New(t, toolRoster("1"), scripts, refereeOpts()...)
	turn := submitAccountSolo(t, h, "s1", "readsolo", workspaceDir(t))
	reqs := h.Adapters["author"].Calls()
	if len(reqs) != 2 || len(reqs[1].Request.Tools) != 0 {
		t.Fatalf("%d requests, the second carrying %d definitions: want the calls spent", len(reqs), len(reqs[1].Request.Tools))
	}
	acct, _ := accountOf(t, h, turn, 0)
	if want := []string{"read_file", "list_dir", "search_files"}; !slices.Equal(offeredNames(acct), want) || len(acct.Withdrawn) != 0 || len(acct.Withheld) != 0 {
		t.Fatalf("account %+v after the calls were spent", acct)
	}
}

// bash offered at the round's first request and withdrawn, with its reason,
// when the gate closes before a later request of the round. The request
// carrying unstage_effect is not part of this; the partition and the dispatch
// hold.
func TestAuthorAccountWithdrawsBashWhenTheGateCloses(t *testing.T) {
	var h *enginetest.Harness
	step := toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`))
	step.Build = func(transport.CompleteRequest) string {
		h.Engine.ExecGate().Close("another call: containment not confirmed empty")
		return toolStepText
	}
	be := passingBackend(allCaps)
	opts := execOpts(t, be, fakeShell(t, "bash"))
	h = enginetest.New(t, execRoster("\n[tools]\nmax_calls_per_turn = 5\n"), map[string][]fake.Step{"author": {step, enginetest.Reply(authorText)}}, opts...)
	turn := submitAccountSolo(t, h, "s1", "exec", workspaceDir(t))
	acct, _ := accountOf(t, h, turn, 0)
	if !slices.Contains(offeredNames(acct), "read_file") || slices.Contains(offeredNames(acct), tools.NameBash) {
		t.Errorf("offered %v: want bash gone and read_file still there", offeredNames(acct))
	}
	if got := reasonMap(acct.Withdrawn); !mapsEqualStr(got, map[string]string{tools.NameBash: "containment_unverified"}) {
		t.Errorf("withdrawn %v", got)
	}
	if len(acct.Withheld) != 0 {
		t.Errorf("withheld %v", acct.Withheld)
	}
	reqs := h.Adapters["author"].Calls()
	if len(reqs) != 2 {
		t.Fatalf("%d author requests, want 2", len(reqs))
	}
	var first, second []string
	for _, d := range reqs[0].Request.Tools {
		first = append(first, d.Function.Name)
	}
	for _, d := range reqs[1].Request.Tools {
		second = append(second, d.Function.Name)
	}
	if !slices.Contains(first, tools.NameBash) || slices.Contains(second, tools.NameBash) {
		t.Errorf("first request carries %v, second %v: want bash only in the first", first, second)
	}
}

// With the gate closed at the round's first request, bash is withheld, never
// withdrawn, and no row says otherwise.
func TestAuthorAccountWithholdsBashOnAClosedGate(t *testing.T) {
	be := passingBackend(allCaps)
	h := enginetest.New(t, execRoster(""), map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}, execOpts(t, be, fakeShell(t, "bash"))...)
	h.Engine.ExecGate().Close("call c1 unverified")
	turn := submitAccountSolo(t, h, "s1", "exec", workspaceDir(t))
	acct, _ := accountOf(t, h, turn, 0)
	if got := reasonMap(acct.Withheld); !mapsEqualStr(got, map[string]string{tools.NameBash: "containment_unverified"}) || len(acct.Withdrawn) != 0 {
		t.Fatalf("withheld %v withdrawn %v", got, acct.Withdrawn)
	}
}

// An MCP tool is withheld by its listing; one whose local gate closes mid-turn
// stays offered and its refused call is in the author's evidence.
func TestAuthorAccountMCPToolStaysOfferedWhenTheGateCloses(t *testing.T) {
	var h *enginetest.Harness
	step := toolStepWith(call("c0", "mcp_0_alpha", `{"q":"a"}`))
	step.Build = func(transport.CompleteRequest) string {
		h.Engine.ExecGate().Close("another call: containment not confirmed empty")
		return toolStepText
	}
	roster := mcpCallRoster + `
[mcp.loc]
transport = "stdio"
command = "loc-server"
timeout_s = 1
[mcp.loc.tools]
alpha = "read"

[presets.locsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:loc"]
`
	c := mcpCallHarness{roster: roster, pin: []string{"docs", "loc"},
		scripts: map[string][]fake.Step{"author": {step, allowReply(), enginetest.Reply(authorText)}}}
	h, _ = c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "locsolo", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	acct, _ := accountOf(t, h, reply.TurnID, 0)
	if len(acct.Offered) != 1 || acct.Offered[0].Name != "loc/alpha" || acct.Offered[0].ProviderName != "mcp_0_alpha" {
		t.Fatalf("offered %+v: want loc/alpha as mcp_0_alpha", acct.Offered)
	}
	if len(acct.Withdrawn) != 0 || len(acct.Withheld) != 0 {
		t.Fatalf("withdrawn %v withheld %v: an MCP tool never moves", acct.Withdrawn, acct.Withheld)
	}
	calls := toolCalls(t, h, reply.TurnID)
	if len(calls) != 1 || calls[0].Result == nil || calls[0].Result.ErrorCode != "mcp_not_sent" {
		t.Fatalf("calls %+v: want the refused call in the evidence", calls)
	}
}

// The display state across a conversation's turns, each against the
// preceding turn in journal order.
func TestAuthorAccountLineAcrossAConversation(t *testing.T) {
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
`
	var steps []fake.Step
	for i := 0; i < 6; i++ {
		steps = append(steps, enginetest.Reply(authorText))
	}
	c := mcpCallHarness{roster: roster, scripts: map[string][]fake.Step{"author": steps}}
	h, _ := c.start(t)
	var conv *string
	want := []struct{ preset, line string }{
		{"readsolo", journal.AuthorToolsLineWithheld},
		{"readsolo", journal.AuthorToolsLineNone},
		{"mcpalpha", journal.AuthorToolsLineNothingWithheld},
		{"mcpalpha", journal.AuthorToolsLineNone},
		{"solo", journal.AuthorToolsLineNone},
		{"readsolo", journal.AuthorToolsLineWithheld},
	}
	for i, w := range want {
		preset := w.preset
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s" + string(rune('a'+i)), Input: "question", Preset: &preset, ConversationID: conv})
		if err != nil {
			t.Fatalf("turn %d: %v", i, err)
		}
		conv = &reply.ConversationID
		wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
		acct, ok := accountOf(t, h, reply.TurnID, 0)
		if !ok || acct.Line != w.line {
			t.Fatalf("turn %d (%s): line %q, ok %v, want %q", i+1, w.preset, acct.Line, ok, w.line)
		}
	}
}
