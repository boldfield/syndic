package engine_test

import (
	"strings"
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

// A turn that ended before any dispatch wrote no message, and its input is in
// the next turn's history document. The turn is accepted while the author's
// pool is held by an unconfirmed cancel, so it queues, and is cancelled there.
func TestHistoryDocumentCarriesInputOfTurnEndedBeforeDispatch(t *testing.T) {
	const queuedInput = "QUEUED-NEVER-DISPATCHED-INPUT-MARKER"
	scripts := map[string][]fake.Step{"author": {{Kind: fake.StepKindHang}, enginetest.Reply(authorText)}}
	h := enginetest.New(t, schedRoster("100000h", "100000h", []reviewer{{"r1", "p"}}, nil, ""), scripts,
		enginetest.ClockStart(farFuture), enginetest.CancelUnconfirmed())
	first, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	attemptID := attemptsOf(h, first.TurnID, "author")[0]
	if err := h.Engine.Cancel(first.TurnID); err != nil {
		t.Fatal(err)
	}
	waitHold(t, h, attemptID, false)

	conv := first.ConversationID
	queued, err := h.Engine.Submit(soloIn("s2", queuedInput, &conv))
	if err != nil {
		t.Fatal(err)
	}
	waitParticipantState(t, h, "author", engine.ParticipantQueued)
	if n := len(attemptsOf(h, queued.TurnID, "author")); n != 0 {
		t.Fatalf("queued turn has %d attempts", n)
	}
	if err := h.Engine.Cancel(queued.TurnID); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, queued.TurnID, engine.StateCancelled, "cancelled")
	wantStoredInput(t, h, queued.TurnID, queuedInput)
	var messages int
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM messages WHERE turn_id = ?`, queued.TurnID).Scan(&messages); err != nil || messages != 0 {
		t.Fatalf("queued turn has %d messages, %v", messages, err)
	}

	if _, err := h.Engine.Release(wire.ReleaseRequest{Pool: "default", Reason: "server restarted"}); err != nil {
		t.Fatal(err)
	}
	next, err := h.Engine.Submit(soloIn("s3", "third", &conv))
	if err != nil {
		t.Fatal(err)
	}
	if next.ContextHash == "" {
		t.Fatal("the next turn has no context hash")
	}
	doc, err := h.Store.HistoryDocument(next.ContextHash)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), queuedInput) {
		t.Fatalf("history document lacks the input of the turn that ended before dispatch:\n%s", doc)
	}
}
