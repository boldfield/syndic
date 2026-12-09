package engine_test

import (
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

// failStep is a reviewer attempt that fails with the HTTP status.
func failStep(code int) fake.Step { return httpStep(code) }

func excusalClassStep(class transport.FailureClass) fake.Step {
	s := httpStep(400)
	s.FailureClass = class
	return s
}

func roundScripts(r1 []fake.Step) map[string][]fake.Step {
	s := approvers("r2")
	s["r1"] = r1
	return s
}

func submitExcusal(t *testing.T, h *enginetest.Harness) string {
	t.Helper()
	reply, err := h.Engine.Submit(excusalReq())
	if err != nil {
		t.Fatal(err)
	}
	return reply.TurnID
}

// A reviewer whose attempt finally fails in an excusable class is excused with
// the class and status as cause, and the attempt's id, and the turn goes on.
func TestExcusalRoundFinalFailure(t *testing.T) {
	cases := map[string]struct {
		step  fake.Step
		cause string
	}{
		"rejected_config": {failStep(401), "failed:rejected_config:http_401"},
		"quota":           {failStep(402), "failed:quota:http_402"},
		"throttled":       {failStep(429), "failed:throttled:http_429"},
		"server_fault":    {failStep(500), "failed:server_fault:http_500"},
	}
	for name, c := range cases {
		h := enginetest.New(t, excusalRoster("1")+"\n[retry]\nmax = 0\n", roundScripts([]fake.Step{c.step}))
		turn := submitExcusal(t, h)
		wantEnd(t, h, turn, engine.StateApproved, "approved_reduced:r1")
		xs := excusals(t, h, turn)
		if len(xs) != 1 || xs[0].Participant != "r1" || xs[0].Cause != c.cause || xs[0].AttemptID == nil {
			t.Fatalf("%s: excusals = %+v, want cause %q with an attempt id", name, xs, c.cause)
		}
	}
}

// An uncertain result holds capacity, so its reviewer is in a pool of its own.
func TestExcusalRoundUncertain(t *testing.T) {
	r := restartRoster([]rpart{author(),
		{id: "r1", endpoint: "local2", model: "llama3", pool: "p1"},
		{id: "r2", endpoint: "local", model: "llama3", pool: "p2"}},
		map[string]string{"p1": "concurrency = 1\n", "p2": "concurrency = 1\n"})
	r = strings.Replace(r, "required_reviewers = [\"r1\", \"r2\"]\n", "required_reviewers = [\"r1\", \"r2\"]\nmin_reviewers = 1\n", 1)
	h := enginetest.New(t, r, roundScripts([]fake.Step{failStep(504)}))
	turn := submitExcusal(t, h)
	wantEnd(t, h, turn, engine.StateApproved, "approved_reduced:r1")
	xs := excusals(t, h, turn)
	if len(xs) != 1 || xs[0].Cause != "failed:uncertain:http_504" || xs[0].AttemptID == nil {
		t.Fatalf("excusals = %+v", xs)
	}
}

// A retry that cannot fit before the deadline excuses the reviewer.
func TestExcusalRoundRetryCannotFit(t *testing.T) {
	h := enginetest.New(t, excusalRoster("1"), roundScripts([]fake.Step{throttledAfter(7200_000)}), enginetest.WithRand(constReader(0)))
	turn := submitExcusal(t, h)
	wantEnd(t, h, turn, engine.StateApproved, "approved_reduced:r1")
	xs := excusals(t, h, turn)
	if len(xs) != 1 || xs[0].Cause != "failed:throttled:http_429" || xs[0].AttemptID == nil {
		t.Fatalf("excusals = %+v", xs)
	}
}

// A result of class local, rejected_request or bad_response is never excused.
func TestExcusalRoundNeverExcusedClasses(t *testing.T) {
	for _, class := range []transport.FailureClass{transport.FailureClassLocal, transport.FailureClassRejectedRequest, transport.FailureClassBadResponse} {
		h := enginetest.New(t, excusalRoster("1"), roundScripts([]fake.Step{excusalClassStep(class)}))
		turn := submitExcusal(t, h)
		row := waitEnded(t, h, turn)
		if row.TerminalState != engine.StateIncomplete || !strings.HasPrefix(row.TerminalReason, "reviewer_failed:r1:") {
			t.Fatalf("%s: ended %q %q", class, row.TerminalState, row.TerminalReason)
		}
		if n := len(excusals(t, h, turn)); n != 0 {
			t.Fatalf("%s: %d excusals", class, n)
		}
	}
}

// A verdict malformed twice is not excused, and neither is a repair that fails.
func TestExcusalRoundMalformedAndFailedRepair(t *testing.T) {
	bad := enginetest.Reply("not a verdict")
	h := enginetest.New(t, excusalRoster("1"), roundScripts([]fake.Step{bad, bad}))
	turn := submitExcusal(t, h)
	wantEnd(t, h, turn, engine.StateIncomplete, "malformed_twice:r1")
	if n := len(excusals(t, h, turn)); n != 0 {
		t.Fatalf("%d excusals", n)
	}

	h = enginetest.New(t, excusalRoster("1")+"\n[retry]\nmax = 0\n", roundScripts([]fake.Step{bad, failStep(401)}))
	turn = submitExcusal(t, h)
	row := waitEnded(t, h, turn)
	if row.TerminalState != engine.StateIncomplete || !strings.HasPrefix(row.TerminalReason, "reviewer_failed:r1:") {
		t.Fatalf("failed repair ended %q %q", row.TerminalState, row.TerminalReason)
	}
	if n := len(excusals(t, h, turn)); n != 0 {
		t.Fatalf("%d excusals after a failed repair", n)
	}
}

// An excusal that breaks the floor ends the turn at once.
func TestExcusalRoundFloor(t *testing.T) {
	scripts := approvers()
	scripts["r1"], scripts["r2"] = []fake.Step{failStep(401)}, []fake.Step{failStep(401)}
	h := enginetest.New(t, excusalRoster("1")+"\n[retry]\nmax = 0\n", scripts)
	turn := submitExcusal(t, h)
	wantEnd(t, h, turn, engine.StateIncomplete, "reviewers_unavailable:0/1")
	if n := len(excusals(t, h, turn)); n != 2 {
		t.Fatalf("%d excusals, want 2", n)
	}

	// min_reviewers 2 of 2 is the full set: nothing is excused.
	h = enginetest.New(t, excusalRoster("2")+"\n[retry]\nmax = 0\n", roundScripts([]fake.Step{failStep(401)}))
	turn = submitExcusal(t, h)
	row := waitEnded(t, h, turn)
	if row.TerminalState != engine.StateIncomplete || len(excusals(t, h, turn)) != 0 {
		t.Fatalf("ended %q %q", row.TerminalState, row.TerminalReason)
	}
}

func queuedRoster(min string) string {
	r := restartRoster([]rpart{author(),
		{id: "r1", endpoint: "local2", model: "llama3", pool: "p"},
		{id: "r2", endpoint: "local", model: "llama3", pool: "p"}},
		map[string]string{"p": "concurrency = 1\n"})
	return strings.Replace(r, "required_reviewers = [\"r1\", \"r2\"]\n", "required_reviewers = [\"r1\", \"r2\"]\nmin_reviewers = "+min+"\n", 1)
}

// A queued first dispatch removed by a suspension is excused with no attempt.
func TestExcusalRoundQueuedDispatchSuspended(t *testing.T) {
	h := enginetest.New(t, queuedRoster("1"), approvers("r1", "r2"), enginetest.WithRand(constReader(0)))
	reviewerCooldown(t, h, h.Clock.Now().UTC().Add(5*time.Minute), false)
	turn := submitExcusal(t, h)
	waitFor(t, "r2 sent past the cooling r1", func() bool { return len(h.Adapters["r2"].Calls()) == 1 })
	suspendRow(t, h, "local2", "llama3", "operator")
	h.Engine.FlushSuspended()
	wantEnd(t, h, turn, engine.StateApproved, "approved_reduced:r1")
	xs := excusals(t, h, turn)
	if len(xs) != 1 || xs[0].Cause != "suspended:operator" || xs[0].AttemptID != nil {
		t.Fatalf("excusals = %+v", xs)
	}
	if n := len(h.Adapters["r1"].Calls()); n != 0 {
		t.Fatalf("r1 calls = %d", n)
	}
}

// A repair that cannot be sent because the reviewer is suspended ends the turn.
func TestExcusalRoundRepairSuspended(t *testing.T) {
	h := enginetest.New(t, excusalRoster("1"), roundScripts([]fake.Step{enginetest.Reply("not a verdict")}))
	h.Engine.SetBeforeStartHook(func(p string) {
		if p == "r1" && len(h.Adapters["r1"].Calls()) == 1 {
			suspendRow(t, h, "local2", "llama3", "operator")
		}
	})
	turn := submitExcusal(t, h)
	wantEnd(t, h, turn, engine.StateIncomplete, "reviewer_failed:r1:suspended")
	if n := len(excusals(t, h, turn)); n != 0 {
		t.Fatalf("%d excusals", n)
	}
}

func lookupExcusalRoster() string {
	r := reviewerToolRoster("3", "0")
	r = strings.Replace(r, "[[endpoints]]", "[[participants]]\nid = \"r2\"\nmodel = \"llama2\"\nroute = \"api\"\nendpoint = \"local2\"\neligible_roles = [\"reviewer\"]\npool = \"default\"\naccept_unknown_truncation = true\n\n[[endpoints]]", 1)
	i := strings.Index(r, "[[endpoints]]")
	j := strings.Index(r[i:], "\n[presets.review]") + i
	ep := strings.Replace(strings.Replace(r[i:j], `name = "local"`, `name = "local2"`, 1), "11434", "11435", 1)
	r = r[:j] + "\n" + ep + r[j:]
	return strings.Replace(r, "required_reviewers = [\"reviewer\"]\ntools = [\"read\", \"write\"]", "required_reviewers = [\"reviewer\", \"r2\"]\nmin_reviewers = 1\ntools = [\"read\", \"write\"]", 1)
}

func lookupExcusalScripts(reviewer ...fake.Step) map[string][]fake.Step {
	return map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": reviewer,
		"r2":       {approveStep()},
	}
}

// A reviewer that becomes suspended after its tool step is excused with the
// tool step's attempt, and no continuation attempt is created.
func TestExcusalRoundContinuationSuspended(t *testing.T) {
	dir := workspaceDir(t)
	var h *enginetest.Harness
	h = enginetest.New(t, lookupExcusalRoster(), lookupExcusalScripts(lookupStep(readCall("r1")), approveStep()),
		enginetest.WithBeforeToolEffect(func(turnID, attemptID, name string) {
			suspendRow(t, h, "local", "llama3", "operator")
		}))
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "approved_reduced:reviewer")
	checkContinuationExcusal(t, h, reply.TurnID)
}

// The same for one that becomes suspended while its continuation is queued.
func TestExcusalRoundQueuedContinuationSuspended(t *testing.T) {
	dir := workspaceDir(t)
	h := enginetest.New(t, lookupExcusalRoster(), lookupExcusalScripts(lookupStep(readCall("r1")), approveStep()))
	h.Engine.SetBeforeStartHook(func(p string) {
		if p == "reviewer" && len(h.Adapters["reviewer"].Calls()) == 1 {
			suspendRow(t, h, "local", "llama3", "operator")
		}
	})
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "approved_reduced:reviewer")
	checkContinuationExcusal(t, h, reply.TurnID)
}

func checkContinuationExcusal(t *testing.T, h *enginetest.Harness, turn string) {
	t.Helper()
	xs := excusals(t, h, turn)
	reqs := requestsOf(h, "reviewer")
	if len(reqs) != 1 {
		t.Fatalf("%d reviewer requests, want only the tool step's", len(reqs))
	}
	if len(xs) != 1 || xs[0].Cause != "suspended:operator" || xs[0].AttemptID == nil || *xs[0].AttemptID != reqs[0].Envelope.AttemptID {
		t.Fatalf("excusals = %+v, want the tool step's attempt", xs)
	}
}

// A continuation that is sent and returns a malformed verdict twice is not
// excused.
func TestExcusalRoundContinuationMalformedTwice(t *testing.T) {
	dir := workspaceDir(t)
	bad := enginetest.Reply("not a verdict")
	h := enginetest.New(t, lookupExcusalRoster(), lookupExcusalScripts(lookupStep(readCall("r1")), bad, bad))
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "malformed_twice:reviewer")
	if n := len(excusals(t, h, reply.TurnID)); n != 0 {
		t.Fatalf("%d excusals", n)
	}
}

// A continuation that cannot be sent for a cooldown past the deadline is
// excused with cause cooldown; suspended wins when both hold.
func TestExcusalRoundContinuationCooling(t *testing.T) {
	for _, both := range []bool{false, true} {
		dir := workspaceDir(t)
		var h *enginetest.Harness
		h = enginetest.New(t, lookupExcusalRoster(), lookupExcusalScripts(lookupStep(readCall("r1")), approveStep()),
			enginetest.WithBeforeToolEffect(func(turnID, attemptID, name string) {
				const key = "origin:http://localhost:11434|cred:"
				now := h.Clock.Now().UTC()
				cooldownAt(t, h, key, now.Add(2*time.Hour))
				if both {
					suspendRow(t, h, "local", "llama3", "quota")
				}
			}))
		reply, err := h.Engine.Submit(toolReq("s1", "readreview", dir))
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "approved_reduced:reviewer")
		want := "cooldown"
		if both {
			want = "suspended:quota"
		}
		xs := excusals(t, h, reply.TurnID)
		if len(xs) != 1 || xs[0].Cause != want || xs[0].AttemptID == nil {
			t.Fatalf("both=%v: excusals = %+v", both, xs)
		}
	}
}

func cooldownAt(t *testing.T, h *enginetest.Harness, key string, at time.Time) {
	t.Helper()
	err := h.Store.Tx(func(tx *journal.Tx) error {
		return tx.RecordCooldown(journal.Cooldown{ScopeKey: key, Identity: key, Model: journal.WholeScopeModel, NotBefore: at, Cause: "throttled", ObservedAt: h.Clock.Now().UTC()})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func noExcusals(t *testing.T, h *enginetest.Harness, turn, name string) {
	t.Helper()
	if n := len(excusals(t, h, turn)); n != 0 {
		t.Fatalf("%s: %d excusals", name, n)
	}
}

// A truncated or refused result fails the gate; with excusal enabled it ends the
// turn as v4 does and excuses nobody.
func TestExcusalRoundGateFailureNotExcused(t *testing.T) {
	for _, status := range []transport.CompletionStatus{transport.StatusTruncated, transport.StatusRefused} {
		step := fake.Step{Kind: fake.StepKindReply, Text: "x", Status: status, TransportStatus: transport.TransportStatusOK}
		h := enginetest.New(t, excusalRoster("1"), roundScripts([]fake.Step{step}))
		turn := submitExcusal(t, h)
		wantEnd(t, h, turn, engine.StateIncomplete, "reviewer_failed:r1:"+string(status))
		noExcusals(t, h, turn, string(status))
	}
}

// Retries that run out are a final failure: the reviewer is excused with the
// class and status of the last attempt.
func TestExcusalRoundRetriesExhausted(t *testing.T) {
	h := enginetest.New(t, excusalRoster("1")+"\n[retry]\nmax = 2\n",
		roundScripts([]fake.Step{failStep(500), failStep(500), failStep(500)}), enginetest.WithRand(constReader(0)))
	turn := submitExcusal(t, h)
	waitFor(t, "turn ended", func() bool {
		h.Clock.Advance(10 * time.Second)
		row, err := h.Store.GetTurn(turn)
		return err == nil && row.TerminalState != ""
	})
	wantEnd(t, h, turn, engine.StateApproved, "approved_reduced:r1")
	xs := excusals(t, h, turn)
	if len(xs) != 1 || xs[0].Cause != "failed:server_fault:http_500" || xs[0].AttemptID == nil {
		t.Fatalf("excusals = %+v", xs)
	}
	if n := len(h.Adapters["r1"].Calls()); n < 2 {
		t.Fatalf("r1 calls = %d, want a retry", n)
	}
}

// A reviewer ended while waiting, because it became suspended, is excused.
func TestExcusalRoundWaitingSuspended(t *testing.T) {
	h := enginetest.New(t, excusalRoster("1"), roundScripts([]fake.Step{throttledAfter(5000), approveStep()}), enginetest.WithRand(constReader(0)))
	turn := submitExcusal(t, h)
	awaitWaits(t, h, 1)
	suspendRow(t, h, "local2", "llama3", "operator")
	h.Engine.FlushSuspended()
	wantEnd(t, h, turn, engine.StateApproved, "approved_reduced:r1")
	xs := excusals(t, h, turn)
	if len(xs) != 1 || xs[0].Cause != "failed:throttled:http_429" || xs[0].AttemptID == nil {
		t.Fatalf("excusals = %+v", xs)
	}
}

// A repair that cannot be sent because the reviewer is cooling past the
// deadline ends the turn reviewer_failed:<participant>:rate_limited.
func TestExcusalRoundRepairCooling(t *testing.T) {
	h := enginetest.New(t, excusalRoster("1"), roundScripts([]fake.Step{enginetest.Reply("not a verdict")}))
	h.Engine.SetBeforeStartHook(func(p string) {
		if p == "r1" && len(h.Adapters["r1"].Calls()) == 1 {
			reviewerCooldown(t, h, h.Clock.Now().UTC().Add(2*time.Hour), false)
		}
	})
	turn := submitExcusal(t, h)
	wantEnd(t, h, turn, engine.StateIncomplete, "reviewer_failed:r1:rate_limited")
	noExcusals(t, h, turn, "repair cooling")
}

// A passed attempt deadline is not excused.
func TestExcusalRoundDeadlineNotExcused(t *testing.T) {
	h := enginetest.New(t, excusalRoster("1"), roundScripts([]fake.Step{throttledAfter(5000), approveStep()}), enginetest.WithRand(constReader(0)))
	advanced := make(chan struct{})
	h.Engine.SetBeforeSendHook(func(id string) {
		calls := h.Adapters["r1"].Calls()
		if len(calls) == 1 && calls[0].Request.Envelope.AttemptID == id {
			<-advanced
			h.Clock.Jump(301 * time.Second)
		}
	})
	turn := submitExcusal(t, h)
	awaitWaits(t, h, 1)
	h.Clock.Advance(5 * time.Second)
	close(advanced)
	id := h.Adapters["r1"].Calls()[0].Request.Envelope.AttemptID
	wantEnd(t, h, turn, engine.StateIncomplete, "deadline:attempt:"+id)
	noExcusals(t, h, turn, "deadline")
}

// A reviewer refused its reservation is not excused.
func TestExcusalRoundReservationRefusedNotExcused(t *testing.T) {
	scripts := roundScripts([]fake.Step{approveStep()})
	scripts["author"] = []fake.Step{enginetest.Reply(strings.Repeat("a", 30000))}
	h := enginetest.New(t, excusalRoster("1"), scripts, enginetest.WithContextBound("r1", 30000))
	turn := submitExcusal(t, h)
	wantEnd(t, h, turn, engine.StateIncomplete, "budget:context:r1")
	noExcusals(t, h, turn, "reservation")
}

// A third bad_response that also suspends the member ends the turn as v4 does.
func TestExcusalRoundThirdBadResponseSuspends(t *testing.T) {
	bad := statusStep(200, transport.TransportStatusMalformedBody, transport.FailureClassBadResponse)
	scripts := roundScripts([]fake.Step{bad, bad, bad})
	scripts["r2"] = []fake.Step{approveStep(), approveStep(), approveStep()}
	scripts["author"] = []fake.Step{enginetest.Reply(authorText), enginetest.Reply(authorText), enginetest.Reply(authorText)}
	h := enginetest.New(t, excusalRoster("1")+"\n[retry]\nmax = 0\n", scripts)
	var turn string
	for i := range 3 {
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s" + string(rune('1'+i)), Input: "what is the answer?"})
		if err != nil {
			t.Fatal(err)
		}
		turn = reply.TurnID
		waitEnded(t, h, turn)
		waitFor(t, "slots given back", func() bool { return h.Engine.Inflight("r1") == 0 && h.Engine.Inflight("r2") == 0 })
	}
	row := waitEnded(t, h, turn)
	if row.TerminalState != engine.StateIncomplete || !strings.HasPrefix(row.TerminalReason, "reviewer_failed:r1:") {
		t.Fatalf("ended %q %q", row.TerminalState, row.TerminalReason)
	}
	noExcusals(t, h, turn, "third bad_response")
	if m := healthRow(t, h, "local2", "llama3"); m.State != journal.HealthSuspended || m.Cause != "bad_response" {
		t.Fatalf("row = %+v", m)
	}
}
