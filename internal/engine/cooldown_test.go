package engine_test

import (
	"math"
	"strings"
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

func cooldownEvents(h *enginetest.Harness) []*wire.EvCooldown {
	var out []*wire.EvCooldown
	for _, ev := range h.Events() {
		if c, ok := ev.Payload.(*wire.EvCooldown); ok {
			out = append(out, c)
		}
	}
	return out
}

func storedCooldowns(t *testing.T, h *enginetest.Harness) []journal.Cooldown {
	t.Helper()
	var out []journal.Cooldown
	err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		out, err = tx.ListCooldowns(h.Clock.Now())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A throttled result records a cooldown whether or not a retry follows, and
// the cooldown is the full wait, never capped.
func TestCooldownRecordedWhateverBecomesOfTheRetry(t *testing.T) {
	turnShort := strings.Replace(strings.Replace(enginetest.RosterTOML, `turn        = "900s"`, `turn        = "100s"`, 1), `attempt     = "300s"`, `attempt     = "100s"`, 1)
	cases := []struct {
		name   string
		roster string
		step   fake.Step
		wait   time.Duration
	}{
		{"a retry follows", enginetest.RosterTOML, throttledAfter(2000), 2 * time.Second},
		{"retry.max is zero", enginetest.RosterTOML + "\n[retry]\nmax = 0\n", throttledAfter(2000), 2 * time.Second},
		{"wait above max_server_wait", enginetest.RosterTOML, throttledAfter(121_000), 121 * time.Second},
		{"no room before the deadline", turnShort + "\n[retry]\nmax_server_wait = \"1000s\"\n", throttledAfter(100_000), 100 * time.Second},
		{"a two day wait", enginetest.RosterTOML, throttledAfter(48 * 3600 * 1000), 48 * time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, tc.roster, map[string][]fake.Step{"author": {tc.step, enginetest.Reply("fine")}},
				enginetest.WithRand(constReader(0)))
			start := h.Clock.Now().UTC()
			if _, err := h.Engine.Submit(soloReq("s1")); err != nil {
				t.Fatal(err)
			}
			awaitEvents(t, h, wire.EventKindCooldown, 1)
			rows := storedCooldowns(t, h)
			if len(rows) != 1 {
				t.Fatalf("%d cooldowns, want 1", len(rows))
			}
			c := rows[0]
			if c.Unbounded || !c.NotBefore.Equal(start.Add(tc.wait)) || c.Model != journal.WholeScopeModel || c.Cause != "throttled" {
				t.Fatalf("cooldown = %+v, want not_before %v", c, start.Add(tc.wait))
			}
			ev := cooldownEvents(h)
			if len(ev) != 1 || ev[0].NotBefore == nil || ev[0].Unbounded || ev[0].ScopeKey != c.ScopeKey {
				t.Fatalf("cooldown events = %+v", ev)
			}
			if got, ok, err := h.Engine.CoolingUntil("local", "llama2"); err != nil || !ok || !got.NotBefore.Equal(c.NotBefore) {
				t.Fatalf("coolingUntil = %+v %v %v", got, ok, err)
			}
		})
	}
}

// The jitter of the wait is in the cooldown.
func TestCooldownIncludesJitter(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML+"\n[retry]\nmax = 0\n", map[string][]fake.Step{"author": {throttledAfter(2000)}},
		enginetest.WithRand(constReader(0xff)))
	start := h.Clock.Now().UTC()
	if _, err := h.Engine.Submit(soloReq("s1")); err != nil {
		t.Fatal(err)
	}
	awaitEvents(t, h, wire.EventKindCooldown, 1)
	c := storedCooldowns(t, h)[0]
	if d := c.NotBefore.Sub(start); d < 2*time.Second || d > 2500*time.Millisecond {
		t.Fatalf("cooldown lasts %v, want within [2s, 2.5s]", d)
	}
}

// An unbounded wait records an unbounded cooldown.
func TestCooldownUnbounded(t *testing.T) {
	step := httpStep(429)
	step.ServerWait = transport.ServerWait{Kind: transport.ServerWaitUnbounded}
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {step}})
	if _, err := h.Engine.Submit(soloReq("s1")); err != nil {
		t.Fatal(err)
	}
	awaitEvents(t, h, wire.EventKindCooldown, 1)
	c := storedCooldowns(t, h)[0]
	if !c.Unbounded || c.Cause != "unrepresentable_wait" {
		t.Fatalf("cooldown = %+v", c)
	}
	if ev := cooldownEvents(h)[0]; !ev.Unbounded || ev.NotBefore != nil || ev.Cause != "unrepresentable_wait" {
		t.Fatalf("event = %+v", ev)
	}
	h.Clock.Advance(1000 * time.Hour)
	if _, ok, _ := h.Engine.CoolingUntil("local", "llama2"); !ok {
		t.Fatal("an unbounded cooldown ended")
	}
}

// A throttled result with no stated wait records the backoff; a result that is
// neither throttled nor states a wait records nothing.
func TestCooldownWithoutAStatedWait(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML+"\n[retry]\nmax = 0\n", map[string][]fake.Step{"author": {httpStep(429)}},
		enginetest.WithRand(constReader(0)))
	start := h.Clock.Now().UTC()
	if _, err := h.Engine.Submit(soloReq("s1")); err != nil {
		t.Fatal(err)
	}
	awaitEvents(t, h, wire.EventKindCooldown, 1)
	if c := storedCooldowns(t, h)[0]; !c.NotBefore.Equal(start.Add(time.Second)) {
		t.Fatalf("cooldown = %+v, want one second on", c)
	}

	h = enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {httpStep(400)}})
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "author_failed:http_400")
	if rows := storedCooldowns(t, h); len(rows) != 0 {
		t.Fatalf("cooldowns = %+v", rows)
	}
}

// A request the engine cancels before any response is received has no class
// and records nothing.
func TestCooldownNothingWhenCancelledWithNoResponse(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {{Kind: fake.StepKindHang}}}, enginetest.ClockStart(farFuture), enginetest.CancelUnconfirmed())
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	if err := h.Engine.Cancel(reply.TurnID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "adapter Cancel", func() bool { return len(h.Adapters["author"].CancelCalls()) == 1 })
	if rows := storedCooldowns(t, h); len(rows) != 0 {
		t.Fatalf("cooldowns = %+v, want none", rows)
	}
	if ev := cooldownEvents(h); len(ev) != 0 {
		t.Fatalf("cooldown events = %+v", ev)
	}
}

// okAfter is a completed reply that states a wait of ms.
func okAfter(ms int64) fake.Step {
	step := enginetest.Reply("fine")
	step.ServerWait = transport.ServerWait{Kind: transport.ServerWaitDuration, Millis: ms}
	return step
}

// A 429 with Retry-After whose headers are received as the engine cancels the
// turn is quarantined for the turn and its cooldown is recorded; so is the
// cooldown of a completed reply that states a wait.
func TestCooldownRecordedForQuarantinedResult(t *testing.T) {
	cases := []struct {
		name  string
		step  fake.Step
		cause string
	}{
		{"throttled", throttledAfter(60_000), "throttled"},
		{"ok with a wait", okAfter(60_000), "server_wait"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {tc.step}},
				enginetest.ClockStart(farFuture), enginetest.CancelUnconfirmed(), enginetest.WithRand(constReader(0)))
			release := h.Hold("author")
			start := h.Clock.Now().UTC()
			reply, err := h.Engine.Submit(soloReq("s1"))
			if err != nil {
				t.Fatal(err)
			}
			waitCount(t, h, wire.EventKindAttemptBegun, 1)
			attemptID := attemptsOf(h, reply.TurnID, "author")[0]
			if err := h.Engine.Cancel(reply.TurnID); err != nil {
				t.Fatal(err)
			}
			if rows := storedCooldowns(t, h); len(rows) != 0 {
				t.Fatalf("cooldowns before the response = %+v", rows)
			}
			release()
			waitFor(t, "cooldown recorded", func() bool { return len(storedCooldowns(t, h)) == 1 })
			if !getAttempt(t, h, attemptID).Quarantined {
				t.Fatal("the result is not quarantined")
			}
			c := storedCooldowns(t, h)[0]
			if c.Cause != tc.cause || !c.NotBefore.Equal(start.Add(60*time.Second)) {
				t.Fatalf("cooldown = %+v", c)
			}
			if ev := cooldownEvents(h); len(ev) != 1 || ev[0].Cause != tc.cause {
				t.Fatalf("cooldown events = %+v", ev)
			}
		})
	}
}

func twoEndpointRoster(extraLocal, extraLocal2 string) string {
	r := restartRoster([]rpart{author(), {id: "r1", endpoint: "local2", model: "llama3", pool: "default"}}, nil)
	r = strings.Replace(r, "name = \"local\"\n", "name = \"local\"\n"+extraLocal, 1)
	return strings.Replace(r, "name = \"local2\"\n", "name = \"local2\"\n"+extraLocal2, 1)
}

const (
	authA = "auth = { source = \"env\", name = \"KEY_A\" }\n"
	authB = "auth = { source = \"env\", name = \"KEY_B\" }\n"
)

// sameOriginRoster has both endpoints at the origin of the first, with the
// given credential lines.
func sameOriginRoster(authLocal, authLocal2 string) string {
	r := twoEndpointRoster(authLocal, authLocal2)
	i := strings.Index(r, "name = \"local2\"")
	j := strings.Index(r[i:], "base_url")
	k := strings.Index(r[i+j:], "\n")
	return r[:i+j] + `base_url = "http://localhost:11434"` + r[i+j+k:]
}

// Endpoints with different derived scopes do not share a cooldown;
// rate_limit_scope joins them.
func TestCooldownScopes(t *testing.T) {
	cases := []struct {
		name        string
		roster      string
		wantLocal2  bool
		wantInModel bool
	}{
		{"different origins", twoEndpointRoster("", ""), false, false},
		{"same origin and credential", sameOriginRoster(authA, authA), true, false},
		{"same origin, different credentials", sameOriginRoster(authA, authB), false, false},
		{"joined by name", twoEndpointRoster("rate_limit_scope = \"x\"\n", "rate_limit_scope = \"x\"\n"), true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, tc.roster, map[string][]fake.Step{"author": {throttledAfter(60_000)}})
			if _, err := h.Engine.Submit(soloReq("s1")); err != nil {
				t.Fatal(err)
			}
			awaitEvents(t, h, wire.EventKindCooldown, 1)
			if _, ok, err := h.Engine.CoolingUntil("local", "llama2"); err != nil || !ok {
				t.Fatalf("local not cooling: %v %v", ok, err)
			}
			if _, ok, err := h.Engine.CoolingUntil("local2", "llama3"); err != nil || ok != tc.wantLocal2 {
				t.Fatalf("local2 cooling = %v (%v), want %v", ok, err, tc.wantLocal2)
			}
		})
	}
}

// rate_limit_per_model confines a cooldown to its model, and a whole-scope
// record and a model record together give the later time.
func TestCooldownPerModel(t *testing.T) {
	h := enginetest.New(t, twoEndpointRoster("rate_limit_per_model = true\n", ""), map[string][]fake.Step{"author": {throttledAfter(60_000)}},
		enginetest.WithRand(constReader(0)))
	if _, err := h.Engine.Submit(soloReq("s1")); err != nil {
		t.Fatal(err)
	}
	awaitEvents(t, h, wire.EventKindCooldown, 1)
	if ev := cooldownEvents(h)[0]; ev.Model != "llama2" {
		t.Fatalf("event model = %q", ev.Model)
	}
	if _, ok, _ := h.Engine.CoolingUntil("local", "llama2"); !ok {
		t.Fatal("the limited model is not cooling")
	}
	if _, ok, _ := h.Engine.CoolingUntil("local", "llama3"); ok {
		t.Fatal("another model is cooling")
	}
	// A whole-scope record that ends earlier combines with the model's as the
	// later time.
	now := h.Clock.Now().UTC()
	var whole journal.Cooldown
	err := h.Store.Tx(func(tx *journal.Tx) error {
		rows, err := tx.ListCooldowns(now)
		if err != nil {
			return err
		}
		whole = rows[0]
		whole.Model = journal.WholeScopeModel
		whole.NotBefore = now.Add(10 * time.Second)
		return tx.RecordCooldown(whole)
	})
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err := h.Engine.CoolingUntil("local", "llama2")
	if err != nil || !ok || !got.NotBefore.Equal(now.Add(60*time.Second)) {
		t.Fatalf("coolingUntil = %+v %v %v, want the later 60 s", got, ok, err)
	}
	if got, ok, _ := h.Engine.CoolingUntil("local", "llama3"); !ok || !got.NotBefore.Equal(now.Add(10*time.Second)) {
		t.Fatalf("other model = %+v %v, want the whole-scope 10 s", got, ok)
	}
}

// A cooldown survives a restart, still stops an endpoint that is given a
// scope name, and one that matches no endpoint is listed as unmatched.
func TestCooldownRestart(t *testing.T) {
	roster := twoEndpointRoster("", "")
	h := enginetest.New(t, roster, map[string][]fake.Step{"author": {throttledAfter(60_000)}})
	if _, err := h.Engine.Submit(soloReq("s1")); err != nil {
		t.Fatal(err)
	}
	awaitEvents(t, h, wire.EventKindCooldown, 1)

	// Under a name the derived record still matches by its identity.
	named := twoEndpointRoster("rate_limit_scope = \"x\"\n", "")
	s := restart(t, h, named, nil)
	ev := lastStarted(t, h)
	if len(ev.Cooldowns) != 1 || len(ev.UnmatchedCooldowns) != 0 {
		t.Fatalf("engine_started cooldowns %+v unmatched %+v", ev.Cooldowns, ev.UnmatchedCooldowns)
	}
	if _, ok, err := s.CoolingUntil("local", "llama2"); err != nil || !ok {
		t.Fatalf("not cooling under a name: %v %v", ok, err)
	}
	// A cooldown earned under the name stops it after the name is changed.
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		return tx.RecordCooldown(journal.Cooldown{ScopeKey: "name:x", Identity: "origin:http://localhost:11434|cred:", NotBefore: h.Clock.Now().Add(time.Hour), Cause: "throttled", ObservedAt: h.Clock.Now()})
	}); err != nil {
		t.Fatal(err)
	}
	// A record of another scope entirely matches no endpoint.
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		return tx.RecordCooldown(journal.Cooldown{ScopeKey: "name:gone", Identity: "origin:http://elsewhere|cred:", NotBefore: h.Clock.Now().Add(time.Hour), Cause: "throttled", ObservedAt: h.Clock.Now()})
	}); err != nil {
		t.Fatal(err)
	}
	s2 := restart(t, h, twoEndpointRoster("rate_limit_scope = \"y\"\n", ""), nil)
	ev = lastStarted(t, h)
	if len(ev.UnmatchedCooldowns) != 1 || ev.UnmatchedCooldowns[0].ScopeKey != "name:gone" || len(ev.Cooldowns) != 2 {
		t.Fatalf("engine_started cooldowns %+v unmatched %+v", ev.Cooldowns, ev.UnmatchedCooldowns)
	}
	if _, ok, err := s2.CoolingUntil("local", "llama2"); err != nil || !ok {
		t.Fatalf("not cooling after the name changed: %v %v", ok, err)
	}
	// The unmatched record is kept.
	found := false
	for _, c := range storedCooldowns(t, h) {
		found = found || c.ScopeKey == "name:gone"
	}
	if !found {
		t.Fatal("the unmatched record was dropped")
	}
}

// A cooldown earned under a scope name still stops the endpoint after the
// name is removed or changed.
func TestCooldownEarnedUnderANameSurvivesItsRemoval(t *testing.T) {
	for _, tc := range []struct{ name, extra string }{{"removed", ""}, {"changed", "rate_limit_scope = \"y\"\n"}} {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, twoEndpointRoster("rate_limit_scope = \"x\"\n", ""), map[string][]fake.Step{"author": {throttledAfter(60_000)}})
			if _, err := h.Engine.Submit(soloReq("s1")); err != nil {
				t.Fatal(err)
			}
			awaitEvents(t, h, wire.EventKindCooldown, 1)
			if c := storedCooldowns(t, h)[0]; c.ScopeKey != "name:x" {
				t.Fatalf("scope key = %q", c.ScopeKey)
			}
			s := restart(t, h, twoEndpointRoster(tc.extra, ""), nil)
			if ev := lastStarted(t, h); len(ev.Cooldowns) != 1 || len(ev.UnmatchedCooldowns) != 0 {
				t.Fatalf("engine_started cooldowns %+v unmatched %+v", ev.Cooldowns, ev.UnmatchedCooldowns)
			}
			if _, ok, err := s.CoolingUntil("local", "llama2"); err != nil || !ok {
				t.Fatalf("not cooling: %v %v", ok, err)
			}
		})
	}
}

// A turn cancelled while it waits for a retry keeps the cooldown the throttled
// result recorded.
func TestCooldownSurvivesCancelDuringTheWait(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(5000), enginetest.Reply("fine")}},
		enginetest.WithRand(constReader(0)))
	start := h.Clock.Now().UTC()
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	// The clock moves before the cancel, so a cooldown recorded again at the
	// cancel would end later.
	h.Clock.Advance(2 * time.Second)
	if err := h.Engine.Cancel(reply.TurnID); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateCancelled, "cancelled")
	if ev := cooldownEvents(h); len(ev) != 1 {
		t.Fatalf("cooldown events = %+v, want one", ev)
	}
	rows := storedCooldowns(t, h)
	if len(rows) != 1 || !rows[0].NotBefore.Equal(start.Add(5*time.Second)) {
		t.Fatalf("cooldowns = %+v, want one until %v", rows, start.Add(5*time.Second))
	}
	if got, ok, err := h.Engine.CoolingUntil("local", "llama2"); err != nil || !ok || !got.NotBefore.Equal(rows[0].NotBefore) {
		t.Fatalf("coolingUntil = %+v %v %v", got, ok, err)
	}
}

// A completed result that states a wait records a cooldown.
func TestCooldownFromSuccessfulResultWithWait(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {okAfter(5000)}}, enginetest.WithRand(constReader(0)))
	start := h.Clock.Now().UTC()
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	rows := storedCooldowns(t, h)
	if len(rows) != 1 || !rows[0].NotBefore.Equal(start.Add(5*time.Second)) || rows[0].Unbounded || rows[0].Cause != "server_wait" {
		t.Fatalf("cooldowns = %+v", rows)
	}
	if ev := cooldownEvents(h); len(ev) != 1 || ev[0].Cause != "server_wait" {
		t.Fatalf("cooldown events = %+v", ev)
	}
}

// A referee reply that is ok and states a wait records a cooldown against the
// referee's endpoint and model, not the caller's.
func TestCooldownFromRefereeResultWithWait(t *testing.T) {
	step := allowReply()
	step.ServerWait = transport.ServerWait{Kind: transport.ServerWaitDuration, Millis: 5000}
	roster := strings.Replace(refereeRoster(""), "name = \"local\"\n", "name = \"local\"\nrate_limit_per_model = true\n", 1)
	opts := append(refereeOpts(), enginetest.WithRand(constReader(0)))
	run := runReferee(t, roster, opts, []fake.Step{step}, nil, []webCall{{tools.NameWebFetch, "https://example.com/b"}})
	wantEnd(t, run.h, run.turn, engine.StateSoloComplete, "solo_ok")
	if run.errs[0] != nil || !run.outs[0].Allow {
		t.Fatalf("outcome %+v, err %v", run.outs[0], run.errs[0])
	}
	rows := storedCooldowns(t, run.h)
	if len(rows) != 1 || rows[0].Model != "refmodel" || rows[0].Unbounded || rows[0].Cause != "server_wait" {
		t.Fatalf("cooldowns = %+v", rows)
	}
	if ev := cooldownEvents(run.h); len(ev) != 1 || ev[0].Model != "refmodel" {
		t.Fatalf("cooldown events = %+v", ev)
	}
	if _, ok, err := run.h.Engine.CoolingUntil("local", "refmodel"); err != nil || !ok {
		t.Fatalf("refmodel not cooling: %v %v", ok, err)
	}
	if _, ok, err := run.h.Engine.CoolingUntil("local", "llama2"); err != nil || ok {
		t.Fatalf("the caller's model is cooling: %v %v", ok, err)
	}
}

// A waiting attempt the checks before its retry end, after the clock has
// moved, records its cooldown once: when its result was observed. The stale
// result its end hands back records none again.
func TestCooldownNotRecordedAgainWhenPresendEndsTheWait(t *testing.T) {
	for _, tc := range []struct {
		name string
		act  func(h *enginetest.Harness, id string)
		end  func(t *testing.T, h *enginetest.Harness, turnID string, a *journal.AttemptRow)
	}{
		{"attempt cancelled", func(h *enginetest.Harness, id string) { h.Engine.MarkCancelled(id) }, wantEndedTurnOpen},
		{"attempt deadline", func(h *enginetest.Harness, _ string) { h.Clock.Jump(301 * time.Second) },
			func(t *testing.T, h *enginetest.Harness, turnID string, a *journal.AttemptRow) {
				wantEnd(t, h, turnID, engine.StateIncomplete, "deadline:attempt:"+a.ID)
			}},
		{"turn deadline", func(h *enginetest.Harness, _ string) { h.Clock.Jump(1000 * time.Second) },
			func(t *testing.T, h *enginetest.Harness, turnID string, _ *journal.AttemptRow) {
				wantEnd(t, h, turnID, engine.StateIncomplete, "deadline:turn")
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The checks run once the clock has reached the end of the wait,
			// which is the not_before the result recorded.
			var due time.Time
			h, turnID, a := presendRun(t, func(h *enginetest.Harness, _, id string) {
				due = h.Clock.Now().UTC()
				tc.act(h, id)
			})
			tc.end(t, h, turnID, a)
			waitFor(t, "slot given back", func() bool { return h.Engine.Inflight("author") == 0 })
			ev := cooldownEvents(h)
			if len(ev) != 1 || ev[0].NotBefore == nil {
				t.Fatalf("cooldown events = %+v, want one", ev)
			}
			got, err := time.Parse(time.RFC3339Nano, *ev[0].NotBefore)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Equal(due) {
				t.Fatalf("not_before = %v, want %v", got, due)
			}
		})
	}
}

// A stated wait too long for a time.Duration is kept exactly; one whose end
// cannot be written is unbounded.
func TestCooldownLongerThanADuration(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ms        int64
		unbounded bool
	}{
		{"317 years", 10_000_000_000_000, false},
		{"the largest wait", math.MaxInt64, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {okAfter(tc.ms)}}, enginetest.WithRand(constReader(0)))
			start := h.Clock.Now().UTC()
			reply, err := h.Engine.Submit(soloReq("s1"))
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
			rows := storedCooldowns(t, h)
			if len(rows) != 1 {
				t.Fatalf("cooldowns = %+v, want one", rows)
			}
			c := rows[0]
			if tc.unbounded {
				if !c.Unbounded || c.Cause != "unrepresentable_wait" {
					t.Fatalf("cooldown = %+v, want unbounded", c)
				}
				return
			}
			want := time.UnixMilli(start.UnixMilli() + tc.ms).UTC()
			if c.Unbounded || !c.NotBefore.Equal(want) {
				t.Fatalf("cooldown = %+v, want not_before %v", c, want)
			}
		})
	}
}
