package engine

import (
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// Health causes (v10 section 4, "Cause and what the client sees").
const (
	causeUnreachable      = "unreachable"
	causeThrottled        = "throttled"
	causeServerError      = "server_error"
	causeUncertain        = "uncertain"
	causeBadResponse      = "bad_response"
	causeQuota            = "quota"
	causeUnauthorized     = "unauthorized"
	causeModelUnavailable = "model_unavailable"
)

// effectKind is what a result does to one health row.
type effectKind int

const (
	effectNone effectKind = iota
	// effectSuccess: the row's streak resets.
	effectSuccess
	// effectFailure: the row's streak counts one more.
	effectFailure
	// effectSuspend: the row is suspended at once.
	effectSuspend
)

// healthEffect is a result's effect on one row, with the cause it gives a
// failure or a suspension.
type healthEffect struct {
	kind  effectKind
	cause string
}

// beginAttempt begins an attempt and records the generations of its two health
// rows on its first dispatch row. e.mu is held.
func (e *Engine) beginAttempt(tx *journal.Tx, p journal.AttemptParams) (string, error) {
	id, err := tx.BeginAttemptWith(p)
	if err != nil {
		return "", err
	}
	return id, e.recordSendGenerations(tx, id, 0)
}

// errTrialBusy refuses a send that needs a row in trial owned by another
// attempt.
var errTrialBusy = errors.New("engine: a trial the send needs is owned by another attempt")

// beginSend is beginAttempt for a send that waits for a trial: ownership of
// every row of the attempt that is in trial is taken in the same Tx, both rows
// or neither, or the Tx fails with errTrialBusy. e.mu is held.
func (e *Engine) beginSend(tx *journal.Tx, p journal.AttemptParams) (string, error) {
	id, err := e.beginAttempt(tx, p)
	if err != nil {
		return "", err
	}
	return id, e.takeTrials(tx, id, true)
}

// trialRows are the rows of the attempt's scope that are in trial, the
// endpoint row first. e.mu is held.
func (e *Engine) trialRows(tx *journal.Tx, attemptID string) ([]journal.HealthRow, error) {
	if e.roster == nil {
		return nil, nil
	}
	row, err := tx.GetAttempt(attemptID)
	if err != nil || row == nil {
		return nil, err
	}
	endpoint, model := e.scopeOf(row)
	if _, found := e.findEndpoint(endpoint); !found {
		return nil, nil
	}
	var out []journal.HealthRow
	for _, m := range []string{"", model} {
		r, err := tx.GetHealthRow(endpoint, m)
		if err != nil {
			return nil, err
		}
		if r.State == journal.HealthTrial {
			out = append(out, r)
		}
	}
	return out, nil
}

// takeTrials checks that every row of the attempt's scope that is in trial is
// free or the attempt's own, else returns errTrialBusy, and when take is set
// writes the attempt as owner of each free one. Nothing is written unless
// every row can be taken. e.mu is held.
func (e *Engine) takeTrials(tx *journal.Tx, attemptID string, take bool) error {
	rows, err := e.trialRows(tx, attemptID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.TrialOwner != "" && r.TrialOwner != attemptID {
			return errTrialBusy
		}
	}
	if !take {
		return nil
	}
	for _, r := range rows {
		if r.TrialOwner == attemptID {
			continue
		}
		if err := tx.SetHealthTrialOwner(r.EndpointName, r.Model, attemptID); err != nil {
			return err
		}
	}
	return nil
}

// releaseTrials clears the ownership the attempt holds, when its trial ends
// with a row untouched or the attempt ends without a result. e.mu is held.
func (e *Engine) releaseTrials(tx *journal.Tx, attemptID string) error {
	rows, err := tx.ListHealthRows()
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.State != journal.HealthTrial || r.TrialOwner != attemptID {
			continue
		}
		if err := tx.SetHealthTrialOwner(r.EndpointName, r.Model, ""); err != nil {
			return err
		}
		e.trialPending = true
	}
	return nil
}

// trialBusy reports whether a send for the participant needs a trial another
// attempt owns, so that a dispatch queued for it is passed over. An unreadable
// row reads as free: the begin Tx meets the failure. e.mu is held.
func (e *Engine) trialBusy(participant string) bool {
	if e.roster == nil {
		return false
	}
	pc := e.participantConfig(participant)
	if _, found := e.findEndpoint(pc.Endpoint); !found {
		return false
	}
	busy := false
	_ = e.tx(func(tx *journal.Tx, _ hub.Emit) error {
		for _, m := range []string{"", pc.Model} {
			r, err := tx.GetHealthRow(pc.Endpoint, m)
			if err != nil {
				return err
			}
			if r.State == journal.HealthTrial && r.TrialOwner != "" {
				busy = true
			}
		}
		return nil
	})
	return busy
}

// sendBlocked reports whether a send for the participant must wait: its scope
// is cooling or a trial it needs is owned. e.mu is held.
func (e *Engine) sendBlocked(participant string) bool {
	return e.coolingNow(participant) || e.trialBusy(participant)
}

// trialSignal is the channel closed when trials have changed. e.mu is held.
func (e *Engine) trialSignal() <-chan struct{} {
	if e.trialSig == nil {
		e.trialSig = make(chan struct{})
	}
	return e.trialSig
}

// settleTrials runs the checks of every queued dispatch again, and wakes
// every retry waiting behind a trial, once trials have changed. e.mu is held.
func (e *Engine) settleTrials() {
	if !e.trialPending {
		return
	}
	e.trialPending = false
	if e.trialSig != nil {
		close(e.trialSig)
		e.trialSig = nil
	}
	if e.roster == nil {
		return
	}
	names := make([]string, 0, len(e.pools))
	for name := range e.pools {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		e.kick(name)
	}
}

// startHealthRows clears every trial owner and returns the rows that are not
// healthy, as engine_started lists them.
func startHealthRows(tx *journal.Tx) ([]wire.EvMemberHealth, error) {
	if err := tx.ClearAllTrialOwners(); err != nil {
		return nil, err
	}
	rows, err := tx.ListUnhealthyRows()
	if err != nil {
		return nil, err
	}
	var out []wire.EvMemberHealth
	for _, r := range rows {
		out = append(out, memberHealthEvent(r))
	}
	return out, nil
}

// recordSendGenerations records, on the attempt's dispatch row, the present
// generation of the member row and of the endpoint row the send is governed
// by, creating either row when it does not exist. A roster-less engine or an
// attempt whose endpoint is unknown records none. e.mu is held.
func (e *Engine) recordSendGenerations(tx *journal.Tx, attemptID string, index int) error {
	if e.roster == nil {
		return nil
	}
	row, err := tx.GetAttempt(attemptID)
	if err != nil || row == nil {
		return err
	}
	endpoint, model := e.scopeOf(row)
	if endpoint == "" {
		return nil
	}
	member, err := tx.GetHealthRow(endpoint, model)
	if err != nil {
		return err
	}
	whole, err := tx.GetHealthRow(endpoint, "")
	if err != nil {
		return err
	}
	return tx.SetSendHealthGenerations(attemptID, index, member.Generation, whole.Generation)
}

// effectiveClass is the class a result is judged by: the adapter's, or for a
// result that carries none the one its transport status implies. Empty means
// the result is not a failure of the endpoint.
func effectiveClass(f *failure) transport.FailureClass {
	if f.class != transport.FailureClassNone {
		return f.class
	}
	ts := f.transportStatus
	switch {
	case strings.HasPrefix(ts, statusNotSentPrefix):
		return transport.FailureClassLocal
	case strings.HasPrefix(ts, statusAdapterErrPrefix):
		return transport.FailureClassUncertain
	}
	switch ts {
	case transport.TransportStatusUnreachable:
		return transport.FailureClassUnreachable
	case transport.TransportStatusUnauthorized, transport.TransportStatusModelUnavailable:
		return transport.FailureClassRejectedConfig
	case transport.TransportStatusReset, transport.TransportStatusTimeout:
		return transport.FailureClassUncertain
	case transport.TransportStatusMalformedBody:
		return transport.FailureClassBadResponse
	}
	return transport.FailureClassNone
}

// healthEffects is the table of v10 section 4, "Which row a result touches":
// what the result does to the endpoint row and to the member row.
func healthEffects(res transport.CompleteResult, f *failure) (endpoint, member healthEffect) {
	success := healthEffect{kind: effectSuccess}
	if f == nil {
		if res.TransportStatus == transport.TransportStatusCancelled {
			return
		}
		return success, success
	}
	switch class := effectiveClass(f); class {
	case transport.FailureClassUnreachable:
		endpoint = healthEffect{effectFailure, causeUnreachable}
	case transport.FailureClassQuota:
		endpoint = healthEffect{effectSuspend, causeQuota}
	case transport.FailureClassRejectedConfig:
		switch {
		case f.httpStatus == 403:
			endpoint, member = success, healthEffect{effectSuspend, causeUnauthorized}
		case f.httpStatus == 401 || (f.httpStatus == 0 && f.transportStatus == transport.TransportStatusUnauthorized):
			endpoint = healthEffect{effectSuspend, causeUnauthorized}
		default:
			endpoint, member = success, healthEffect{effectSuspend, causeModelUnavailable}
		}
	case transport.FailureClassRejectedRequest:
		return success, success
	case transport.FailureClassThrottled, transport.FailureClassServerFault,
		transport.FailureClassUncertain, transport.FailureClassBadResponse:
		member = healthEffect{effectFailure, map[transport.FailureClass]string{
			transport.FailureClassThrottled:   causeThrottled,
			transport.FailureClassServerFault: causeServerError,
			transport.FailureClassUncertain:   causeUncertain,
			transport.FailureClassBadResponse: causeBadResponse,
		}[class]}
		// Only an uncertain result may have no response behind it.
		if class != transport.FailureClassUncertain || f.httpStatus != 0 {
			endpoint = success
		}
	}
	return
}

// recordHealthIn applies the final result of an attempt to its member row and
// its endpoint row, in the Tx that records the result. A result applies to a
// row's state and streak only if it was sent under the row's present
// generation; any other is written to the row's last_result. An attempt that
// ended early without a result of its own counts for nothing. e.mu is held.
func (e *Engine) recordHealthIn(tx *journal.Tx, emit hub.Emit, attemptID string, res transport.CompleteResult, f *failure) error {
	if e.roster == nil {
		return nil
	}
	// An attempt that counts for nothing leaves the rows it owns untouched.
	if f != nil && (f.early || f.deadline) {
		return e.releaseTrials(tx, attemptID)
	}
	endpointEffect, memberEffect := healthEffects(res, f)
	if endpointEffect.kind == effectNone && memberEffect.kind == effectNone {
		return e.releaseTrials(tx, attemptID)
	}
	row, err := tx.GetAttempt(attemptID)
	if err != nil || row == nil {
		return err
	}
	index := 0
	if row.RetryCount != nil {
		index = *row.RetryCount
	}
	d, found, err := tx.GetDispatch(attemptID, index)
	if err != nil || !found {
		return err
	}
	endpoint, model := e.scopeOf(row)
	last := journal.LastResult{TransportStatus: res.TransportStatus, At: e.clock.Now().UTC()}
	if last.TransportStatus == "" {
		last.TransportStatus = transport.TransportStatusOK
	}
	if f != nil {
		last.Class, last.TransportStatus = string(effectiveClass(f)), f.transportStatus
	}
	for _, t := range []struct {
		model  string
		gen    *int64
		effect healthEffect
	}{
		{"", d.HealthGenerationEndpoint, endpointEffect},
		{model, d.HealthGenerationMember, memberEffect},
	} {
		if t.effect.kind == effectNone || t.gen == nil {
			continue
		}
		if err := e.applyHealth(tx, emit, attemptID, endpoint, t.model, *t.gen, t.effect, last); err != nil {
			return err
		}
	}
	// A row the result left untouched stays in trial with no owner.
	return e.releaseTrials(tx, attemptID)
}

// applyHealth applies one effect to one row sent under generation gen.
func (e *Engine) applyHealth(tx *journal.Tx, emit hub.Emit, attemptID, endpoint, model string, gen int64, eff healthEffect, last journal.LastResult) error {
	row, err := tx.GetHealthRow(endpoint, model)
	if err != nil {
		return err
	}
	if row.Generation != gen {
		return tx.SetHealthLastResult(endpoint, model, last)
	}
	if row.State == journal.HealthTrial {
		// Only the attempt that owns the trial judges it.
		if row.TrialOwner != attemptID {
			return nil
		}
		return e.judgeTrial(tx, emit, row, eff)
	}
	if row.State != journal.HealthHealthy {
		return nil
	}
	streak := row.Streak
	suspend := eff.kind == effectSuspend
	switch eff.kind {
	case effectSuccess:
		streak = 0
	case effectFailure:
		streak++
		suspend = streak >= e.suspendAfter()
	}
	if streak != row.Streak {
		if err := tx.SetHealthStreak(endpoint, model, streak); err != nil {
			return err
		}
		row.Streak = streak
	} else if !suspend {
		return nil
	}
	if suspend {
		e.suspensionPending = true
		e.throttlePending = e.throttlePending || eff.cause == causeThrottled
		now := e.clock.Now().UTC()
		interval := e.suspendInterval()
		if row, err = tx.SetHealthState(endpoint, model, journal.HealthSuspended, eff.cause, now, interval, now.Add(interval)); err != nil {
			return err
		}
		row.Streak = streak
	}
	if err := emitMemberHealth(emit, row); err != nil {
		return err
	}
	if !suspend {
		return nil
	}
	return e.announceHealth(tx, emit, endpoint, model)
}

// judgeTrial applies the final result of the attempt that owns a row's trial:
// a success restores the row with streak 0; a failure, or a result that
// suspends it at once, suspends it again with its check interval doubled up
// to suspend.check_max_interval. e.mu is held.
func (e *Engine) judgeTrial(tx *journal.Tx, emit hub.Emit, row journal.HealthRow, eff healthEffect) error {
	now := e.clock.Now().UTC()
	var err error
	if eff.kind == effectSuccess {
		if row, err = tx.SetHealthState(row.EndpointName, row.Model, journal.HealthHealthy, "", time.Time{}, 0, time.Time{}); err != nil {
			return err
		}
		if row.Streak != 0 {
			if err := tx.SetHealthStreak(row.EndpointName, row.Model, 0); err != nil {
				return err
			}
			row.Streak = 0
		}
	} else {
		interval := row.CheckInterval
		if interval <= 0 {
			interval = e.suspendInterval()
		}
		interval = min(interval*2, e.suspendMaxInterval())
		e.suspensionPending = true
		e.throttlePending = e.throttlePending || eff.cause == causeThrottled
		if row, err = tx.SetHealthState(row.EndpointName, row.Model, journal.HealthSuspended, eff.cause, now, interval, now.Add(interval)); err != nil {
			return err
		}
	}
	e.trialPending = true
	if err := emitMemberHealth(emit, row); err != nil {
		return err
	}
	return e.announceHealth(tx, emit, row.EndpointName, wholeToEmpty(row.Model))
}

// wholeToEmpty is the model argument announceHealth takes for a row: empty
// for the endpoint row.
func wholeToEmpty(model string) string {
	if model == journal.WholeEndpointModel {
		return ""
	}
	return model
}

// suspendMaxInterval is suspend.check_max_interval, with its default. e.mu is
// held.
func (e *Engine) suspendMaxInterval() time.Duration {
	if e.roster != nil && e.roster.Suspend.CheckMaxInterval != nil {
		return e.roster.Suspend.CheckMaxInterval.Duration
	}
	return 10 * time.Minute
}

// promoteThrottled moves every row suspended as throttled whose cooldown has
// passed to trial, with no check sent, and times the move of the rest. A row
// under an unbounded cooldown stays suspended until the cooldown is cleared.
// e.mu is held.
func (e *Engine) promoteThrottled() {
	e.throttlePending = false
	if e.roster == nil {
		return
	}
	var next time.Time
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		next = time.Time{}
		rows, err := tx.ListUnhealthyRows()
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.State != journal.HealthSuspended || r.Cause != causeThrottled {
				continue
			}
			if _, found := e.findEndpoint(r.EndpointName); !found {
				continue
			}
			cd, cooling, err := e.coolingUntil(tx, r.EndpointName, wholeToEmpty(r.Model))
			if err != nil {
				return err
			}
			if cooling {
				if !cd.Unbounded && (next.IsZero() || cd.NotBefore.Before(next)) {
					next = cd.NotBefore
				}
				continue
			}
			moved, err := tx.SetHealthState(r.EndpointName, r.Model, journal.HealthTrial, r.Cause, r.Since, r.CheckInterval, r.NextCheck)
			if err != nil {
				return err
			}
			if err := emitMemberHealth(emit, moved); err != nil {
				return err
			}
			if err := e.announceHealth(tx, emit, moved.EndpointName, wholeToEmpty(moved.Model)); err != nil {
				return err
			}
			e.trialPending = true
		}
		return nil
	})
	if e.stopThrottle != nil {
		e.stopThrottle()
		e.stopThrottle = nil
	}
	if err != nil || next.IsZero() {
		return
	}
	e.stopThrottle = e.clock.AfterFunc(max(next.Sub(e.clock.Now()), 0), func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.stopThrottle == nil {
			return
		}
		e.stopThrottle = nil
		e.promoteThrottled()
		e.settleTrials()
	})
}

// suspendAfter is suspend.after, with its default. e.mu is held.
func (e *Engine) suspendAfter() int {
	if e.roster != nil && e.roster.Suspend.After != nil {
		return *e.roster.Suspend.After
	}
	return 3
}

// suspendInterval is suspend.check_interval, with its default. e.mu is held.
func (e *Engine) suspendInterval() time.Duration {
	if e.roster != nil && e.roster.Suspend.CheckInterval != nil {
		return e.roster.Suspend.CheckInterval.Duration
	}
	return 30 * time.Second
}

// emitMemberHealth emits member_health for a row as it now stands.
func emitMemberHealth(emit hub.Emit, r journal.HealthRow) error {
	return emit("", wire.EventKindMemberHealth, memberHealthEvent(r))
}

// memberHealthEvent is the event body for a row as it now stands.
func memberHealthEvent(r journal.HealthRow) wire.EvMemberHealth {
	ev := wire.EvMemberHealth{
		EndpointName: r.EndpointName,
		Model:        r.Model,
		State:        r.State,
		Cause:        r.Cause,
		Streak:       r.Streak,
		Generation:   r.Generation,
	}
	if !r.Since.IsZero() {
		s := r.Since.UTC().Format(cooldownTime)
		ev.Since = &s
	}
	if !r.NextCheck.IsZero() {
		s := r.NextCheck.UTC().Format(cooldownTime)
		ev.NextCheck = &s
	}
	return ev
}

// causeOperator is the cause of an operator's suspension.
const causeOperator = "operator"

// healthCauseStates maps a row's cause to the participant state the client
// sees (v10 section 4, "Cause and what the client sees").
var healthCauseStates = map[string]string{
	causeUnreachable:      "unreachable",
	causeThrottled:        "rate_limited",
	causeServerError:      "server_error",
	causeUncertain:        ParticipantUnknown,
	causeBadResponse:      "bad_response",
	causeQuota:            "quota",
	causeUnauthorized:     "unauthorized",
	causeModelUnavailable: "model_unavailable",
	causeOperator:         "suspended",
}

// participantRateLimited and participantTrial are the states a cooldown and a
// row that admits only a trial show.
const (
	participantRateLimited = "rate_limited"
	participantTrial       = "trial"
)

// errMemberSuspended refuses a send to a member whose member row or endpoint
// row is suspended.
var errMemberSuspended = errors.New("engine: the member is suspended")

// statusSuspended is the status of the turn's failure for a dispatch the
// suspension check refused.
const statusSuspended = "suspended"

// failStatus is the <status> of the failure of a dispatch that could not
// begin: suspended when the member is, else error.
func failStatus(err error) string {
	if errors.Is(err, errMemberSuspended) {
		return statusSuspended
	}
	if errors.Is(err, errRateLimited) {
		return statusRateLimited
	}
	return "error"
}

// suspendedRow is the row that stops a send to model on the endpoint: the
// endpoint row first, then the member row. ok is false when neither is
// suspended. e.mu is held.
func (e *Engine) suspendedRow(tx *journal.Tx, endpoint, model string) (journal.HealthRow, bool, error) {
	if e.roster == nil {
		return journal.HealthRow{}, false, nil
	}
	if _, found := e.findEndpoint(endpoint); !found {
		return journal.HealthRow{}, false, nil
	}
	for _, m := range []string{"", model} {
		row, err := tx.GetHealthRow(endpoint, m)
		if err != nil {
			return journal.HealthRow{}, false, err
		}
		if row.State == journal.HealthSuspended {
			return row, true, nil
		}
	}
	return journal.HealthRow{}, false, nil
}

// refuseSuspended is the suspension check in the Tx that begins an attempt:
// errMemberSuspended while the participant's member row or endpoint row is
// suspended. A read failure is returned as itself, so an unreadable row never
// lets the send through. e.mu is held.
func (e *Engine) refuseSuspended(tx *journal.Tx, participant string) error {
	if e.roster == nil {
		return nil
	}
	pc := e.participantConfig(participant)
	_, suspended, err := e.suspendedRow(tx, pc.Endpoint, pc.Model)
	if err != nil {
		return err
	}
	if suspended {
		return errMemberSuspended
	}
	return nil
}

// refuseSend runs the checks that precede the begin of an attempt, in order:
// the member is not suspended, then its scope is not cooling. e.mu is held.
func (e *Engine) refuseSend(tx *journal.Tx, participant string) error {
	if err := e.refuseSuspended(tx, participant); err != nil {
		return err
	}
	return e.refuseCooling(tx, participant)
}

// checkSuspended is the third check before a retry is sent: its member and
// its endpoint are not suspended. Otherwise the attempt ends with status
// error and its last transport status, a final failure of its own last class.
func (e *Engine) checkSuspended(c *presend, tx *journal.Tx, _ hub.Emit) (bool, error) {
	if err := e.refuseSuspended(tx, c.participant); err != nil {
		if !errors.Is(err, errMemberSuspended) {
			return false, err
		}
		// The failure stands as the attempt's final one: it is accepted as
		// a result, which needs the attempt in flight. An attempt that was
		// waiting had no result of its own, so it counts for nothing.
		row, err := tx.GetAttempt(c.req.Envelope.AttemptID)
		if err != nil {
			return false, err
		}
		if row != nil && row.State == journal.AttemptWaiting && c.f != nil {
			c.f.early = true
		}
		if err := tx.MarkAttemptInFlight(c.req.Envelope.AttemptID); err != nil {
			return false, err
		}
		c.outcome = sendFinal
		return true, nil
	}
	return false, nil
}

// healthState is the participant state its health rows show: that of the
// endpoint row when it is not healthy, else of the member row's. A row in
// trial shows trial. A healthy participant under a cooldown is rate_limited.
// It is empty when nothing applies. e.mu is held.
func (e *Engine) healthState(participant string) string {
	state := ""
	_ = e.tx(func(tx *journal.Tx, _ hub.Emit) error {
		var err error
		state, err = e.healthStateIn(tx, participant)
		return err
	})
	return state
}

// healthStateIn is healthState read in tx. e.mu is held.
func (e *Engine) healthStateIn(tx *journal.Tx, participant string) (string, error) {
	if e.roster == nil {
		return "", nil
	}
	pc := e.participantConfig(participant)
	return e.healthStateFor(tx, pc.Endpoint, pc.Model)
}

// healthStateFor is the participant-facing health state of a model on an
// endpoint, as healthStateIn reports it for a participant. e.mu is held.
func (e *Engine) healthStateFor(tx *journal.Tx, endpoint, model string) (string, error) {
	if _, found := e.findEndpoint(endpoint); !found {
		return "", nil
	}
	for _, m := range []string{"", model} {
		row, err := tx.GetHealthRow(endpoint, m)
		if err != nil {
			return "", err
		}
		switch row.State {
		case journal.HealthSuspended:
			if s := healthCauseStates[row.Cause]; s != "" {
				return s, nil
			}
			return ParticipantUnknown, nil
		case journal.HealthTrial:
			return participantTrial, nil
		}
	}
	_, cooling, err := e.coolingUntil(tx, endpoint, model)
	if err != nil || !cooling {
		return "", err
	}
	return participantRateLimited, nil
}

// restState is the state a participant announces once its last attempt has
// ended: unknown while the attempt holds capacity, else what its health rows
// show, else idle. The per-attempt failure state is not announced; the rows
// are the source. e.mu is held.
func (e *Engine) restState(tx *journal.Tx, participant string, f *failure) (string, error) {
	if f != nil && f.hold {
		return ParticipantUnknown, nil
	}
	state, err := e.healthStateIn(tx, participant)
	if err != nil || state == "" {
		return ParticipantIdle, err
	}
	return state, nil
}

// announceHealth emits participant_state, as the rows now show it, for every
// settled participant a row covers: the endpoint's when model is empty, else
// the member's. A participant that is running, queued, cancelling, held or
// unprobed is announced by its own path. e.mu is held.
func (e *Engine) announceHealth(tx *journal.Tx, emit hub.Emit, endpoint, model string) error {
	if e.roster == nil {
		return nil
	}
	for _, p := range e.roster.Participants {
		if p.Endpoint != endpoint || (model != "" && p.Model != model) {
			continue
		}
		if !e.built.Participants[p.ID].Usable || e.running[p.ID] || e.queued[p.ID] || e.specialState(p.ID) != "" {
			continue
		}
		state, err := e.restState(tx, p.ID, nil)
		if err != nil {
			return err
		}
		if err := emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: p.ID, State: state}); err != nil {
			return err
		}
	}
	return nil
}

// scopeSuspended reports whether a send to the participant is stopped by a
// suspended row. An unreadable row reads as not suspended: the checks in the
// Tx that precedes the send meet the failure. e.mu is held.
func (e *Engine) scopeSuspended(participant string) bool {
	if e.roster == nil {
		return false
	}
	pc := e.participantConfig(participant)
	suspended := false
	_ = e.tx(func(tx *journal.Tx, _ hub.Emit) error {
		_, ok, err := e.suspendedRow(tx, pc.Endpoint, pc.Model)
		suspended = ok
		return err
	})
	return suspended
}

// settleHealth runs what a change of health rows leaves to do: it ends what a
// suspension stopped, times the move to trial of a row suspended as
// throttled, and runs the checks again for what a trial blocked. e.mu is held.
func (e *Engine) settleHealth() {
	e.kickHealth()
	e.flushSuspended()
	if e.throttlePending {
		e.promoteThrottled()
	}
	e.settleTrials()
}

// flushSuspended ends what a suspension stopped. Every queued dispatch for a
// member that has become suspended leaves the queue, its participant announced
// at the state its rows show, and runs its begin, which the suspension check
// refuses, so it fails through its role's own failure path; a retry queued for
// a slot is granted one, and its checks end it. Every attempt waiting for such
// a member wakes at once. A request in flight is not cancelled. e.mu is held.
func (e *Engine) flushSuspended() {
	if !e.suspensionPending {
		return
	}
	e.suspensionPending = false
	if e.roster == nil {
		return
	}
	for _, t := range e.turns {
		ids := make([]string, 0, len(t.waking))
		for id := range t.waking {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			var participant string
			_ = e.tx(func(tx *journal.Tx, _ hub.Emit) error {
				row, err := tx.GetAttempt(id)
				if err != nil || row == nil {
					return err
				}
				participant = row.Participant
				return nil
			})
			if participant == "" || !e.scopeSuspended(participant) {
				continue
			}
			close(t.waking[id])
			delete(t.waking, id)
		}
	}
	names := make([]string, 0, len(e.pools))
	for name := range e.pools {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		p := e.pools[name]
		var stopped []*queuedDispatch
		kept := p.queue[:0:0]
		for _, q := range p.queue {
			if e.isOpen(q.t) && !q.t.delivering && e.scopeSuspended(q.participant) {
				stopped = append(stopped, q)
				continue
			}
			kept = append(kept, q)
		}
		p.queue = kept
		for _, q := range stopped {
			delete(e.queued, q.participant)
			// The refused begin never runs the participant, so no release
			// announces it: it rests here at what its rows now show.
			_ = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
				state := e.specialState(q.participant)
				if state == "" {
					var err error
					if state, err = e.restState(tx, q.participant, nil); err != nil {
						return err
					}
				}
				return emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: q.participant, State: state})
			})
			e.launch(p, q.participant, q.start)
		}
	}
}
