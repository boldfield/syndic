package engine

import (
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
)

// tableEngine is an engine with a roster of one author and two reviewers in
// one pool, whose journal transactions refuse, for tests of the dispatch
// table alone.
func tableEngine() *Engine {
	return &Engine{
		roster: &config.Roster{Participants: []config.Participant{
			{ID: "author", Endpoint: "ep"},
			{ID: "r1", Endpoint: "ep", Pool: "reviewers"},
			{ID: "r2", Endpoint: "ep", Pool: "reviewers"},
		}},
		clock:           realClock{},
		pools:           map[string]*pool{},
		attemptDispatch: map[string]*dispatch{},
		holds:           map[string]*hold{},
		cancelling:      map[string]int{},
		pstate:          map[string]string{},
		closed:          true, // the journal transaction refuses
	}
}

// Two slot-holding dispatches of one participant in one turn, as a review
// whose cancellation is unconfirmed and that turn's terminal delivery to the
// same reviewer are: releasing one removes its record and its slot and
// changes nothing of the other, which is still found by its attempt.
func TestReleaseChangesOnlyItsOwnDispatch(t *testing.T) {
	e := tableEngine()
	tr := &openTurn{id: "t1", turnDeadline: time.Now().Add(time.Hour)}
	e.openLocked(tr)
	p := e.poolState(e.poolOf("r1"))
	review := &dispatch{t: tr, participant: "r1", phase: phaseReview, seq: e.nextDispatchSeq(), start: func(*dispatch) {}}
	delivery := &dispatch{t: tr, participant: "r1", phase: phaseDelivery, seq: e.nextDispatchSeq(), start: func(*dispatch) {}}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.launch(p, review)
	e.markRunning(review, "a-review", phaseReview)
	e.launch(p, delivery)
	e.markRunning(delivery, "a-delivery", phaseDelivery)
	if p.running != 2 || e.holders("r1") != 2 {
		t.Fatalf("pool running %d, r1 holders %d; want 2 and 2", p.running, e.holders("r1"))
	}
	// The record's facts, which a release of another must not touch.
	type facts struct {
		t                                  *openTurn
		participant, phase, attemptID      string
		seq                                int
		queued, running, announced, rested bool
	}
	factsOf := func(d *dispatch) facts {
		return facts{d.t, d.participant, d.phase, d.attemptID, d.seq, d.queued, d.running, d.announced, d.rested}
	}
	before := factsOf(delivery)

	e.releaseLocked(review)

	if p.running != 1 || e.holders("r1") != 1 {
		t.Fatalf("pool running %d, r1 holders %d after one release; want 1 and 1", p.running, e.holders("r1"))
	}
	if e.dispatchOf("a-review") != nil {
		t.Fatal("the released review is still found by its attempt")
	}
	if got := e.dispatchOf("a-delivery"); got != delivery {
		t.Fatalf("the delivery is found as %p, want %p", got, delivery)
	}
	if got := factsOf(delivery); got != before {
		t.Fatalf("the delivery's record changed: %+v, was %+v", got, before)
	}
	if !e.participantRunning("r1") {
		t.Fatal("r1 is not running though its delivery is")
	}
	e.releaseLocked(delivery)
	if p.running != 0 || len(e.dispatches) != 0 || len(e.attemptDispatch) != 0 {
		t.Fatalf("pool running %d, %d dispatches, %d indexed after both releases; want none", p.running, len(e.dispatches), len(e.attemptDispatch))
	}
}

// Removing a dispatch clears the element it vacated in the table's backing
// array, so the table keeps neither the dispatch nor its turn alive.
func TestRemoveDispatchClearsTheVacatedElement(t *testing.T) {
	e := tableEngine()
	tr := &openTurn{id: "t1"}
	first := &dispatch{t: tr, participant: "r1"}
	second := &dispatch{t: tr, participant: "r2"}
	e.addDispatch(first)
	e.addDispatch(second)
	if !e.removeDispatch(second) {
		t.Fatal("the second dispatch was not recorded")
	}
	if len(e.dispatches) != 1 || e.dispatches[0] != first {
		t.Fatalf("table = %v, want the first alone", e.dispatches)
	}
	if rest := e.dispatches[:2]; rest[1] != nil {
		t.Fatalf("the vacated element still holds %+v", rest[1])
	}
	if e.removeDispatch(second) {
		t.Fatal("a removed dispatch was removed again")
	}
}

// A pool's queue is in arrival order among its dispatches whatever their
// turns, and a dispatch returned to the queue (its begin refused for a
// cooldown) takes the place its arrival gives it, behind what arrived before
// it and ahead of what arrived after, not the head.
func TestQueueKeepsArrivalOrderAcrossRequeue(t *testing.T) {
	e := tableEngine()
	turnA := &openTurn{id: "a", turnDeadline: time.Now().Add(time.Hour)}
	turnB := &openTurn{id: "b", turnDeadline: time.Now().Add(time.Hour)}
	p := e.poolState(e.poolOf("r1"))
	first := &dispatch{t: turnA, participant: "r1", seq: e.nextDispatchSeq()}
	granted := &dispatch{t: turnB, participant: "r2", seq: e.nextDispatchSeq()}
	third := &dispatch{t: turnA, participant: "r2", seq: e.nextDispatchSeq()}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.enqueue(p, first)
	e.enqueue(p, third)
	// granted was sent ahead of first, which its pool passed over, and its
	// begin refused it: back it goes, in arrival order.
	if !e.requeueCooling(granted, errScopeCooling) {
		t.Fatal("a cooling refusal was not requeued")
	}
	want := []*dispatch{first, granted, third}
	if len(p.queue) != len(want) {
		t.Fatalf("queue has %d dispatches, want %d", len(p.queue), len(want))
	}
	for i, d := range want {
		if p.queue[i] != d {
			t.Fatalf("queue[%d] is the dispatch of %s for %s, want %s for %s", i, p.queue[i].participant, p.queue[i].t.id, d.participant, d.t.id)
		}
		if !d.queued {
			t.Fatalf("queue[%d] is not marked queued", i)
		}
	}
	if e.requeueCooling(granted, errClosed) {
		t.Fatal("an unrelated error was requeued")
	}
	// Dropping one turn's queued dispatches drops that turn's only.
	e.dropQueued(turnA)
	if len(p.queue) != 1 || p.queue[0] != granted || len(e.dispatches) != 1 {
		t.Fatalf("queue after dropping A = %d dispatches, table %d; want B's alone", len(p.queue), len(e.dispatches))
	}
}

// markRunning binds the attempt to its dispatch's record and indexes it by
// the attempt; a record that begins another attempt (a retry keeps the same
// one) leaves the index clean.
func TestMarkRunningIndexesTheAttempt(t *testing.T) {
	e := tableEngine()
	tr := &openTurn{id: "t1"}
	d := &dispatch{t: tr, participant: "r1", phase: phaseReview}
	e.addDispatch(d)
	e.markRunning(d, "a1", phaseReview)
	if e.dispatchOf("a1") != d || d.attemptID != "a1" || !d.running || !d.announced || d.rested {
		t.Fatalf("after markRunning: %+v, index %v", *d, e.attemptDispatch)
	}
	d.rested = true
	e.markRunning(d, "a1", phaseReview)
	if d.rested {
		t.Fatal("a retry's begin left the record rested")
	}
	e.markRunning(d, "a2", phaseDelivery)
	if e.dispatchOf("a1") != nil || e.dispatchOf("a2") != d || d.phase != phaseDelivery {
		t.Fatalf("after a second attempt: %+v, index %v", *d, e.attemptDispatch)
	}
}

// A completion announces the participant's rest unless another dispatch of
// the participant is active: begun and not yet rested. A holder that already
// rested (an author inside an accepted tool step) does not hold it back, so
// settleRest marks the completing record rested; an active holder does, and
// the record stays unrested for its release to report.
func TestRestIsSettledPastARestedHolder(t *testing.T) {
	e := tableEngine()
	tr := &openTurn{id: "t1", turnDeadline: time.Now().Add(time.Hour)}
	other := &openTurn{id: "t2", turnDeadline: time.Now().Add(time.Hour)}
	p := e.poolState(e.poolOf("author"))
	step := &dispatch{t: tr, participant: "author", phase: phaseAuthor, seq: e.nextDispatchSeq(), start: func(*dispatch) {}}
	done := &dispatch{t: other, participant: "author", phase: phaseAuthor, seq: e.nextDispatchSeq(), start: func(*dispatch) {}}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.launch(p, step)
	e.markRunning(step, "a-step", phaseAuthor)
	e.launch(p, done)
	e.markRunning(done, "a-done", phaseAuthor)
	if !e.otherActive(done) || !e.otherActive(step) {
		t.Fatal("two begun dispatches are not active to each other")
	}
	// The step's result was handled while done was active: its rest is not
	// announced and it stays unrested.
	e.settleRest(step)
	if step.rested {
		t.Fatal("the step rested while another dispatch of the author was active")
	}
	// Once done is at rest, the step's rest is announced on its account.
	done.rested = true
	if e.otherActive(step) {
		t.Fatal("a rested holder counts as active")
	}
	e.settleRest(step)
	if !step.rested {
		t.Fatal("the step did not rest past a rested holder")
	}
	if e.participantRunning("author") {
		t.Fatal("the author is running with every dispatch rested")
	}
	if e.holders("author") != 2 {
		t.Fatalf("holders = %d, want 2: rest gives back no slot", e.holders("author"))
	}
}
