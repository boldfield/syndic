package journal_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/journal"
)

type selectionFixture struct {
	*convFixture
	run, conv string
}

func newSelectionFixture(t *testing.T) *selectionFixture {
	t.Helper()
	f := newConvFixture(t)
	run, _, err := f.store.CreateRun([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	return &selectionFixture{convFixture: f, run: run, conv: f.createConversation(t, nil)}
}

const interimBudget = `{"projected":10,"worst_case_projected":10,"reserved":5,"charged":40,"limit":50,"exhausted":false}`

func (f *selectionFixture) selecting(t *testing.T, submission string, tainted bool) string {
	t.Helper()
	var turn string
	err := f.store.Tx(func(tx *journal.Tx) error {
		var err error
		turn, err = tx.CreateSelectingTurn(journal.SelectingTurnParams{
			RunID:          f.run,
			ConversationID: f.conv,
			SubmissionID:   submission,
			SubmissionHash: "hash-" + submission,
			Input:          "what is the weather",
			FileTainted:    tainted,
			Candidates:     json.RawMessage(`[{"preset":"solo","admissible":true},{"preset":"review","admissible":true}]`),
			TurnDeadline:   time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			TurnDeadlineMS: 60000,
			BudgetJSON:     json.RawMessage(interimBudget),
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

func (f *selectionFixture) leave(t *testing.T, turn string, limit int, by string) (journal.LeaveSelectingResult, error) {
	t.Helper()
	var res journal.LeaveSelectingResult
	cause := ""
	if by == journal.SelectedByFallback {
		cause = "malformed"
	}
	err := f.store.Tx(func(tx *journal.Tx) error {
		var err error
		res, err = tx.LeaveSelecting(journal.LeaveSelectingParams{
			TurnID:             turn,
			Preset:             "review",
			Mode:               "review",
			AttemptDeadlineMS:  1000,
			TurnDeadlineMS:     90000,
			TurnDeadline:       time.Date(2026, 12, 1, 0, 1, 0, 0, time.UTC),
			FileTainted:        true,
			BudgetLimit:        limit,
			Projected:          70,
			WorstCaseProjected: 80,
			Selection: journal.SelectionRecord{
				By:          by,
				Cause:       cause,
				Offered:     []string{"solo", "review"},
				Fallback:    "review",
				Context:     "input",
				ContextSent: "input",
			},
			Reason: "needs a second look",
		})
		return err
	})
	return res, err
}

func TestSelectingTurnIsCreatedWithWhatTheSubmitStores(t *testing.T) {
	f := newSelectionFixture(t)
	turn := f.selecting(t, "s1", true)

	row, err := f.store.GetTurn(turn)
	if err != nil {
		t.Fatal(err)
	}
	if row.Preset != "" || row.TerminalState != "" {
		t.Fatalf("preset %q, terminal %q; a selecting turn has neither", row.Preset, row.TerminalState)
	}
	if row.Input == nil || *row.Input != "what is the weather" {
		t.Fatalf("input = %v", row.Input)
	}
	if !row.FileTainted || row.SubmissionID != "s1" || row.SubmissionHash != "hash-s1" || row.TurnDeadlineMS != 60000 || row.TurnDeadline == nil {
		t.Fatalf("turn row = %+v", row)
	}
	var budget map[string]any
	if err := json.Unmarshal(row.BudgetJSON, &budget); err != nil || budget["limit"] != float64(50) {
		t.Fatalf("budget = %s, %v", row.BudgetJSON, err)
	}
	found, ok, err := f.store.FindSubmission("s1")
	if err != nil || !ok || found.ID != turn {
		t.Fatalf("FindSubmission = %+v, %v, %v", found, ok, err)
	}
	err = f.store.Tx(func(tx *journal.Tx) error {
		st, ok, err := tx.SelectingTurn(turn)
		if err != nil || !ok || !st.Selecting || st.Selection != nil || !strings.Contains(string(st.Candidates), `"review"`) {
			t.Fatalf("SelectingTurn = %+v, %v, %v", st, ok, err)
		}
		_, err = tx.CreateSelectingTurn(journal.SelectingTurnParams{
			RunID: f.run, ConversationID: f.conv, SubmissionID: "s1", SubmissionHash: "x",
			Candidates: json.RawMessage(`[]`), BudgetJSON: json.RawMessage(interimBudget),
		})
		if !errors.Is(err, journal.ErrDuplicateSubmission) {
			t.Fatalf("duplicate submission = %v", err)
		}
		return errors.New("rollback")
	})
	if err == nil || err.Error() != "rollback" {
		t.Fatal(err)
	}
}

func TestOrdinaryTurnDidNotBeginSelecting(t *testing.T) {
	f := newSelectionFixture(t)
	turn := f.createTurn(t, f.run, f.conv)
	err := f.store.Tx(func(tx *journal.Tx) error {
		_, ok, err := tx.SelectingTurn(turn)
		if ok || err != nil {
			t.Fatalf("SelectingTurn = %v, %v", ok, err)
		}
		if _, err := tx.LeaveSelecting(journal.LeaveSelectingParams{TurnID: turn, Preset: "p", Mode: "solo"}); !errors.Is(err, journal.ErrNotSelecting) {
			t.Fatalf("LeaveSelecting = %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSelectorAttemptPrecedesTheSelectionRecordAndParticipantsFollowIt(t *testing.T) {
	f := newSelectionFixture(t)
	turn := f.selecting(t, "s1", false)

	selector, err := f.store.BeginAttemptWith(journal.AttemptParams{TurnID: turn, Participant: "local/small", Phase: journal.PhaseSelector})
	if err != nil {
		t.Fatalf("a selector attempt of a selecting turn: %v", err)
	}
	if _, err := f.store.BeginAttemptWith(journal.AttemptParams{TurnID: turn, Participant: "author", Phase: "author"}); err == nil {
		t.Fatal("a participant attempt was journaled before the selection record")
	}
	if _, err := f.store.BeginAttempt(turn, "author", "author", 0, nil, ""); err == nil {
		t.Fatal("a participant attempt was journaled before the selection record (BeginAttempt)")
	}

	res, err := f.leave(t, turn, 100, journal.SelectedBySelector)
	if err != nil {
		t.Fatal(err)
	}
	_ = res
	author, err := f.store.BeginAttemptWith(journal.AttemptParams{TurnID: turn, Participant: "author", Phase: "author"})
	if err != nil {
		t.Fatalf("participant attempt after the record: %v", err)
	}

	events, err := f.store.EventsSince(0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var selected int
	for _, ev := range events {
		if ev.Kind == journal.EventKindModeSelected && ev.TurnID == turn {
			selected++
		}
	}
	if selected != 1 {
		t.Fatalf("%d mode_selected events, want 1", selected)
	}
	_ = selector
	_ = author
}

func TestLeaveSelectingWritesTheRecordTheEventAndTheTurnsFigures(t *testing.T) {
	f := newSelectionFixture(t)
	turn := f.selecting(t, "s1", false)

	res, err := f.leave(t, turn, 100, journal.SelectedByFallback)
	if err != nil {
		t.Fatal(err)
	}
	if res.BudgetExhausted {
		t.Fatal("charged 40 under limit 100 is exhausted")
	}
	rec := res.Selection
	if rec.TurnID != turn || rec.Preset != "review" || rec.By != "fallback" || rec.Cause != "malformed" || rec.ReasonSHA256 == "" {
		t.Fatalf("record = %+v", rec)
	}
	if rec.Excluded == nil || len(rec.Excluded) != 0 {
		t.Fatalf("excluded = %#v, want an empty list", rec.Excluded)
	}

	reason, err := f.store.Content(rec.ReasonSHA256)
	if err != nil || string(reason) != "needs a second look" {
		t.Fatalf("reason content = %q, %v", reason, err)
	}

	row, err := f.store.GetTurn(turn)
	if err != nil {
		t.Fatal(err)
	}
	if row.Preset != "review" || row.Mode != "review" || row.TurnDeadlineMS != 90000 || row.AttemptDeadlineMS != 1000 || !row.FileTainted {
		t.Fatalf("turn row = %+v", row)
	}
	if got := row.TurnDeadline.Format(time.RFC3339); got != "2026-12-01T00:01:00Z" {
		t.Fatalf("deadline = %s", got)
	}
	var budget map[string]any
	if err := json.Unmarshal(row.BudgetJSON, &budget); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"limit": 100.0, "projected": 70.0, "worst_case_projected": 80.0, "reserved": 5.0, "charged": 40.0, "exhausted": false}
	for k, v := range want {
		if budget[k] != v {
			t.Errorf("budget[%s] = %v, want %v (%s)", k, budget[k], v, row.BudgetJSON)
		}
	}

	var event journal.Event
	events, err := f.store.EventsSince(0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Kind == journal.EventKindModeSelected {
			event = ev
		}
	}
	var payload journal.SelectionRecord
	if err := json.Unmarshal(event.Data, &payload); err != nil || payload.TurnID != turn || payload.By != "fallback" || payload.ReasonSHA256 != rec.ReasonSHA256 {
		t.Fatalf("event %s: %+v, %v", event.Data, payload, err)
	}

	err = f.store.Tx(func(tx *journal.Tx) error {
		st, _, err := tx.SelectingTurn(turn)
		if err != nil || st.Selecting || st.Selection == nil || st.Selection.Preset != "review" || len(st.Selection.Offered) != 2 {
			t.Fatalf("SelectingTurn = %+v, %v", st, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.leave(t, turn, 100, journal.SelectedBySelector); !errors.Is(err, journal.ErrNotSelecting) {
		t.Fatalf("second leave = %v", err)
	}
}

func TestLeaveSelectingJudgesExhaustionAgainstTheNewLimit(t *testing.T) {
	f := newSelectionFixture(t)
	over := f.selecting(t, "s1", false)
	res, err := f.leave(t, over, 30, journal.SelectedBySelector)
	if err != nil || !res.BudgetExhausted {
		t.Fatalf("charged 40 over limit 30: %+v, %v", res, err)
	}
	row, err := f.store.GetTurn(over)
	if err != nil || !strings.Contains(string(row.BudgetJSON), `"exhausted":true`) || !strings.Contains(string(row.BudgetJSON), `"charged":40`) {
		t.Fatalf("budget = %s, %v", row.BudgetJSON, err)
	}

	atLimit := f.selecting(t, "s2", false)
	res, err = f.leave(t, atLimit, 40, journal.SelectedBySelector)
	if err != nil || res.BudgetExhausted {
		t.Fatalf("charged 40 at limit 40: %+v, %v", res, err)
	}
}

func TestLeaveSelectingNeverClearsTaint(t *testing.T) {
	f := newSelectionFixture(t)
	turn := f.selecting(t, "s1", true)
	err := f.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.LeaveSelecting(journal.LeaveSelectingParams{
			TurnID: turn, Preset: "solo", Mode: "solo", BudgetLimit: 100,
			Selection: journal.SelectionRecord{By: journal.SelectedByOnlyCandidate, Fallback: "solo", Context: "input", ContextSent: "none"},
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	row, err := f.store.GetTurn(turn)
	if err != nil || !row.FileTainted {
		t.Fatalf("tainted = %v, %v", row.FileTainted, err)
	}
}

func TestLeaveSelectingLosesToATerminalTransition(t *testing.T) {
	f := newSelectionFixture(t)
	turn := f.selecting(t, "s1", false)
	if err := f.store.Tx(func(tx *journal.Tx) error { return tx.EndTurn(turn, "cancelled", "cancelled") }); err != nil {
		t.Fatal(err)
	}
	if _, err := f.leave(t, turn, 100, journal.SelectedBySelector); !errors.Is(err, journal.ErrNotSelecting) {
		t.Fatalf("leave after cancel = %v", err)
	}
	err := f.store.Tx(func(tx *journal.Tx) error {
		st, ok, err := tx.SelectingTurn(turn)
		if err != nil || !ok || st.Selecting || st.Selection != nil {
			t.Fatalf("SelectingTurn = %+v, %v, %v", st, ok, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSelectionRecordIsImmutable(t *testing.T) {
	f := newSelectionFixture(t)
	turn := f.selecting(t, "s1", false)
	if _, err := f.leave(t, turn, 100, journal.SelectedBySelector); err != nil {
		t.Fatal(err)
	}
	conn := f.db.Conn()
	if _, err := conn.Exec(`UPDATE turn_selections SET preset = 'solo' WHERE turn_id = ?`, turn); err == nil {
		t.Fatal("selection record updated")
	}
	if _, err := conn.Exec(`DELETE FROM turn_selections WHERE turn_id = ?`, turn); err == nil {
		t.Fatal("selection record deleted")
	}
	if _, err := conn.Exec(`UPDATE turns SET selection_candidates = '[]' WHERE id = ?`, turn); err == nil {
		t.Fatal("candidates evaluation changed")
	}
	if _, err := conn.Exec(`UPDATE turns SET began_selecting = 0 WHERE id = ?`, turn); err == nil {
		t.Fatal("began_selecting cleared")
	}
}

func TestPreviousEndedTurn(t *testing.T) {
	f := newSelectionFixture(t)
	read := func() (journal.PreviousTurn, bool) {
		t.Helper()
		var prev journal.PreviousTurn
		var ok bool
		if err := f.store.Tx(func(tx *journal.Tx) error {
			var err error
			prev, ok, err = tx.PreviousEndedTurn(f.conv)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return prev, ok
	}
	if _, ok := read(); ok {
		t.Fatal("a conversation with no turn has a previous turn")
	}

	first := f.selecting(t, "s1", false)
	if _, err := f.leave(t, first, 100, journal.SelectedBySelector); err != nil {
		t.Fatal(err)
	}
	if _, ok := read(); ok {
		t.Fatal("an open turn is not an ended turn")
	}
	if err := f.store.Tx(func(tx *journal.Tx) error { return tx.EndTurn(first, "approved", "done") }); err != nil {
		t.Fatal(err)
	}
	if prev, ok := read(); !ok || prev.TurnID != first || prev.Preset != "review" || prev.NoPreset || prev.State != "approved" {
		t.Fatalf("previous = %+v, %v", prev, ok)
	}

	second := f.selecting(t, "s2", false)
	if prev, _ := read(); prev.TurnID != first {
		t.Fatalf("the open selecting turn is the previous turn: %+v", prev)
	}
	if err := f.store.Tx(func(tx *journal.Tx) error { return tx.EndTurn(second, "cancelled", "cancelled") }); err != nil {
		t.Fatal(err)
	}
	if prev, ok := read(); !ok || prev.TurnID != second || prev.Preset != "" || !prev.NoPreset || prev.State != "cancelled" {
		t.Fatalf("previous = %+v, %v; want the turn that ended while selecting, with no preset", prev, ok)
	}
}

func TestLeaveSelectingRefusesACauseOnANonFallbackChooser(t *testing.T) {
	f := newSelectionFixture(t)
	turn := f.selecting(t, "s1", false)
	err := f.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.LeaveSelecting(journal.LeaveSelectingParams{
			TurnID: turn, Preset: "review", Mode: "review",
			Selection: journal.SelectionRecord{By: journal.SelectedBySelector, Cause: "malformed"},
		})
		return err
	})
	if err == nil || errors.Is(err, journal.ErrNotSelecting) {
		t.Fatalf("a selector choice with a cause = %v; want a refusal", err)
	}
}
