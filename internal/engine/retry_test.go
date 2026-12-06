package engine_test

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// constReader is a random source that yields one byte forever: 0 adds no
// jitter, 0xff the most.
type constReader byte

func (c constReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(c)
	}
	return len(p), nil
}

var _ io.Reader = constReader(0)

func httpStep(code int) fake.Step {
	return fake.Step{
		Kind: fake.StepKindReply, Status: transport.StatusError,
		TransportStatus: fmt.Sprintf("http_%d", code), HTTPStatus: code,
	}
}

func throttledAfter(ms int64) fake.Step {
	s := httpStep(429)
	s.ServerWait = transport.ServerWait{Kind: transport.ServerWaitDuration, Millis: ms}
	return s
}

func waitEvents(h *enginetest.Harness) []*wire.EvAttemptWait {
	var out []*wire.EvAttemptWait
	for _, ev := range h.Events() {
		if w, ok := ev.Payload.(*wire.EvAttemptWait); ok {
			out = append(out, w)
		}
	}
	return out
}

// awaitEvents blocks until n events of the kind have been emitted, on the
// hub's subscription rather than by polling.
func awaitEvents(t *testing.T, h *enginetest.Harness, kind string, n int) {
	t.Helper()
	sub, _, err := h.Hub.Subscribe(0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for seen := 0; seen < n; {
		ev, err := sub.Next(ctx)
		if err != nil {
			t.Fatalf("waiting for %d %s events: %v", n, kind, err)
		}
		if ev.Kind == kind {
			seen++
		}
	}
}

// awaitWaits blocks until n attempt_wait events have been emitted.
func awaitWaits(t *testing.T, h *enginetest.Harness, n int) []*wire.EvAttemptWait {
	t.Helper()
	awaitEvents(t, h, wire.EventKindAttemptWait, n)
	return waitEvents(h)
}

func authorCalls(h *enginetest.Harness) int { return len(h.Adapters["author"].Calls()) }

// A 429 with Retry-After: 2 is retried once after 2 s, with one attempt_wait at
// the result and one new dispatch row at the send.
func TestRetryAfterWaitsWithoutADispatch(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(2000), enginetest.Reply("fine")}},
		enginetest.WithRand(constReader(0)))
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waits := awaitWaits(t, h, 1)
	w := waits[0]
	if w.N != 1 || w.Class != "throttled" || w.TransportStatus != "http_429" || w.DelayMs != 2000 || w.ServerWaitMs == nil || *w.ServerWaitMs != 2000 {
		t.Fatalf("attempt_wait = %+v", w)
	}
	a := attemptRow(t, h, reply.TurnID)
	if a.State != "waiting" || (a.RetryCount != nil && *a.RetryCount != 0) {
		t.Fatalf("waiting attempt: state %q retry_count %v", a.State, a.RetryCount)
	}
	if n := dispatchRows(t, h, a.ID); n != 1 {
		t.Fatalf("%d dispatch rows while waiting, want 1", n)
	}
	h.Clock.Advance(1999 * time.Millisecond)
	if n := authorCalls(h); n != 1 {
		t.Fatalf("calls = %d before 2 s, want 1", n)
	}
	h.Clock.Advance(time.Millisecond)
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	if n := authorCalls(h); n != 2 {
		t.Fatalf("calls = %d, want 2", n)
	}
	a = getAttempt(t, h, a.ID)
	if a.RetryCount == nil || *a.RetryCount != 1 {
		t.Fatalf("retry_count = %v", a.RetryCount)
	}
	if n := dispatchRows(t, h, a.ID); n != 2 {
		t.Fatalf("%d dispatch rows, want 2", n)
	}
	if n := len(waitEvents(h)); n != 1 {
		t.Fatalf("%d attempt_wait events, want 1", n)
	}
}

// Jitter only lengthens a delay, by at most a quarter.
func TestRetryJitterOnlyLengthens(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(2000), enginetest.Reply("fine")}},
		enginetest.WithRand(constReader(0xff)))
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	w := awaitWaits(t, h, 1)[0]
	if w.DelayMs < 2000 || w.DelayMs > 2500 {
		t.Fatalf("delay_ms = %d, want within [2000, 2500]", w.DelayMs)
	}
	if w.ServerWaitMs == nil || *w.ServerWaitMs != 2000 {
		t.Fatalf("server_wait_ms = %v", w.ServerWaitMs)
	}
	h.Clock.Advance(time.Duration(w.DelayMs) * time.Millisecond)
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
}

// With no server-stated wait the delay is base x 2^(n-1), capped, plus jitter.
func TestRetryBackoffDoublesAndCaps(t *testing.T) {
	roster := enginetest.RosterTOML + "\n[retry]\nbase = \"1s\"\nmax_delay = \"3s\"\nmax = 3\n"
	h := enginetest.New(t, roster, map[string][]fake.Step{"author": {httpStep(429), httpStep(429), httpStep(429), enginetest.Reply("fine")}},
		enginetest.WithRand(constReader(0xff)))
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	bases := []int64{1000, 2000, 3000}
	for n, base := range bases {
		w := awaitWaits(t, h, n+1)[n]
		if w.N != n+1 || w.DelayMs < base || w.DelayMs > base+base/4 || w.ServerWaitMs != nil {
			t.Fatalf("wait %d = %+v, want delay in [%d, %d]", n+1, w, base, base+base/4)
		}
		h.Clock.Advance(time.Duration(w.DelayMs) * time.Millisecond)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
}

// retry.max bounds retries over all classes together.
func TestRetryMaxBoundsAllClasses(t *testing.T) {
	roster := retryRoster("1ms", "max = 2")
	h := enginetest.New(t, roster, map[string][]fake.Step{"author": {
		transportStep(transport.TransportStatusUnreachable, transport.StatusError), httpStep(429), httpStep(429), enginetest.Reply("never asked"),
	}})
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	advanceUntilCalls(t, h, "author", 3)
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "author_failed:http_429")
	if n := authorCalls(h); n != 3 {
		t.Fatalf("calls = %d, want 3", n)
	}
	a := attemptRow(t, h, reply.TurnID)
	if a.Status == nil || *a.Status != "error" || a.RetryCount == nil || *a.RetryCount != 2 {
		t.Fatalf("attempt status %v retry_count %v", a.Status, a.RetryCount)
	}
	if n := dispatchRows(t, h, a.ID); n != 3 {
		t.Fatalf("%d dispatch rows, want 3", n)
	}
}

// max_after_possible_work bounds the retries that follow a server_fault.
func TestRetryMaxAfterPossibleWork(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra string
		calls int
	}{
		{"default of one", "", 2},
		{"zero", "max_after_possible_work = 0", 1},
		{"two", "max_after_possible_work = 2", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, retryRoster("1ms", tc.extra), map[string][]fake.Step{"author": {
				httpStep(500), httpStep(500), httpStep(500), enginetest.Reply("never asked"),
			}})
			reply, err := h.Engine.Submit(soloReq("s1"))
			if err != nil {
				t.Fatal(err)
			}
			advanceUntilCalls(t, h, "author", tc.calls)
			wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "author_failed:http_500")
			if n := authorCalls(h); n != tc.calls {
				t.Fatalf("calls = %d, want %d", n, tc.calls)
			}
			a := attemptRow(t, h, reply.TurnID)
			if a.Status == nil || *a.Status != "error" {
				t.Fatalf("attempt status %v", a.Status)
			}
		})
	}
}

// A server_fault does not use up the allowance of the other classes.
func TestRetryServerFaultThenThrottled(t *testing.T) {
	h := enginetest.New(t, retryRoster("1ms", ""), map[string][]fake.Step{"author": {
		httpStep(500), httpStep(429), httpStep(429), enginetest.Reply("fine"),
	}})
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	advanceUntilCalls(t, h, "author", 4)
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
}

// No other class is retried, nor is a result with NoRetry; only uncertain
// opens a hold.
func TestRetryNeverForTheOtherClasses(t *testing.T) {
	noRetry := httpStep(429)
	noRetry.NoRetry = true
	cases := []struct {
		name string
		step fake.Step
		hold bool
		want string
	}{
		{"local", fake.Step{Kind: fake.StepKindReply, Status: transport.StatusError, TransportStatus: "http_400", FailureClass: transport.FailureClassLocal}, false, "http_400"},
		{"quota", fake.Step{Kind: fake.StepKindReply, Status: transport.StatusError, TransportStatus: "http_429", FailureClass: transport.FailureClassQuota}, false, "http_429"},
		{"rejected_config", fake.Step{Kind: fake.StepKindReply, Status: transport.StatusError, TransportStatus: "http_404", FailureClass: transport.FailureClassRejectedConfig}, false, "http_404"},
		{"rejected_request", fake.Step{Kind: fake.StepKindReply, Status: transport.StatusError, TransportStatus: "http_400", FailureClass: transport.FailureClassRejectedRequest}, false, "http_400"},
		{"bad_response", fake.Step{Kind: fake.StepKindReply, Status: transport.StatusError, TransportStatus: "http_200", FailureClass: transport.FailureClassBadResponse}, false, "http_200"},
		{"uncertain 502", fake.Step{Kind: fake.StepKindReply, Status: transport.StatusInterrupted, TransportStatus: "http_502", FailureClass: transport.FailureClassUncertain}, true, "http_502"},
		{"uncertain 504", fake.Step{Kind: fake.StepKindReply, Status: transport.StatusInterrupted, TransportStatus: "http_504", FailureClass: transport.FailureClassUncertain}, true, "http_504"},
		{"NoRetry on a throttled", noRetry, false, "http_429"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, retryRoster("1ms", ""), map[string][]fake.Step{"author": {tc.step, enginetest.Reply("never asked")}})
			reply, err := h.Engine.Submit(soloReq("s1"))
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "author_failed:"+tc.want)
			if n := authorCalls(h); n != 1 {
				t.Fatalf("calls = %d, want 1", n)
			}
			if n := len(waitEvents(h)); n != 0 {
				t.Fatalf("%d attempt_wait events", n)
			}
			a := attemptRow(t, h, reply.TurnID)
			if n := dispatchRows(t, h, a.ID); n != 1 {
				t.Fatalf("%d dispatch rows", n)
			}
			if _, found := getHold(t, h, a.ID); found != tc.hold {
				t.Fatalf("hold = %v, want %v", found, tc.hold)
			}
		})
	}
}

// A retry that would be sent at or after a deadline is not made, and a server
// wait that is too long or unbounded is not waited; each ends the attempt as a
// final failure of its class, not as a deadline.
func TestRetryCannotFit(t *testing.T) {
	unbounded := httpStep(429)
	unbounded.ServerWait = transport.ServerWait{Kind: transport.ServerWaitUnbounded}
	// The turn's deadline caps an attempt's, so the two are equal here.
	turnShort := strings.Replace(strings.Replace(enginetest.RosterTOML, `turn        = "900s"`, `turn        = "100s"`, 1), `attempt     = "300s"`, `attempt     = "100s"`, 1)
	cases := []struct {
		name   string
		roster string
		step   fake.Step
	}{
		{"attempt deadline", enginetest.RosterTOML + "\n[retry]\nmax_server_wait = \"1000s\"\n", throttledAfter(300_000)},
		{"turn deadline", turnShort + "\n[retry]\nmax_server_wait = \"1000s\"\n", throttledAfter(100_000)},
		{"server wait above the limit", enginetest.RosterTOML, throttledAfter(121_000)},
		{"unbounded server wait", enginetest.RosterTOML, unbounded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, tc.roster, map[string][]fake.Step{"author": {tc.step, enginetest.Reply("never asked")}})
			reply, err := h.Engine.Submit(soloReq("s1"))
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "author_failed:http_429")
			if n := authorCalls(h); n != 1 {
				t.Fatalf("calls = %d, want 1", n)
			}
			if n := len(waitEvents(h)); n != 0 {
				t.Fatalf("%d attempt_wait events", n)
			}
			a := attemptRow(t, h, reply.TurnID)
			if a.Status == nil || *a.Status != "error" {
				t.Fatalf("attempt status %v, want error", a.Status)
			}
		})
	}
}

// With a pool concurrency of 1, another member of the pool is dispatched while
// the first waits: a waiting attempt holds no slot.
func TestRetryWaitFreesThePoolSlot(t *testing.T) {
	roster := schedRoster("300s", "900s", []reviewer{{"r1", "p"}, {"r2", "p"}}, map[string]int{"p": 1}, "")
	scripts := approvers("r1", "r2")
	scripts["r1"] = []fake.Step{throttledAfter(5000), approveStep()}
	h := enginetest.New(t, roster, scripts, enginetest.WithRand(constReader(0)))
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"})
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	awaitEvents(t, h, wire.EventKindAttemptCompleted, 2) // the author and r2; r1 is waiting
	if len(h.Adapters["r2"].Calls()) == 0 {
		t.Fatal("r2 was not dispatched while r1 waited")
	}
	if n := len(h.Adapters["r1"].Calls()); n != 1 {
		t.Fatalf("r1 calls = %d while waiting, want 1", n)
	}
	h.Clock.Advance(5 * time.Second)
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	if n := len(h.Adapters["r1"].Calls()); n != 2 {
		t.Fatalf("r1 calls = %d, want 2", n)
	}
}

// A result with only the unreachable transport status is retried as the
// unreachable class: recorded on its dispatch row and named in the event.
func TestClasslessUnreachableIsRecordedAsUnreachable(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {transportStep(transport.TransportStatusUnreachable, transport.StatusError), enginetest.Reply("fine")}},
		enginetest.WithRand(constReader(0)))
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	w := awaitWaits(t, h, 1)[0]
	if w.Class != "unreachable" {
		t.Fatalf("attempt_wait class = %q", w.Class)
	}
	a := attemptRow(t, h, reply.TurnID)
	var class string
	if err := h.DB.Conn().QueryRow(`SELECT failure_class FROM attempt_dispatches WHERE attempt_id = ? AND dispatch_index = 0`, a.ID).Scan(&class); err != nil {
		t.Fatal(err)
	}
	if class != "unreachable" {
		t.Fatalf("dispatch failure_class = %q", class)
	}
	h.Clock.Advance(time.Duration(w.DelayMs) * time.Millisecond)
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
}
