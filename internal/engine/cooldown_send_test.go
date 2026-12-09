package engine_test

import (
	"sync"
	"sync/atomic"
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

// twoScopeReviewers is a roster whose reviewers r1 and r2 share the pool p of
// width 1 on endpoints of different scopes, so that a cooldown of one does not
// stop the other.
func twoScopeReviewers() string {
	return restartRoster([]rpart{author(),
		{id: "r1", endpoint: "local", model: "llama3", pool: "p"},
		{id: "r2", endpoint: "local2", model: "llama3", pool: "p"}},
		map[string]string{"p": "concurrency = 1\n"})
}

// extendCooldown records a cooldown on the endpoint local ending at at, as a
// result observed meanwhile would.
func extendCooldown(t *testing.T, h *enginetest.Harness, at time.Time) {
	t.Helper()
	const key = "origin:http://localhost:11434|cred:"
	err := h.Store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordCooldownReport(journal.Cooldown{
			ScopeKey: key, Identity: key, Model: journal.WholeScopeModel,
			NotBefore: at, Cause: "throttled", ObservedAt: h.Clock.Now().UTC(),
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// extendedRun throttles the author for 5 s and, when the wait ends and before
// the retry is sent, extends the cooldown by extra.
func extendedRun(t *testing.T, extra time.Duration) (*enginetest.Harness, string) {
	t.Helper()
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(5000), enginetest.Reply("fine")}},
		enginetest.WithRand(constReader(0)))
	var once sync.Once
	h.Engine.SetBeforeSendHook(func(string) {
		once.Do(func() { extendCooldown(t, h, h.Clock.Now().UTC().Add(extra)) })
	})
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	h.Clock.Advance(5 * time.Second)
	return h, reply.TurnID
}

// A cooldown extended during the wait to a time before both deadlines keeps
// the attempt waiting, emits attempt_wait again, uses no retry, and the retry
// is then sent.
func TestCooldownExtendedWithinDeadlinesKeepsTheAttemptWaiting(t *testing.T) {
	h, turnID := extendedRun(t, 3*time.Second)
	w := awaitWaits(t, h, 2)
	if w[1].N != 1 || w[1].DelayMs != 3000 || w[1].Class != w[0].Class {
		t.Fatalf("second attempt_wait = %+v after %+v", w[1], w[0])
	}
	a := attemptRow(t, h, turnID)
	if got := getAttempt(t, h, a.ID); got.State != "waiting" {
		t.Fatalf("attempt state %q, want waiting", got.State)
	}
	if n := authorCalls(h); n != 1 {
		t.Fatalf("calls = %d while cooling, want 1", n)
	}
	if h.Engine.Inflight("author") != 0 {
		t.Fatal("a cooling attempt holds a slot")
	}
	h.Clock.Advance(3 * time.Second)
	wantEnd(t, h, turnID, engine.StateSoloComplete, "solo_ok")
	if n := authorCalls(h); n != 2 {
		t.Fatalf("calls = %d, want 2", n)
	}
	if got := getAttempt(t, h, a.ID); got.RetryCount == nil || *got.RetryCount != 1 {
		t.Fatalf("retry_count = %v, want 1: the cooldown used no retry", got.RetryCount)
	}
}

// A cooldown extended past a deadline ends the attempt as a final failure of
// its class.
func TestCooldownExtendedPastADeadlineEndsTheAttempt(t *testing.T) {
	h, turnID := extendedRun(t, 400*time.Second) // past the attempt's 300 s
	wantEnd(t, h, turnID, engine.StateIncomplete, "author_failed:http_429")
	if n := authorCalls(h); n != 1 {
		t.Fatalf("calls = %d, want 1", n)
	}
	if n := len(waitEvents(h)); n != 1 {
		t.Fatalf("%d attempt_wait events, want 1", n)
	}
	// The turn ends before the attempt's slot is given back, in a later
	// critical section.
	waitFor(t, "slot given back", func() bool { return h.Engine.Inflight("author") == 0 })
}

// A queued dispatch to a cooling member does not stop the dispatch queued
// behind it, and is sent when the cooldown ends.
func TestQueueSkipsACoolingMember(t *testing.T) {
	roster := restartRoster([]rpart{author(),
		{id: "r1", endpoint: "local2", model: "llama3", pool: "p"},
		{id: "r2", endpoint: "local", model: "llama3", pool: "p"}},
		map[string]string{"p": "concurrency = 1\n"})
	h := enginetest.New(t, roster, approvers("r1", "r2"), enginetest.WithRand(constReader(0)))
	now := h.Clock.Now().UTC()
	err := h.Store.Tx(func(tx *journal.Tx) error {
		return tx.RecordCooldown(journal.Cooldown{
			ScopeKey: "origin:http://localhost:11435|cred:", Identity: "origin:http://localhost:11435|cred:",
			Model: journal.WholeScopeModel, NotBefore: now.Add(10 * time.Second), Cause: "throttled", ObservedAt: now,
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := h.Engine.CoolingUntil("local2", "llama3"); !ok {
		t.Fatal("local2 is not cooling")
	}
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "r2 sent past the cooling r1", func() bool { return len(h.Adapters["r2"].Calls()) == 1 })
	h.Clock.Advance(9 * time.Second)
	if n := len(h.Adapters["r1"].Calls()); n != 0 {
		t.Fatalf("r1 calls = %d before its cooldown ended", n)
	}
	h.Clock.Advance(time.Second)
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	if n := len(h.Adapters["r1"].Calls()); n != 1 {
		t.Fatalf("r1 calls = %d, want 1", n)
	}
}

// A delivery is not held by a cooldown of its scope: it is not sent, and it is
// recorded not_sent:rate_limited.
func TestDeliveryIsNotQueuedBehindACoolingScope(t *testing.T) {
	t.Cleanup(engine.EnableDelivery())
	roster := restartRoster([]rpart{author(), {id: "r1", endpoint: "local2", model: "llama3", pool: "p"}},
		map[string]string{"p": "concurrency = 1\n"})
	var h *enginetest.Harness
	cool := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		extendCooldown(t, h, h.Clock.Now().UTC().Add(time.Hour))
		return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
	})
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), ack()},
		"r1":     {cool, ack()},
	}
	h = enginetest.New(t, roster, scripts)
	turnID := submitReview(t, h, "s1")
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
	for _, a := range waitDeliveries(t, h, turnID, 2) {
		if (a.Participant == "author") != (a.TransportStatus != nil && *a.TransportStatus == "not_sent:rate_limited") {
			t.Fatalf("delivery to %s = %+v", a.Participant, a)
		}
	}
	if n := len(deliveryCalls(h, "author")); n != 0 {
		t.Fatalf("%d deliveries sent to a cooling author", n)
	}
}

// A repair is not sent before the cooldown in force for its scope has passed.
func TestRepairWaitsForTheCooldown(t *testing.T) {
	var h *enginetest.Harness
	malformed := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		extendCooldown(t, h, h.Clock.Now().UTC().Add(10*time.Second))
		return fake.VerdictProseApprove()
	})
	h = enginetest.New(t, enginetest.RosterTOML, reviewScriptsMultiple(malformed, approveStep()))
	turnID := submitReview(t, h, "s1")
	waitFor(t, "first reviewer attempt", func() bool { return len(h.Adapters["reviewer"].Calls()) == 1 })
	// The repair is queued, and its wake timer armed, in one critical section.
	waitParticipantState(t, h, "reviewer", engine.ParticipantQueued)
	settle(t, h)
	h.Clock.Advance(9 * time.Second)
	settle(t, h)
	if n := len(h.Adapters["reviewer"].Calls()); n != 1 {
		t.Fatalf("reviewer calls = %d while cooling, want 1", n)
	}
	h.Clock.Advance(time.Second)
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
	if n := len(h.Adapters["reviewer"].Calls()); n != 2 {
		t.Fatalf("reviewer calls = %d, want 2", n)
	}
}

// The continuation after a tool step is not sent before the cooldown the
// step's own result stated has passed.
func TestToolContinuationWaitsForTheCooldown(t *testing.T) {
	dir := workspaceDir(t)
	step := toolStepWith(call("c1", tools.NameListDir, `{"path":"."}`))
	step.ServerWait = transport.ServerWait{Kind: transport.ServerWaitDuration, Millis: 10_000}
	h := enginetest.New(t, toolRoster("3"), map[string][]fake.Step{"author": {step, enginetest.Reply("final answer")}},
		enginetest.WithRand(constReader(0)))
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "tool step sent", func() bool { return authorCalls(h) == 1 })
	// The step's cooldown is recorded when its result is accepted, relative to
	// the clock's now; the continuation is then queued and its wake timer
	// armed in one critical section. Wait for that before moving the clock.
	waitParticipantState(t, h, "author", engine.ParticipantQueued)
	settle(t, h)
	h.Clock.Advance(9 * time.Second)
	settle(t, h)
	if n := authorCalls(h); n != 1 {
		t.Fatalf("author calls = %d while cooling, want 1", n)
	}
	h.Clock.Advance(2 * time.Second)
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	if n := authorCalls(h); n != 2 {
		t.Fatalf("author calls = %d, want 2", n)
	}
}

// coolAtStart installs a hook that records a cooldown of whole for the
// endpoint local when the queue has decided the nth dispatch of participant
// may be sent, and before the Tx that begins it. corrupt, when set, makes the
// cooldown unreadable instead. It reports whether the hook has run.
func coolAtStart(t *testing.T, h *enginetest.Harness, participant string, nth int, whole time.Duration, corrupt bool) func() bool {
	t.Helper()
	var fired atomic.Bool
	starts := 0
	h.Engine.SetBeforeStartHook(func(p string) {
		if p != participant {
			return
		}
		if starts++; starts != nth {
			return
		}
		extendCooldown(t, h, h.Clock.Now().UTC().Add(whole))
		if corrupt {
			if _, err := h.DB.Conn().Exec(`UPDATE cooldowns SET not_before = 'unreadable'`); err != nil {
				t.Error(err)
			}
		}
		fired.Store(true)
	})
	return fired.Load
}

// A cooldown recorded after the queue decided a dispatch may be sent, and
// before the Tx that begins its attempt, stops the send: the check is in that
// Tx for every role. The dispatch queues again, holds no slot, and is sent
// when the cooldown ends.
func TestCooldownCheckedInTheTxThatBeginsTheAttempt(t *testing.T) {
	cases := []struct {
		name        string
		participant string
		nth         int
		run         func(t *testing.T) (*enginetest.Harness, func() string, func() int)
		state       string
		reason      string
	}{
		{"first send", "author", 1, func(t *testing.T) (*enginetest.Harness, func() string, func() int) {
			h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {enginetest.Reply("fine")}})
			return h, func() string {
				reply, err := h.Engine.Submit(soloReq("s1"))
				if err != nil {
					t.Fatal(err)
				}
				return reply.TurnID
			}, func() int { return authorCalls(h) }
		}, engine.StateSoloComplete, "solo_ok"},
		{"reviewer", "reviewer", 1, func(t *testing.T) (*enginetest.Harness, func() string, func() int) {
			h := enginetest.New(t, enginetest.RosterTOML, reviewScripts(approveStep()))
			return h, func() string { return submitReview(t, h, "s1") }, func() int { return len(h.Adapters["reviewer"].Calls()) }
		}, engine.StateApproved, "all_approved"},
		{"repair", "reviewer", 2, func(t *testing.T) (*enginetest.Harness, func() string, func() int) {
			h := enginetest.New(t, enginetest.RosterTOML, reviewScriptsMultiple(enginetest.Reply(fake.VerdictProseApprove()), approveStep()))
			return h, func() string { return submitReview(t, h, "s1") }, func() int { return len(h.Adapters["reviewer"].Calls()) }
		}, engine.StateApproved, "all_approved"},
		{"tool continuation", "author", 2, func(t *testing.T) (*enginetest.Harness, func() string, func() int) {
			dir := workspaceDir(t)
			step := toolStepWith(call("c1", tools.NameListDir, `{"path":"."}`))
			h := enginetest.New(t, toolRoster("3"), map[string][]fake.Step{"author": {step, enginetest.Reply("final answer")}},
				enginetest.WithRand(constReader(0)))
			return h, func() string {
				reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
				if err != nil {
					t.Fatal(err)
				}
				return reply.TurnID
			}, func() int { return authorCalls(h) }
		}, engine.StateSoloComplete, "solo_ok"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, submit, calls := tc.run(t)
			fired := coolAtStart(t, h, tc.participant, tc.nth, 10*time.Second, false)
			turnID := submit()
			waitFor(t, "the cooldown recorded at the start", fired)
			settle(t, h)
			h.Clock.Advance(9 * time.Second)
			settle(t, h)
			if n := calls(); n != tc.nth-1 {
				t.Fatalf("%s calls = %d while cooling, want %d", tc.participant, n, tc.nth-1)
			}
			if n := h.Engine.Inflight(tc.participant); n != 0 {
				t.Fatalf("a refused dispatch holds %d slots", n)
			}
			h.Clock.Advance(time.Second)
			wantEnd(t, h, turnID, tc.state, tc.reason)
			if n := calls(); n != tc.nth {
				t.Fatalf("%s calls = %d, want %d", tc.participant, n, tc.nth)
			}
		})
	}
}

// A cooldown that cannot be read in the Tx that begins the attempt does not
// let the send through: the dispatch ends and nothing is sent.
func TestUnreadableCooldownStopsTheSend(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {enginetest.Reply("fine")}})
	coolAtStart(t, h, "author", 1, 10*time.Second, true)
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "author_failed:error")
	if n := authorCalls(h); n != 0 {
		t.Fatalf("author calls = %d, want 0", n)
	}
}
