package engine

import "testing"

// One participant has two slot-holding dispatches in a turn: a cancelled
// review not yet returned and the turn's terminal delivery. Ending one
// changes its record and not the other's.
func TestDispatchEndsTouchOnlyTheirOwnRecord(t *testing.T) {
	e := &Engine{}
	turn := &openTurn{}
	review := e.addDispatch(turn, "r1", false, "att-review", phaseReview)
	review.running = true
	e.markRunning(turn, "r1", "att-delivery", phaseDelivery)

	d := e.findDispatch(func(d *dispatch) bool { return d.attemptID == "att-delivery" })
	if d == nil || d == review || d.phase != phaseDelivery || !d.running {
		t.Fatalf("delivery record = %+v, want its own running record", d)
	}
	e.endRunning("att-delivery")
	if d.running || !review.running {
		t.Fatalf("ending the delivery left running: delivery %v, review %v", d.running, review.running)
	}
	if got := e.dropSlot(turn, "r1", "att-delivery"); got != d {
		t.Fatalf("dropSlot(delivery) = %+v", got)
	}
	if !e.runningAny("r1") || e.inflight("r1") != 1 {
		t.Fatalf("the review's record was disturbed: running %v, inflight %d", e.runningAny("r1"), e.inflight("r1"))
	}
	if got := e.dropSlot(turn, "r1", "att-review"); got != review {
		t.Fatalf("dropSlot(review) = %+v", got)
	}
	if e.inflight("r1") != 0 {
		t.Fatal("a record remains")
	}
}

// A dispatch completing is not the participant's last while another turn's
// request to it is queued: the participant does not go idle.
func TestLastInflightCountsQueuedDispatches(t *testing.T) {
	e := &Engine{}
	a, b := &openTurn{}, &openTurn{}
	e.addDispatch(a, "r1", false, "att-a", phaseReview).running = true
	if !e.lastInflight("r1") {
		t.Fatal("a lone running dispatch is the last")
	}
	q := e.addDispatch(b, "r1", true, "", phaseReview)
	if e.lastInflight("r1") {
		t.Fatal("a queued dispatch in another turn must keep the participant from idle")
	}
	e.removeDispatch(q)
	if !e.lastInflight("r1") {
		t.Fatal("last again once the queued dispatch is gone")
	}
}
