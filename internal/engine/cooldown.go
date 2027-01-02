package engine

import (
	"errors"
	"io"
	"math"
	"slices"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// causeUnrepresentableWait is the cause of the cooldown a wait that cannot be
// represented records (v10 section 3, "When one is recorded").
const causeUnrepresentableWait = "unrepresentable_wait"

// causeServerWait is the cause of the cooldown a result that is not
// throttled and fails in no class records for the wait it states.
const causeServerWait = "server_wait"

// cooldownTime is how a cooldown's not_before is written in an event.
const cooldownTime = time.RFC3339Nano

// statesCooldown reports whether the result requires a cooldown: a throttled
// one, or any other that carries a server-stated wait.
func (f *failure) statesCooldown() bool {
	return f != nil && (f.class == transport.FailureClassThrottled || f.serverWait.Kind != transport.ServerWaitAbsent)
}

// cooldownOf is what a result records a cooldown for: its failure, or, for a
// transport-ok result, the wait it states. It is nil for an ok result that
// states none.
func cooldownOf(res transport.CompleteResult, fail *failure) *failure {
	if fail != nil {
		return fail
	}
	if res.ServerWait.Kind == transport.ServerWaitAbsent {
		return nil
	}
	return &failure{serverWait: res.ServerWait}
}

// maxCooldownYear is the last year a cooldown's not_before can be written in
// the journal. A wait that ends later cannot be held, and records an
// unbounded cooldown: it is never replaced by a shorter one.
const maxCooldownYear = 9999

// cooldownUntil is the not_before of the cooldown a result observed at now
// requires: now plus the wait v10 section 2 computes for it, the server's
// wait or the backoff of retry n, and the jitter either way. It is never
// capped by max_server_wait, and a stated wait is kept exactly however long
// it is. unbounded is set for a wait that cannot be held. ok is false when
// the result states no wait and is not throttled. e.mu is held.
func (e *Engine) cooldownUntil(now time.Time, f *failure, n int) (notBefore time.Time, unbounded, ok bool) {
	var delay time.Duration
	switch {
	case f.serverWait.Kind == transport.ServerWaitUnbounded:
		return time.Time{}, true, true
	case f.serverWait.Kind == transport.ServerWaitDuration && f.serverWait.Millis >= 0:
		ms := f.serverWait.Millis
		if ms > maxJitteredMillis {
			// The wait and its jitter do not fit a time.Duration; they are
			// added in milliseconds.
			ms, ok = addJitterMillis(e.rand, ms)
			if !ok {
				return time.Time{}, true, true
			}
			notBefore = addMillis(now, ms)
			if notBefore.Year() > maxCooldownYear {
				return time.Time{}, true, true
			}
			return notBefore, false, true
		}
		delay = time.Duration(ms) * time.Millisecond
	case f.class == transport.FailureClassThrottled:
		_, _, base, maxDelay, _ := e.retryBounds()
		delay = backoff(base, maxDelay, n)
	default:
		return time.Time{}, false, false
	}
	return now.Add(delay + jitterOf(e.rand, delay).Truncate(time.Millisecond)), false, true
}

// maxJitteredMillis is the longest wait in milliseconds that, with its
// jitter of up to a quarter, still fits a time.Duration.
const maxJitteredMillis = int64(math.MaxInt64/time.Millisecond) / 5 * 4

// addJitterMillis is ms with its jitter added, in milliseconds. ok is false
// when the sum does not fit a signed 64-bit count.
func addJitterMillis(r io.Reader, ms int64) (int64, bool) {
	j := int64(float64(ms) * jitterFrac(r))
	if j < 0 || ms > math.MaxInt64-j {
		return 0, false
	}
	return ms + j, true
}

// addMillis is t plus ms milliseconds, for any non-negative ms, without the
// bound of a time.Duration.
func addMillis(t time.Time, ms int64) time.Time {
	return time.Unix(t.Unix()+ms/1000, int64(t.Nanosecond())+ms%1000*int64(time.Millisecond)).In(t.Location())
}

// scopeOf is the endpoint name and model a result of the attempt is held
// against: the referee's for a referee attempt, else the participant's.
// e.mu is held.
func (e *Engine) scopeOf(row *journal.AttemptRow) (endpoint, model string) {
	return e.scopeFor(row.Participant, row.Phase)
}

// scopeFor is scopeOf for an attempt not yet written. e.mu is held.
func (e *Engine) scopeFor(participant, phase string) (endpoint, model string) {
	p := e.participantConfig(participant)
	if phase == phaseReferee {
		if ref, _, ok := e.refereeOf(p.Endpoint); ok {
			return ref.RunEndpoint, ref.Model
		}
	}
	return p.Endpoint, p.Model
}

// recordCooldownIn records the cooldown a result requires, in the Tx that
// records the result, and emits cooldown when one is recorded or extended. A
// result that requires none, or whose endpoint is not in the roster, records
// nothing, and so does one whose cooldown the Tx that entered its retry wait
// already recorded. due, when not nil, is the end of the wait already
// computed for the result (the retry's). e.mu is held.
func (e *Engine) recordCooldownIn(tx *journal.Tx, emit hub.Emit, attemptID string, f *failure, due *time.Time) error {
	if !f.statesCooldown() || f.cooldownRecorded || e.roster == nil {
		return nil
	}
	row, err := tx.GetAttempt(attemptID)
	if err != nil || row == nil {
		return err
	}
	n := 1
	if row.RetryCount != nil {
		n = *row.RetryCount + 1
	}
	now := e.clock.Now().UTC()
	var unbounded bool
	var notBefore time.Time
	if due != nil {
		notBefore = *due
	} else {
		var ok bool
		if notBefore, unbounded, ok = e.cooldownUntil(now, f, n); !ok {
			return nil
		}
	}
	name, model := e.scopeOf(row)
	return e.recordCooldownFor(tx, emit, name, model, f, now, notBefore, unbounded)
}

// recordCooldownFor writes the cooldown of a result observed at now on the
// endpoint, for model, with the not_before and unboundedness already computed.
// e.mu is held.
func (e *Engine) recordCooldownFor(tx *journal.Tx, emit hub.Emit, name, model string, f *failure, now, notBefore time.Time, unbounded bool) error {
	ep, found := e.findEndpoint(name)
	if !found {
		return nil
	}
	c := journal.Cooldown{
		ScopeKey:   config.ScopeKey(ep),
		Identity:   config.DerivedIdentity(ep),
		Model:      journal.WholeScopeModel,
		NotBefore:  notBefore,
		Unbounded:  unbounded,
		Cause:      string(f.class),
		ObservedAt: now,
	}
	if f.class == transport.FailureClassNone {
		c.Cause = causeServerWait
	}
	if ep.RateLimitPerModel && model != "" {
		c.Model = model
	}
	if unbounded {
		c.NotBefore = time.Time{}
		c.Cause = causeUnrepresentableWait
	}
	changed, err := tx.RecordCooldownReport(c)
	if err != nil || !changed {
		return err
	}
	ev := wire.EvCooldown{ScopeKey: c.ScopeKey, Model: c.Model, Unbounded: unbounded, Cause: c.Cause}
	if !unbounded {
		s := c.NotBefore.Format(cooldownTime)
		ev.NotBefore = &s
	}
	return emit("", wire.EventKindCooldown, ev)
}

// findEndpoint is the roster's endpoint of that name.
func (e *Engine) findEndpoint(name string) (config.EndpointProfile, bool) {
	for _, ep := range e.roster.Endpoints {
		if ep.Name == name {
			return ep, true
		}
	}
	return config.EndpointProfile{}, false
}

// coolingUntil is the cooldown in force for a send to model on the endpoint:
// the latest not_before among the unexpired records that match its present
// scope key or derived identity, an unbounded one outlasting all. ok is false
// when nothing stops the send, or the endpoint is not in the roster. It is
// read in the Tx that precedes the send. e.mu is held.
func (e *Engine) coolingUntil(tx *journal.Tx, endpoint, model string) (journal.Cooldown, bool, error) {
	ep, found := e.findEndpoint(endpoint)
	if !found {
		return journal.Cooldown{}, false, nil
	}
	return tx.MatchCooldown(config.ScopeKey(ep), config.DerivedIdentity(ep), model, e.clock.Now().UTC())
}

// startCooldowns reads the cooldowns from the journal at start: those that
// stop an endpoint of the roster and those that match none. Expired records
// are dropped by the read.
func startCooldowns(tx *journal.Tx, roster *config.Roster, now time.Time) (matched, unmatched []wire.CooldownRecord, err error) {
	rows, err := tx.ListCooldowns(now)
	if err != nil {
		return nil, nil, err
	}
	keys, ids := map[string]bool{}, map[string]bool{}
	for _, ep := range roster.Endpoints {
		keys[config.ScopeKey(ep)] = true
		ids[config.DerivedIdentity(ep)] = true
	}
	for _, c := range rows {
		rec := wire.CooldownRecord{ScopeKey: c.ScopeKey, Identity: c.Identity, Model: c.Model, Unbounded: c.Unbounded, Cause: c.Cause}
		if !c.Unbounded {
			s := c.NotBefore.UTC().Format(cooldownTime)
			rec.NotBefore = &s
		}
		if keys[c.ScopeKey] || ids[c.Identity] {
			matched = append(matched, rec)
		} else {
			unmatched = append(unmatched, rec)
		}
	}
	return matched, unmatched, nil
}

// errScopeCooling refuses the begin of an attempt whose scope is cooling.
var errScopeCooling = errors.New("engine: the attempt's scope is cooling")

// errRateLimited is a send that cannot be made because the scope's cooldown
// is unbounded or outlasts the turn's deadline.
var errRateLimited = errors.New("engine: the attempt's scope is cooling past the deadline")

// statusRateLimited is the status of the turn's failure for a dispatch that
// errRateLimited refused.
const statusRateLimited = "rate_limited"

// refuseCooling is the cooldown check in the Tx that begins an attempt, run
// before anything else the Tx writes (v10 section 3, "What it stops"). It
// returns errScopeCooling while the cooldown in force for the participant's
// model on its endpoint has not passed, and a read failure as itself, so an
// unreadable cooldown never lets the send through. e.mu is held.
func (e *Engine) refuseCooling(tx *journal.Tx, participant string) error {
	if e.roster == nil {
		return nil
	}
	pc := e.participantConfig(participant)
	_, cooling, err := e.coolingUntil(tx, pc.Endpoint, pc.Model)
	if err != nil {
		return err
	}
	if cooling {
		return errScopeCooling
	}
	return nil
}

// requeueCooling puts a dispatch whose begin Tx refused it for a cooldown or
// for a trial another attempt owns
// back in its pool's queue, in its place in arrival order, with start to run it again, and gives
// back the slot it took without journaling anything for it. The queue passes
// it over until the cooldown ends and its timer wakes the queue. It reports
// false, doing nothing, for any other error. e.mu is held.
func (e *Engine) requeueCooling(t *openTurn, participant string, err error, start func()) bool {
	if !errors.Is(err, errScopeCooling) && !errors.Is(err, errTrialBusy) {
		return false
	}
	name := e.poolOf(participant)
	p := e.poolState(name)
	if p.running > 0 {
		p.running--
	}
	// The dispatch queues again with its own record, in its place in arrival
	// order.
	d := e.launched(t, participant)
	if d == nil {
		d = e.addDispatch(t, participant, true, "", "")
	}
	d.queued = true
	_ = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		return emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: participant, State: ParticipantQueued})
	})
	i := 0
	for i < len(p.queue) && p.queue[i].rec.seq < d.seq {
		i++
	}
	p.queue = slices.Insert(p.queue, i, &queuedDispatch{t: t, participant: participant, start: start, rec: d})
	e.armWake(name, p)
	return true
}
