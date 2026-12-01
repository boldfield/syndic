package engine_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// heldPoolRoster is the referee roster with the default pool of two slots.
func heldPoolRoster() string {
	return refereeRoster("\n[pools.default]\nconcurrency = 2\n")
}

func timedOutStep() fake.Step {
	return fake.Step{Kind: fake.StepKindReply, Status: transport.StatusInterrupted, TransportStatus: transport.TransportStatusTimeout}
}

// heldResult is what a referee request put to a pool with some holds came to.
type heldResult struct {
	allow bool
	cause string
	// sent is how many referee requests were sent for the call after the
	// holds' own, and verdict and recorded the decision journaled for it.
	sent     int
	verdict  string
	recorded string
}

// heldKind runs holds timed-out referee decisions of the caller's pool, then
// one more call, and reports the last.
type heldKind struct {
	name string
	run  func(t *testing.T, holds int) heldResult
}

func lastEvent(t *testing.T, h *enginetest.Harness, n int) (verdict, cause string) {
	t.Helper()
	evs := refereeEvents(t, h)
	if len(evs) != n {
		t.Fatalf("%d decision events, want %d", len(evs), n)
	}
	return evs[n-1]["verdict"], evs[n-1]["cause"]
}

func heldKinds() []heldKind {
	steps := func(holds int) []fake.Step {
		var s []fake.Step
		for i := 0; i < holds; i++ {
			s = append(s, timedOutStep())
		}
		return append(s, allowReply())
	}
	return []heldKind{
		{"web_fetch", func(t *testing.T, holds int) heldResult {
			var calls []webCall
			for i := 0; i <= holds; i++ {
				calls = append(calls, webCall{tools.NameWebFetch, fmt.Sprintf("https://example.com/%d", i)})
			}
			run := runReferee(t, heldPoolRoster(), refereeOpts(), steps(holds), nil, calls)
			waitFor(t, "every decision", func() bool { return run.done(holds + 1) })
			out := run.outs[holds]
			if run.errs[holds] != nil {
				t.Fatal(run.errs[holds])
			}
			verdict, cause := lastEvent(t, run.h, holds+1)
			return heldResult{out.Allow, out.Cause, len(refereeAttempts(t, run.h, run.turn)) - holds, verdict, cause}
		}},
		{"bash", func(t *testing.T, holds int) heldResult {
			var commands []string
			for i := 0; i <= holds; i++ {
				commands = append(commands, fmt.Sprintf("cat a.txt #%d", i))
			}
			replies := steps(holds)
			replies[holds] = enginetest.Reply(commandAllow)
			run := runCommand(t, heldPoolRoster(), refereeOpts(), replies, nil, commands...)
			waitFor(t, "every decision", func() bool { return run.done(holds + 1) })
			out := run.outs[holds]
			if run.errs[holds] != nil {
				t.Fatal(run.errs[holds])
			}
			waitFor(t, "the decision records", func() bool { return len(run.decisions(t)) == holds+1 })
			d := run.decisions(t)[holds]
			return heldResult{out.Allow, out.Cause, len(refereeAttempts(t, run.h, run.turn)) - holds, d.Decision, d.Cause}
		}},
		{"mcp read", func(t *testing.T, holds int) heldResult {
			var specs []string
			for i := 0; i <= holds; i++ {
				specs = append(specs, fmt.Sprintf(`mcp_0_alpha|{"q":"%d"}`, i))
			}
			ch := mcpCallHarness{referee: steps(holds)}
			ch.scripts = mcpAuthorCalls(ch.referee, specs...)
			ch.roster = "\n[pools.default]\nconcurrency = 2\n" + mcpCallRoster
			h, seam := ch.start(t)
			turn := mcpSubmit(t, h, "s1")
			waitFor(t, "every decision", func() bool { return len(refereeEvents(t, h)) == holds+1 })
			verdict, cause := lastEvent(t, h, holds+1)
			sent := len(refereeAttempts(t, h, turn)) - holds
			// A call is sent, once, exactly when the referee allowed it.
			waitFor(t, "the call's outcome", func() bool {
				calls := toolCalls(t, h, turn)
				return len(calls) == holds+1 && calls[holds].Result != nil
			})
			allowed := verdict == "allow"
			if got := seam.sent(); (got == 1) != allowed || got > 1 {
				t.Fatalf("%d MCP calls sent for verdict %s", got, verdict)
			}
			_ = h.Engine.Cancel(turn)
			return heldResult{allowed, cause, sent, verdict, cause}
		}},
	}
}

// With a pool of two slots, one hold whose request has returned leaves a
// slot: the referee's request is sent and its allow authorises the call. Two
// holds leave none: the call is denied for held capacity and nothing is sent.
func TestRefereeHeldCapacityOnlyWhenHoldsFillPool(t *testing.T) {
	for _, k := range heldKinds() {
		t.Run(k.name+"/one hold", func(t *testing.T) {
			r := k.run(t, 1)
			if !r.allow || r.sent != 1 || r.verdict != "allow" {
				t.Fatalf("result %+v: one hold of two must not refuse the request", r)
			}
		})
		t.Run(k.name+"/two holds", func(t *testing.T) {
			r := k.run(t, 2)
			if r.allow || r.sent != 0 || r.verdict != "deny" {
				t.Fatalf("result %+v: two holds fill a pool of two", r)
			}
			if k.name != "bash" && (r.cause != "pool_held" || r.recorded != "pool_held") {
				t.Fatalf("result %+v: want the cause pool_held", r)
			}
			if k.name == "bash" && (r.cause != "pool_held" || r.recorded != journal.RefereeCauseAdapterError) {
				t.Fatalf("result %+v: want pool_held, recorded as adapter_error", r)
			}
		})
	}
}

// One hold of a pool of one fills it, as before.
func TestRefereeHeldCapacityPoolOfOne(t *testing.T) {
	run := runReferee(t, refereeRoster(""), refereeOpts(), []fake.Step{timedOutStep(), allowReply()}, nil, []webCall{
		{tools.NameWebFetch, "https://example.com/1"},
		{tools.NameWebFetch, "https://example.com/2"},
	})
	waitFor(t, "both decisions", func() bool { return run.done(2) })
	if out := run.outs[1]; out.Allow || out.Cause != "pool_held" || out.AttemptID != "" || out.Reason != "capacity is held" {
		t.Fatalf("outcome %+v", out)
	}
	if n := len(refereeAttempts(t, run.h, run.turn)); n != 1 {
		t.Fatalf("%d referee requests, want only the first", n)
	}
}

// After the operator releases one of two holds of a pool of two, the next
// referee request is sent.
func TestRefereeRequestSentAfterReleaseOfOneOfTwoHolds(t *testing.T) {
	var (
		h    *enginetest.Harness
		turn string
		once sync.Once
		outs []engine.RefereeOutcome
		ids  []string
		mu   sync.Mutex
	)
	hook := func(turnID, attemptID, _ string) {
		once.Do(func() {
			call := func(i int) {
				c := webCall{tools.NameWebFetch, fmt.Sprintf("https://example.com/%d", i)}
				r := &refereeRun{h: h}
				id := r.journalWeb(t, attemptID, 20+i, c)
				out, err := h.Engine.DispatchReferee(turnID, "author", id, c.name, c.target)
				if err != nil {
					t.Error(err)
				}
				mu.Lock()
				outs = append(outs, out)
				mu.Unlock()
			}
			call(0)
			call(1)
			call(2)
			mu.Lock()
			ids = []string{outs[0].AttemptID, outs[1].AttemptID}
			mu.Unlock()
			if _, err := h.Engine.Release(wire.ReleaseRequest{Pool: "default", AttemptID: &ids[0], Reason: "operator checked"}); err != nil {
				t.Error(err)
			}
			call(3)
		})
	}
	script := []fake.Step{toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`)), timedOutStep(), timedOutStep(), allowReply(), enginetest.Reply("final answer")}
	opts := append(refereeOpts(), enginetest.WithBeforeToolEffect(hook))
	h = enginetest.New(t, heldPoolRoster(), map[string][]fake.Step{"author": script}, opts...)
	reply, err := h.Engine.Submit(toolReq("s1", "web", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn = reply.TurnID
	waitFor(t, "four decisions", func() bool { mu.Lock(); defer mu.Unlock(); return len(outs) == 4 })
	if outs[2].Allow || outs[2].Cause != "pool_held" || outs[2].AttemptID != "" {
		t.Fatalf("third outcome %+v: two holds fill the pool", outs[2])
	}
	if !outs[3].Allow || outs[3].AttemptID == "" {
		t.Fatalf("fourth outcome %+v: one release leaves a slot, the request must be sent and allowed", outs[3])
	}
	if n := len(refereeAttempts(t, h, turn)); n != 3 {
		t.Fatalf("%d referee requests, want the two holds' and the one after the release", n)
	}
}

// Holds whose request is still in flight, or that apply to no pool of the
// caller, do not count; a hold on several pools counts once in each.
func TestRefereeHeldCapacityCountsOnlyThePoolsSettledHolds(t *testing.T) {
	roster := heldPoolRoster() + "\n[pools.other]\nconcurrency = 1\n"
	h := enginetest.New(t, roster, map[string][]fake.Step{})
	e := h.Engine
	held := func(pool string) bool { return e.PoolHeld(pool) }

	e.AddHold("h-flight-1", []string{"default"}, true)
	e.AddHold("h-flight-2", []string{"default"}, true)
	if held("default") {
		t.Fatal("two holds whose request is in flight must not count")
	}
	e.AddHold("h-other", []string{"other"}, false)
	if held("default") {
		t.Fatal("a hold on another pool must not count")
	}
	if !held("other") {
		t.Fatal("the other pool's own hold fills its one slot")
	}
	e.AddHold("h-both", []string{"default", "other"}, false)
	if held("default") {
		t.Fatal("one settled hold of two must not fill the pool")
	}
	e.AddHold("h-second", []string{"default"}, false)
	if !held("default") {
		t.Fatal("two settled holds, one of them on two pools, must fill a pool of two")
	}
	if !held("other") {
		t.Fatal("the shared hold counts in the other pool as well")
	}
}

// A hold recovered at start that applies to a pool through its group counts
// once in that pool.
func TestRefereeHeldCapacityCountsHoldRecoveredThroughGroup(t *testing.T) {
	for _, hung := range []int{1, 2} {
		t.Run(fmt.Sprintf("%d hung", hung), func(t *testing.T) {
			initial := restartRoster([]rpart{
				author(),
				{id: "r1", endpoint: "local", model: "llama3", pool: "p1"},
				{id: "r2", endpoint: "local2", model: "llama3", pool: "p2"},
			}, map[string]string{"p1": "concurrency = 1", "p2": "concurrency = 1"})
			scripts := map[string][]fake.Step{"author": {enginetest.Reply(authorText)}, "r1": {{Kind: fake.StepKindHang}}, "r2": {{Kind: fake.StepKindHang}}}
			if hung == 1 {
				scripts["r2"] = []fake.Step{approveStep()}
			}
			h := enginetest.New(t, initial, scripts, enginetest.ClockStart(farFuture))
			turnID := submitReview(t, h, "s1")
			waitCount(t, h, wire.EventKindAttemptBegun, 3)
			if hung == 1 {
				r2 := attemptsOf(h, turnID, "r2")[0]
				waitFor(t, "r2's attempt completed", func() bool { return getAttempt(t, h, r2).State == "completed" })
			}
			merged := restartRoster([]rpart{
				author(),
				{id: "r1", endpoint: "local", model: "llama3", pool: "shared"},
				{id: "r2", endpoint: "local2", model: "llama3", pool: "shared"},
			}, map[string]string{"shared": "concurrency = 2"})
			s := restart(t, h, merged, approvers("r1", "r2"))
			if got := len(s.poolHolds(t, "shared")); got != hung {
				t.Fatalf("shared pool shows %d holds, want %d", got, hung)
			}
			if want, got := hung == 2, s.PoolHeld("shared"); got != want {
				t.Fatalf("PoolHeld = %v with %d holds of 2 slots, want %v", got, hung, want)
			}
		})
	}
}
