package engine

import (
	"context"
	"errors"
	"slices"

	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// stopRun is one attempt at the graceful stop, started by the first Stop
// call or by the admission of a reload. Later Stop calls wait on done while
// it runs.
type stopRun struct {
	done     chan struct{}
	err      error
	finished bool // guarded by Engine.mu
}

// stopPhase is what the first half of a stop, run under e.mu, hands to the
// second half: the grace period's timer, started before any cancellation was
// asked for.
type stopPhase struct {
	graceDone <-chan struct{}
	stopGrace func() bool
}

// StopReport is what the engine tells its owner once a stop has finished
// (v12 delta, section 4, step 1). It is read after Stopped() is closed.
type StopReport struct {
	// Err is nil when the graceful stop completed in full: every open turn
	// ended, engine_stopping is in the journal, the cancellations had their
	// grace period, every running command's outcome is journaled, and a
	// check child of a reload has been reaped. A Stop whose context ended
	// first reports that error, as does one whose terminal transaction did
	// not commit; an explicit Stop retries the latter and a report of the
	// retry replaces this one.
	Err error
	// Reload is true when a reload was admitted, no stop signal cleared it,
	// and the stop completed: the owner replaces the image. ReloadID is the
	// identifier the next run will carry, and Executable the path of the
	// executable the check ran and admission found unchanged (v12 delta,
	// section 3, step 3), which the replacement executes. The engine itself
	// replaces no image.
	Reload     bool
	ReloadID   string
	Executable string
}

// errStopTerminal is returned by Stop when the transaction that ends the open
// turns did not commit. The engine keeps refusing work and Stop may be called
// again.
var errStopTerminal = errors.New("engine: stop: terminal transaction failed")

// Stop stops the engine in an orderly way: Submit, Cancel, Override and
// Release refuse from now on, every open turn ends as incomplete with reason
// engine_stop, in submission order, deliveries of earlier turns are dropped
// or cancelled, and the adapter cancellations get stop_grace, measured with
// the engine's Clock, to return. A running command is terminated by its
// turn's end, and Stop waits for its termination sequence, which is bounded,
// and for its outcome to be journaled. engine_stopping is emitted, and Stopping() closed, before the
// cancellations start; what they confirm within the grace period is recorded
// after it, and after Stop returns nothing more is written to the journal.
//
// The lifecycle state moves to stopping and the open turns' terminal outcomes
// are committed under one hold of the lifecycle lock, so no ordinary terminal
// path can end a turn for another reason once the state has changed. A
// stop signal is a Stop call: it cancels the reload whose check is running,
// whose request is then answered stopping, and clears a reload that was
// admitted, so that no replacement follows (v12 delta, section 3, "Stop
// signals"); in both cases the stop proceeds as it does without a reload. A
// cancelled check is joined before the stop is reported complete, after the
// journal has closed, so the join neither extends the grace period nor
// admits a late record.
//
// A call made while another runs, or while the stop of an admitted reload
// runs, waits for it and returns its result; a call made after it finished
// returns nil. If ctx ends first Stop returns its error at once, leaving what
// was committed, which is what a crash would.
func (e *Engine) Stop(ctx context.Context) error {
	e.mu.Lock()
	if r := e.stop; r != nil {
		// A signal after admission cancels the replacement, whether the
		// stop is still running or has finished and awaits the owner.
		e.clearReloadLocked()
		finished := r.finished
		e.mu.Unlock()
		if finished {
			return nil
		}
		select {
		case <-r.done:
			return r.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	r := e.newStopRunLocked()
	e.stopping = true
	e.clearReloadLocked()
	check := e.reloadCheck
	if check != nil {
		check.cancel()
	}
	phase, err := e.beginStopLocked()
	e.mu.Unlock()

	if err == nil {
		err = e.finishStop(ctx, phase)
	}
	if check != nil {
		// The check's group was killed when it was cancelled; the runner
		// reaps it and removes its files before it returns. A context that
		// ends first is the second signal: the stop was cut short.
		select {
		case <-check.done:
		case <-ctx.Done():
			if err == nil {
				err = ctx.Err()
			}
		}
	}
	if e.mcp.Stop != nil {
		e.mcp.Stop(ctx)
	}
	e.stopDone(r, err)
	return err
}

// newStopRunLocked starts a stop attempt. A report published by an earlier
// attempt that failed is withdrawn: the owner learns how this one ends from
// a new Stopped() channel. e.mu is held.
func (e *Engine) newStopRunLocked() *stopRun {
	r := &stopRun{done: make(chan struct{})}
	e.stop = r
	if e.stoppedClosed {
		e.stoppedCh = make(chan struct{})
		e.stoppedClosed = false
		e.stopReport = StopReport{}
	}
	return r
}

// clearReloadLocked cancels a pending reload: the stop continues as one a
// signal started, and the report says no replacement follows. e.mu is held.
func (e *Engine) clearReloadLocked() {
	e.reloadID = ""
	e.reloadExe = ""
	e.stopReport.Reload = false
	e.stopReport.ReloadID = ""
	e.stopReport.Executable = ""
}

// beginStopLocked is the first half of a stop, with the lifecycle state
// already stopping: it ends every open turn and the deliveries in flight in
// the terminal transaction, announces engine_stopping and starts the adapter
// cancellations. It returns errStopTerminal when the terminal transaction did
// not commit, in which case nothing was written. e.mu is held.
func (e *Engine) beginStopLocked() (*stopPhase, error) {
	if !e.started {
		e.closeJournal()
		close(e.stoppingCh)
		return nil, nil
	}
	turns, deliveries, err := e.stopTerminals()
	if err != nil {
		return nil, err
	}
	return e.announceStopLocked(turns, deliveries)
}

// announceStopLocked is the part of a stop that follows a committed terminal
// transaction: the grace period starts, engine_stopping goes out, Stopping()
// closes and the adapter cancellations are launched. turns holds one
// terminal per ended turn and deliveries the earlier turns' deliveries; each
// is cancelled on a goroutine of its own, so one adapter's Cancel that does
// not return within the grace period keeps no other turn's cancellation
// from being asked for. e.mu is held.
func (e *Engine) announceStopLocked(turns []*terminal, deliveries *terminal) (*stopPhase, error) {
	// The grace period starts here, before any cancellation can be asked
	// for, so a test that advances the clock once a Cancel has begun is
	// sure to find the timer. Close a channel on expiry to signal the main
	// loop, and also broadcast on the cond to wake any Wait() in progress.
	graceDone := make(chan struct{})
	stopGrace := e.clock.AfterFunc(e.roster.Engine.StopGrace.Duration, func() {
		close(graceDone)
		e.mu.Lock()
		e.cancelersOut.Broadcast()
		e.mu.Unlock()
	})

	// engine_stopping goes out before the adapter cancellations start, so it
	// precedes everything they record and Stopping() is closed for the whole
	// grace period. It carries the reload_id of an admitted reload.
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		return emit("", wire.EventKindEngineStopping, wire.EvEngineStopping{RunID: e.runID, ReloadID: e.reloadID})
	})
	if err != nil {
		stopGrace()
		e.closeJournal()
		return nil, err
	}
	close(e.stoppingCh)
	for _, term := range turns {
		e.launchCancels(term)
	}
	e.launchCancels(deliveries)
	return &stopPhase{graceDone: graceDone, stopGrace: stopGrace}, nil
}

// finishStop is the second half of a stop: it waits for the cancellations,
// for at most the grace period, and for a running command's outcome, then
// closes the journal. A nil phase is a stop of an engine that never started.
// e.mu is not held on entry or return.
func (e *Engine) finishStop(ctx context.Context, phase *stopPhase) error {
	if phase == nil {
		return nil
	}
	defer phase.stopGrace()

	// Wait for the cancellations, for at most the grace period. What they
	// confirm meanwhile is recorded as usual.
	unsubscribeCtx := context.AfterFunc(ctx, func() {
		// Context was cancelled; broadcast to wake any Wait() that might be in progress.
		e.mu.Lock()
		e.cancelersOut.Broadcast()
		e.mu.Unlock()
	})
	defer unsubscribeCtx()

	var ctxErr error
	e.mu.Lock()
wait:
	for e.cancelers > 0 {
		// grace and ctx both broadcast on cancelersOut when they fire, so
		// the Wait below always wakes for them.
		select {
		case <-phase.graceDone:
			break wait
		case <-ctx.Done():
			ctxErr = ctx.Err()
			break wait
		default:
		}
		e.cancelersOut.Wait()
	}
	// A running command is terminated by the turn's end under its own
	// bounded sequence; its outcome is journaled before Stop returns.
	for e.execRunning > 0 && ctxErr == nil {
		select {
		case <-ctx.Done():
			ctxErr = ctx.Err()
			continue
		default:
		}
		e.cancelersOut.Wait()
	}

	// The journal closes under the same lock as the decision to return:
	// nothing is written after Stop returns. A context that ended leaves
	// what was committed, as a crash would.
	e.closeJournal()
	e.mu.Unlock()
	return ctxErr
}

// stopDone records how a stop attempt ended and publishes it to the owner:
// Stopped() closes and StopReport says whether the stop completed and
// whether a reload is pending. A terminal transaction that did not commit
// leaves the engine stopping and lets an explicit Stop try again. e.mu is
// not held.
func (e *Engine) stopDone(r *stopRun, err error) {
	e.mu.Lock()
	r.err = err
	r.finished = true
	if errors.Is(err, errStopTerminal) {
		e.stop = nil
	}
	e.stopReport = StopReport{Err: err}
	if err == nil && e.reloadID != "" {
		e.stopReport.Reload = true
		e.stopReport.ReloadID = e.reloadID
		e.stopReport.Executable = e.reloadExe
	}
	if !e.stoppedClosed {
		close(e.stoppedCh)
		e.stoppedClosed = true
	}
	e.mu.Unlock()
	close(r.done)
}

// closeJournal stops the engine writing to the journal. e.mu is held.
func (e *Engine) closeJournal() {
	e.gate.Lock()
	e.closed = true
	e.gate.Unlock()
}

// stopTerminals ends every open turn with engine_stop, in submission order,
// and requests cancellation of the in-flight deliveries of earlier turns,
// dropping the queued ones, all in one Tx: if it does not commit, no turn has
// ended, no delivery has been stopped and no turn has left the registry, so
// a retry starts from the same place. It returns one terminal per turn, in
// submission order, each with that turn's holds, and the deliveries' holds,
// whose adapter cancellations the caller starts, one launch each. e.mu is
// held.
//
// A turn the journal already has ended, as when a later engine recovered it,
// fails the Tx. Such a stale turn leaves the registry and the rest are ended
// again without it. Its cleanup, which can free a trial and so move a pool,
// runs once every queue the committed Tx reported is dropped, so nothing a
// stopped turn or delivery queued starts. When no Tx commits, the cleanup
// runs with kicks held: on a Stop the engine is stopping and a retry ends the
// rest, so nothing starts; on a forced reload the engine keeps running, so
// the pools are kicked once the stale turns are gone.
func (e *Engine) stopTerminals() ([]*terminal, *terminal, error) {
	turns := slices.Clone(e.turns)
	var stale []*openTurn
	var deliveries *terminal
	var terms []*terminal
	for {
		err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
			deliveries = &terminal{}
			terms = terms[:0]
			// Every queue of these turns and deliveries is dropped once the
			// Tx commits, so none of their dispatches outlives it.
			ending := map[*openTurn]bool{}
			for _, t := range turns {
				ending[t] = true
			}
			for _, t := range e.deliveries {
				ending[t] = true
			}
			if err := e.stopDeliveriesIn(tx, emit, deliveries, ending); err != nil {
				return err
			}
			// A participant whose cancellation an earlier part of this Tx
			// requested is cancelling when a later turn's queue is dropped.
			staged := map[string]bool{}
			for _, h := range deliveries.holds {
				staged[h.participant] = true
			}
			for _, t := range turns {
				term, err := e.endStagedIn(tx, emit, t, StateIncomplete, reasonEngineStop, staged, ending)
				if err != nil {
					return err
				}
				terms = append(terms, term)
			}
			return nil
		})
		if err == nil {
			break
		}
		// Not committed. Unless the journal already has one of the turns
		// ended, the stop has ended nothing and changes nothing.
		var live []*openTurn
		for _, t := range turns {
			if row, err := e.store.GetTurn(t.id); err == nil && row.TerminalState != "" {
				e.closeLocked(t)
				stale = append(stale, t)
				continue
			}
			live = append(live, t)
		}
		if len(live) == len(turns) {
			e.cleanUpStaleHeld(stale)
			return nil, nil, errStopTerminal
		}
		turns = live
	}

	// Nothing a stopped turn or delivery queued starts: every queue the Tx
	// reported is dropped before any turn's cleanup, which can move a pool.
	for _, t := range turns {
		e.dropQueued(t)
	}
	for _, t := range e.deliveries {
		e.dropQueued(t)
	}
	for _, t := range stale {
		e.turnEnded(t)
	}
	for i, t := range turns {
		e.commitTerminal(t, terms[i])
		e.deliverTerminal(t, StateIncomplete, reasonEngineStop)
	}
	e.applyHolds(deliveries)
	for _, t := range e.deliveries {
		for id := range t.pending {
			e.attemptDone(t, id)
		}
	}
	return terms, deliveries, nil
}

// cleanUpStaleHeld runs the cleanup of turns a failed stop found already
// ended in the journal, which have left the registry, with kicks held: the
// turns still open keep what they queued, and none of it starts by this. On
// a forced reload the engine keeps running, so every pool is kicked once the
// hold is released; on a Stop the engine is stopping, and a retry ends the
// turns still open. e.mu is held.
func (e *Engine) cleanUpStaleHeld(stale []*openTurn) {
	if len(stale) == 0 {
		return
	}
	e.kicksHeld = true
	for _, t := range stale {
		e.turnEnded(t)
	}
	e.kicksHeld = false
	if !e.stopping {
		e.kickPools()
	}
}

// stopDeliveriesIn requests cancellation of and holds capacity for the
// deliveries in flight, and reports the participants of the queued ones as
// no longer queued, inside the caller's Tx. The turns they belong to are not
// touched. ending names the turns and deliveries whose dispatches the Tx ends.
// e.mu is held.
func (e *Engine) stopDeliveriesIn(tx *journal.Tx, emit hub.Emit, term *terminal, ending map[*openTurn]bool) error {
	for _, t := range e.deliveries {
		if err := e.reportDroppedIn(tx, emit, t, ending); err != nil {
			return err
		}
		attempts, err := tx.ListAttempts(t.id)
		if err != nil {
			return err
		}
		if err := e.holdPendingIn(tx, emit, term, attempts, phaseDelivery); err != nil {
			return err
		}
	}
	return nil
}

// Stopping returns a channel that is closed once engine_stopping is in the
// journal, so the server can close client connections at the right moment.
func (e *Engine) Stopping() <-chan struct{} {
	return e.stoppingCh
}

// Stopped returns a channel that is closed once the stop in progress, started
// by Stop or by an admitted reload, has finished; StopReport then says how.
// An attempt whose terminal transaction did not commit closes it too, with
// Err set; an explicit Stop retries, and Stopped then returns a new channel
// for the retry.
func (e *Engine) Stopped() <-chan struct{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stoppedCh
}

// StopReport is the report of the stop whose Stopped() channel is closed. A
// stop signal after the stop finished and before the owner has acted clears
// its pending reload: the report read after that says no replacement follows.
func (e *Engine) StopReport() StopReport {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stopReport
}

// RefuseIfStopping answers stopping once the engine's lifecycle state is
// stopping, as a submit is refused. A request that passes it is carried on
// with whatever the state becomes.
func (e *Engine) RefuseIfStopping() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopping {
		return refusal(wire.ErrorCodeStopping)
	}
	return nil
}
