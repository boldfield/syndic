package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of the display state line stored with the author's tool account
// (v5 addendum 1, section 5), against the preceding turn of the conversation.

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
