package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// A later turn's history carries a deliberate turn's input and approved
// answer, and none of its proposals, critiques or disposition.
func TestDeliberateTurnHistoryCarriesInputAndAnswerOnly(t *testing.T) {
	const (
		input       = "FIRST-TURN-INPUT-MARKER"
		answer      = "FIRST-TURN-ANSWER-MARKER"
		proposalA   = "FIRST-PROPOSAL-A-MARKER"
		proposalB   = "FIRST-PROPOSAL-B-MARKER"
		critiqueA   = "FIRST-CRITIQUE-A-MARKER"
		critiqueB   = "FIRST-CRITIQUE-B-MARKER"
		disposition = "FIRST-DISPOSITION-MARKER"
	)
	firstEnvelope := "=== SYNDIC ANSWER ===\n" + answer + "\n=== SYNDIC DISPOSITION ===\n" + disposition
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply(proposalA), enginetest.Reply(critiqueA), enginetest.Reply(firstEnvelope), enginetest.Reply("sp"), enginetest.Reply("sc"), enginetest.Reply(deliberateEnvelope)},
		"reviewer": {enginetest.Reply(proposalB), enginetest.Reply(critiqueB), approveStep(), enginetest.Reply("sp2"), enginetest.Reply("sc2"), approveStep()},
	})
	name := "deliberate"
	first, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: input, Preset: &name})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, first.TurnID, engine.StateApproved, "all_approved")
	before := map[string]int{"author": len(h.Adapters["author"].Calls()), "reviewer": len(h.Adapters["reviewer"].Calls())}

	conv := first.ConversationID
	second, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "SECOND-TURN-INPUT", Preset: &name, ConversationID: &conv})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, second.TurnID, engine.StateApproved, "all_approved")

	checked := 0
	for role, n := range before {
		for _, c := range h.Adapters[role].Calls()[n:] {
			var all strings.Builder
			for _, m := range c.Request.Messages {
				all.WriteString(m.Content)
				all.WriteString("\n")
			}
			for _, want := range []string{input, answer} {
				if !strings.Contains(all.String(), want) {
					t.Fatalf("%s request of the second turn lacks %q", role, want)
				}
			}
			for _, bad := range []string{proposalA, proposalB, critiqueA, critiqueB, disposition} {
				if strings.Contains(all.String(), bad) {
					t.Fatalf("%s request of the second turn carries %q", role, bad)
				}
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no second-turn request was checked")
	}
}
