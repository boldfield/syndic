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

// StopReport is what the engine tells its owner when its stop is over (v12
// delta, section 4): whether the stop completed, and whether a reload is
// pending. The engine replaces no image; the owner does.
type StopReport struct {
	// Err is the stop's error; the stop is complete only when it is nil.
	Err error
	// Reload is true when a reload was admitted and no stop signal has
	// cleared it since; ReloadID is its identifier.
	Reload   bool
	ReloadID string
}

// Stopped returns a channel that is closed once the stop is over, and
// StopReport then holds what the owner needs to know.
func (e *Engine) Stopped() <-chan struct{} { return e.stoppedCh }

// StopReport returns the report of the stop. It is meaningful once Stopped is
// closed. A report of a failed stop is replaced when a retry by Stop
// completes it; a stop signal clears a pending reload from the report.
func (e *Engine) StopReport() StopReport {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stopReport
}

// reportStopLocked publishes the report of the finished stop. e.mu is held.
func (e *Engine) reportStopLocked(err error) {
	select {
	case <-e.stoppedCh:
		// A report of a completed stop is final; one of a failed stop is
		// replaced by the outcome of the retry.
		if e.stopReport.Err == nil {
			return
		}
	default:
	}
	e.stopReport = StopReport{Err: err}
	if err == nil && e.reloadID != "" {
		e.stopReport.Reload = true
		e.stopReport.ReloadID = e.reloadID
	}
	select {
	case <-e.stoppedCh:
	default:
		close(e.stoppedCh)
	}
}

// clearReloadLocked clears a pending reload. e.mu is held.
// A report already published is cleared too, so the owner that reads it
// before it replaces the image sees that no replacement follows.
func (e *Engine) clearReloadLocked() {
	e.reloadID = ""
	e.stopReport.Reload = false
	e.stopReport.ReloadID = ""
}

// cancelCheckLocked kills the check child, if one runs. e.mu is held.
func (e *Engine) cancelCheckLocked() {
	if e.checkCancel != nil {
		e.checkCancel()
	}
}

// Reload is the request `reload` (v12 delta, section 3, steps 1 to 5 and 7).
// It runs the check as a child without holding e.mu, then admits under it. On
// admission the engine is in the state a stop signal puts it in, the graceful
// stop runs in the background whether or not the caller is still there, and
// the reply names the run that is ending and the run that will follow.
func (e *Engine) Reload(ctx context.Context, force bool) (wire.ReloadAcceptedReply, error) {
	e.mu.Lock()
	switch {
	case e.stopping:
		e.mu.Unlock()
		return wire.ReloadAcceptedReply{}, refusal(wire.ErrorCodeStopping)
	case e.reloading:
		e.mu.Unlock()
		return wire.ReloadAcceptedReply{}, detailRefusal(wire.ErrorCodeBusy, wire.BusyDetailReload)
	case !e.started && e.runState == "probing":
		e.mu.Unlock()
		return wire.ReloadAcceptedReply{}, refusal(wire.ErrorCodeProbing)
	case !e.started:
		e.mu.Unlock()
		return wire.ReloadAcceptedReply{}, errors.New("engine: not started")
	}
	e.reloading = true
	checkCtx, cancel := context.WithCancel(ctx)
	e.checkCancel = cancel
	checkDone := make(chan struct{})
	e.checkDone = checkDone
	run := e.reloadCheck
	e.mu.Unlock()

	var out reload.Outcome
	if run != nil {
		out = run(checkCtx)
	} else {
		out = reload.Run(checkCtx, e.reloadCfg)
	}
	cancel()
	// The check has ended and its child is reaped: a stop signal that
	// cancelled it may go on.
	close(checkDone)

	e.mu.Lock()
	defer e.mu.Unlock()
	e.reloading = false
	e.checkCancel = nil
	e.checkDone = nil

	if e.stopping {
		return wire.ReloadAcceptedReply{}, refusal(wire.ErrorCodeStopping)
	}
	if err := ctx.Err(); err != nil {
		return wire.ReloadAcceptedReply{}, err
	}
	switch {
	case out.Canceled:
		return wire.ReloadAcceptedReply{}, refusal(wire.ErrorCodeStopping)
	case out.Detail != "":
		return wire.ReloadAcceptedReply{}, detailRefusal(wire.ErrorCodeReloadUnavailable, out.Detail)
	case !out.OK:
		r := refusal(wire.ErrorCodeRosterInvalid)
		r.Refusals = append([]string{}, out.Refusals...)
		return wire.ReloadAcceptedReply{}, r
	}

	// Admission, step 5, in its order.
	switch {
	case !out.Identity.Unchanged():
		return wire.ReloadAcceptedReply{}, detailRefusal(wire.ErrorCodeReloadUnavailable, wire.ReloadDetailExecutableChanged)
	case e.applying != "":
		return wire.ReloadAcceptedReply{}, busyRefusal(busyApply, e.applying)
	case !force && e.open != nil:
		return wire.ReloadAcceptedReply{}, busyRefusal(busyTurn, e.open.id)
	case !force && len(e.deliveries) > 0:
		return wire.ReloadAcceptedReply{}, detailRefusal(wire.ErrorCodeBusy, wire.BusyDetailDelivery)
	}
	id, err := e.newReloadID()
	if err != nil {
		return wire.ReloadAcceptedReply{}, fmt.Errorf("engine: reload id: %w", err)
	}

	// The commit: from here the stop and the start happen. The open turn and
	// the deliveries are ended under this same hold of the lifecycle lock, so
	// no other terminal path can end the turn for a reason of its own after
	// admission.
	r := &stopRun{done: make(chan struct{})}
	e.stop = r
	e.stopping = true
	e.reloadID = id
	g, err := e.beginStopLocked()
	go e.runReloadStop(r, g, err)
	if err != nil {
		return wire.ReloadAcceptedReply{}, fmt.Errorf("engine: reload: %w", err)
	}
	return wire.ReloadAcceptedReply{RunID: e.runID, ReloadID: id, RosterFileSHA256: out.Hash}, nil
}

// runReloadStop finishes the stop of an admitted reload, begun as g with err.
// No caller waits for its error, so a stop that fails is reported to the
// owner as failed, with no reload pending; an explicit Stop may still retry
// it, and a retry that completes replaces that report.
func (e *Engine) runReloadStop(r *stopRun, g *stopGrace, err error) {
	ctx := context.Background()
	if g != nil {
		err = e.finishStop(ctx, g)
	}
	if err = e.stopDone(ctx, r, err); err == nil {
		return
	}
	e.mu.Lock()
	e.clearReloadLocked()
	e.reportStopLocked(err)
	e.mu.Unlock()
}

// newReloadID returns 128 random bits in hexadecimal. e.mu is held.
func (e *Engine) newReloadID() (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(e.rand, b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// detailRefusal is a refusal of code with a detail word.
func detailRefusal(code, detail string) *wire.Error {
	r := refusal(code)
	r.Detail = strPtr(detail)
	return r
}
