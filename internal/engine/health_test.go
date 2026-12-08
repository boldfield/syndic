package engine_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// noRetryRoster is the default roster with retries off, so that each send of a
// failing script is one attempt's final result.
const noRetryRoster = enginetest.RosterTOML + "\n[retry]\nmax = 0\n"

func healthRow(t *testing.T, h *enginetest.Harness, endpoint, model string) journal.HealthRow {
	t.Helper()
	var r journal.HealthRow
	err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		r, err = tx.GetHealthRow(endpoint, model)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// soloTurns runs n solo turns one after the other, each to its end.
func soloTurns(t *testing.T, h *enginetest.Harness, n int) {
	t.Helper()
	for i := range n {
		reply, err := h.Engine.Submit(soloReq(fmt.Sprintf("s%d-%d", i, h.Clock.Now().UnixNano())))
		if err != nil {
			t.Fatal(err)
		}
		waitEnded(t, h, reply.TurnID)
		waitFor(t, "slot given back", func() bool { return h.Engine.Inflight("author") == 0 })
	}
}

func statusStep(code int, ts string, class transport.FailureClass) fake.Step {
	return fake.Step{Kind: fake.StepKindReply, Status: transport.StatusError, TransportStatus: ts, HTTPStatus: code, FailureClass: class}
}

func authorScript(steps ...fake.Step) map[string][]fake.Step {
	return map[string][]fake.Step{"author": steps}
}

func TestA401SuspendsTheEndpointRowAndA403OnlyTheMember(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(401, "unauthorized", transport.FailureClassRejectedConfig)))
	soloTurns(t, h, 1)
	ep := healthRow(t, h, "local", "*")
	if ep.State != journal.HealthSuspended || ep.Cause != "unauthorized" || ep.Since.IsZero() || ep.NextCheck.IsZero() || ep.CheckInterval == 0 {
		t.Fatalf("endpoint row after a 401 = %+v", ep)
	}
	if m := healthRow(t, h, "local", "llama2"); m.State != journal.HealthHealthy || m.Streak != 0 {
		t.Fatalf("member row after a 401 = %+v", m)
	}

	h = enginetest.New(t, noRetryRoster, authorScript(statusStep(403, "unauthorized", transport.FailureClassRejectedConfig)))
	soloTurns(t, h, 1)
	m := healthRow(t, h, "local", "llama2")
	if m.State != journal.HealthSuspended || m.Cause != "unauthorized" {
		t.Fatalf("member row after a 403 = %+v", m)
	}
	if ep := healthRow(t, h, "local", "*"); ep.State != journal.HealthHealthy {
		t.Fatalf("endpoint row after a 403 = %+v", ep)
	}
	if other := healthRow(t, h, "local", "llama3"); other.State != journal.HealthHealthy {
		t.Fatalf("another model's row after a 403 = %+v", other)
	}
}

func TestOtherRejectedConfigAndQuotaSuspend(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(404, "model_unavailable", transport.FailureClassRejectedConfig)))
	soloTurns(t, h, 1)
	if m := healthRow(t, h, "local", "llama2"); m.State != journal.HealthSuspended || m.Cause != "model_unavailable" {
		t.Fatalf("member row after a 404 = %+v", m)
	}
	h = enginetest.New(t, noRetryRoster, authorScript(statusStep(402, "http_402", transport.FailureClassQuota)))
	soloTurns(t, h, 1)
	if ep := healthRow(t, h, "local", "*"); ep.State != journal.HealthSuspended || ep.Cause != "quota" {
		t.Fatalf("endpoint row after quota = %+v", ep)
	}
	if m := healthRow(t, h, "local", "llama2"); m.State != journal.HealthHealthy {
		t.Fatalf("member row after quota = %+v", m)
	}
}

func TestStreakSuspendsAtThreeExhaustedFaults(t *testing.T) {
	fault := func() fake.Step { return statusStep(500, "http_500", transport.FailureClassServerFault) }
	h := enginetest.New(t, noRetryRoster, authorScript(fault(), fault()))
	soloTurns(t, h, 2)
	if m := healthRow(t, h, "local", "llama2"); m.State != journal.HealthHealthy || m.Streak != 2 {
		t.Fatalf("after two 500s: %+v", m)
	}
	if ep := healthRow(t, h, "local", "*"); ep.State != journal.HealthHealthy || ep.Streak != 0 {
		t.Fatalf("endpoint row after two 500s: %+v", ep)
	}

	h = enginetest.New(t, noRetryRoster, authorScript(fault(), fault(), fault()))
	soloTurns(t, h, 3)
	if m := healthRow(t, h, "local", "llama2"); m.State != journal.HealthSuspended || m.Cause != "server_error" || m.Streak != 3 {
		t.Fatalf("after three 500s: %+v", m)
	}
	var evs []*wire.EvMemberHealth
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvMemberHealth); ok {
			evs = append(evs, p)
		}
	}
	if len(evs) == 0 || evs[len(evs)-1].State != "suspended" || evs[len(evs)-1].Cause != "server_error" || evs[len(evs)-1].Since == nil {
		t.Fatalf("member_health events = %+v", evs)
	}
}

func TestStreakResetsOnSuccessOrRejectedRequestButNotOnLocal(t *testing.T) {
	fault := func() fake.Step { return statusStep(500, "http_500", transport.FailureClassServerFault) }
	for name, between := range map[string]fake.Step{
		"success":          enginetest.Reply("fine"),
		"rejected_request": statusStep(400, "http_400", transport.FailureClassRejectedRequest),
	} {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t, noRetryRoster, authorScript(fault(), fault(), between, fault(), fault()))
			soloTurns(t, h, 5)
			if m := healthRow(t, h, "local", "llama2"); m.State != journal.HealthHealthy || m.Streak != 2 {
				t.Fatalf("row = %+v", m)
			}
		})
	}
	t.Run("local", func(t *testing.T) {
		local := fake.Step{Kind: fake.StepKindNotSent}
		h := enginetest.New(t, noRetryRoster, authorScript(fault(), fault(), local, fault()))
		soloTurns(t, h, 4)
		if m := healthRow(t, h, "local", "llama2"); m.State != journal.HealthSuspended || m.Streak != 3 {
			t.Fatalf("row = %+v", m)
		}
	})
}

func TestAnAttemptEndedWhileWaitingCountsForNothing(t *testing.T) {
	roster := enginetest.RosterTOML + "\n[suspend]\nafter = 1\n"
	h := enginetest.New(t, roster, authorScript(throttledAfter(5000), enginetest.Reply("never asked")), enginetest.WithRand(constReader(0)))
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	if err := h.Engine.Cancel(reply.TurnID); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateCancelled, "cancelled")
	waitFor(t, "slot given back", func() bool { return h.Engine.Inflight("author") == 0 })
	if m := healthRow(t, h, "local", "llama2"); m.State != journal.HealthHealthy || m.Streak != 0 {
		t.Fatalf("row = %+v", m)
	}
}

func TestUnreachableOnThreeModelsSuspendsTheEndpointRow(t *testing.T) {
	roster := restartRoster([]rpart{
		{id: "author", endpoint: "local2", model: "llama2", pool: "p"},
		{id: "r1", endpoint: "local", model: "llama2", pool: "p"},
		{id: "r2", endpoint: "local", model: "llama3", pool: "p"},
		{id: "r3", endpoint: "local", model: "llama4", pool: "p"}},
		map[string]string{"p": "concurrency = 3\n"})
	roster = strings.ReplaceAll(roster, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "llama4"]`) + "\n[retry]\nmax = 0\n"
	down := fake.Step{Kind: fake.StepKindReply, Status: transport.StatusError, TransportStatus: transport.TransportStatusUnreachable,
		FailureClass: transport.FailureClassUnreachable}
	scripts := approvers("r1", "r2", "r3")
	for _, id := range []string{"r1", "r2", "r3"} {
		scripts[id] = []fake.Step{down}
	}
	h := enginetest.New(t, roster, scripts)
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"})
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, h, reply.TurnID)
	waitFor(t, "endpoint row suspended", func() bool {
		return healthRow(t, h, "local", "*").State == journal.HealthSuspended
	})
	if ep := healthRow(t, h, "local", "*"); ep.Cause != "unreachable" {
		t.Fatalf("endpoint row = %+v", ep)
	}
	for _, m := range []string{"llama2", "llama3", "llama4"} {
		if r := healthRow(t, h, "local", m); r.State != journal.HealthHealthy || r.Streak != 0 {
			t.Fatalf("member row %s = %+v", m, r)
		}
	}
}

func TestThreeBadResponsesSuspendTheMember(t *testing.T) {
	bad := func() fake.Step {
		return statusStep(200, transport.TransportStatusMalformedBody, transport.FailureClassBadResponse)
	}
	h := enginetest.New(t, noRetryRoster, authorScript(bad(), bad(), bad()))
	soloTurns(t, h, 3)
	if m := healthRow(t, h, "local", "llama2"); m.State != journal.HealthSuspended || m.Cause != "bad_response" {
		t.Fatalf("row = %+v", m)
	}
	if ep := healthRow(t, h, "local", "*"); ep.State != journal.HealthHealthy || ep.Streak != 0 {
		t.Fatalf("endpoint row = %+v", ep)
	}
}

// suspendDuringSend returns a step that, while the send is in flight, suspends
// the member row as the operator would, so the result arrives under an older
// generation.
func suspendDuringSend(h **enginetest.Harness, step fake.Step) fake.Step {
	step.Build = func(transport.CompleteRequest) string {
		err := (*h).Store.Tx(func(tx *journal.Tx) error {
			now := (*h).Clock.Now().UTC()
			_, err := tx.SetHealthState("local", "llama2", journal.HealthSuspended, "operator", now, 0, now)
			return err
		})
		if err != nil {
			panic(err)
		}
		return step.Text
	}
	return step
}

func TestAResultUnderAnOlderGenerationChangesOnlyLastResult(t *testing.T) {
	var h *enginetest.Harness
	ok := enginetest.Reply("fine")
	fault := statusStep(500, "http_500", transport.FailureClassServerFault)
	for name, tc := range map[string]struct {
		step   fake.Step
		class  string
		status string
	}{
		"success": {ok, "", "ok"},
		"failure": {fault, "server_fault", "http_500"},
	} {
		t.Run(name, func(t *testing.T) {
			h = enginetest.New(t, noRetryRoster, authorScript(suspendDuringSend(&h, tc.step)))
			soloTurns(t, h, 1)
			m := healthRow(t, h, "local", "llama2")
			if m.State != journal.HealthSuspended || m.Cause != "operator" || m.Streak != 0 {
				t.Fatalf("row = %+v", m)
			}
			if m.LastResult == nil || m.LastResult.Class != tc.class || m.LastResult.TransportStatus != tc.status {
				t.Fatalf("last_result = %+v", m.LastResult)
			}
		})
	}
}

func TestDispatchRowRecordsTheGenerations(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(enginetest.Reply("fine")))
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, h, reply.TurnID)
	a := attemptRow(t, h, reply.TurnID)
	var d journal.Dispatch
	err = h.Store.Tx(func(tx *journal.Tx) error {
		var found bool
		var err error
		d, found, err = tx.GetDispatch(a.ID, 0)
		if err == nil && !found {
			t.Fatal("no dispatch row")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	m, ep := healthRow(t, h, "local", "llama2"), healthRow(t, h, "local", "*")
	if d.HealthGenerationMember == nil || *d.HealthGenerationMember != m.Generation ||
		d.HealthGenerationEndpoint == nil || *d.HealthGenerationEndpoint != ep.Generation {
		t.Fatalf("dispatch generations %v %v, rows %d %d", d.HealthGenerationMember, d.HealthGenerationEndpoint, m.Generation, ep.Generation)
	}
}

// A final failure received after the turn was cancelled is quarantined for the
// turn and still counts once for the member row.
func TestAQuarantinedFailureCountsOnce(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(500, "http_500", transport.FailureClassServerFault)),
		enginetest.ClockStart(farFuture), enginetest.CancelUnconfirmed())
	release := h.Hold("author")
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	attemptID := attemptsOf(h, reply.TurnID, "author")[0]
	if err := h.Engine.Cancel(reply.TurnID); err != nil {
		t.Fatal(err)
	}
	if m := healthRow(t, h, "local", "llama2"); m.Streak != 0 {
		t.Fatalf("streak before the response = %d", m.Streak)
	}
	release()
	waitFor(t, "quarantined failure counted", func() bool { return healthRow(t, h, "local", "llama2").Streak == 1 })
	if !getAttempt(t, h, attemptID).Quarantined {
		t.Fatal("the result is not quarantined")
	}
	time.Sleep(100 * time.Millisecond)
	if m := healthRow(t, h, "local", "llama2"); m.State != journal.HealthHealthy || m.Streak != 1 {
		t.Fatalf("member row = %+v, want streak 1", m)
	}
}
