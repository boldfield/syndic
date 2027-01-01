package engine

import (
	"encoding/binary"
	"errors"
	"io"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// retryPlan is one retry the engine will make: how long the attempt waits and
// the server-stated wait that set it, if any.
type retryPlan struct {
	n          int
	delay      time.Duration
	due        time.Time
	serverWait *int64
}

// retryBounds is the [retry] table with its defaults, for a roster that was
// not loaded with them (a test engine without one).
func (e *Engine) retryBounds() (max, afterFault int, base, maxDelay, maxServerWait time.Duration) {
	r := config.Retry{}
	if e.roster != nil {
		r = e.roster.Retry
	}
	max, afterFault = 3, 1
	base, maxDelay, maxServerWait = time.Second, 60*time.Second, 120*time.Second
	if r.Max != nil {
		max = *r.Max
		afterFault = min(afterFault, max)
	}
	if r.MaxAfterPossibleWork != nil {
		afterFault = *r.MaxAfterPossibleWork
	}
	if r.Base != nil {
		base = r.Base.Duration
	}
	if r.MaxDelay != nil {
		maxDelay = r.MaxDelay.Duration
	}
	if r.MaxServerWait != nil {
		maxServerWait = r.MaxServerWait.Duration
	}
	return
}

// backoff is the delay before retry n (from 1): base × 2^(n-1), capped.
func backoff(base, maxDelay time.Duration, n int) time.Duration {
	d := base
	for i := 1; i < n; i++ {
		if d >= maxDelay || d <= 0 {
			break
		}
		d *= 2
	}
	if d > maxDelay || d < 0 {
		d = maxDelay
	}
	return d
}

// jitterOf is a random addition in [0, 25%] of d, from the engine's random
// source. A source that fails adds nothing.
func jitterOf(r io.Reader, d time.Duration) time.Duration {
	return time.Duration(float64(d) * jitterFrac(r))
}

// jitterFrac is the fraction of a delay jitter adds, in [0, 0.25], from the
// random source. A source that fails gives zero.
func jitterFrac(r io.Reader) float64 {
	var b [8]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0
	}
	return 0.25 * float64(binary.BigEndian.Uint64(b[:])>>11) / float64(uint64(1)<<53)
}

// planRetry decides whether the failed send is retried, after retries sends
// already retried and after retriesAfterFault of them following a server_fault.
// It reports false when no retry is allowed: not a retried class, NoRetry, the
// counts, a server wait that is too long or unbounded, or a send that would
// not happen before both deadlines. e.mu is held.
func (e *Engine) planRetry(t *openTurn, req transport.CompleteRequest, f *failure, retries, retriesAfterFault int) (retryPlan, bool) {
	if !f.retry || f.noRetry || !e.isOpen(t) {
		return retryPlan{}, false
	}
	if _, pending := t.pending[req.Envelope.AttemptID]; !pending {
		return retryPlan{}, false
	}
	max, afterFault, base, maxDelay, maxServerWait := e.retryBounds()
	if retries >= max {
		return retryPlan{}, false
	}
	if f.class == transport.FailureClassServerFault && retriesAfterFault >= afterFault {
		return retryPlan{}, false
	}
	p := retryPlan{n: retries + 1}
	switch f.serverWait.Kind {
	case transport.ServerWaitUnbounded:
		return retryPlan{}, false
	case transport.ServerWaitDuration:
		ms := f.serverWait.Millis
		if ms < 0 || ms > maxServerWait.Milliseconds() {
			return retryPlan{}, false
		}
		p.serverWait = &ms
		p.delay = time.Duration(ms) * time.Millisecond
	default:
		p.delay = backoff(base, maxDelay, p.n)
	}
	// Whole milliseconds, so the event's delay_ms is the delay waited.
	p.delay += jitterOf(e.rand, p.delay).Truncate(time.Millisecond)
	p.due = e.clock.Now().UTC().Add(p.delay)
	if !p.due.Before(t.turnDeadline) || !p.due.Before(req.Deadline) {
		return retryPlan{}, false
	}
	return p, true
}

// enterWait records the retried result and moves the attempt to waiting in
// one Tx, then gives back the pool slot. It reports false, with nothing
// changed, when the Tx failed. e.mu is held.
func (e *Engine) enterWait(t *openTurn, participant string, req transport.CompleteRequest, usage *transport.Usage, f *failure, p retryPlan) bool {
	id := req.Envelope.AttemptID
	orig := f
	if f.class == transport.FailureClassNone {
		// A classless unreachable result is retried as the unreachable class.
		g := *f
		g.class = transport.FailureClassUnreachable
		f = &g
	}
	exceeded := false
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		exceeded = false
		if err := recordSendResult(tx, id, f); err != nil {
			return err
		}
		if err := e.recordCooldownIn(tx, emit, id, f, &p.due); err != nil {
			return err
		}
		var err error
		if exceeded, err = e.settle(tx, emit, t.id, id, usage, true, f); err != nil {
			return err
		}
		if err := tx.MarkAttemptWaiting(id, p.due); err != nil {
			return err
		}
		if err := tx.SetWaitStatus(id, f.transportStatus); err != nil {
			return err
		}
		return emit(t.id, wire.EventKindAttemptWait, wire.EvAttemptWait{
			AttemptID:       id,
			N:               p.n,
			Class:           string(f.class),
			TransportStatus: f.transportStatus,
			DelayMs:         p.delay.Milliseconds(),
			ServerWaitMs:    p.serverWait,
		})
	})
	if err != nil {
		return false
	}
	orig.cooldownRecorded = true
	if exceeded {
		e.markExceeded(participant)
	}
	e.releaseLocked(t, participant, id)
	return true
}

// retryOpen reports whether the attempt's turn is still open with the attempt
// pending, which is all that is worth queueing for a slot. e.mu is held.
func (e *Engine) retryOpen(t *openTurn, req transport.CompleteRequest) bool {
	if !e.isOpen(t) {
		return false
	}
	_, pending := t.pending[req.Envelope.AttemptID]
	return pending
}

// waitForSlot queues the waiting attempt for a pool slot like a new dispatch
// and blocks until it holds one. A queued dispatch holds no slot. The slot is
// always held on return, even when the attempt's turn ended while it queued,
// so the caller's release stays balanced; a turn that ended while queued
// reports false. e.mu is not held.
func (e *Engine) waitForSlot(t *openTurn, participant, id, phase string) bool {
	granted := make(chan bool, 1)
	e.mu.Lock()
	name := e.poolOf(participant)
	p := e.poolState(name)
	concurrency, _ := e.roster.PoolFor(name)
	if e.occupied(name) < concurrency && !e.sendableQueued(p) {
		e.takeSlot(t, participant, id, phase)
		e.mu.Unlock()
		return true
	}
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		return emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: participant, State: ParticipantQueued})
	})
	if err != nil {
		e.takeSlot(t, participant, id, phase)
		e.mu.Unlock()
		return false
	}
	p.queue = append(p.queue, &queuedDispatch{
		t:           t,
		participant: participant,
		rec:         e.addDispatch(t, participant, true, id, phase),
		start:       func() { granted <- true },
		dropped:     func() { granted <- false },
		retry:       true,
	})
	e.mu.Unlock()
	if <-granted {
		return true
	}
	e.mu.Lock()
	e.takeSlot(t, participant, id, phase)
	e.mu.Unlock()
	return false
}

// takeSlot takes a pool slot for the participant without queueing. e.mu is
// held.
func (e *Engine) takeSlot(t *openTurn, participant, id, phase string) {
	e.poolState(e.poolOf(participant)).running++
	e.addDispatch(t, participant, false, id, phase)
}

// sendOutcome is what the checks before a retry decided.
type sendOutcome int

const (
	// sendDone: every check passed and the dispatch row was written.
	sendDone sendOutcome = iota
	// sendEnded: the attempt ends without a dispatch row, with no hold; the
	// turn may have been ended by the check.
	sendEnded
	// sendQueued: the pool does not admit it; it stays queued.
	sendQueued
	// sendWaiting: the scope is cooling to a time before both deadlines; the
	// attempt stays waiting until then and uses no retry.
	sendWaiting
	// sendFinal: the cooldown leaves no room before a deadline; the retry
	// cannot fit and the failure stands as the attempt's final one.
	sendFinal
	// sendTrial: a trial the send needs is owned by another attempt; it stays
	// queued behind the trial, holding no slot, and its checks run again from
	// the top when trials change.
	sendTrial
)

// presend is the state of the checks run immediately before a retry is sent.
type presend struct {
	t           *openTurn
	participant string
	req         transport.CompleteRequest
	// f and n are the failed result and the number of the retry that would
	// follow, for the attempt_wait a cooldown re-emits.
	f *failure
	n int

	outcome sendOutcome
	// until is the end of the cooldown a sendWaiting attempt waits for.
	until time.Time
	// waitEnded is set when a check ended the waiting row itself.
	waitEnded bool
	// reserved is the send's reservation once checkReservation granted it;
	// nil when the participant has no budget constants and nothing was
	// reserved.
	reserved *int64
	// term, state and reason are set when a check ended the turn in its Tx.
	term          *terminal
	state, reason string
}

// presendCheck is one check before a retry is sent. It reports whether it
// decided, in which case the checks after it do not run. The list is ordered
// (v10 section 2, "When the wait ends"): a check is added at its place.
type presendCheck func(e *Engine, c *presend, tx *journal.Tx, emit hub.Emit) (decided bool, err error)

// presendChecks is the order of the checks. e.mu is held while they run.
var presendChecks = []presendCheck{
	(*Engine).checkAttemptLive,
	(*Engine).checkDeadlines,
	(*Engine).checkSuspended,
	(*Engine).checkCooldown,
	(*Engine).checkTrial,
	(*Engine).checkPoolAdmits,
	(*Engine).checkReservation,
}

// checkAttemptLive: the turn is open, the attempt's epoch is current and
// nothing has cancelled it. Otherwise the attempt ends as a cancelled or
// superseded one, with no dispatch row and no hold.
func (e *Engine) checkAttemptLive(c *presend, tx *journal.Tx, _ hub.Emit) (bool, error) {
	id := c.req.Envelope.AttemptID
	live := e.retryOpen(c.t, c.req) && !e.cancelled[id]
	if live {
		turn, err := tx.GetTurn(c.t.id)
		if err != nil {
			return false, err
		}
		live = turn.TerminalState == "" && turn.Epoch == c.req.Envelope.Epoch
	}
	if !live {
		c.outcome = sendEnded
		// The attempt ends here, still waiting when only its epoch or a
		// cancellation says so, with its last transport status and no hold.
		// A turn that ended already ended the row in its own Tx.
		row, err := tx.GetAttempt(id)
		if err != nil {
			return false, err
		}
		if row != nil && row.State == journal.AttemptWaiting {
			if err := tx.EndWaitingAttempt(id); err != nil {
				return false, err
			}
			c.waitEnded = true
		}
	}
	return !live, nil
}

// checkDeadlines: neither the turn's deadline nor the attempt's has passed.
// Otherwise the turn ends with v4's deadline outcome.
func (e *Engine) checkDeadlines(c *presend, tx *journal.Tx, emit hub.Emit) (bool, error) {
	now := e.clock.Now()
	reason := ""
	switch {
	case !now.Before(c.t.turnDeadline):
		reason = reasonDeadlineTurn
	case !now.Before(c.req.Deadline) && e.isSelectorSend(c.t, c.participant):
		// The selector's deadline is not the turn's: the failure stands as
		// the attempt's final one and the result's own deadline check chooses
		// the fallback. Nothing was sent, so the row stays waiting: it ends
		// as a waiting attempt, with no hold.
		c.outcome = sendFinal
		return true, nil
	case !now.Before(c.req.Deadline):
		reason = attemptDeadlineReason(c.t, c.req.Envelope.AttemptID)
	default:
		return false, nil
	}
	return true, e.endCheck(c, tx, emit, reason, nil)
}

// checkCooldown: the cooldown in force for the attempt's scope has passed.
// Otherwise, when it ends before both deadlines the attempt stays waiting
// until then, emits attempt_wait again with the new time and uses no retry;
// when it does not, the retry cannot fit.
func (e *Engine) checkCooldown(c *presend, tx *journal.Tx, emit hub.Emit) (bool, error) {
	pc := e.participantConfig(c.participant)
	cd, cooling, err := e.coolingUntil(tx, pc.Endpoint, pc.Model)
	if err != nil || !cooling {
		return false, err
	}
	if cd.Unbounded || !cd.NotBefore.Before(c.t.turnDeadline) || !cd.NotBefore.Before(c.req.Deadline) {
		id := c.req.Envelope.AttemptID
		// The failure stands as the attempt's final one: it is accepted
		// as a result, which needs the attempt in flight.
		if err := tx.MarkAttemptInFlight(id); err != nil {
			return false, err
		}
		c.outcome = sendFinal
		return true, nil
	}
	id := c.req.Envelope.AttemptID
	if err := tx.MarkAttemptWaiting(id, cd.NotBefore); err != nil {
		return false, err
	}
	ev := wire.EvAttemptWait{
		AttemptID:       id,
		N:               c.n,
		Class:           string(c.f.class),
		TransportStatus: c.f.transportStatus,
		DelayMs:         max(cd.NotBefore.Sub(e.clock.Now()).Milliseconds(), 0),
	}
	if c.f.serverWait.Kind == transport.ServerWaitDuration {
		ev.ServerWaitMs = &c.f.serverWait.Millis
	}
	c.outcome, c.until = sendWaiting, cd.NotBefore
	return true, emit(c.t.id, wire.EventKindAttemptWait, ev)
}

// checkTrial: every trial the send needs is free or the attempt's own.
// Otherwise the attempt stays queued behind the trial. Ownership is taken
// only when every check has passed, in the Tx that writes the dispatch row.
func (e *Engine) checkTrial(c *presend, tx *journal.Tx, _ hub.Emit) (bool, error) {
	err := e.takeTrials(tx, c.req.Envelope.AttemptID, false)
	if errors.Is(err, errTrialBusy) {
		c.outcome = sendTrial
		return true, nil
	}
	return false, err
}

// checkPoolAdmits: the slot the attempt took is within its pool's
// concurrency, holds included. Otherwise it stays queued.
func (e *Engine) checkPoolAdmits(c *presend, _ *journal.Tx, _ hub.Emit) (bool, error) {
	name := e.poolOf(c.participant)
	concurrency, _ := e.roster.PoolFor(name)
	if e.occupied(name) <= concurrency {
		return false, nil
	}
	c.outcome = sendQueued
	return true, nil
}

// checkReservation: the send's reservation is granted. The retry reserves the
// request's estimate plus MaxOutputTokens by itself; the earlier send's
// reservation was settled in the Tx that recorded its result (v10 section 2,
// "Reservations"). Otherwise v4's budget path ends the turn, never an
// excusal.
func (e *Engine) checkReservation(c *presend, tx *journal.Tx, emit hub.Emit) (bool, error) {
	pb, missing := e.sendBudget(c.t, c.participant)
	if missing != "" {
		return false, nil
	}
	est, err := reserveWith(tx, c.t, pb, c.req.Messages, c.req.Tools, c.req.MaxOutputTokens)
	if err == nil {
		c.reserved = i64Ptr(satAdd(est, c.req.MaxOutputTokens))
		return false, nil
	}
	refusal, ok := asRefusal(err)
	if !ok {
		return false, err
	}
	return true, e.endCheck(c, tx, emit, refusal.reason(), func() error {
		return emit(c.t.id, wire.EventKindBudget, refusal.event(c.t.id))
	})
}

// endCheck ends the turn as incomplete with reason in the checks' Tx, after
// pre when given. The attempt is waiting, so the terminal path holds nothing
// for it.
func (e *Engine) endCheck(c *presend, tx *journal.Tx, emit hub.Emit, reason string, pre func() error) error {
	if pre != nil {
		if err := pre(); err != nil {
			return err
		}
	}
	term, err := e.endIn(tx, emit, c.t, StateIncomplete, reason)
	if err != nil {
		return err
	}
	c.outcome, c.term, c.state, c.reason = sendEnded, term, StateIncomplete, reason
	return nil
}

// sendRetry runs the checks and, when all pass, writes the retry's dispatch
// row, increments retry_count and moves the attempt back to in flight, in one
// Tx. A check that fails decides and nothing is written for the send: a
// journaled retry is a dispatched one. It reports sendEnded too when the Tx
// failed. e.mu is held.
func (e *Engine) sendRetry(t *openTurn, participant string, req transport.CompleteRequest, f *failure, n int, phase string) (sendOutcome, time.Time) {
	id := req.Envelope.AttemptID
	c := &presend{t: t, participant: participant, req: req, f: f, n: n}
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		*c = presend{t: t, participant: participant, req: req, f: f, n: n}
		for _, check := range presendChecks {
			if decided, err := check(e, c, tx, emit); err != nil || decided {
				return err
			}
		}
		if err := e.takeTrials(tx, id, true); err != nil {
			return err
		}
		if err := tx.MarkAttemptInFlight(id); err != nil {
			return err
		}
		index, err := tx.RecordRetryDispatch(id)
		if err != nil {
			return err
		}
		if err := e.recordSendGenerations(tx, id, index); err != nil {
			return err
		}
		if c.reserved == nil {
			return nil
		}
		return tx.SetSendReservation(id, index, *c.reserved)
	})
	if err != nil {
		return sendEnded, time.Time{}
	}
	if c.waitEnded {
		if t.waitEnded == nil {
			t.waitEnded = map[string]bool{}
		}
		t.waitEnded[id] = true
	}
	if c.term != nil || c.reason != "" {
		e.commitTerminal(t, c.term)
		e.deliverTerminal(t, c.state, c.reason)
		e.launchCancels(c.term)
	}
	if c.outcome != sendDone {
		return c.outcome, c.until
	}
	e.calling[id] = true
	e.markRunning(t, participant, id, phase)
	return sendDone, time.Time{}
}

// acceptResult accepts an attempt's result as tx.AcceptResult does for an
// open turn, except that the result of an attempt the checks before its retry
// already ended is never accepted: it is a superseded one, and the caller
// handles it as v4 handles a late result. e.mu is held.
func (e *Engine) acceptResult(tx *journal.Tx, t *openTurn, attemptID string, epoch int, out journal.AttemptOutput) (bool, error) {
	if t.waitEnded[attemptID] {
		return false, nil
	}
	return tx.AcceptResult(attemptID, epoch, "", out)
}
