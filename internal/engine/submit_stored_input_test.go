package engine_test

import (
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

func wantStoredInput(t *testing.T, h *enginetest.Harness, turnID, want string) {
	t.Helper()
	row, err := h.Store.GetTurn(turnID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Input == nil || *row.Input != want {
		t.Fatalf("stored input = %v, want %q", row.Input, want)
	}
}

// Every path that creates a turn stores its input: solo, ordinary review and
// deliberate submits.
func TestSubmitStoresInputWhenTurnIsCreated(t *testing.T) {
	t.Run("solo", func(t *testing.T) {
		h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("answer"))
		reply := submitSolo(t, h, soloIn("s1", "solo input", nil))
		wantStoredInput(t, h, reply.TurnID, "solo input")
	})
	t.Run("review", func(t *testing.T) {
		h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
			"author":   {enginetest.Reply("answer")},
			"reviewer": {approveStep()},
		})
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "review input"})
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		wantStoredInput(t, h, reply.TurnID, "review input")
	})
	t.Run("deliberate", func(t *testing.T) {
		envelope := "=== SYNDIC ANSWER ===\nanswer\n=== SYNDIC DISPOSITION ===\nd"
		h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
			"author":   {enginetest.Reply("pa"), enginetest.Reply("ca"), enginetest.Reply(envelope)},
			"reviewer": {enginetest.Reply("pb"), enginetest.Reply("cb"), approveStep()},
		})
		name := "deliberate"
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "deliberate input", Preset: &name})
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		wantStoredInput(t, h, reply.TurnID, "deliberate input")
	})
}
