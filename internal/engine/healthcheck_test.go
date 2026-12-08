package engine_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

func checkCalls(h *enginetest.Harness) int {
	n := 0
	for _, a := range h.Adapters {
		n += a.ModelsCheckCalls()
	}
	return n
}

func okCheck(models ...string) fake.ModelsCheckStep {
	return fake.ModelsCheckStep{Result: transport.ModelsCheck{Status: 200, OK: true, Usable: true, Listed: models != nil, Models: models}}
}

func statusCheck(code int) fake.ModelsCheckStep {
	return fake.ModelsCheckStep{Result: transport.ModelsCheck{Status: code}}
}

// advanceWhenArmed waits until the engine waits on the clock for d, then advances it.
func advanceWhenArmed(t *testing.T, h *enginetest.Harness, d time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.Clock.WaitTimer(ctx, d); err != nil {
		t.Fatalf("no timer for %v: %v", d, err)
	}
	h.Clock.Advance(d)
}

func healthChecks(h *enginetest.Harness) []wire.EvHealthCheck {
	var out []wire.EvHealthCheck
	for _, ev := range h.Events() {
		if ev.Kind == wire.EventKindHealthCheck {
			out = append(out, *ev.Payload.(*wire.EvHealthCheck))
		}
	}
	return out
}

// A suspended row is checked at the interval, which doubles on failure; a
// passing check gives trial and changes no streak.
func TestAHealthCheckDoublesOnFailureAndAPassGivesTrial(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(401, "unauthorized", transport.FailureClassRejectedConfig)),
		enginetest.WithModelsChecks(statusCheck(500), okCheck()))
	soloTurns(t, h, 1)
	if r := healthRow(t, h, "local", "*"); r.State != journal.HealthSuspended {
		t.Fatalf("row = %+v", r)
	}
	advanceWhenArmed(t, h, 30*time.Second)
	waitFor(t, "first check", func() bool { return checkCalls(h) == 1 })
	waitFor(t, "interval doubled", func() bool { return healthRow(t, h, "local", "*").CheckInterval == time.Minute })
	r := healthRow(t, h, "local", "*")
	if r.State != journal.HealthSuspended || !r.NextCheck.Equal(h.Clock.Now().Add(time.Minute)) {
		t.Fatalf("row after a failed check = %+v", r)
	}
	advanceWhenArmed(t, h, time.Minute)
	waitFor(t, "trial", func() bool { return healthRow(t, h, "local", "*").State == journal.HealthTrial })
	if r := healthRow(t, h, "local", "*"); r.Streak != 0 || r.Cause != "unauthorized" {
		t.Fatalf("row after a passing check = %+v", r)
	}
	got := healthChecks(h)
	if len(got) != 2 || got[0].OK || got[0].Status != 500 || !got[1].OK || got[1].Status != 200 || got[0].EndpointName != "local" || got[0].Model != "*" {
		t.Fatalf("health_check events = %+v", got)
	}
}

// The interval stops at suspend.check_max_interval.
func TestAHealthCheckIntervalStopsAtItsMaximum(t *testing.T) {
	roster := noRetryRoster + "\n[suspend]\ncheck_max_interval = \"45s\"\n"
	h := enginetest.New(t, roster, authorScript(statusStep(401, "unauthorized", transport.FailureClassRejectedConfig)),
		enginetest.WithModelsChecks(statusCheck(500)))
	soloTurns(t, h, 1)
	advanceWhenArmed(t, h, 30*time.Second)
	waitFor(t, "interval", func() bool { return healthRow(t, h, "local", "*").CheckInterval == 45*time.Second })
}

// An endpoint whose /models answers 404 moves its rows to trial at
// next_check.
func TestAnEndpointWithoutAModelsRouteMovesToTrial(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(401, "unauthorized", transport.FailureClassRejectedConfig)),
		enginetest.WithModelsChecks(statusCheck(404)))
	soloTurns(t, h, 1)
	advanceWhenArmed(t, h, 30*time.Second)
	waitFor(t, "trial", func() bool { return healthRow(t, h, "local", "*").State == journal.HealthTrial })
}

// A model_unavailable member passes only when the list names its model, and
// has no usable check when the list cannot decide.
func TestAModelUnavailableCheckNeedsTheListToNameTheModel(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(404, "model_unavailable", transport.FailureClassRejectedConfig)),
		enginetest.WithModelsChecks(okCheck("other"), okCheck("llama2")))
	soloTurns(t, h, 1)
	advanceWhenArmed(t, h, 30*time.Second)
	waitFor(t, "failed check", func() bool { return healthRow(t, h, "local", "llama2").CheckInterval == time.Minute })
	if r := healthRow(t, h, "local", "llama2"); r.State != journal.HealthSuspended {
		t.Fatalf("row = %+v", r)
	}
	advanceWhenArmed(t, h, time.Minute)
	waitFor(t, "trial", func() bool { return healthRow(t, h, "local", "llama2").State == journal.HealthTrial })
}

func TestAModelUnavailableCheckWithAnUndecidingListMovesToTrial(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(404, "model_unavailable", transport.FailureClassRejectedConfig)),
		enginetest.WithModelsChecks(okCheck()))
	soloTurns(t, h, 1)
	advanceWhenArmed(t, h, 30*time.Second)
	waitFor(t, "trial", func() bool { return healthRow(t, h, "local", "llama2").State == journal.HealthTrial })
}

// A quota row is checked at the maximum interval only.
func TestAQuotaRowIsCheckedAtTheMaximumInterval(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(402, "http_402", transport.FailureClassQuota)),
		enginetest.WithModelsChecks(okCheck()))
	soloTurns(t, h, 1)
	if r := healthRow(t, h, "local", "*"); r.Cause != "quota" {
		t.Fatalf("row = %+v", r)
	}
	advanceWhenArmed(t, h, 10*time.Minute)
	waitFor(t, "trial", func() bool { return healthRow(t, h, "local", "*").State == journal.HealthTrial })
	if n := checkCalls(h); n != 1 {
		t.Fatalf("checks = %d", n)
	}
}

// A check answered 429 with a stated wait records a cooldown and fails, and
// the next check waits for the cooldown.
func TestAThrottledCheckRecordsACooldownAndFails(t *testing.T) {
	limited := fake.ModelsCheckStep{Result: transport.ModelsCheck{
		Status: 429, FailureClass: transport.FailureClassThrottled,
		ServerWait: transport.ServerWait{Kind: transport.ServerWaitDuration, Millis: 300000},
	}}
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(401, "unauthorized", transport.FailureClassRejectedConfig)),
		enginetest.WithModelsChecks(limited, okCheck()), enginetest.WithRand(constReader(0)))
	soloTurns(t, h, 1)
	advanceWhenArmed(t, h, 30*time.Second)
	waitFor(t, "failed check", func() bool { return healthRow(t, h, "local", "*").CheckInterval == time.Minute })
	cooled := false
	for _, ev := range h.Events() {
		cooled = cooled || ev.Kind == wire.EventKindCooldown
	}
	if !cooled {
		t.Fatal("no cooldown recorded")
	}
	// The check due in a minute waits for the cooldown (five minutes from the
	// failed check): the loop's timer is the cooldown's end.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.Clock.WaitTimer(ctx, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	h.Clock.Advance(time.Minute)
	if n := checkCalls(h); n != 1 {
		t.Fatalf("a check was sent under a cooldown: %d", n)
	}
	h.Clock.Advance(10 * time.Minute)
	waitFor(t, "check after cooldown", func() bool { return checkCalls(h) == 2 })
	waitFor(t, "trial", func() bool { return healthRow(t, h, "local", "*").State == journal.HealthTrial })
}

// No check starts after engine_stopping.
func TestNoHealthCheckStartsAfterStopping(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(401, "unauthorized", transport.FailureClassRejectedConfig)),
		enginetest.WithModelsChecks(okCheck()))
	soloTurns(t, h, 1)
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.Clock.Advance(time.Hour)
	time.Sleep(50 * time.Millisecond)
	if n := checkCalls(h); n != 0 {
		t.Fatalf("checks after stop = %d", n)
	}
}

// checkProbe wraps the fake adapters so a test can hold CheckModels, count the
// checks in flight, and see the context each received.
type checkProbe struct {
	mu       sync.Mutex
	adapters map[string]*fake.Adapter
	inflight int
	maxIn    int
	started  chan struct{}
	release  chan struct{}
	ctxs     []context.Context
}

func newCheckProbe() *checkProbe {
	return &checkProbe{adapters: map[string]*fake.Adapter{}, started: make(chan struct{}, 16), release: make(chan struct{}, 16)}
}

func (p *checkProbe) option(script map[string][]fake.Step) enginetest.Option {
	return enginetest.WithAdapters(func(part config.Participant, _ config.EndpointProfile) (transport.Adapter, string, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		fa := p.adapters[part.ID]
		if fa == nil {
			fa = fake.New(script[part.ID], fake.Options{DefaultReportedModel: enginetest.DefaultReportedModel})
			p.adapters[part.ID] = fa
		}
		return probedAdapter{Adapter: fa, p: p}, enginetest.AdapterVersion, nil
	})
}

type probedAdapter struct {
	transport.Adapter
	p *checkProbe
}

func (a probedAdapter) CheckModels(ctx context.Context) (transport.ModelsCheck, error) {
	p := a.p
	p.mu.Lock()
	p.inflight++
	p.maxIn = max(p.maxIn, p.inflight)
	p.ctxs = append(p.ctxs, ctx)
	p.mu.Unlock()
	p.started <- struct{}{}
	defer func() {
		p.mu.Lock()
		p.inflight--
		p.mu.Unlock()
	}()
	select {
	case <-p.release:
		return transport.ModelsCheck{Status: 200, OK: true, Usable: true, Listed: true, Models: []string{"llama2", "llama3"}}, nil
	case <-ctx.Done():
		return transport.ModelsCheck{}, ctx.Err()
	}
}

func (p *checkProbe) stats() (inflight, maxIn, calls int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inflight, p.maxIn, len(p.ctxs)
}

func waitStarted(t *testing.T, p *checkProbe) {
	t.Helper()
	select {
	case <-p.started:
	case <-time.After(10 * time.Second):
		t.Fatal("no check started")
	}
}

// seedRow journals a suspended row of the member the roster has, as another
// path of the engine would have.
func seedRow(t *testing.T, h *enginetest.Harness, model, cause string) {
	t.Helper()
	now := h.Clock.Now()
	err := h.Store.Tx(func(tx *journal.Tx) error {
		_, err := tx.SetHealthState("local", model, journal.HealthSuspended, cause, now, 30*time.Second, now.Add(30*time.Second))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Checks run one at a time for the whole engine, through no pool slot, and
// reserve nothing: the pool may be full and no hold is open while one is out.
func TestHealthChecksRunOneAtATimeThroughNoSlotAndReserveNothing(t *testing.T) {
	p := newCheckProbe()
	h := enginetest.New(t, noRetryRoster, nil, p.option(authorScript(statusStep(404, "model_unavailable", transport.FailureClassRejectedConfig))))
	soloTurns(t, h, 1)
	seedRow(t, h, "llama3", "model_unavailable")
	for range 64 {
		h.Engine.TakeSlot("author")
		h.Engine.TakeSlot("reviewer")
	}
	before, _ := h.Store.UnreleasedHolds()
	reservedBefore := reservations(t, h)
	advanceWhenArmed(t, h, 30*time.Second)
	waitStarted(t, p)
	// The first check is out; the second row is due too and must wait.
	if in, _, _ := p.stats(); in != 1 {
		t.Fatalf("in flight = %d", in)
	}
	if n := h.Engine.Inflight("author") + h.Engine.Inflight("reviewer"); n != 128 {
		t.Fatalf("a check changed the pool: %d slots held", n)
	}
	if holds, _ := h.Store.UnreleasedHolds(); len(holds) != len(before) {
		t.Fatalf("holds during a check = %d, before = %d", len(holds), len(before))
	}
	if got := reservations(t, h); got != reservedBefore {
		t.Fatalf("budget reservations during a check = %q, before = %q", got, reservedBefore)
	}
	select {
	case <-p.started:
		t.Fatal("a second check started while the first was out")
	case <-time.After(50 * time.Millisecond):
	}
	p.release <- struct{}{}
	waitStarted(t, p)
	p.release <- struct{}{}
	waitFor(t, "both rows to trial", func() bool {
		return healthRow(t, h, "local", "llama2").State == journal.HealthTrial && healthRow(t, h, "local", "llama3").State == journal.HealthTrial
	})
	if _, maxIn, calls := p.stats(); maxIn != 1 || calls != 2 {
		t.Fatalf("max in flight = %d, checks = %d", maxIn, calls)
	}
	if holds, _ := h.Store.UnreleasedHolds(); len(holds) != len(before) {
		t.Fatalf("holds after the checks = %d, before = %d", len(holds), len(before))
	}
	if got := reservations(t, h); got != reservedBefore {
		t.Fatalf("budget reservations after the checks = %q, before = %q", got, reservedBefore)
	}
}

// reservations summarises every budget reservation the journal holds: the
// dispatch rows and the tokens reserved on them.
func reservations(t *testing.T, h *enginetest.Harness) string {
	t.Helper()
	var n, tokens int64
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*), COALESCE(SUM(reserved_tokens), 0) FROM attempt_dispatches`).Scan(&n, &tokens); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%d dispatches, %d tokens", n, tokens)
}

// A check in flight when the engine stops is cancelled, Stop returns, and
// nothing is applied to the row.
func TestAHealthCheckInFlightIsCancelledByStop(t *testing.T) {
	p := newCheckProbe()
	h := enginetest.New(t, noRetryRoster, nil, p.option(authorScript(statusStep(401, "unauthorized", transport.FailureClassRejectedConfig))))
	soloTurns(t, h, 1)
	advanceWhenArmed(t, h, 30*time.Second)
	waitStarted(t, p)
	stopped := make(chan error, 1)
	go func() { stopped <- h.Engine.Stop(context.Background()) }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not return with a check in flight")
	}
	p.mu.Lock()
	ctx := p.ctxs[0]
	p.mu.Unlock()
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the check in flight was not cancelled")
	}
	waitFor(t, "check to return", func() bool { in, _, _ := p.stats(); return in == 0 })
	r := healthRow(t, h, "local", "*")
	if r.State != journal.HealthSuspended || r.CheckInterval != 30*time.Second {
		t.Fatalf("row after a cancelled check = %+v", r)
	}
	if got := healthChecks(h); len(got) != 0 {
		t.Fatalf("health_check events = %+v", got)
	}
}

// Cause operator and cause throttled are never checked.
func TestOperatorAndThrottledRowsAreNeverChecked(t *testing.T) {
	for _, cause := range []string{"operator", "throttled"} {
		t.Run(cause, func(t *testing.T) {
			h := enginetest.New(t, noRetryRoster, authorScript(statusStep(404, "model_unavailable", transport.FailureClassRejectedConfig)),
				enginetest.WithModelsChecks(statusCheck(500)))
			soloTurns(t, h, 1)
			seedRow(t, h, "llama3", cause)
			advanceWhenArmed(t, h, 30*time.Second)
			// The check of the llama2 row fails and re-arms; by then the loop
			// has passed over every other row.
			waitFor(t, "failed check", func() bool { return healthRow(t, h, "local", "llama2").CheckInterval == time.Minute })
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := h.Clock.WaitTimer(ctx, time.Minute); err != nil {
				t.Fatal(err)
			}
			if n := checkCalls(h); n != 1 {
				t.Fatalf("checks = %d, want 1 (the %s row is not checked)", n, cause)
			}
			if r := healthRow(t, h, "local", "llama3"); r.State != journal.HealthSuspended || r.CheckInterval != 30*time.Second {
				t.Fatalf("row = %+v", r)
			}
		})
	}
}
