package engine

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// healthCheckTimeout is the bound on one health check (v10 section 4,
// "Recovery").
const healthCheckTimeout = 10 * time.Second

// kickHealth wakes the health-check loop to look at the rows again. It never
// blocks.
func (e *Engine) kickHealth() {
	select {
	case e.healthWake <- struct{}{}:
	default:
	}
}

// checkable reports whether the engine checks a row at all: an operator's
// suspension and a throttled one are never checked.
func checkable(r journal.HealthRow) bool {
	return r.State == journal.HealthSuspended && r.Cause != causeOperator && r.Cause != causeThrottled
}

// checkDue is when the row is next checked, and whether it can be: a row that
// is under a cooldown waits for it, and one under an unbounded cooldown is
// looked at again after its own interval. A quota row is checked at the
// maximum interval only. e.mu is held.
func (e *Engine) checkDue(tx *journal.Tx, r journal.HealthRow) (time.Time, error) {
	due := r.NextCheck
	if r.Cause == causeQuota {
		if q := r.Since.Add(e.suspendMaxInterval()); due.Before(q) {
			due = q
		}
	}
	cd, cooling, err := e.coolingUntil(tx, r.EndpointName, wholeToEmpty(r.Model))
	if err != nil {
		return due, err
	}
	if cooling {
		if cd.Unbounded {
			due = e.clock.Now().Add(max(r.CheckInterval, e.suspendInterval()))
		} else if cd.NotBefore.After(due) {
			due = cd.NotBefore
		}
	}
	return due, nil
}

// nextHealthCheck is the row to check next and when. ok is false when no row
// needs a check. err is the journal's, when the rows could not be read. e.mu
// is held.
func (e *Engine) nextHealthCheck() (row journal.HealthRow, due time.Time, ok bool, err error) {
	err = e.tx(func(tx *journal.Tx, _ hub.Emit) error {
		rows, err := tx.ListUnhealthyRows()
		if err != nil {
			return err
		}
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].EndpointName != rows[j].EndpointName {
				return rows[i].EndpointName < rows[j].EndpointName
			}
			return rows[i].Model < rows[j].Model
		})
		for _, r := range rows {
			if !checkable(r) {
				continue
			}
			if _, found := e.findEndpoint(r.EndpointName); !found {
				continue
			}
			d, err := e.checkDue(tx, r)
			if err != nil {
				return err
			}
			if !ok || d.Before(due) {
				row, due, ok = r, d, true
			}
		}
		return nil
	})
	return
}

// healthAdapter is an adapter that reaches the endpoint. e.mu is held.
func (e *Engine) healthAdapter(endpoint string) transport.Adapter {
	for _, p := range e.roster.Participants {
		if p.Endpoint == endpoint && e.adapters[p.ID] != nil {
			return e.adapters[p.ID]
		}
	}
	return nil
}

// runHealthChecks is the one background loop of the engine: it checks the
// suspended rows one at a time, turn or no turn, through no pool slot, until
// the engine stops.
func (e *Engine) runHealthChecks() {
	for {
		e.mu.Lock()
		if e.stopping {
			e.mu.Unlock()
			return
		}
		row, due, ok, err := e.nextHealthCheck()
		if err != nil {
			// The rows could not be read: look again after one interval.
			row, due, ok = journal.HealthRow{}, e.clock.Now().Add(e.suspendInterval()), false
		}
		if !ok || err != nil || e.clock.Now().Before(due) {
			var timer <-chan struct{}
			stop := func() bool { return false }
			if ok || err != nil {
				c := make(chan struct{})
				timer = c
				stop = e.clock.AfterFunc(due.Sub(e.clock.Now()), func() { close(c) })
			}
			e.mu.Unlock()
			select {
			case <-e.healthWake:
			case <-timer:
			case <-e.stoppingCh:
			}
			stop()
			continue
		}
		e.checkRow(row)
		e.mu.Unlock()
	}
}

// checkRow sends one check for the row and applies its outcome. e.mu is held
// on entry and return, and released while the request is out.
func (e *Engine) checkRow(row journal.HealthRow) {
	adapter := e.healthAdapter(row.EndpointName)
	var res transport.ModelsCheck
	var err error
	if adapter != nil {
		ctx, cancel := context.WithTimeout(context.Background(), healthCheckTimeout)
		done := make(chan struct{})
		go func() {
			select {
			case <-e.stoppingCh:
				cancel()
			case <-done:
			}
		}()
		e.mu.Unlock()
		res, err = adapter.CheckModels(ctx)
		e.mu.Lock()
		close(done)
		cancel()
	}
	// A check in flight when the engine stops counts only if its response had
	// been received.
	if e.stopping && (err != nil || res.Status == 0) {
		return
	}
	_ = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		return e.applyCheck(tx, emit, row, adapter != nil, res, err)
	})
	e.settleTrials()
}

// noUsableRoute is a status that says the endpoint has no models route.
func noUsableRoute(status int) bool {
	return status == 404 || status == 405 || status == 501
}

// applyCheck records one check's response and applies its outcome to the row,
// in one Tx. sent is false when no adapter reaches the endpoint. e.mu is held.
func (e *Engine) applyCheck(tx *journal.Tx, emit hub.Emit, picked journal.HealthRow, sent bool, res transport.ModelsCheck, err error) error {
	now := e.clock.Now().UTC()
	if err != nil {
		res = transport.ModelsCheck{}
	}
	f := &failure{class: res.FailureClass, serverWait: res.ServerWait, httpStatus: res.Status}
	stated := f.statesCooldown()
	if stated {
		if nb, unbounded, ok := e.cooldownUntil(now, f, 1); ok {
			model := wholeToEmpty(picked.Model)
			if err := e.recordCooldownFor(tx, emit, picked.EndpointName, model, f, now, nb, unbounded); err != nil {
				return err
			}
		}
	}
	pass, noCheck := false, false
	switch {
	case !sent:
		noCheck = true
	case err != nil || stated:
	case noUsableRoute(res.Status):
		noCheck = true
	case !res.OK:
	case picked.Cause == causeModelUnavailable && picked.Model != journal.WholeEndpointModel:
		if !res.Listed {
			noCheck = true
		} else {
			pass = slices.Contains(res.Models, picked.Model)
		}
	default:
		pass = true
	}
	if err := emit("", wire.EventKindHealthCheck, wire.EvHealthCheck{
		EndpointName: picked.EndpointName, Model: picked.Model, OK: pass, Status: res.Status,
	}); err != nil {
		return err
	}
	row, err := tx.GetHealthRow(picked.EndpointName, picked.Model)
	if err != nil {
		return err
	}
	if row.State != journal.HealthSuspended || row.Generation != picked.Generation {
		return nil
	}
	if pass || noCheck {
		moved, err := tx.SetHealthState(row.EndpointName, row.Model, journal.HealthTrial, row.Cause, row.Since, row.CheckInterval, row.NextCheck)
		if err != nil {
			return err
		}
		e.trialPending = true
		if err := emitMemberHealth(emit, moved); err != nil {
			return err
		}
		return e.announceHealth(tx, emit, moved.EndpointName, wholeToEmpty(moved.Model))
	}
	interval := row.CheckInterval
	if interval <= 0 {
		interval = e.suspendInterval()
	}
	interval = min(interval*2, e.suspendMaxInterval())
	if row.Cause == causeQuota {
		interval = e.suspendMaxInterval()
	}
	if err := tx.SetHealthCheck(row.EndpointName, row.Model, interval, now.Add(interval)); err != nil {
		return err
	}
	row.CheckInterval, row.NextCheck = interval, now.Add(interval)
	return emitMemberHealth(emit, row)
}
