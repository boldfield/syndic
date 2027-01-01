package engine

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"github.com/boldfield/syndic/internal/reload"
	"github.com/boldfield/syndic/internal/wire"
)

// The engine's side of a reload (v12 delta, section 3): the lifecycle
// state, the check run without any lock held, and admission under the
// lifecycle lock. The handoff that replaces the image is the owner's.

// reloadCheck is a reload whose check is running (steps 2 to 4). A second
// reload meanwhile is busy; a stop signal cancels it and joins done. It is
// published in Engine.reloadCheck fully formed, under the lifecycle lock, so
// a stop that finds it there can cancel it at once.
type reloadCheck struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

// errReloadCheckCancelled is the error of a check that reported itself
// cancelled when neither a stop signal nor the requesting context did it.
var errReloadCheckCancelled = errors.New("engine: reload: check cancelled")

// Reload asks the engine to end this run and start a new one in the same
// process, after checking that the roster on disk would be accepted (v12
// delta, section 3). It returns the accepted reply, or a *wire.Error with
// the refusal of the step that refused it, in the delta's order: stopping,
// busy with reload, probing, reload_unavailable with no_executable, the
// check's roster_invalid or reload_unavailable, and at admission stopping,
// executable_changed, busy with apply, busy with the turn's id, busy with
// delivery. In every refused case nothing changed: the run continues under
// its roster and no event is journaled.
//
// Neither the lifecycle lock nor any lock a request needs is held while the
// check child runs. ctx bounds the check: a requesting client that goes
// away during it ends the check, and the reload with it. What the check
// returned is read under the lifecycle lock, whatever it is: a stop signal
// that arrived while the check ran wins over the check's own result, and the
// request is answered stopping. Admission is the same hold of the lock: the
// state becomes stopping, with a reload pending and a fresh reload_id, in
// the same hold as the terminal transaction that ends the open turn
// (possible only with force) and the deliveries in flight, so no ordinary
// terminal path can end the turn for another reason afterwards. From there
// the stop runs whether or not the client is still connected, and whether
// or not ctx has ended; it is the graceful stop in full, and the engine is
// in exactly the state a stop signal puts it in. Should the terminal
// transaction not commit, the state does not change and the request fails
// with the transaction's error.
//
// When the stop has finished the engine reports it through Stopped() and
// StopReport, with the reload pending unless a stop signal cleared it.
func (e *Engine) Reload(ctx context.Context, force bool) (wire.ReloadAcceptedReply, error) {
	check, err := e.beginReloadCheck(ctx)
	if err != nil {
		return wire.ReloadAcceptedReply{}, err
	}
	defer check.cancel()
	out := e.runReloadCheck(check.ctx)
	// The check has returned, cancelled or not, before its result is read
	// or a refusal returned; a stop that cancelled it may join it now.
	defer close(check.done)
	return e.decideReload(ctx, check, force, out)
}

// beginReloadCheck is steps 1 and 2: it refuses a reload the lifecycle state
// or another reload's check refuses, and registers this one's check, with
// the context a stop signal cancels, in one hold of the lifecycle lock.
func (e *Engine) beginReloadCheck(ctx context.Context) (*reloadCheck, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case e.stopping:
		return nil, refusal(wire.ErrorCodeStopping)
	case e.reloadCheck != nil:
		return nil, busyDetail(wire.BusyDetailReload)
	case !e.started && e.runState == "probing":
		return nil, refusal(wire.ErrorCodeProbing)
	case !e.started:
		return nil, errors.New("engine: not started")
	}
	check := &reloadCheck{done: make(chan struct{})}
	check.ctx, check.cancel = context.WithCancel(ctx)
	e.reloadCheck = check
	return check, nil
}

// runReloadCheck is steps 3 and 4: the executable identified and run with
// -check as a child, or the stand-in a test installed. No lock is held.
func (e *Engine) runReloadCheck(ctx context.Context) reload.Outcome {
	if e.reloadCheckFn != nil {
		return e.reloadCheckFn(ctx)
	}
	return reload.Run(ctx, reload.Config{Args: e.reloadArgs, After: e.reloadCheckAfter})
}

// decideReload reads the check's result and, when it is ok, is step 5, in
// one hold of the lifecycle lock, serialized with submit, apply and the
// terminal transactions. The lifecycle state is consulted first whatever the
// check returned: a stop signal that arrived while the check ran, or a
// requesting client that went away, is answered before the check's own
// refusal is. Then each refusal of admission in its order, and otherwise the
// commit and the start of the stop. The check is unregistered in the same
// hold, so the next reload is let in exactly when this one's fate is fixed.
func (e *Engine) decideReload(ctx context.Context, check *reloadCheck, force bool, out reload.Outcome) (wire.ReloadAcceptedReply, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.reloadCheck == check {
		e.reloadCheck = nil
	}
	switch {
	case e.stopping:
		return wire.ReloadAcceptedReply{}, refusal(wire.ErrorCodeStopping)
	case ctx.Err() != nil:
		// The requesting client went away during the check.
		return wire.ReloadAcceptedReply{}, ctx.Err()
	case out.Canceled:
		return wire.ReloadAcceptedReply{}, errReloadCheckCancelled
	case len(out.Refusals) > 0:
		invalid := refusal(wire.ErrorCodeRosterInvalid)
		invalid.Refusals = out.Refusals
		return wire.ReloadAcceptedReply{}, invalid
	case !out.OK:
		return wire.ReloadAcceptedReply{}, reloadUnavailable(out.Detail)
	case !out.Identity.Unchanged():
		return wire.ReloadAcceptedReply{}, reloadUnavailable(wire.ReloadDetailExecutableChanged)
	case e.applying != "":
		// Whatever force is: a reload never interrupts an apply.
		return wire.ReloadAcceptedReply{}, busyRefusal(busyApply, e.applying)
	case !force && len(e.turns) > 0:
		// Any non-terminal state, selecting and waiting between retries
		// included: an open turn is in the registry until its terminal commits.
		return wire.ReloadAcceptedReply{}, busyRefusal(busyTurn, e.turns[0].id)
	case !force && len(e.deliveries) > 0:
		// Ending a delivery would record a capacity hold for a request the
		// operator did not ask to end.
		return wire.ReloadAcceptedReply{}, busyDetail(wire.BusyDetailDelivery)
	}
	reloadID, err := newReloadID(e.rand)
	if err != nil {
		return wire.ReloadAcceptedReply{}, err
	}

	// The commit. The terminal transaction that ends the open turn and the
	// deliveries in flight is the first durable act of the stop, and the
	// state changes with it: if it does not commit, nothing has changed and
	// the state stays running.
	term, deliveries, err := e.stopTerminals()
	if err != nil {
		return wire.ReloadAcceptedReply{}, fmt.Errorf("engine: reload: %w", err)
	}
	e.stopping = true
	e.reloadID = reloadID
	e.reloadExe = out.Identity.Path
	r := e.newStopRunLocked()
	reply := wire.ReloadAcceptedReply{RunID: e.runID, ReloadID: reloadID, RosterFileSHA256: out.Hash}
	phase, err := e.announceStopLocked(term, deliveries)

	// The rest of the stop, as a stop signal's, runs to its end on its own
	// once the lock is released: the reply does not gate it and the client's
	// connection does not bound it. Its outcome reaches the owner through
	// Stopped() and StopReport.
	go e.runReloadStop(r, phase, err)
	return reply, nil
}

// runReloadStop finishes the stop an admitted reload began and reports it.
func (e *Engine) runReloadStop(r *stopRun, phase *stopPhase, err error) {
	if err == nil {
		err = e.finishStop(context.Background(), phase)
	}
	if e.mcp.Stop != nil {
		e.mcp.Stop(context.Background())
	}
	e.stopDone(r, err)
}

// newReloadID is a fresh reload_id: 128 random bits, hexadecimal.
func newReloadID(r io.Reader) (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", fmt.Errorf("engine: reload id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// reloadUnavailable is error{code: "reload_unavailable", detail}.
func reloadUnavailable(detail string) *wire.Error {
	r := refusal(wire.ErrorCodeReloadUnavailable)
	r.Detail = strPtr(detail)
	return r
}

// busyDetail is error{code: "busy", detail} with no turn named.
func busyDetail(detail string) *wire.Error {
	r := refusal(wire.ErrorCodeBusy)
	r.Detail = strPtr(detail)
	return r
}
