package engine_test

import (
	"context"
	"testing"
	"time"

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
		enginetest.WithModelsChecks(limited, okCheck()))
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
	// The check due in a minute waits for the cooldown (about five minutes).
	h.Clock.Advance(time.Minute)
	time.Sleep(50 * time.Millisecond)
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
