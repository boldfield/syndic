package engine

import (
	"context"
	"errors"
	"time"

	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
)

// Participant states derived from a failed dispatch. They last until the
// participant's next dispatch.
const (
	stateUnreachable      = "unreachable"
	stateUnauthorized     = "unauthorized"
	stateModelUnavailable = "model_unavailable"
)

const (
	statusNotSentPrefix    = "not_sent:"
	statusAdapterErrPrefix = "adapter_error:"
	statusReset            = transport.TransportStatusReset
)

// failure is what a failed Complete does to its attempt and turn.
type failure struct {
	// attemptStatus and transportStatus are what the attempt records;
	// transportStatus is also the <status> of the turn's terminal reason.
	attemptStatus   transport.CompletionStatus
	transportStatus string
	// retry: the class is one the retry policy retries, unless noRetry.
	retry bool
	// noRetry: the response forbade a retry (x-should-retry: false).
	noRetry bool
	// hold: the request may have reached the server, so capacity is held.
	hold bool
	// state is the participant state the failure sets, if any.
	state string
	// class and serverWait are the adapter's, recorded on the dispatch row.
	class      transport.FailureClass
	serverWait transport.ServerWait
	// cooldownRecorded: the Tx that entered the retry wait recorded the
	// result's cooldown, so a later handling of the same result records none.
	cooldownRecorded bool
	// httpStatus is the status of the response received; zero when none was.
	httpStatus int
	// early: the attempt ended while it waited to be sent again, without a
	// result of its own; this failure is the last send's, and counts for
	// nothing in health.
	early bool
	// deadline: the engine's own delivery deadline ended the attempt; the
	// failure is synthesized, counts for nothing in health, and the real
	// result, if it arrives late, counts once.
	deadline bool
}

// classRules is the mapping from a failure class to its failure. Only
// uncertain holds capacity; unreachable, throttled and server_fault are
// retried.
var classRules = map[transport.FailureClass]failure{
	transport.FailureClassUncertain:       {attemptStatus: transport.StatusInterrupted, hold: true},
	transport.FailureClassUnreachable:     {attemptStatus: transport.StatusError, retry: true, state: stateUnreachable},
	transport.FailureClassLocal:           {attemptStatus: transport.StatusError},
	transport.FailureClassQuota:           {attemptStatus: transport.StatusError},
	transport.FailureClassRejectedConfig:  {attemptStatus: transport.StatusError},
	transport.FailureClassRejectedRequest: {attemptStatus: transport.StatusError},
	transport.FailureClassBadResponse:     {attemptStatus: transport.StatusError},
	transport.FailureClassThrottled:       {attemptStatus: transport.StatusError, retry: true},
	transport.FailureClassServerFault:     {attemptStatus: transport.StatusError, retry: true},
}

// failureRules is the mapping from a transport status to its failure, for a
// result that carries no class. Statuses not listed here and not "ok" are
// treated like an http_<code>. For a classed result it only supplies the
// participant state the status sets.
var failureRules = map[string]failure{
	transport.TransportStatusUnreachable:      {attemptStatus: transport.StatusError, retry: true, state: stateUnreachable},
	transport.TransportStatusReset:            {attemptStatus: transport.StatusInterrupted, hold: true},
	transport.TransportStatusTimeout:          {attemptStatus: transport.StatusInterrupted, hold: true},
	transport.TransportStatusUnauthorized:     {attemptStatus: transport.StatusError, state: stateUnauthorized},
	transport.TransportStatusModelUnavailable: {attemptStatus: transport.StatusError, state: stateModelUnavailable},
	transport.TransportStatusMalformedBody:    {attemptStatus: transport.StatusError},
	transport.TransportStatusBodyTooLarge:     {attemptStatus: transport.StatusError},
}

// classifyDispatch maps what Complete returned to a failure. It returns nil
// for a transport-ok result, whose completion status is handled as usual. The
// result's class decides the outcome; a result with no class falls back to its
// transport status.
func classifyDispatch(res transport.CompleteResult, goErr error) *failure {
	ts := res.TransportStatus
	if goErr != nil {
		ts = statusAdapterErrPrefix + goErr.Error()
		if errors.Is(goErr, transport.ErrNotSent) {
			ts = statusNotSentPrefix + goErr.Error()
		}
	} else if ts == "" || ts == transport.TransportStatusOK {
		if res.FailureClass == transport.FailureClassNone {
			return nil
		}
	}
	var f failure
	if cf, ok := classRules[res.FailureClass]; ok {
		f = cf
		if sr, ok := failureRules[res.TransportStatus]; ok && f.state == "" && goErr == nil {
			f.state = sr.state
		}
	} else if goErr != nil {
		if errors.Is(goErr, transport.ErrNotSent) {
			f = failure{attemptStatus: transport.StatusError}
		} else {
			f = failure{attemptStatus: transport.StatusInterrupted, hold: true}
		}
	} else {
		// A cancel the engine did not make is as uncertain as a reset.
		// callOnce keeps the engine's own cancels away from here.
		if ts == transport.TransportStatusCancelled {
			ts = statusReset
		}
		rule, ok := failureRules[ts]
		if !ok {
			// http_<code> and anything unknown: the attempt failed, nothing
			// is known to be running.
			rule = failure{attemptStatus: transport.StatusError}
		}
		f = rule
	}
	f.transportStatus = ts
	f.class, f.serverWait, f.noRetry = res.FailureClass, res.ServerWait, res.NoRetry
	f.httpStatus = res.HTTPStatus
	return &f
}

// applyTo returns res with the failure's statuses recorded.
func (f *failure) applyTo(req transport.CompleteRequest, res transport.CompleteResult) transport.CompleteResult {
	if res.Envelope == (transport.AttemptEnvelope{}) {
		res.Envelope = req.Envelope
	}
	res.Status = f.attemptStatus
	res.TransportStatus = f.transportStatus
	return res
}

// callOnce calls the adapter once and classifies what came back.
// A result the adapter reported as cancelled after the engine itself cancelled
// the attempt (ours reports true) keeps the adapter's own status.
func callOnce(a transport.Adapter, req transport.CompleteRequest, ours func() bool) (transport.CompleteResult, *failure) {
	res, err := a.Complete(context.Background(), req)
	if err == nil && res.TransportStatus == transport.TransportStatusCancelled && ours() {
		return res, nil
	}
	f := classifyDispatch(res, err)
	if f != nil {
		res = f.applyTo(req, res)
	}
	return res, f
}

// complete calls the participant's adapter and classifies the outcome. A
// failure of a retried class waits without a pool slot and is sent again,
// within the counts and delays of the retry policy. The failure is nil for a
// transport-ok result. It returns with the pool slot held, as it was called.
func (e *Engine) complete(t *openTurn, participant string, req transport.CompleteRequest) (transport.CompleteResult, *failure) {
	a := e.adapterFor(participant)
	ours := func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.cancelled[req.Envelope.AttemptID]
	}
	res, f := callOnce(a, req, ours)
	var retries, afterFault int
	for f != nil {
		e.returned(req.Envelope.AttemptID)
		if !e.retry(t, participant, req, res.Usage, f, retries, afterFault) {
			return res, f
		}
		retries++
		if f.class == transport.FailureClassServerFault {
			afterFault++
		}
		res, f = callOnce(a, req, ours)
	}
	e.returned(req.Envelope.AttemptID)
	return res, f
}

// retry waits out the delay of the failed send and sends again, when the
// failure is retried and a retry is allowed. It reports whether the attempt
// was sent again; the caller's slot is held on return either way, and on false the
// failure stands.
func (e *Engine) retry(t *openTurn, participant string, req transport.CompleteRequest, usage *transport.Usage, f *failure, retries, afterFault int) bool {
	id := req.Envelope.AttemptID
	e.mu.Lock()
	phase := e.phaseOf(id)
	p, ok := e.planRetry(t, req, f, retries, afterFault)
	var wake chan struct{}
	var done <-chan struct{}
	var stop func() bool
	if ok {
		// The timer exists before attempt_wait is observable, so a clock
		// advanced on seeing the event cannot pass it.
		wake, done, stop = e.armWait(t, id, p.delay)
		if ok = e.enterWait(t, participant, req, usage, f, p); !ok {
			stop()
			delete(t.waking, id)
		}
	}
	e.mu.Unlock()
	if !ok {
		return false
	}
	for {
		// The turn's end wakes the wait: nothing is at the server, so the
		// attempt ends at once.
		select {
		case <-done:
		case <-wake:
			stop()
		}
		e.mu.Lock()
		delete(t.waking, id)
		e.mu.Unlock()

		e.mu.Lock()
		open := e.retryOpen(t, req)
		// A suspended member ends the attempt at once: the checks before
		// the send do, without queueing for a slot first.
		suspended := open && e.scopeSuspended(participant)
		if !open || suspended {
			e.takeSlot(t, participant, id, phase)
		}
		e.mu.Unlock()
		if !open || (!suspended && !e.waitForSlot(t, participant, id, phase)) {
			f.early = true
			return false
		}
		if hook := e.beforeSendHook; hook != nil {
			hook(id)
		}
		e.mu.Lock()
		outcome, until := e.sendRetry(t, participant, req, f, p.n, phase)
		switch outcome {
		case sendDone:
			e.mu.Unlock()
			return true
		case sendQueued:
			// Only an attempt that is sent holds a slot.
			e.releaseLocked(t, participant, id)
			e.mu.Unlock()
			// It queues again for a slot at once.
			wake, done, stop = nil, closedChan, func() bool { return false }
		case sendTrial:
			// Behind a trial it holds no slot; a change of trials, or the
			// turn's end, wakes it to run its checks again from the top.
			wake, done, stop = e.armTrialWait(t, id)
			e.releaseLocked(t, participant, id)
			e.mu.Unlock()
		case sendWaiting:
			// A cooldown holds it until it ends; the slot is given up.
			wake, done, stop = e.armWait(t, id, until.Sub(e.clock.Now()))
			e.releaseLocked(t, participant, id)
			e.mu.Unlock()
		default:
			// sendFinal and sendEnded: the failure stands; after sendEnded
			// it is not the attempt's own result.
			f.early = f.early || outcome == sendEnded
			e.mu.Unlock()
			return false
		}
	}
}

// closedChan is a channel that is already closed, for a wait with nothing to
// wait for.
var closedChan = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

// armTrialWait registers the channel the turn's end closes to wake a retry
// queued behind a trial, and the signal a change of trials closes. e.mu is
// held.
func (e *Engine) armTrialWait(t *openTurn, id string) (wake chan struct{}, done <-chan struct{}, stop func() bool) {
	wake = make(chan struct{})
	if t.waking == nil {
		t.waking = map[string]chan struct{}{}
	}
	t.waking[id] = wake
	return wake, e.trialSignal(), func() bool { return false }
}

// armWait starts the timer of a waiting attempt's wait of d and registers the
// channel the turn's end closes to wake it. e.mu is held.
func (e *Engine) armWait(t *openTurn, id string, d time.Duration) (wake chan struct{}, done <-chan struct{}, stop func() bool) {
	d = max(d, 0)
	fired := make(chan struct{})
	wake = make(chan struct{})
	stop = e.clock.AfterFunc(d, func() { close(fired) })
	if t.waking == nil {
		t.waking = map[string]chan struct{}{}
	}
	t.waking[id] = wake
	return wake, fired, stop
}

// failedIn opens the capacity hold a failure needs, in the Tx that records
// the attempt's output, and records the cooldown the result requires. It
// returns nil when no hold is needed.
func (e *Engine) failedIn(tx *journal.Tx, emit hub.Emit, participant, attemptID string, res transport.CompleteResult, f *failure) (*hold, error) {
	if f != nil && f.class != transport.FailureClassNone {
		if err := recordSendResult(tx, attemptID, f); err != nil {
			return nil, err
		}
	}
	if err := e.recordCooldownIn(tx, emit, attemptID, cooldownOf(res, f), nil); err != nil {
		return nil, err
	}
	if err := e.recordHealthIn(tx, emit, attemptID, res, f); err != nil {
		return nil, err
	}
	if f == nil || !f.hold {
		return nil, nil
	}
	return e.holdIn(tx, emit, attemptID, participant, e.clock.Now().UTC())
}

// recordSendResult records the result's class and server-stated wait on the
// attempt's latest dispatch row.
func recordSendResult(tx *journal.Tx, attemptID string, f *failure) error {
	row, err := tx.GetAttempt(attemptID)
	if err != nil || row == nil {
		return err
	}
	index := 0
	if row.RetryCount != nil {
		index = *row.RetryCount
	}
	if _, found, err := tx.GetDispatch(attemptID, index); err != nil || !found {
		return err
	}
	r := journal.SendResult{FailureClass: string(f.class)}
	switch f.serverWait.Kind {
	case transport.ServerWaitDuration:
		ms := f.serverWait.Millis
		r.ServerWaitMs = &ms
	case transport.ServerWaitUnbounded:
		r.ServerWaitUnbounded = true
	}
	return tx.RecordSendResult(attemptID, index, r)
}

// failedCommitted applies a committed failure to memory: the hold counts
// against its pool. e.mu is held.
func (e *Engine) failedCommitted(t *openTurn, participant string, f *failure, h *hold) {
	if h != nil {
		h.calling = e.calling[h.attemptID]
		e.holds[h.attemptID] = h
		e.armHold(h)
		if e.lastInflight(participant) {
			// Already announced by the completion Tx; syncParticipant must not repeat it.
			e.pstate[participant] = ParticipantUnknown
		}
	}
}

// markRunning records that turn t's dispatch to the participant has begun its
// attempt, whose phase is given. A retried attempt finds the record it kept;
// any other takes one of the turn's that has not begun an attempt. A failure
// state is no longer ended here: it is the state of the participant's health
// rows. e.mu is held.
func (e *Engine) markRunning(t *openTurn, participant, attemptID, phase string) {
	d := e.findDispatch(func(d *dispatch) bool { return d.attemptID == attemptID && !d.queued })
	if d == nil {
		d = e.findDispatch(func(d *dispatch) bool {
			return d.t == t && d.participant == participant && !d.queued && d.attemptID == ""
		})
	}
	if d == nil {
		d = e.addDispatch(t, participant, false, attemptID, phase)
	}
	d.running = true
	d.attemptID = attemptID
	d.phase = phase
}
