package engine

import (
	"sort"
	"time"

	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// tickInterval is how often a turn reports its remaining time.
const tickInterval = time.Second

// pool is one resource pool: how many requests are in flight and who waits.
type pool struct {
	running int
	queue   []*queuedDispatch
	// wakeAt and stopWake are the timer that wakes the queue when the
	// cooldown that passed a queued dispatch over ends; stopWake is nil
	// when none is armed.
	wakeAt   time.Time
	stopWake func() bool
}

// queuedDispatch is a dispatch waiting for a slot. start runs with Engine.mu
// held once the slot is taken, and must hand the slot back through
// releaseLocked if it fails to begin the attempt.
type queuedDispatch struct {
	t           *openTurn
	participant string
	start       func()
	// rec is the dispatch's record in the table while it queues.
	rec *dispatch
	// dropped, when set, runs instead of start if the turn ended while the
	// dispatch queued, with Engine.mu held.
	dropped func()
	// retry marks the dispatch of a waiting attempt's retry. The queue does
	// not pass it over for a cooldown: the check before the send decides
	// whether it waits again or cannot fit (v10 section 2).
	retry bool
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

// schedule admits a dispatch to its pool. With a free slot and nothing ahead
// of it, start runs at once; otherwise the dispatch queues, first in first
// out, and the participant is queued. e.mu is held.
func (e *Engine) schedule(t *openTurn, participant, phase string, start func()) error {
	// A delivering turn has ended and its deadline with it; only its
	// deliveries run.
	if !t.delivering && (!e.isOpen(t) || e.turnExpired(t)) {
		return nil
	}
	name := e.poolOf(participant)
	p := e.poolState(name)
	concurrency, _ := e.roster.PoolFor(name)
	if e.occupied(name) < concurrency && !e.sendableQueued(p) && (t.delivering || !e.sendBlocked(participant)) {
		e.launch(p, e.addDispatch(t, participant, false, "", phase), start)
		return nil
	}
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		return emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: participant, State: ParticipantQueued})
	})
	if err != nil {
		return err
	}
	p.queue = append(p.queue, &queuedDispatch{t: t, participant: participant, start: start, rec: e.addDispatch(t, participant, true, "", phase)})
	e.armWake(name, p)
	return nil
}

// launch takes a slot of the pool for the dispatch d and runs start. A
// dispatch that queued keeps its record, with the attempt id and phase it had
// while it queued: a retry's attempt already exists. e.mu is held.
// While start runs, d is the dispatch launched names.
func (e *Engine) launch(p *pool, d *dispatch, start func()) {
	p.running++
	d.queued = false
	if hook := e.beforeStartHook; hook != nil {
		hook(d.participant)
	}
	prev := e.launching
	e.launching = d
	defer func() { e.launching = prev }()
	start()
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

// lastInflight reports whether the dispatch completing now is the
// participant's only one holding a slot, in any turn, so its completion takes
// the participant to idle. A participant's state is one value (v17 section 3),
// so another turn's request still in flight keeps it running. Dispatches
// abandoned at a deadline hold their slot until Complete returns.
func (e *Engine) lastInflight(participant string) bool {
	return e.inflight(participant) <= 1 && !e.queuedAny(participant)
}

// release gives back the pool slot of turn t's attempt whose Complete call has
// returned. An empty attemptID names a dispatch that has begun no attempt.
func (e *Engine) release(t *openTurn, participant, attemptID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.releaseLocked(t, participant, attemptID)
}

// releaseLocked frees the slot of one dispatch of turn t to the participant
// and starts the head of the queue while slots remain. It changes that
// dispatch's record and the pool, and no other dispatch's, whatever turn it
// belongs to. A dispatch still marked running here ended without reporting
// idle (its result was never accepted), and one marked unrested has its rest
// still owed. Its rest is reported now unless a dispatch of the participant
// that remains reports it: one queued, or one holding a slot that is itself
// running or unrested. The state is worked out from the dispatches that
// remain, so a slot holder whose result was handled counts as at rest.
func (e *Engine) releaseLocked(t *openTurn, participant, attemptID string) {
	name := e.poolOf(participant)
	p := e.poolState(name)
	if p.running > 0 {
		p.running--
	}
	d := e.dropSlot(t, participant, attemptID)
	owed := d != nil && (d.running || d.unrested)
	if owed && e.findDispatch(func(o *dispatch) bool {
		return o.participant == participant && !o.queued && (o.running || o.unrested)
	}) != nil {
		owed = false
	}
	if owed && !e.queuedAny(participant) {
		// A cancelling or unknown participant is reported by syncParticipant.
		if e.specialState(participant) == "" {
			_ = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
				// The rest state is what the health rows show, idle when
				// they show nothing.
				state, err := e.restState(tx, participant, nil)
				if err != nil {
					return err
				}
				return emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: participant, State: state})
			})
		}
	}
	e.settleHealth()
	e.kick(name)
	e.syncParticipant(participant)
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
		p.queue = append(p.queue[:idx], p.queue[idx+1:]...)
		if !e.isOpen(head.t) && !head.t.delivering {
			e.removeDispatch(head.rec)
			if head.dropped != nil {
				head.dropped()
			}
			continue
		}
		// The participant was reported queued for it: until its attempt
		// begins, its release owes the rest state.
		head.rec.unrested = true
		e.launch(p, head.rec, head.start)
	}
	e.armWake(name, p)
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

// dropQueued removes the turn's queued dispatches. They never start; the
// terminal Tx already reported their participants. e.mu is held.
func (e *Engine) dropQueued(t *openTurn) {
	for _, p := range e.pools {
		kept := p.queue[:0]
		for _, q := range p.queue {
			if q.t == t {
				e.removeDispatch(q.rec)
				if q.dropped != nil {
					q.dropped()
				}
				continue
			}
			kept = append(kept, q)
		}
		p.queue = kept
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
