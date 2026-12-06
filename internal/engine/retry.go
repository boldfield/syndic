package engine

import (
	"encoding/binary"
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
	var b [8]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0
	}
	frac := float64(binary.BigEndian.Uint64(b[:])>>11) / float64(uint64(1)<<53)
	return time.Duration(float64(d) * 0.25 * frac)
}

// planRetry decides whether the failed send is retried, after retries sends
// already retried and after retriesAfterFault of them following a server_fault.
// It reports false when no retry is allowed: not a retried class, NoRetry, the
// counts, a server wait that is too long or unbounded, or a send that would
// not happen before both deadlines. e.mu is held.
func (e *Engine) planRetry(t *openTurn, req transport.CompleteRequest, f *failure, retries, retriesAfterFault int) (retryPlan, bool) {
	if !f.retry || f.noRetry || e.open != t {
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
func (e *Engine) enterWait(t *openTurn, participant string, req transport.CompleteRequest, f *failure, p retryPlan) bool {
	id := req.Envelope.AttemptID
	if f.class == transport.FailureClassNone {
		// A classless unreachable result is retried as the unreachable class.
		g := *f
		g.class = transport.FailureClassUnreachable
		f = &g
	}
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := recordSendResult(tx, id, f); err != nil {
			return err
		}
		if err := tx.MarkAttemptWaiting(id, p.due); err != nil {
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
	e.releaseLocked(participant)
	return true
}

// retryFits reports whether a retry sent now still has a turn, a pending
// attempt and room before both deadlines. e.mu is held.
func (e *Engine) retryFits(t *openTurn, req transport.CompleteRequest) bool {
	if e.open != t {
		return false
	}
	if _, pending := t.pending[req.Envelope.AttemptID]; !pending {
		return false
	}
	now := e.clock.Now()
	return now.Before(t.turnDeadline) && now.Before(req.Deadline)
}

// waitForSlot queues the waiting attempt for a pool slot like a new dispatch
// and blocks until it holds one. A queued dispatch holds no slot. The slot is
// always held on return, even when the attempt's turn ended while it queued,
// so the caller's release stays balanced; a turn that ended while queued
// reports false. e.mu is not held.
func (e *Engine) waitForSlot(t *openTurn, participant string) bool {
	granted := make(chan bool, 1)
	e.mu.Lock()
	name := e.poolOf(participant)
	p := e.poolState(name)
	concurrency, _ := e.roster.PoolFor(name)
	if e.occupied(name) < concurrency && len(p.queue) == 0 {
		e.takeSlot(participant)
		e.mu.Unlock()
		return true
	}
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		return emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: participant, State: ParticipantQueued})
	})
	if err != nil {
		e.takeSlot(participant)
		e.mu.Unlock()
		return false
	}
	e.queued[participant] = true
	p.queue = append(p.queue, &queuedDispatch{
		t:           t,
		participant: participant,
		start:       func() { granted <- true },
		dropped:     func() { granted <- false },
	})
	e.mu.Unlock()
	if <-granted {
		return true
	}
	e.mu.Lock()
	e.takeSlot(participant)
	e.mu.Unlock()
	return false
}

// takeSlot takes a pool slot for the participant without queueing. e.mu is
// held.
func (e *Engine) takeSlot(participant string) {
	e.poolState(e.poolOf(participant)).running++
	e.inflight[participant]++
}

// resend writes the retry's dispatch row, increments retry_count and moves the
// attempt back to in flight, in one Tx. It reports false, with nothing
// written, when the retry no longer fits or the Tx failed: a journaled retry
// is a dispatched one. e.mu is held.
func (e *Engine) resend(t *openTurn, participant string, req transport.CompleteRequest) bool {
	if !e.retryFits(t, req) {
		return false
	}
	id := req.Envelope.AttemptID
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := tx.MarkAttemptInFlight(id); err != nil {
			return err
		}
		_, err := tx.RecordRetryDispatch(id)
		return err
	})
	if err != nil {
		return false
	}
	e.calling[id] = true
	e.markRunning(participant)
	return true
}
