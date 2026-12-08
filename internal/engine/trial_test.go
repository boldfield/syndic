package engine_test

import (
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// setTrial puts a row in trial with the cause and streak of the suspension it
// is recovering from, and owner when given.
func setTrial(t *testing.T, h *enginetest.Harness, endpoint, model, owner string, streak int) {
	t.Helper()
	err := h.Store.Tx(func(tx *journal.Tx) error {
		now := h.Clock.Now().UTC()
		if _, err := tx.SetHealthState(endpoint, model, journal.HealthTrial, "server_error", now, 30*time.Second, now); err != nil {
			return err
		}
		if err := tx.SetHealthStreak(endpoint, model, streak); err != nil {
			return err
		}
		if owner == "" {
			return nil
		}
		return tx.SetHealthTrialOwner(endpoint, model, owner)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A transport-ok trial restores every row it owns, with streak 0, and the
// owner is cleared.
func TestATrialThatSucceedsRestoresEveryRowItOwns(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(enginetest.Reply("fine")))
	setTrial(t, h, "local", "llama2", "", 2)
	setTrial(t, h, "local", "*", "", 1)
	if got := healthStateOf(t, h, "author"); got != "trial" {
		t.Fatalf("participant of rows in trial shows %q", got)
	}
	release := h.Hold("author")
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "request in flight", func() bool { return h.Engine.Inflight("author") == 1 })
	id := attemptRow(t, h, reply.TurnID).ID
	for _, m := range []string{"llama2", "*"} {
		if r := healthRow(t, h, "local", m); r.State != journal.HealthTrial || r.TrialOwner != id || r.Cause != "server_error" {
			t.Fatalf("row %s during its trial = %+v", m, r)
		}
	}
	release()
	waitEnded(t, h, reply.TurnID)
	for _, m := range []string{"llama2", "*"} {
		if r := healthRow(t, h, "local", m); r.State != journal.HealthHealthy || r.Streak != 0 || r.TrialOwner != "" {
			t.Fatalf("row %s after a transport-ok trial = %+v", m, r)
		}
	}
}

// A trial answered 500 restores the endpoint row and suspends the member row
// with its interval doubled.
func TestATrialAnswered500SuspendsTheMemberRowOnly(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(500, "http_500", transport.FailureClassServerFault)))
	setTrial(t, h, "local", "llama2", "", 0)
	setTrial(t, h, "local", "*", "", 0)
	soloTurns(t, h, 1)
	m := healthRow(t, h, "local", "llama2")
	if m.State != journal.HealthSuspended || m.Cause != "server_error" || m.CheckInterval != time.Minute || m.TrialOwner != "" {
		t.Fatalf("member row = %+v", m)
	}
	if !m.NextCheck.Equal(m.Since.Add(time.Minute)) {
		t.Fatalf("next_check = %v, since = %v", m.NextCheck, m.Since)
	}
	if ep := healthRow(t, h, "local", "*"); ep.State != journal.HealthHealthy || ep.TrialOwner != "" {
		t.Fatalf("endpoint row = %+v", ep)
	}
}

// The doubled interval stops at suspend.check_max_interval.
func TestATrialFailureDoublesTheIntervalUpToItsMaximum(t *testing.T) {
	roster := noRetryRoster + "\n[suspend]\ncheck_max_interval = \"45s\"\n"
	h := enginetest.New(t, roster, authorScript(statusStep(500, "http_500", transport.FailureClassServerFault)))
	setTrial(t, h, "local", "llama2", "", 0)
	soloTurns(t, h, 1)
	if m := healthRow(t, h, "local", "llama2"); m.State != journal.HealthSuspended || m.CheckInterval != 45*time.Second {
		t.Fatalf("member row = %+v", m)
	}
}

// A trial that ends at a deadline, or is cancelled, leaves the row in trial
// with no owner.
func TestATrialThatEndsAtADeadlineLeavesTheRowInTrial(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(enginetest.Reply("fine")))
	setTrial(t, h, "local", "llama2", "", 1)
	release := h.Hold("author")
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "request in flight", func() bool { return h.Engine.Inflight("author") == 1 })
	if r := healthRow(t, h, "local", "llama2"); r.TrialOwner == "" {
		t.Fatal("the trial has no owner while its attempt is in flight")
	}
	h.Clock.Advance(time.Hour)
	waitEnded(t, h, reply.TurnID)
	release()
	waitFor(t, "slot given back", func() bool { return h.Engine.Inflight("author") == 0 })
	if r := healthRow(t, h, "local", "llama2"); r.State != journal.HealthTrial || r.TrialOwner != "" || r.Streak != 1 {
		t.Fatalf("row after a deadline = %+v", r)
	}
}

// An endpoint row in trial admits one attempt across its models; a second
// waits until the trial ends.
func TestAnEndpointTrialAdmitsOneAttemptAcrossModels(t *testing.T) {
	roster := restartRoster([]rpart{author(),
		{id: "r1", endpoint: "local2", model: "llama3", pool: "p"},
		{id: "r2", endpoint: "local2", model: "llama2", pool: "p"}},
		map[string]string{"p": "concurrency = 2\n"})
	h := enginetest.New(t, roster, approvers("r1", "r2"))
	setTrial(t, h, "local2", "*", "", 0)
	release := h.Hold("r1")
	releaseR2 := h.Hold("r2")
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "one reviewer in flight", func() bool { return h.Engine.Inflight("r1")+h.Engine.Inflight("r2") >= 1 })
	time.Sleep(100 * time.Millisecond)
	if n := h.Engine.Inflight("r1") + h.Engine.Inflight("r2"); n != 1 {
		t.Fatalf("%d attempts under one endpoint trial", n)
	}
	owner := healthRow(t, h, "local2", "*").TrialOwner
	if owner == "" {
		t.Fatal("endpoint trial has no owner")
	}
	release()
	releaseR2()
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	if r := healthRow(t, h, "local2", "*"); r.State != journal.HealthHealthy || r.TrialOwner != "" {
		t.Fatalf("endpoint row = %+v", r)
	}
}

// A retry whose row is in trial owned by another attempt stays queued; when
// that trial restores the row the retry is sent.
func TestARetryBehindATrialIsSentWhenTheRowIsRestored(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(5000), enginetest.Reply("fine")}},
		enginetest.WithRand(constReader(0)))
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	setTrial(t, h, "local", "llama2", "other-attempt", 0)
	h.Clock.Advance(6 * time.Second)
	time.Sleep(100 * time.Millisecond)
	if n := authorCalls(h); n != 1 {
		t.Fatalf("calls = %d: the retry went through a trial another attempt owns", n)
	}
	if h.Engine.Inflight("author") != 0 {
		t.Fatal("the retry holds a slot while it waits behind a trial")
	}
	err = h.Store.Tx(func(tx *journal.Tx) error {
		_, err := tx.SetHealthState("local", "llama2", journal.HealthHealthy, "", time.Time{}, 0, time.Time{})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	h.Engine.NotifyTrials()
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	if n := authorCalls(h); n != 2 {
		t.Fatalf("calls = %d, want 2", n)
	}
}

// When the trial it waits behind suspends the row, the retry ends as a final
// failure.
func TestARetryBehindATrialEndsWhenTheRowIsSuspended(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(5000), enginetest.Reply("fine")}},
		enginetest.WithRand(constReader(0)))
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	setTrial(t, h, "local", "llama2", "other-attempt", 0)
	h.Clock.Advance(6 * time.Second)
	time.Sleep(100 * time.Millisecond)
	suspendRow(t, h, "local", "llama2", "server_error")
	h.Engine.NotifyTrials()
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "author_failed:http_429")
	if n := authorCalls(h); n != 1 {
		t.Fatalf("calls = %d, want 1", n)
	}
}

// A throttled suspension moves to trial when the cooldown passes; under an
// unbounded cooldown it stays suspended.
func TestAThrottledSuspensionMovesToTrialWhenTheCooldownPasses(t *testing.T) {
	roster := noRetryRoster + "\n[suspend]\nafter = 1\n"
	h := enginetest.New(t, roster, authorScript(throttledAfter(2000)))
	soloTurns(t, h, 1)
	if r := healthRow(t, h, "local", "llama2"); r.State != journal.HealthSuspended || r.Cause != "throttled" {
		t.Fatalf("row = %+v", r)
	}
	h.Clock.Advance(3 * time.Second)
	waitFor(t, "row in trial", func() bool { return healthRow(t, h, "local", "llama2").State == journal.HealthTrial })
	r := healthRow(t, h, "local", "llama2")
	if r.Cause != "throttled" || r.TrialOwner != "" {
		t.Fatalf("row in trial = %+v", r)
	}
	if got := healthStateOf(t, h, "author"); got != "trial" {
		t.Fatalf("participant state = %q", got)
	}

	unbounded := httpStep(429)
	unbounded.ServerWait = transport.ServerWait{Kind: transport.ServerWaitUnbounded}
	h = enginetest.New(t, roster, authorScript(unbounded))
	soloTurns(t, h, 1)
	h.Clock.Advance(24 * time.Hour)
	time.Sleep(100 * time.Millisecond)
	if r := healthRow(t, h, "local", "llama2"); r.State != journal.HealthSuspended {
		t.Fatalf("row under an unbounded cooldown = %+v", r)
	}
}

// Suspension, streak and generation survive a restart; a trial owner does not;
// engine_started lists the rows that are not healthy.
func TestHealthRowsSurviveARestart(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, authorScript())
	setTrial(t, h, "local", "llama2", "gone-attempt", 2)
	suspendRow(t, h, "local", "llama3", "quota")
	before := healthRow(t, h, "local", "llama2")
	beforeSuspended := healthRow(t, h, "local", "llama3")
	restart(t, h, enginetest.RosterTOML, nil)
	after := healthRow(t, h, "local", "llama2")
	if after.State != journal.HealthTrial || after.Streak != 2 || after.Generation != before.Generation || after.Cause != "server_error" {
		t.Fatalf("trial row after restart = %+v, before %+v", after, before)
	}
	if after.TrialOwner != "" {
		t.Fatalf("trial_owner survived: %q", after.TrialOwner)
	}
	if s := healthRow(t, h, "local", "llama3"); s.State != journal.HealthSuspended || s.Generation != beforeSuspended.Generation {
		t.Fatalf("suspended row after restart = %+v", s)
	}
	ev := lastStarted(t, h)
	if len(ev.SuspendedRows) != 2 {
		t.Fatalf("suspended_rows = %+v", ev.SuspendedRows)
	}
	for _, r := range ev.SuspendedRows {
		if r.State == journal.HealthHealthy {
			t.Fatalf("a healthy row is listed: %+v", r)
		}
	}
}

// A trial that ends in a failure of class local leaves the row in trial with
// no owner.
func TestATrialEndingLocalLeavesTheRowInTrial(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(400, "http_400", transport.FailureClassLocal)))
	setTrial(t, h, "local", "llama2", "", 1)
	soloTurns(t, h, 1)
	if r := healthRow(t, h, "local", "llama2"); r.State != journal.HealthTrial || r.TrialOwner != "" || r.Streak != 1 {
		t.Fatalf("row after a local failure = %+v", r)
	}
}

// A trial whose attempt is cancelled leaves the row in trial with no owner.
func TestACancelledTrialLeavesTheRowInTrial(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(enginetest.Reply("fine")))
	setTrial(t, h, "local", "llama2", "", 1)
	release := h.Hold("author")
	defer release()
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "request in flight", func() bool { return h.Engine.Inflight("author") == 1 })
	waitFor(t, "trial owned", func() bool { return healthRow(t, h, "local", "llama2").TrialOwner != "" })
	if err := h.Engine.Cancel(reply.TurnID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "owner cleared", func() bool { return healthRow(t, h, "local", "llama2").TrialOwner == "" })
	if r := healthRow(t, h, "local", "llama2"); r.State != journal.HealthTrial || r.Streak != 1 {
		t.Fatalf("row after a cancel = %+v", r)
	}
}

// A dispatch needing a member row and an endpoint row, both in trial, with
// the member row owned by another attempt, waits and takes neither.
func TestADispatchNeedingBothTrialRowsWaitsWhenOneIsOwned(t *testing.T) {
	roster := restartRoster([]rpart{author(), {id: "r1", endpoint: "local2", model: "llama3", pool: "p"}},
		map[string]string{"p": "concurrency = 2\n"})
	h := enginetest.New(t, roster, approvers("r1"))
	setTrial(t, h, "local2", "llama3", "other-attempt", 0)
	setTrial(t, h, "local2", "*", "", 0)
	if _, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "author done", func() bool { return h.Engine.Inflight("author") == 0 && len(h.Adapters["author"].CancelCalls()) == 0 })
	time.Sleep(150 * time.Millisecond)
	if h.Engine.Inflight("r1") != 0 {
		t.Fatal("the dispatch holds a slot while a row it needs is owned")
	}
	if r := healthRow(t, h, "local2", "*"); r.TrialOwner != "" {
		t.Fatalf("the free row was taken: %+v", r)
	}
	if r := healthRow(t, h, "local2", "llama3"); r.TrialOwner != "other-attempt" {
		t.Fatalf("member row = %+v", r)
	}
}

// An endpoint row in trial admits one attempt across its pools.
func TestAnEndpointTrialAdmitsOneAttemptAcrossPools(t *testing.T) {
	roster := restartRoster([]rpart{author(),
		{id: "r1", endpoint: "local2", model: "llama3", pool: "p"},
		{id: "r2", endpoint: "local2", model: "llama2", pool: "q"}},
		map[string]string{"p": "concurrency = 1\n", "q": "concurrency = 1\n"})
	h := enginetest.New(t, roster, approvers("r1", "r2"))
	setTrial(t, h, "local2", "*", "", 0)
	release := h.Hold("r1")
	releaseR2 := h.Hold("r2")
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "one reviewer in flight", func() bool { return h.Engine.Inflight("r1")+h.Engine.Inflight("r2") >= 1 })
	time.Sleep(100 * time.Millisecond)
	if n := h.Engine.Inflight("r1") + h.Engine.Inflight("r2"); n != 1 {
		t.Fatalf("%d attempts under one endpoint trial across pools", n)
	}
	release()
	releaseR2()
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
}
