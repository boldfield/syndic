package engine_test

import (
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

const localKey = "origin:http://localhost:11434|cred:"

func strRef(s string) *string { return &s }

// putRow writes a health row as an earlier failure or an operator would have.
func putRow(t *testing.T, h *enginetest.Harness, model, state, cause string) {
	t.Helper()
	err := h.Store.Tx(func(tx *journal.Tx) error {
		now := h.Clock.Now().UTC()
		_, err := tx.SetHealthState("local", model, state, cause, now, 30*time.Second, now.Add(30*time.Second))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func putCooldown(t *testing.T, h *enginetest.Harness, c journal.Cooldown) {
	t.Helper()
	c.ObservedAt = h.Clock.Now().UTC()
	if c.Cause == "" {
		c.Cause = "throttled"
	}
	if c.Model == "" {
		c.Model = journal.WholeScopeModel
	}
	err := h.Store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordCooldownReport(c)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func cooldownCount(t *testing.T, h *enginetest.Harness) int {
	t.Helper()
	var n int
	err := h.Store.Tx(func(tx *journal.Tx) error {
		rows, err := tx.ListCooldowns(h.Clock.Now().UTC())
		n = len(rows)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func clearedEvents(h *enginetest.Harness) []*wire.EvCooldownCleared {
	var out []*wire.EvCooldownCleared
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvCooldownCleared); ok {
			out = append(out, p)
		}
	}
	return out
}

func newOperatorHarness(t *testing.T) *enginetest.Harness {
	return enginetest.New(t, noRetryRoster, authorScript(enginetest.Reply("fine")))
}

func TestResumeParticipantMovesBothRowsToTrial(t *testing.T) {
	h := newOperatorHarness(t)
	putRow(t, h, "llama2", journal.HealthSuspended, "operator")
	putRow(t, h, "*", journal.HealthSuspended, "unreachable")
	putRow(t, h, "llama3", journal.HealthSuspended, "server_error")
	reply, err := h.Engine.Resume(wire.ResumeRequest{Participant: strRef("author")})
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Rows) != 2 || reply.CooldownsCleared != 0 {
		t.Fatalf("reply = %+v", reply)
	}
	for _, r := range reply.Rows {
		if r.State != journal.HealthTrial || r.Endpoint != "local" {
			t.Fatalf("row %+v", r)
		}
	}
	if r := healthRow(t, h, "local", "llama2"); r.State != journal.HealthTrial || r.Cause != "operator" {
		t.Fatalf("member row = %+v", r)
	}
	if r := healthRow(t, h, "local", "*"); r.State != journal.HealthTrial || r.Cause != "unreachable" {
		t.Fatalf("endpoint row = %+v", r)
	}
	if r := healthRow(t, h, "local", "llama3"); r.State != journal.HealthSuspended {
		t.Fatalf("another member's row = %+v", r)
	}
}

func TestResumeMemberAndEndpoint(t *testing.T) {
	h := newOperatorHarness(t)
	putRow(t, h, "llama2", journal.HealthSuspended, "operator")
	putRow(t, h, "*", journal.HealthSuspended, "quota")
	reply, err := h.Engine.Resume(wire.ResumeRequest{Endpoint: strRef("local")})
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Rows) != 1 || reply.Rows[0].Model != "*" {
		t.Fatalf("resume endpoint rows = %+v", reply.Rows)
	}
	if r := healthRow(t, h, "local", "llama2"); r.State != journal.HealthSuspended {
		t.Fatalf("member row = %+v", r)
	}
	reply, err = h.Engine.Resume(wire.ResumeRequest{Member: &wire.MemberRef{Endpoint: "local", Model: "llama2"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Rows) != 1 || reply.Rows[0].Model != "llama2" || healthRow(t, h, "local", "llama2").State != journal.HealthTrial {
		t.Fatalf("resume member = %+v", reply.Rows)
	}
}

func TestResumeAndSuspendErrors(t *testing.T) {
	h := newOperatorHarness(t)
	cases := []struct {
		req  wire.ResumeRequest
		code string
	}{
		{wire.ResumeRequest{Participant: strRef("nobody")}, wire.ErrorCodeNoSuchParticipant},
		{wire.ResumeRequest{Member: &wire.MemberRef{Endpoint: "local", Model: "nope"}}, wire.ErrorCodeNoSuchMember},
		{wire.ResumeRequest{Member: &wire.MemberRef{Endpoint: "nope", Model: "llama2"}}, wire.ErrorCodeNoSuchEndpoint},
		{wire.ResumeRequest{Endpoint: strRef("nope")}, wire.ErrorCodeNoSuchEndpoint},
		{wire.ResumeRequest{Scope: strRef("nope"), ClearCooldown: true}, wire.ErrorCodeNoSuchScope},
		{wire.ResumeRequest{Scope: strRef("nope")}, wire.ErrorCodeBadRequest},
		{wire.ResumeRequest{}, wire.ErrorCodeBadRequest},
	}
	for _, c := range cases {
		_, err := h.Engine.Resume(c.req)
		_ = wantRefusal(t, err, c.code)
	}
	_, err := h.Engine.Suspend(wire.SuspendRequest{Participant: strRef("nobody"), Reason: "x"})
	_ = wantRefusal(t, err, wire.ErrorCodeNoSuchParticipant)
	_, err = h.Engine.Suspend(wire.SuspendRequest{Endpoint: strRef("nope"), Reason: "x"})
	_ = wantRefusal(t, err, wire.ErrorCodeNoSuchEndpoint)
	_, err = h.Engine.Suspend(wire.SuspendRequest{Member: &wire.MemberRef{Endpoint: "local", Model: "nope"}, Reason: "x"})
	_ = wantRefusal(t, err, wire.ErrorCodeNoSuchMember)
}

func TestPlainResumeDoesNotEndACooldown(t *testing.T) {
	h := newOperatorHarness(t)
	putRow(t, h, "llama2", journal.HealthSuspended, "throttled")
	putCooldown(t, h, journal.Cooldown{ScopeKey: localKey, Identity: localKey, Unbounded: true})
	reply, err := h.Engine.Resume(wire.ResumeRequest{Participant: strRef("author")})
	if err != nil {
		t.Fatal(err)
	}
	if reply.CooldownsCleared != 0 || cooldownCount(t, h) != 1 {
		t.Fatalf("plain resume cleared a cooldown: %+v", reply)
	}
	// An unbounded cooldown does not end with time.
	h.Clock.Advance(48 * time.Hour)
	if cooldownCount(t, h) != 1 {
		t.Fatal("an unbounded cooldown ended with time")
	}
	reply2, err := h.Engine.Resume(wire.ResumeRequest{Participant: strRef("author"), ClearCooldown: true})
	if err != nil {
		t.Fatal(err)
	}
	if reply2.CooldownsCleared != 1 || cooldownCount(t, h) != 0 {
		t.Fatalf("reply = %+v", reply2)
	}
}

func TestClearCooldownDeletesExactlyTheRecordsThatStopTheParticipant(t *testing.T) {
	roster := strings.Replace(noRetryRoster, "name = \"local\"\n", "name = \"local\"\nrate_limit_scope = \"acct\"\n", 1)
	h := enginetest.New(t, roster, authorScript(enginetest.Reply("fine")))
	until := h.Clock.Now().UTC().Add(time.Hour)
	other := "origin:http://elsewhere:1|cred:"
	putCooldown(t, h, journal.Cooldown{ScopeKey: "name:acct", Identity: other, NotBefore: until})
	putCooldown(t, h, journal.Cooldown{ScopeKey: "name:acct", Identity: localKey, Model: "llama2", NotBefore: until})
	putCooldown(t, h, journal.Cooldown{ScopeKey: "name:acct", Identity: localKey, Model: "llama3", NotBefore: until})
	putCooldown(t, h, journal.Cooldown{ScopeKey: "name:unrelated", Identity: other, Model: "m", NotBefore: until})

	reply, err := h.Engine.Resume(wire.ResumeRequest{Participant: strRef("author"), ClearCooldown: true})
	if err != nil {
		t.Fatal(err)
	}
	// The whole-scope record and the llama2 record stop the author; llama3's
	// and the unrelated one do not.
	if reply.CooldownsCleared != 2 || cooldownCount(t, h) != 2 {
		t.Fatalf("reply = %+v, left %d", reply, cooldownCount(t, h))
	}
	if ev := clearedEvents(h); len(ev) != 2 || ev[0].By != "operator" {
		t.Fatalf("cooldown_cleared = %+v", ev)
	}

	reply, err = h.Engine.Resume(wire.ResumeRequest{Scope: strRef("acct"), ClearCooldown: true})
	if err != nil {
		t.Fatal(err)
	}
	if reply.CooldownsCleared != 1 || cooldownCount(t, h) != 1 || len(reply.Rows) != 0 {
		t.Fatalf("scope reply = %+v", reply)
	}
	if ev := clearedEvents(h); len(ev) != 3 || ev[2].ScopeKey != "name:acct" || ev[2].Model != "llama3" {
		t.Fatalf("cooldown_cleared = %+v", ev)
	}
}

func TestATwoDayRetryAfterRecordsATwoDayCooldown(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(throttledAfter(2*24*3600*1000)))
	start := h.Clock.Now().UTC()
	soloTurns(t, h, 1)
	c, ok, err := h.Engine.CoolingUntil("local", "llama2")
	if err != nil || !ok {
		t.Fatalf("cooling = %v, %v", ok, err)
	}
	if d := c.NotBefore.Sub(start); d < 48*time.Hour || d > 72*time.Hour || c.Unbounded {
		t.Fatalf("not_before %v after the send", d)
	}
}

func TestSuspendGivesANewGenerationAndClearsTheTrialOwner(t *testing.T) {
	h := newOperatorHarness(t)
	setTrial(t, h, "local", "llama2", "attempt-x", 1)
	before := healthRow(t, h, "local", "llama2")
	reply, err := h.Engine.Suspend(wire.SuspendRequest{Participant: strRef("author"), Reason: "maintenance"})
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Rows) != 1 || reply.Rows[0].State != journal.HealthSuspended || reply.Rows[0].Model != "llama2" {
		t.Fatalf("reply = %+v", reply)
	}
	after := healthRow(t, h, "local", "llama2")
	if after.Cause != "operator" || after.TrialOwner != "" || after.Generation <= before.Generation {
		t.Fatalf("row = %+v, before %+v", after, before)
	}
	// Suspending a row already suspended for another cause is a new
	// generation again.
	putRow(t, h, "llama3", journal.HealthSuspended, "server_error")
	g := healthRow(t, h, "local", "llama3").Generation
	if _, err := h.Engine.Suspend(wire.SuspendRequest{Member: &wire.MemberRef{Endpoint: "local", Model: "llama3"}, Reason: "x"}); err != nil {
		t.Fatal(err)
	}
	if r := healthRow(t, h, "local", "llama3"); r.Cause != "operator" || r.Generation <= g {
		t.Fatalf("row = %+v", r)
	}
	if _, err := h.Engine.Suspend(wire.SuspendRequest{Participant: strRef("author")}); err == nil {
		t.Fatal("suspend without a reason")
	}
}

func TestSuspendEndpointStopsEveryModelAndOnlyResumeEndsIt(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(enginetest.Reply("fine")))
	reply, err := h.Engine.Suspend(wire.SuspendRequest{Endpoint: strRef("local"), Reason: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Rows) != 1 || reply.Rows[0].Model != "*" {
		t.Fatalf("reply = %+v", reply)
	}
	for _, id := range []string{"author", "reviewer"} {
		if got := healthStateOf(t, h, id); got != "suspended" {
			t.Fatalf("%s shows %q", id, got)
		}
	}
	r, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, h, r.TurnID)
	if n := authorCalls(h); n != 0 {
		t.Fatalf("%d sends reached a suspended endpoint", n)
	}
	h.Clock.Advance(time.Hour)
	if r := healthRow(t, h, "local", "*"); r.State != journal.HealthSuspended {
		t.Fatalf("an operator suspension ended without resume: %+v", r)
	}
	if _, err := h.Engine.Resume(wire.ResumeRequest{Endpoint: strRef("local")}); err != nil {
		t.Fatal(err)
	}
	if got := healthStateOf(t, h, "author"); got != "trial" {
		t.Fatalf("author shows %q", got)
	}
}

func TestRefereeMemberIsResolvedByItsRunEndpoint(t *testing.T) {
	h := enginetest.New(t, remoteRefereeRoster(), nil)
	// The referee runs on lan; the caller's endpoint, cloud, is not its member.
	_, err := h.Engine.Suspend(wire.SuspendRequest{Member: &wire.MemberRef{Endpoint: "cloud", Model: "refmodel"}, Reason: "x"})
	_ = wantRefusal(t, err, wire.ErrorCodeNoSuchMember)
	_, err = h.Engine.Resume(wire.ResumeRequest{Member: &wire.MemberRef{Endpoint: "cloud", Model: "refmodel"}})
	_ = wantRefusal(t, err, wire.ErrorCodeNoSuchMember)
	reply, err := h.Engine.Suspend(wire.SuspendRequest{Member: &wire.MemberRef{Endpoint: "lan", Model: "refmodel"}, Reason: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Rows) == 0 || reply.Rows[0].Endpoint != "lan" {
		t.Fatalf("rows = %+v", reply.Rows)
	}
}

func TestASuccessfulSendDoesNotEndACooldown(t *testing.T) {
	h := newOperatorHarness(t)
	release := h.Hold("author")
	r, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	// The cooldown is recorded after the request was sent and stops its model.
	putCooldown(t, h, journal.Cooldown{ScopeKey: localKey, Identity: localKey, Model: "llama2", NotBefore: h.Clock.Now().UTC().Add(time.Hour)})
	release()
	waitEnded(t, h, r.TurnID)
	if cooldownCount(t, h) != 1 {
		t.Fatal("a transport-ok result from an earlier send ended a cooldown")
	}
}

func TestAPassingCheckDoesNotEndACooldown(t *testing.T) {
	gate := make(chan struct{})
	pass := okCheck()
	pass.Gate = gate
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(401, "unauthorized", transport.FailureClassRejectedConfig)),
		enginetest.WithModelsChecks(pass))
	soloTurns(t, h, 1)
	advanceWhenArmed(t, h, 30*time.Second)
	waitFor(t, "check started", func() bool { return checkCalls(h) == 1 })
	// The cooldown is recorded while the check is in flight; it stops the endpoint.
	putCooldown(t, h, journal.Cooldown{ScopeKey: localKey, Identity: localKey, Model: "*", NotBefore: h.Clock.Now().UTC().Add(24 * time.Hour)})
	close(gate)
	waitFor(t, "trial", func() bool { return healthRow(t, h, "local", "*").State == journal.HealthTrial })
	if cooldownCount(t, h) != 1 {
		t.Fatal("a passing check ended a cooldown")
	}
}
