package engine

import (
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

// cooldownTime is how a cooldown's not_before is written in an event.
const cooldownTime = time.RFC3339Nano

// statesCooldown reports whether the result requires a cooldown: a throttled
// one, or any other that carries a server-stated wait.
func (f *failure) statesCooldown() bool {
	return f != nil && (f.class == transport.FailureClassThrottled || f.serverWait.Kind != transport.ServerWaitAbsent)
}

// cooldownDelay is the wait v10 section 2 computes for a result: the server's
// wait, or the backoff of retry n, and the jitter either way. It is never
// capped by max_server_wait. unbounded is set for a wait that cannot be held.
// ok is false when the result states no wait and is not throttled. e.mu is
// held.
func (e *Engine) cooldownDelay(f *failure, n int) (delay time.Duration, unbounded, ok bool) {
	switch {
	case f.serverWait.Kind == transport.ServerWaitUnbounded:
		return 0, true, true
	case f.serverWait.Kind == transport.ServerWaitDuration && f.serverWait.Millis >= 0:
		delay = time.Duration(f.serverWait.Millis) * time.Millisecond
	case f.class == transport.FailureClassThrottled:
		_, _, base, maxDelay, _ := e.retryBounds()
		delay = backoff(base, maxDelay, n)
	default:
		return 0, false, false
	}
	return delay + jitterOf(e.rand, delay).Truncate(time.Millisecond), false, true
}

// scopeOf is the endpoint name and model a result of the attempt is held
// against: the failure's own when it names them (a referee's), else the
// attempt's participant's.
func scopeOf(e *Engine, participant string, f *failure) (endpoint, model string) {
	if f.endpoint != "" {
		return f.endpoint, f.model
	}
	p := e.participantConfig(participant)
	return p.Endpoint, p.Model
}

// recordCooldownIn records the cooldown a result requires, in the Tx that
// records the result, and emits cooldown when one is recorded or extended. A
// result that requires none, or whose endpoint is not in the roster, records
// nothing. delay, when not nil, is the wait already computed for the result
// (the retry's). e.mu is held.
func (e *Engine) recordCooldownIn(tx *journal.Tx, emit hub.Emit, attemptID string, f *failure, delay *time.Duration) error {
	if !f.statesCooldown() || e.roster == nil {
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
	var unbounded bool
	var d time.Duration
	if delay != nil {
		d = *delay
	} else {
		var ok bool
		if d, unbounded, ok = e.cooldownDelay(f, n); !ok {
			return nil
		}
	}
	name, model := scopeOf(e, row.Participant, f)
	ep, found := e.findEndpoint(name)
	if !found {
		return nil
	}
	now := e.clock.Now().UTC()
	c := journal.Cooldown{
		ScopeKey:   config.ScopeKey(ep),
		Identity:   config.DerivedIdentity(ep),
		Model:      journal.WholeScopeModel,
		NotBefore:  now.Add(d),
		Unbounded:  unbounded,
		Cause:      string(f.class),
		ObservedAt: now,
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
