package engine

import (
	"testing"

	"github.com/boldfield/syndic/internal/config"
)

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

// A start that launches another dispatch to the same participant of the same
// turn, as a review continuation that ends the turn launches its terminal
// delivery, leaves each its own record: the delivery's attempt begins on the
// delivery's record, and the continuation's release takes the
// continuation's.
func TestNestedLaunchKeepsEachDispatchsRecord(t *testing.T) {
	e := &Engine{}
	turn := &openTurn{}
	p := &pool{}
	cont := e.addDispatch(turn, "r1", false, "", phaseReview)
	var delivery *dispatch
	e.launch(p, cont, func() {
		delivery = e.addDispatch(turn, "r1", false, "", phaseDelivery)
		e.launch(p, delivery, func() { e.markRunning(turn, "r1", "att-delivery", phaseDelivery) })
		if got := e.dropSlot(turn, "r1", ""); got != cont {
			t.Errorf("the continuation's release took %+v, want its own record", got)
		}
	})
	if got := e.attemptDispatch("att-delivery"); got != delivery || !delivery.running || delivery.phase != phaseDelivery {
		t.Fatalf("the delivery's attempt is on %+v, want the delivery's record", got)
	}
	if e.inflight("r1") != 1 || cont.attemptID != "" {
		t.Fatalf("inflight %d, continuation attempt %q", e.inflight("r1"), cont.attemptID)
	}
}

// A dispatch given back to its pool's queue at its begin, for a cooldown,
// keeps its record and takes its place in arrival order, behind a dispatch
// that queued before it.
func TestRequeuedDispatchKeepsItsArrivalPlace(t *testing.T) {
	e := &Engine{
		roster: &config.Roster{Participants: []config.Participant{{ID: "r1", Endpoint: "ep"}, {ID: "r2", Endpoint: "ep"}}},
		clock:  realClock{},
		pools:  map[string]*pool{},
		closed: true, // the journal transaction refuses; the events are not under test
	}
	tr := &openTurn{}
	e.openLocked(tr)
	name := e.poolOf("r1")
	p := e.poolState(name)
	first := e.addDispatch(tr, "r1", true, "", phaseReview)
	p.queue = append(p.queue, &queuedDispatch{t: tr, participant: "r1", start: func() {}, rec: first})
	later := e.addDispatch(tr, "r2", false, "", phaseReview)
	e.launch(p, later, func() {
		if !e.requeueCooling(tr, "r2", errScopeCooling, func() {}) {
			t.Error("not requeued")
		}
	})
	if len(p.queue) != 2 || p.queue[0].rec != first || p.queue[1].rec != later {
		t.Fatalf("queue = %v, %v; want r1 then r2", p.queue[0].participant, p.queue[len(p.queue)-1].participant)
	}
	if !later.queued || p.running != 0 || len(e.dispatches) != 2 {
		t.Fatalf("requeued record queued %v, pool running %d, records %d", later.queued, p.running, len(e.dispatches))
	}
}

// Releasing one turn's dispatch changes its record and the pool, and no
// other: the same participant's running dispatch in another turn keeps its
// record as it was, and the table keeps nothing of the released one.
func TestReleaseLeavesAnotherTurnsRecordAsItWas(t *testing.T) {
	e := &Engine{
		roster: &config.Roster{Participants: []config.Participant{{ID: "author", Endpoint: "ep"}}},
		clock:  realClock{},
		pools:  map[string]*pool{},
		closed: true, // the journal transaction refuses; the events are not under test
	}
	a, b := &openTurn{}, &openTurn{}
	e.openLocked(a)
	e.openLocked(b)
	p := e.poolState(e.poolOf("author"))
	p.running = 2
	e.addDispatch(a, "author", false, "att-a", phaseAuthor).running = true
	other := e.addDispatch(b, "author", false, "att-b", phaseAuthor)
	other.running = true
	// A's result is handled while B's dispatch holds a slot: A's rest is owed.
	e.endRunning("att-a")
	before := *other
	e.releaseLocked(a, "author", "att-a")
	if *other != before {
		t.Fatalf("B's record changed: %+v, was %+v", *other, before)
	}
	if p.running != 1 || len(e.dispatches) != 1 || e.dispatches[0] != other {
		t.Fatalf("pool running %d, records %v; want B's alone", p.running, e.dispatches)
	}
	for _, d := range e.dispatches[len(e.dispatches):cap(e.dispatches)] {
		if d != nil {
			t.Fatalf("the table's backing array keeps a removed record: %+v", d)
		}
	}
}
