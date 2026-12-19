package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
)

// What governs a running command and what becomes of it when the turn ends,
// the engine stops or its containment cannot be confirmed (v7 delta, section
// 8, "Lifecycle", and section 3, "Containment unverified"). A command's own
// timeout, the turn's end and the turn deadline bound it; the calling
// attempt's deadline does not, since the call runs after that attempt has
// completed, and the budget does not, since a command is local execution.

// execAreaPrefix names the directory made for each call; execMarker is the
// file in it that names the call, so that recovery knows whose it is;
// execLock is the file in it whose lock the call's supervisor holds while
// anything of its containment may run.
const (
	execAreaPrefix = "syndic-exec-"
	execMarker     = "call"
	execLock       = "supervisor.lock"
)

// callSpec is the part of a call's sandbox.Spec its directory root fixes.
func callSpec(root string) sandbox.Spec {
	return sandbox.Spec{ScratchDir: filepath.Join(root, "scratch"), TempDir: filepath.Join(root, "tmp"), Lock: filepath.Join(root, execLock)}
}

// turnEndChan returns a channel closed when t reaches a terminal state. e.mu
// is held.
func (e *Engine) turnEndChan(t *openTurn) <-chan struct{} {
	if t.endCh == nil {
		t.endCh = make(chan struct{})
		if t.endClosed {
			close(t.endCh)
		}
	}
	return t.endCh
}

// closeTurnEnd is run by every terminal path once the turn has ended. e.mu
// is held.
func (e *Engine) closeTurnEnd(t *openTurn) {
	if t.endClosed {
		return
	}
	t.endClosed = true
	if t.endCh != nil {
		close(t.endCh)
	}
}

// execBegin counts a bash call about to journal and run its command in
// execRunning, so that Stop waits for its termination and outcome. Once Stop
// has begun it counts nothing and reports false: the call runs nothing.
func (e *Engine) execBegin() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopping {
		return false
	}
	e.execRunning++
	return true
}

// execDone ends a call's count in execRunning, waking a Stop that waits on
// it.
func (e *Engine) execDone() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.execRunning--; e.execRunning == 0 {
		e.cancelersOut.Broadcast()
	}
}

// execContext is the context of a running command: it ends with the turn's
// deadline and with the turn's reaching any terminal state, and with nothing
// else.
func (e *Engine) execContext(t *openTurn) (context.Context, context.CancelFunc) {
	ctx, cancel := e.turnContext(t)
	e.mu.Lock()
	ended := e.turnEndChan(t)
	e.mu.Unlock()
	go func() {
		select {
		case <-ended:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// execAbandonCause is why a command of turn t was terminated by its context:
// the cancellation, the deadline, the engine's stop or another terminal
// transition. A context that ended before the turn's terminal state was
// recorded ended with the deadline.
func (e *Engine) execAbandonCause(t *openTurn) string {
	row, err := e.store.GetTurn(t.id)
	switch {
	case err != nil || row.TerminalState == "":
		return journal.ExecCauseTurnDeadline
	case row.TerminalState == StateCancelled:
		return journal.ExecCauseCancelled
	case row.TerminalReason == reasonDeadlineTurn:
		return journal.ExecCauseTurnDeadline
	case row.TerminalReason == reasonEngineStop:
		return journal.ExecCauseEngineStop
	}
	return journal.ExecCauseTerminalTransition
}

// recordAbandoned journals that the call delivers no result, with the cause
// the turn's end gives. A call already journaled abandoned is left as it is.
func (e *Engine) recordAbandoned(t *openTurn, callID string) error {
	err := e.recordExecOutcome(callID, journal.ExecAbandoned, e.execAbandonCause(t))
	if errors.Is(err, journal.ErrExecOutcomeRecorded) {
		return nil
	}
	return err
}

// execRefused ends a call the gate refused. The turn open and the caller's
// epoch current, the caller's next attempt carries the tool error; otherwise
// the call is abandoned, journaled so when its command had been recorded, and
// nothing is delivered. recorded says whether the call's command is journaled.
func (e *Engine) execRefused(t *openTurn, callID string, lim tools.CallLimit, recorded bool, recheck func() error, reason string) (tools.Result, error) {
	if err := recheck(); err != nil {
		if recorded && errors.Is(err, errToolAbandoned) {
			if rerr := e.recordAbandoned(t, callID); rerr != nil {
				return tools.Result{}, rerr
			}
		}
		return tools.Result{}, err
	}
	return e.journalToolError(callID, lim, execErrNotOffered, "bash is not available: %s:%s", execOffGateClosed, reason)
}

// recoverExecCallsIn journals, inside the recovery Tx, every command that was
// running when the engine stopped as abandoned. It is never rerun.
func recoverExecCallsIn(tx *journal.Tx) error {
	calls, err := tx.UnfinishedExecCalls()
	if err != nil {
		return fmt.Errorf("unfinished exec calls: %w", err)
	}
	for _, c := range calls {
		if _, err := tx.RecordExecOutcome(c.ToolCallID, journal.ExecAbandoned, journal.ExecCauseRecovery); err != nil {
			return fmt.Errorf("abandon exec call %s: %w", c.ToolCallID, err)
		}
	}
	return nil
}

// execArea is the directory call directories are made in.
func (e *Engine) execArea() string {
	if e.exec.TempDir != "" {
		return e.exec.TempDir
	}
	return os.TempDir()
}

// recoverExecDirs deals with the directories an earlier run left. Before one
// is removed it is established that nothing of that run's containment is
// running: the backend finds what remains and the termination sequence ends
// it. A directory whose containment cannot be shown empty stays, the call is
// journaled containment unverified and the gate closes, so that exec is not
// offered for the run. A directory is taken to be this journal's only when the
// call it names is recorded here.
func (e *Engine) recoverExecDirs(ctx context.Context) {
	area := e.execArea()
	entries, err := os.ReadDir(area)
	if err != nil {
		return
	}
	var seq sandbox.Sequence
	var backend sandbox.Backend
	if e.execState != nil {
		seq = e.execState.selfTest.Sequence
		if !e.execState.none {
			backend = e.execState.backend
		}
	}
	for _, ent := range entries {
		if !ent.IsDir() || !strings.HasPrefix(ent.Name(), execAreaPrefix) {
			continue
		}
		root := filepath.Join(area, ent.Name())
		b, err := os.ReadFile(filepath.Join(root, execMarker))
		if err != nil || len(b) == 0 {
			continue
		}
		callID := string(b)
		var tc journal.ToolCall
		var started, confirmed bool
		if err := e.store.Tx(func(tx *journal.Tx) error {
			var err error
			if tc, err = tx.GetToolCall(callID); err != nil {
				return err
			}
			calls, err := tx.ExecCallsByTurn(tc.TurnID)
			if err != nil {
				return err
			}
			for _, c := range calls {
				if c.ToolCallID == callID {
					started, confirmed = true, containmentConfirmed(c)
				}
			}
			return nil
		}); err != nil {
			continue
		}
		if started && !confirmed {
			if cause, ok := e.establishNoContainment(ctx, e.recoveryBackend(tc.TurnID, backend), seq, callSpec(root)); !ok {
				e.execGate.Close(fmt.Sprintf("call %s: containment of an earlier run not confirmed empty", callID))
				if err := e.recordExecOutcome(callID, journal.ExecContainmentUnverified, cause); err != nil && !errors.Is(err, journal.ErrExecOutcomeRecorded) {
					log.Printf("engine: call %s: containment outcome not journaled: %v", callID, err)
				}
				continue
			}
		}
		if err := removeCallArea(root); err != nil {
			log.Printf("engine: call %s: exec directory of an earlier run not removed: %v", callID, err)
		}
	}
}

// recoveryBackend is the backend that ran a call of turnID: the unconfined one
// for a turn recorded "none", read from the turn's own record and not from the
// conversation's present opt-out or the roster loaded now (v26 delta, section
// 4). A turn whose state is "required" or unknown has the confined backend:
// the run's when the run is confined, otherwise the one the options supply or
// build, so that a roster loaded now with sandbox = "none" does not give a
// turn recorded "required" the unconfined backend. When none can be had the
// result is nil and the containment is not shown empty.
func (e *Engine) recoveryBackend(turnID string, run sandbox.Backend) sandbox.Backend {
	row, err := e.store.GetTurn(turnID)
	if err == nil && row != nil && SandboxStateOfTurn(e.store, row) == journal.TurnSandboxNone {
		return e.unconfinedBackend()
	}
	switch {
	case run != nil:
		return run
	case e.exec.Backend != nil:
		return e.exec.Backend
	case e.exec.NewBackend != nil:
		if b := e.exec.NewBackend(context.Background(), e.exec.Supervisor, sandbox.SystemLocations{Devices: slices.Clone(sandbox.DeviceNodes)}); b != nil {
			return b
		}
	}
	return nil
}

// establishNoContainment terminates whatever remains of an earlier run's
// containment for the call started with spec. It reports false, with the
// cause to journal, when nothing can show it empty.
func (e *Engine) establishNoContainment(ctx context.Context, backend sandbox.Backend, seq sandbox.Sequence, spec sandbox.Spec) (string, bool) {
	rec, ok := backend.(sandbox.Recoverer)
	if !ok {
		return journal.ExecCauseRecovery, false
	}
	term, err := rec.Recover(ctx, spec)
	if err != nil {
		return journal.ExecCauseRecovery, false
	}
	if term == nil {
		return "", true
	}
	if !seq.Run(term, false, nil) {
		return journal.ExecCauseCleanupDeadline, false
	}
	return "", true
}

// containmentConfirmed reports whether the call's own run already confirmed
// its containment empty: it delivered a result, or was abandoned by a
// termination that did not wait on recovery and was not unverified. A call
// recovery abandoned, or one that is unverified, has not.
func containmentConfirmed(c journal.ExecCall) bool {
	if c.Result != nil {
		return true
	}
	abandoned := false
	for _, o := range c.Outcomes {
		switch {
		case o.Kind == journal.ExecContainmentUnverified:
			return false
		case o.Kind == journal.ExecAbandoned && o.Cause != journal.ExecCauseRecovery:
			abandoned = true
		}
	}
	return abandoned
}
