package engine_test

import (
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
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

// A retry waiting behind a trial that a real attempt owns is sent when that
// attempt's result restores the row: the production result path wakes it.
func TestARetryWakesWhenARealOwnerRestoresTheRow(t *testing.T) {
	// Both reviewers retry after a 500 and a one second backoff. r1 fails half
	// a second after r2, so r2's retry is due first and takes the trial.
	h := enginetest.New(t, reviewRoster("author", "r1", "r2"), map[string][]fake.Step{
		"author": {enginetest.Reply(authorText)},
		"r1":     {statusStep(500, "http_500", transport.FailureClassServerFault), approveStep()},
		"r2":     {statusStep(500, "http_500", transport.FailureClassServerFault), approveStep()},
	}, enginetest.WithRand(constReader(0)))
	releaseR1 := h.Hold("r1")
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"})
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	h.Clock.Advance(500 * time.Millisecond)
	releaseR1()
	awaitWaits(t, h, 2)
	setTrial(t, h, "local", "*", "", 0)
	release := h.Hold("r2")
	h.Clock.Advance(500 * time.Millisecond)
	waitFor(t, "r2's retry owns the trial", func() bool {
		return h.Engine.Inflight("r2") == 1 && healthRow(t, h, "local", "*").TrialOwner != ""
	})
	h.Clock.Advance(time.Second)
	time.Sleep(100 * time.Millisecond)
	if n := len(h.Adapters["r1"].Calls()); n != 1 {
		t.Fatalf("r1 calls = %d: its retry went through a trial another attempt owns", n)
	}
	release()
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	if n := len(h.Adapters["r1"].Calls()); n != 2 {
		t.Fatalf("r1 calls = %d, want 2", n)
	}
	if r := healthRow(t, h, "local", "*"); r.State != journal.HealthHealthy || r.TrialOwner != "" {
		t.Fatalf("endpoint row = %+v", r)
	}
}

// refereeTrial puts the referee's member row in trial with owner, then puts
// one web call to the referee from inside the author's tool step and returns
// the outcome and the harness.
func refereeTrial(t *testing.T, owner string, replies []fake.Step) (*enginetest.Harness, string, engine.RefereeOutcome, error) {
	t.Helper()
	var h *enginetest.Harness
	var out engine.RefereeOutcome
	var derr error
	var once sync.Once
	hook := func(turnID, attemptID, _ string) {
		once.Do(func() {
			r := &refereeRun{h: h}
			id := r.journalWeb(t, attemptID, 20, webCall{tools.NameWebFetch, "https://example.com/b"})
			out, derr = h.Engine.DispatchReferee(turnID, "author", id, tools.NameWebFetch, "https://example.com/b")
		})
	}
	script := append([]fake.Step{toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`))}, replies...)
	script = append(script, enginetest.Reply("final answer"))
	h = enginetest.New(t, refereeRoster(""), map[string][]fake.Step{"author": script},
		append(refereeOpts(), enginetest.WithBeforeToolEffect(hook))...)
	setTrial(t, h, "local", "refmodel", owner, 1)
	reply, err := h.Engine.Submit(toolReq("s1", "web", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	return h, reply.TurnID, out, derr
}

// A referee request to a row in trial owned by another attempt is not sent: it
// is denied with a cause of its own, not the capacity hold's, and the trial
// stays with its owner.
func TestARefereeBehindATrialIsNotSent(t *testing.T) {
	h, turnID, out, err := refereeTrial(t, "other-attempt", nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Allow || out.Cause != "trial_busy" {
		t.Fatalf("outcome = %+v", out)
	}
	if n := len(refereeAttempts(t, h, turnID)); n != 0 {
		t.Fatalf("%d referee attempts begun behind a trial", n)
	}
	if r := healthRow(t, h, "local", "refmodel"); r.State != journal.HealthTrial || r.TrialOwner != "other-attempt" {
		t.Fatalf("referee row = %+v", r)
	}
}

// A referee request that takes a free trial owns it with its attempt, and its
// result restores the row.
func TestARefereeTakingAFreeTrialRestoresTheRow(t *testing.T) {
	h, turnID, out, err := refereeTrial(t, "", []fake.Step{allowReply()})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Allow {
		t.Fatalf("outcome = %+v", out)
	}
	if n := len(refereeAttempts(t, h, turnID)); n != 1 {
		t.Fatalf("%d referee attempts", n)
	}
	if r := healthRow(t, h, "local", "refmodel"); r.State != journal.HealthHealthy || r.TrialOwner != "" || r.Streak != 0 {
		t.Fatalf("referee row = %+v", r)
	}
}

// A terminal delivery never waits: behind a trial another attempt owns it is
// recorded as not sent, with no request made.
func TestADeliveryBehindATrialIsRecordedNotSent(t *testing.T) {
	t.Cleanup(engine.EnableDelivery())
	h := enginetest.New(t, reviewRoster("author", "r1"), map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), ack()},
		"r1":     {approveStep(), ack()},
	})
	release := h.Hold("r1")
	turnID := submitReview(t, h, "s1")
	waitFor(t, "review in flight", func() bool { return h.Engine.Inflight("r1") == 1 })
	setTrial(t, h, "local", "llama3", "other-attempt", 0)
	release()
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
	got := waitDeliveries(t, h, turnID, 2)
	for _, a := range got {
		ts := ""
		if a.TransportStatus != nil {
			ts = *a.TransportStatus
		}
		if (a.Participant == "r1") != (ts == "not_sent:trial") {
			t.Fatalf("delivery to %s has transport status %q", a.Participant, ts)
		}
	}
	if n := len(deliveryCalls(h, "r1")); n != 0 {
		t.Fatalf("%d delivery requests sent behind a trial", n)
	}
	if n := len(deliveryCalls(h, "author")); n != 1 {
		t.Fatalf("author got %d delivery requests", n)
	}
	if r := healthRow(t, h, "local", "llama3"); r.State != journal.HealthTrial || r.TrialOwner != "other-attempt" {
		t.Fatalf("row = %+v", r)
	}
}

// A delivery the budget refuses is not sent, so it takes no trial: a free
// trial on its row is left with no owner.
func TestADeliveryRefusedByTheBudgetLeavesAFreeTrialUnowned(t *testing.T) {
	t.Cleanup(engine.EnableDelivery())
	spent := approveStep()
	spent.Usage = &transport.Usage{Prompt: 10_000_000, Completion: 1}
	h := enginetest.New(t, reviewRoster("author", "r1"), map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), ack()},
		"r1":     {spent, ack()},
	})
	release := h.Hold("r1")
	turnID := submitReview(t, h, "s1")
	waitFor(t, "review in flight", func() bool { return h.Engine.Inflight("r1") == 1 })
	setTrial(t, h, "local", "llama3", "", 0)
	release()
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
	for _, a := range waitDeliveries(t, h, turnID, 2) {
		if a.TransportStatus == nil || *a.TransportStatus != "not_sent:budget" {
			t.Fatalf("delivery = %+v", a)
		}
	}
	if n := len(deliveryCalls(h, "r1")); n != 0 {
		t.Fatalf("%d delivery requests sent", n)
	}
	if r := healthRow(t, h, "local", "llama3"); r.State != journal.HealthTrial || r.TrialOwner != "" {
		t.Fatalf("row after a refused delivery = %+v", r)
	}
}

// A terminal delivery that owns a trial and reaches its deadline gives the
// trial up, and a dispatch queued behind that trial in another pool is sent
// at once, while the delivery's adapter still has not returned after Cancel.
func TestADeliveryDeadlineWakesADispatchQueuedBehindItsTrial(t *testing.T) {
	t.Cleanup(engine.EnableDelivery())
	roster := restartRoster([]rpart{author(),
		{id: "r1", endpoint: "local2", model: "llama3", pool: "p"},
		{id: "r2", endpoint: "local2", model: "llama2", pool: "q"}},
		map[string]string{"p": "concurrency = 1\n", "q": "concurrency = 1\n"})
	// A delivery's reply is never parsed, so every step can approve.
	steps := []fake.Step{approveStep(), approveStep(), approveStep(), approveStep()}
	h := enginetest.New(t, roster, map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), ack(), enginetest.Reply(authorText), ack()},
		"r1":     steps,
		"r2":     steps,
	})
	releaseReview := h.Hold("r1")
	first := submitReview(t, h, "s1")
	waitFor(t, "r1's review in flight", func() bool { return h.Engine.Inflight("r1") == 1 && !h.HoldPending("r1") })
	waitFor(t, "r2's review done", func() bool { return len(h.Adapters["r2"].Calls()) == 1 && h.Engine.Inflight("r2") == 0 })
	// The deliveries to the reviewers are gated before their adapters, so
	// Cancel cannot end their Complete calls.
	releaseR1 := h.Hold("r1")
	releaseR2 := h.Hold("r2")
	setTrial(t, h, "local2", "*", "", 0)
	releaseReview()
	wantEnd(t, h, first, engine.StateApproved, "all_approved")
	waitFor(t, "a delivery owns the endpoint trial", func() bool {
		return healthRow(t, h, "local2", "*").TrialOwner != "" && h.Engine.Inflight("r1")+h.Engine.Inflight("r2") == 1
	})
	owner, other := "r1", "r2"
	if h.Engine.Inflight("r2") == 1 {
		owner, other = "r2", "r1"
	}

	second := submitReview(t, h, "s2")
	waitFor(t, "author done", func() bool { return len(h.Adapters["author"].Calls()) == 3 && h.Engine.Inflight("author") == 0 })
	time.Sleep(150 * time.Millisecond)
	if n := h.Engine.Inflight(other); n != 0 {
		t.Fatalf("%s inflight = %d: its review went through a trial a delivery owns", other, n)
	}

	h.Clock.Advance(61 * time.Second)
	waitFor(t, "the trial given up at the delivery's deadline", func() bool {
		return len(h.Adapters[owner].CancelCalls()) == 1
	})
	waitFor(t, other+"'s review sent", func() bool { return h.Engine.Inflight(other) == 1 })
	if r := healthRow(t, h, "local2", "*"); r.State != journal.HealthTrial || r.TrialOwner == "" {
		t.Fatalf("endpoint row = %+v: %s's review does not own the trial", r, other)
	}
	releaseR1()
	releaseR2()
	wantEnd(t, h, second, engine.StateApproved, "all_approved")
}
