package engine_test

import (
	"encoding/json"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

func dispatchOf(t *testing.T, h *enginetest.Harness, attemptID string, index int) journal.Dispatch {
	t.Helper()
	var d journal.Dispatch
	var found bool
	err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		d, found, err = tx.GetDispatch(attemptID, index)
		return err
	})
	if err != nil || !found {
		t.Fatalf("dispatch %s/%d: found %v, %v", attemptID, index, found, err)
	}
	return d
}

func withUsage(s fake.Step, prompt, completion int) fake.Step {
	s.Usage = &transport.Usage{Prompt: prompt, Completion: completion}
	return s
}

// settledRun runs a solo turn whose first send gets first and whose retry is
// answered, and returns the attempt's two dispatch rows and the turn's budget.
func settledRun(t *testing.T, first fake.Step) (d0, d1 journal.Dispatch, rec recordView) {
	t.Helper()
	h := enginetest.New(t, retryRoster("1ms", ""), map[string][]fake.Step{"author": {first, enginetest.Reply("fine")}})
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	advanceUntilCalls(t, h, "author", 2)
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	id := attemptRow(t, h, reply.TurnID).ID
	d0, d1 = dispatchOf(t, h, id, 0), dispatchOf(t, h, id, 1)
	return d0, d1, budgetOf(t, h, reply.TurnID)
}

func i(p *int64) int64 {
	if p == nil {
		return -1
	}
	return *p
}

func TestSendThrottledIsCreditedAndRetryReservesAgain(t *testing.T) {
	d0, d1, rec := settledRun(t, httpStep(429))
	if d0.ReservedTokens == nil || *d0.ReservedTokens <= 2048 || i(d1.ReservedTokens) != *d0.ReservedTokens {
		t.Fatalf("reservations = %v, %v", d0.ReservedTokens, d1.ReservedTokens)
	}
	if i(d0.Settlement) != 0 || d0.SettledAt == nil || d0.UsagePrompt != nil {
		t.Fatalf("429 row = %+v, want credited back in full", d0)
	}
	// The retry's reservation stands as its charge: the credit left only it.
	if int64(rec.Charged) != *d1.ReservedTokens || i(d1.Settlement) != *d1.ReservedTokens || rec.Reserved != 0 {
		t.Fatalf("budget = %+v, retry row = %+v", rec, d1)
	}
}

func TestSendThrottledWithUsageIsChargedIt(t *testing.T) {
	d0, d1, rec := settledRun(t, withUsage(httpStep(429), 30, 12))
	if i(d0.Settlement) != 42 || i(d0.UsagePrompt) != 30 || i(d0.UsageCompletion) != 12 {
		t.Fatalf("429 row = %+v, want charged 42", d0)
	}
	if int64(rec.Charged) != 42+*d1.ReservedTokens {
		t.Fatalf("charged = %d", rec.Charged)
	}
}

func TestSendServerFaultKeepsReservationOrReported(t *testing.T) {
	d0, d1, rec := settledRun(t, httpStep(500))
	if i(d0.Settlement) != *d0.ReservedTokens || int64(rec.Charged) != *d0.ReservedTokens+*d1.ReservedTokens {
		t.Fatalf("500 row = %+v, budget %+v: the reservation stands and the retry adds a second", d0, rec)
	}
	d0, _, _ = settledRun(t, withUsage(httpStep(500), 3, 4))
	if i(d0.Settlement) != *d0.ReservedTokens || i(d0.UsagePrompt) != 3 {
		t.Fatalf("500 reporting less: row = %+v, want the reservation", d0)
	}
	d0, d1, rec = settledRun(t, withUsage(httpStep(500), 6000, 1000))
	if i(d0.Settlement) != 7000 || int64(rec.Charged) != 7000+*d1.ReservedTokens {
		t.Fatalf("500 reporting more: row = %+v, budget %+v", d0, rec)
	}
}

// A retry's usage never changes the first send's charge, and each row shows
// its own reservation, usage and settlement.
func TestSendRetryUsageLeavesEarlierChargeAlone(t *testing.T) {
	h := enginetest.New(t, retryRoster("1ms", ""), map[string][]fake.Step{"author": {
		withUsage(httpStep(500), 3, 4), withUsage(enginetest.Reply("fine"), 100, 50),
	}})
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	advanceUntilCalls(t, h, "author", 2)
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	id := attemptRow(t, h, reply.TurnID).ID
	d0, d1 := dispatchOf(t, h, id, 0), dispatchOf(t, h, id, 1)
	if i(d0.Settlement) != *d0.ReservedTokens || i(d0.UsagePrompt) != 3 || i(d1.UsagePrompt) != 100 || i(d1.UsageCompletion) != 50 || i(d1.Settlement) != 150 {
		t.Fatalf("rows = %+v, %+v", d0, d1)
	}
	if want := *d0.ReservedTokens + 150; int64(budgetOf(t, h, reply.TurnID).Charged) != want {
		t.Fatalf("charged = %d, want %d", budgetOf(t, h, reply.TurnID).Charged, want)
	}
}

func uncertainStep(usage *transport.Usage) fake.Step {
	return fake.Step{
		Kind: fake.StepKindReply, Status: transport.StatusInterrupted, TransportStatus: transport.TransportStatusReset,
		FailureClass: transport.FailureClassUncertain, Usage: usage,
	}
}

func uncertainRun(t *testing.T, usage *transport.Usage, limit int) (*enginetest.Harness, string, journal.Dispatch) {
	t.Helper()
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {uncertainStep(usage)}})
	release := h.Hold("author")
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitEvents(t, h, wire.EventKindAttemptBegun, 1)
	if limit > 0 {
		err = h.Store.Tx(func(tx *journal.Tx) error {
			turn, err := tx.GetTurn(reply.TurnID)
			if err != nil {
				return err
			}
			rec := map[string]any{}
			if err := json.Unmarshal(turn.BudgetJSON, &rec); err != nil {
				return err
			}
			rec["limit"] = limit
			data, err := json.Marshal(rec)
			if err != nil {
				return err
			}
			return tx.SetTurnBudget(reply.TurnID, data)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	release()
	awaitEvents(t, h, wire.EventKindAttemptCompleted, 1)
	id := attemptRow(t, h, reply.TurnID).ID
	return h, reply.TurnID, dispatchOf(t, h, id, 0)
}

func TestSendUncertainChargedMaxOfReservationAndReported(t *testing.T) {
	h, turnID, d := uncertainRun(t, &transport.Usage{Prompt: 9000, Completion: 1000}, 5000)
	if i(d.Settlement) != 10000 || int64(budgetOf(t, h, turnID).Charged) != 10000 {
		t.Fatalf("row = %+v, budget %+v: want charged what it reported", d, budgetOf(t, h, turnID))
	}
	if !budgetOf(t, h, turnID).Exhausted {
		t.Fatal("the turn's budget is not exhausted by the charge")
	}
	exhausted := 0
	for _, ev := range h.Events() {
		if _, ok := ev.Payload.(*wire.EvBudgetExhausted); ok {
			exhausted++
		}
	}
	if exhausted != 1 {
		t.Fatalf("%d budget_exhausted events, want 1", exhausted)
	}

	for _, usage := range []*transport.Usage{{Prompt: 1, Completion: 1}, nil} {
		h, turnID, d := uncertainRun(t, usage, 0)
		if i(d.Settlement) != *d.ReservedTokens || int64(budgetOf(t, h, turnID).Charged) != *d.ReservedTokens {
			t.Fatalf("usage %v: row = %+v, want the full reservation kept", usage, d)
		}
	}
}

// A late result for a settled send, run through the engine's settlement,
// raises the send's charge and the turn's total once; a lower one, or the same
// one again, changes neither.
func TestSendLateResultOnlyRaisesTheCharge(t *testing.T) {
	h, turnID, d := uncertainRun(t, nil, 0)
	id := d.AttemptID
	reserved := *d.ReservedTokens
	if i(d.Settlement) != reserved {
		t.Fatalf("premise: settlement = %v, want the reservation %d", d.Settlement, reserved)
	}
	before := budgetOf(t, h, turnID)
	late := func(prompt, completion int) (journal.Dispatch, recordView) {
		t.Helper()
		if err := h.Engine.SettleLateForTest(turnID, id, &transport.Usage{Prompt: prompt, Completion: completion}); err != nil {
			t.Fatal(err)
		}
		return dispatchOf(t, h, id, 0), budgetOf(t, h, turnID)
	}
	row, rec := late(1, 1)
	if i(row.Settlement) != reserved || rec.Charged != before.Charged || rec.Reserved != before.Reserved {
		t.Fatalf("a lower late result changed the charge: row %+v, budget %+v (was %+v)", row, rec, before)
	}
	row, rec = late(9000, 1000)
	if i(row.Settlement) != 10000 || rec.Charged != before.Charged-int(reserved)+10000 || rec.Reserved != before.Reserved {
		t.Fatalf("a higher late result: row %+v, budget %+v (was %+v)", row, rec, before)
	}
	raised := rec
	row, rec = late(9000, 1000)
	if i(row.Settlement) != 10000 || rec != raised {
		t.Fatalf("the same late result again: row %+v, budget %+v (was %+v)", row, rec, raised)
	}
	row, rec = late(5, 5)
	if i(row.Settlement) != 10000 || rec != raised {
		t.Fatalf("a lower late result after the raise: row %+v, budget %+v", row, rec)
	}
}

// A late result for a send credited back in full raises its charge to what
// it reported, not to its reservation.
func TestSendLateResultAfterCreditRaisesToReported(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {httpStep(400)}})
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, h, reply.TurnID)
	id := attemptRow(t, h, reply.TurnID).ID
	if d := dispatchOf(t, h, id, 0); i(d.Settlement) != 0 || d.ReservedTokens == nil {
		t.Fatalf("premise: 400 row = %+v, want credited back in full", d)
	}
	before := budgetOf(t, h, reply.TurnID)
	if err := h.Engine.SettleLateForTest(reply.TurnID, id, &transport.Usage{Prompt: 20, Completion: 5}); err != nil {
		t.Fatal(err)
	}
	d, rec := dispatchOf(t, h, id, 0), budgetOf(t, h, reply.TurnID)
	if i(d.Settlement) != 25 || rec.Charged != before.Charged+25 {
		t.Fatalf("row %+v, budget %+v (was %+v): want raised to the 25 reported", d, rec, before)
	}
}

// A retry whose reservation is refused ends the turn budget:turn.
func TestSendRetryRefusedEndsTheTurn(t *testing.T) {
	h := enginetest.New(t, retryRoster("1ms", ""), map[string][]fake.Step{"author": {httpStep(500), enginetest.Reply("never")}})
	release := h.Hold("author")
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitEvents(t, h, wire.EventKindAttemptBegun, 1)
	err = h.Store.Tx(func(tx *journal.Tx) error {
		turn, err := tx.GetTurn(reply.TurnID)
		if err != nil {
			return err
		}
		rec := map[string]any{}
		if err := json.Unmarshal(turn.BudgetJSON, &rec); err != nil {
			return err
		}
		// Room for the first send's reservation, charged as it stands, but
		// not for a second.
		rec["limit"] = int(rec["charged"].(float64)) + 1
		data, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		return tx.SetTurnBudget(reply.TurnID, data)
	})
	if err != nil {
		t.Fatal(err)
	}
	release()
	advanceUntilCalls(t, h, "author", 1)
	for range 50 {
		h.Clock.Advance(1e6)
	}
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "budget:turn")
	if n := authorCalls(h); n != 1 {
		t.Fatalf("calls = %d, want the retry not sent", n)
	}
	id := attemptRow(t, h, reply.TurnID).ID
	if n := dispatchRows(t, h, id); n != 1 {
		t.Fatalf("%d dispatch rows, want 1", n)
	}
}

func TestSendProbeReservesNothing(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	env.spies["author"].fail = transport.ErrUncertain
	env.start(nil)
	if n := env.count(`SELECT COUNT(*) FROM attempts WHERE phase = 'probe'`); n == 0 {
		t.Fatal("premise: no probe attempt")
	}
	if n := env.count(`SELECT COUNT(*) FROM attempt_dispatches d JOIN attempts a ON a.id = d.attempt_id
		WHERE a.phase = 'probe' AND d.reserved_tokens IS NOT NULL`); n != 0 {
		t.Fatalf("%d probe dispatch rows carry a reservation", n)
	}
}

// A reviewer's retry whose reservation is refused ends the turn budget:turn;
// it is not an excusal and the review does not go on without that reviewer.
func TestSendReviewerRetryRefusedEndsTheTurn(t *testing.T) {
	scripts := map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": {httpStep(500), approveStep()},
	}
	h := enginetest.New(t, retryRoster("1ms", ""), scripts)
	release := h.Hold("reviewer")
	turnID := submitReview(t, h, "s1")
	awaitEvents(t, h, wire.EventKindAttemptBegun, 2)
	err := h.Store.Tx(func(tx *journal.Tx) error {
		turn, err := tx.GetTurn(turnID)
		if err != nil {
			return err
		}
		rec := map[string]any{}
		if err := json.Unmarshal(turn.BudgetJSON, &rec); err != nil {
			return err
		}
		// Room for the first send's reservation, not for a second.
		rec["limit"] = int(rec["charged"].(float64)) + 1
		data, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		return tx.SetTurnBudget(turnID, data)
	})
	if err != nil {
		t.Fatal(err)
	}
	release()
	advanceUntilCalls(t, h, "reviewer", 1)
	for range 50 {
		h.Clock.Advance(1e6)
	}
	wantEnd(t, h, turnID, engine.StateIncomplete, "budget:turn")
	if n := len(h.Adapters["reviewer"].Calls()); n != 1 {
		t.Fatalf("reviewer calls = %d, want the retry not sent", n)
	}
	if rows := verdictRows(t, h, turnID); len(rows) != 0 {
		t.Fatalf("verdicts = %+v, want the review not to go on", rows)
	}
}
