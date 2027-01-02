package engine

import (
	"slices"
	"sort"
	"time"

	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// tickInterval is how often a turn reports its remaining time.
const tickInterval = time.Second

// pool is one resource pool: how many requests are in flight and who waits.
// The queue is in arrival order (dispatch.seq), whatever turns its dispatches
// belong to.
type pool struct {
	running int
	queue   []*dispatch
	// wakeAt and stopWake are the timer that wakes the queue when the
	// cooldown that passed a queued dispatch over ends; stopWake is nil
	// when none is armed.
	wakeAt   time.Time
	stopWake func() bool
}

// poolOf returns the pool a participant dispatches through.
func (e *Engine) poolOf(participant string) string {
	return poolName(e.participantConfig(participant))
}

func (e *Engine) poolState(name string) *pool {
	p := e.pools[name]
	if p == nil {
		p = &pool{}
		e.pools[name] = p
	}
	return p
}

// schedule admits a dispatch of the turn's request to the participant, in
// phase, to its pool. With a free slot and nothing ahead of it, start runs
// at once with the dispatch's record; otherwise the dispatch queues, in
// arrival order, and is reported queued. e.mu is held.
func (e *Engine) schedule(t *openTurn, participant, phase string, start func(*dispatch)) error {
	// A delivering turn has ended and its deadline with it; only its
	// deliveries run.
	if !t.delivering && (!e.isOpen(t) || e.turnExpired(t)) {
		return nil
	}
	name := e.poolOf(participant)
	p := e.poolState(name)
	concurrency, _ := e.roster.PoolFor(name)
	d := &dispatch{t: t, participant: participant, phase: phase, start: start, seq: e.nextDispatchSeq()}
	if e.occupied(name) < concurrency && !e.sendableQueued(p) && (t.delivering || !e.sendBlocked(participant)) {
		e.launch(p, d)
		return nil
	}
	if err := e.emitQueued(participant); err != nil {
		return err
	}
	e.enqueue(p, d)
	e.armWake(name, p)
	return nil
}

// emitQueued reports the participant queued, in a Tx of its own. e.mu is
// held.
func (e *Engine) emitQueued(participant string) error {
	return e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		return emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: participant, State: ParticipantQueued})
	})
}

// enqueue puts d, reported queued, into the pool's queue at its place in
// arrival order and records it. e.mu is held.
func (e *Engine) enqueue(p *pool, d *dispatch) {
	d.queued = true
	d.announced = true
	d.running = false
	d.rested = false
	e.addDispatch(d)
	i := sort.Search(len(p.queue), func(i int) bool { return p.queue[i].seq > d.seq })
	p.queue = slices.Insert(p.queue, i, d)
}

// launch takes a slot of the pool for the dispatch and runs its start with
// its record. e.mu is held.
func (e *Engine) launch(p *pool, d *dispatch) {
	p.running++
	d.queued = false
	e.addDispatch(d)
	if hook := e.beforeStartHook; hook != nil {
		hook(d.participant)
	}
	d.start(d)
}

// scopeCooling is the cooldown in force for a send to the participant's
// model on its endpoint. ok is false when nothing stops the send. It only
// orders the queue, so that a cooling member is passed over and the queue is
// woken when its cooldown ends; the gate is refuseCooling, in the Tx that
// begins the attempt, which refuses a send this read let through. An
// unreadable cooldown reads here as not cooling: the begin Tx meets the read
// failure and the dispatch ends without a send. e.mu is held.
func (e *Engine) scopeCooling(participant string) (c journal.Cooldown, ok bool) {
	if e.roster == nil {
		return journal.Cooldown{}, false
	}
	pc := e.participantConfig(participant)
	_ = e.tx(func(tx *journal.Tx, _ hub.Emit) error {
		var err error
		c, ok, err = e.coolingUntil(tx, pc.Endpoint, pc.Model)
		return err
	})
	return c, ok
}

// coolingNow reports whether the participant's scope is cooling. e.mu is held.
func (e *Engine) coolingNow(participant string) bool {
	_, ok := e.scopeCooling(participant)
	return ok
}

// sendableQueued reports whether a dispatch queued in the pool may be sent
// now, so that a new one must go behind it. e.mu is held.
func (e *Engine) sendableQueued(p *pool) bool {
	for _, q := range p.queue {
		if q.retry || q.t.delivering || !e.sendBlocked(q.participant) {
			return true
		}
	}
	return false
}

// armWake arms the timer that wakes the pool's queue when the earliest
// cooldown that passed a queued dispatch over ends. An unbounded cooldown
// arms none: it ends when the operator clears it. e.mu is held.
func (e *Engine) armWake(name string, p *pool) {
	var at time.Time
	for _, q := range p.queue {
		if q.retry || q.t.delivering {
			continue
		}
		if c, ok := e.scopeCooling(q.participant); ok && !c.Unbounded && (at.IsZero() || c.NotBefore.Before(at)) {
			at = c.NotBefore
		}
	}
	if at.IsZero() || (p.stopWake != nil && p.wakeAt.Equal(at)) {
		return
	}
	if p.stopWake != nil {
		p.stopWake()
	}
	p.wakeAt = at
	p.stopWake = e.clock.AfterFunc(max(at.Sub(e.clock.Now()), 0), func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if p.stopWake == nil || !p.wakeAt.Equal(at) {
			return
		}
		p.stopWake = nil
		e.kick(name)
	})
}

// release gives back the pool slot of a dispatch whose Complete call has
// returned.
func (e *Engine) release(d *dispatch) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.releaseLocked(d)
}

// releaseLocked frees the slot d holds, forgets its record and starts the
// head of the queue while slots remain. It changes d's record and its pool
// and no other dispatch's. A dispatch that was reported queued or running
// and whose end no Tx announced (its result was never accepted, or it was
// begun for nothing) is announced now, unless another dispatch of the
// participant is active (otherActive) and reports it when its own request
// ends: queued when another of its dispatches waits, else its rest. A holder
// that has already rested holds nothing back, so the last slot given back
// never leaves the stream at running. A cancelling or unknown participant is
// reported by syncParticipant instead. e.mu is held.
func (e *Engine) releaseLocked(d *dispatch) {
	name := e.poolOf(d.participant)
	p := e.poolState(name)
	if e.removeDispatch(d) && !d.queued && p.running > 0 {
		p.running--
	}
	d.queued = false
	if !e.otherActive(d) && d.announced && !d.rested && e.specialState(d.participant) == "" {
		_ = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
			// The rest state is what the health rows show, idle when
			// they show nothing, unless another dispatch still waits.
			state, err := e.restStateAfter(tx, d, nil)
			if err != nil {
				return err
			}
			return emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: d.participant, State: state})
		})
		d.rested = true
	}
	e.settleHealth()
	e.kick(name)
	e.syncParticipant(d.participant)
}

// kick starts the first queued dispatch that may be sent while slots remain.
// A dispatch whose scope is cooling is passed over, so a cooling member never
// blocks another of its pool. While kicks are held (kicksHeld) it starts
// nothing; the holder kicks every pool when it releases them and the engine
// keeps running. e.mu is held.
func (e *Engine) kick(name string) {
	if e.kicksHeld {
		return
	}
	p := e.poolState(name)
	concurrency, _ := e.roster.PoolFor(name)
	for e.occupied(name) < concurrency {
		idx := -1
		for i := 0; i < len(p.queue) && idx < 0; i++ {
			q := p.queue[i]
			// An open turn whose deadline has passed ends here, before
			// anything of it is sent. When its end commits it leaves the
			// registry and dropping its queue takes q out and reports it
			// idle, so the scan starts again. When its end cannot commit it
			// stays open and q is judged below.
			if e.isOpen(q.t) && e.turnExpired(q.t) && !e.isOpen(q.t) {
				idx = -2
				break
			}
			// A dispatch whose turn is no longer open, and is not
			// delivering, is taken out below and dropped.
			if !e.isOpen(q.t) && !q.t.delivering || q.retry || q.t.delivering || !e.sendBlocked(q.participant) {
				idx = i
			}
		}
		if idx == -2 {
			continue
		}
		if idx < 0 {
			break
		}
		head := p.queue[idx]
		p.queue = slices.Delete(p.queue, idx, idx+1)
		if !e.isOpen(head.t) && !head.t.delivering {
			e.dropDispatch(head)
			continue
		}
		e.launch(p, head)
	}
	e.armWake(name, p)
}

// dropDispatch forgets a queued dispatch whose turn ended, already taken out
// of its queue, and runs its dropped hook. The terminal Tx reported its
// participant, so nothing of it is announced again. e.mu is held.
func (e *Engine) dropDispatch(d *dispatch) {
	e.removeDispatch(d)
	d.rested = true
	if d.dropped != nil {
		d.dropped()
	}
}

// kickPools kicks every pool, in name order. e.mu is held.
func (e *Engine) kickPools() {
	names := make([]string, 0, len(e.pools))
	for name := range e.pools {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		e.kick(name)
	}
}

// dropQueued removes the turn's queued dispatches, and those of no other
// turn. They never start; the terminal Tx already reported their
// participants. e.mu is held.
func (e *Engine) dropQueued(t *openTurn) {
	for _, p := range e.pools {
		var dropped []*dispatch
		kept := p.queue[:0]
		for _, q := range p.queue {
			if q.t == t {
				dropped = append(dropped, q)
				continue
			}
			kept = append(kept, q)
		}
		clear(p.queue[len(kept):])
		p.queue = kept
		for _, q := range dropped {
			e.dropDispatch(q)
		}
	}
}

// attemptDeadline is the deadline of an attempt dispatched now: the attempt
// duration from now, but never past the turn's.
func (e *Engine) attemptDeadline(t *openTurn) time.Time {
	deadline := e.clock.Now().UTC().Add(t.attemptDeadline)
	if t.turnDeadline.Before(deadline) {
		deadline = t.turnDeadline
	}
	return deadline
}

// turnExpired ends the open turn with deadline:turn when its deadline has
// already passed, so nothing is dispatched after it. e.mu is held.
func (e *Engine) turnExpired(t *openTurn) bool {
	if e.clock.Now().Before(t.turnDeadline) {
		return false
	}
	e.finishLocked(t, StateIncomplete, reasonDeadlineTurn)
	return true
}

// armTurn starts the turn's deadline timer and its once-a-second report. The
// timer fires at the turn's recorded deadline, however long ago that was set;
// a deadline already past ends the turn here. e.mu is held.
func (e *Engine) armTurn(t *openTurn) {
	if e.turnExpired(t) {
		return
	}
	d := t.turnDeadline.Sub(e.clock.Now())
	t.stopTurn = e.clock.AfterFunc(d, func() { e.onTurnDeadline(t) })
	t.stopTick = e.clock.AfterFunc(tickInterval, func() { e.onTick(t) })
}

// armAttempt starts the timer for a begun attempt. e.mu is held.
func (e *Engine) armAttempt(t *openTurn, attemptID string, deadline time.Time) {
	e.armAttemptWith(t, attemptID, deadline, func() { e.onAttemptDeadline(t, attemptID) })
}

// armAttemptWith starts the timer for a begun attempt with the handler its
// deadline runs. e.mu is held.
func (e *Engine) armAttemptWith(t *openTurn, attemptID string, deadline time.Time, onDeadline func()) {
	t.pending[attemptID] = deadline
	e.calling[attemptID] = true
	d := deadline.Sub(e.clock.Now())
	t.stopAttempt[attemptID] = e.clock.AfterFunc(d, onDeadline)
}

// attemptDone stops the attempt's timer once its result has been handled.
// e.mu is held.
func (e *Engine) attemptDone(t *openTurn, attemptID string) {
	if stop := t.stopAttempt[attemptID]; stop != nil {
		stop()
	}
	delete(t.stopAttempt, attemptID)
	delete(t.pending, attemptID)
}

// turnEnded is the cleanup every terminal path runs after the terminal state
// committed: no timer of the turn fires and nothing it queued starts. e.mu is
// held.
func (e *Engine) turnEnded(t *openTurn) {
	if t.stopTurn != nil {
		t.stopTurn()
	}
	if t.stopTick != nil {
		t.stopTick()
	}
	for id := range t.stopAttempt {
		e.attemptDone(t, id)
	}
	if t.selecting != nil && t.selecting.stopDeadline != nil {
		t.selecting.stopDeadline()
		t.selecting.stopDeadline = nil
	}
	for id, wake := range t.waking {
		close(wake)
		delete(t.waking, id)
	}
	e.dropQueued(t)
	e.settleTrials()
	e.closeTurnEnd(t)
	if end := e.mcp.EndTurn; end != nil {
		go end(t.id)
	}
}

func (e *Engine) onTurnDeadline(t *openTurn) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.isOpen(t) {
		return
	}
	e.finishLocked(t, StateIncomplete, reasonDeadlineTurn)
}

func (e *Engine) onAttemptDeadline(t *openTurn, attemptID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.isOpen(t) {
		return
	}
	if _, pending := t.pending[attemptID]; !pending {
		return
	}
	e.finishLocked(t, StateIncomplete, attemptDeadlineReason(t, attemptID))
}

// attemptDeadlineReason is the reason a turn ends with when the attempt's
// deadline passes: the failure of the proposal, critique or integration the
// attempt is, or deadline:attempt:<attempt_id>.
func attemptDeadlineReason(t *openTurn, attemptID string) string {
	if id, ok := t.proposalAttempts[attemptID]; ok {
		return reasonProposalFailed + id
	}
	if id, ok := t.critiqueAttempts[attemptID]; ok {
		return reasonCritiqueFailed + id
	}
	if attemptID == t.integrationAttempt {
		return reasonIntegrationFailed + t.author
	}
	return reasonDeadlineAttempt + attemptID
}

// onTick reports the remaining time of the turn and of each running attempt,
// then arms the next report.
func (e *Engine) onTick(t *openTurn) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.isOpen(t) {
		return
	}
	now := e.clock.Now()
	remaining := func(deadline time.Time) int64 {
		if ms := deadline.Sub(now).Milliseconds(); ms > 0 {
			return ms
		}
		return 0
	}
	ids := make([]string, 0, len(t.pending))
	for id := range t.pending {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	_ = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := emit(t.id, wire.EventKindDeadline, wire.EvDeadline{
			TurnID:      t.id,
			Kind:        "turn",
			RemainingMs: remaining(t.turnDeadline),
		}); err != nil {
			return err
		}
		for _, id := range ids {
			attemptID := id
			if err := emit(t.id, wire.EventKindDeadline, wire.EvDeadline{
				TurnID:      t.id,
				Kind:        "attempt",
				AttemptID:   &attemptID,
				RemainingMs: remaining(t.pending[id]),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	t.stopTick = e.clock.AfterFunc(tickInterval, func() { e.onTick(t) })
}
