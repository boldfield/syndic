package engine_test

import (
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

// suspendRow suspends the row of the endpoint's model, "*" for the endpoint
// row, with cause, as a result or the operator would.
func suspendRow(t *testing.T, h *enginetest.Harness, endpoint, model, cause string) {
	t.Helper()
	err := h.Store.Tx(func(tx *journal.Tx) error {
		now := h.Clock.Now().UTC()
		_, err := tx.SetHealthState(endpoint, model, journal.HealthSuspended, cause, now, 30*time.Second, now.Add(30*time.Second))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func healthStateOf(t *testing.T, h *enginetest.Harness, id string) string {
	t.Helper()
	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range st.Participants {
		if p.ID == id {
			return p.State
		}
	}
	t.Fatalf("no participant %s", id)
	return ""
}

// No attempt is dispatched to a member whose member row or endpoint row is
// suspended.
func TestNoDispatchToASuspendedMember(t *testing.T) {
	for _, row := range []string{"llama2", "*"} {
		h := enginetest.New(t, enginetest.RosterTOML, authorScript(enginetest.Reply("fine")))
		suspendRow(t, h, "local", row, "quota")
		_, err := h.Engine.Submit(soloReq("s1"))
		_ = wantRefusal(t, err, wire.ErrorCodeAuthorUnavailable)
		if n := authorCalls(h); n != 0 {
			t.Fatalf("row %q: %d calls to a suspended member", row, n)
		}
	}
}

// Each cause yields the wire state of the cause table, and a participant
// whose endpoint row is suspended shows that row's state first.
func TestParticipantStateIsThatOfItsSuspendedRow(t *testing.T) {
	want := map[string]string{
		"unreachable": "unreachable", "throttled": "rate_limited", "server_error": "server_error",
		"uncertain": "unknown", "bad_response": "bad_response", "quota": "quota",
		"unauthorized": "unauthorized", "model_unavailable": "model_unavailable", "operator": "suspended",
	}
	for cause, state := range want {
		h := enginetest.New(t, enginetest.RosterTOML, authorScript())
		if got := healthStateOf(t, h, "author"); got != "idle" {
			t.Fatalf("healthy participant is %q", got)
		}
		suspendRow(t, h, "local", "llama2", cause)
		if got := healthStateOf(t, h, "author"); got != state {
			t.Fatalf("member row cause %q shows %q, want %q", cause, got, state)
		}
		suspendRow(t, h, "local", "*", "quota")
		want := "quota"
		if got := healthStateOf(t, h, "author"); got != want {
			t.Fatalf("endpoint row suspended shows %q, want %q", got, want)
		}
	}
}

// A member that becomes suspended while its attempt is waiting ends that
// attempt at once.
func TestASuspensionEndsAWaitingAttempt(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(5000), enginetest.Reply("fine")}},
		enginetest.WithRand(constReader(0)))
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	suspendRow(t, h, "local", "llama2", "operator")
	h.Engine.FlushSuspended()
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "author_failed:http_429")
	if n := authorCalls(h); n != 1 {
		t.Fatalf("calls = %d, want 1: no retry goes to a suspended member", n)
	}
	a := attemptRow(t, h, reply.TurnID)
	if got := getAttempt(t, h, a.ID); got.State == "waiting" {
		t.Fatal("the attempt is still waiting")
	}
}

// A dispatch queued for a member that becomes suspended is removed from the
// queue and fails its turn with status suspended; its neighbour is unaffected.
func TestASuspensionRemovesAQueuedDispatch(t *testing.T) {
	roster := restartRoster([]rpart{author(),
		{id: "r1", endpoint: "local2", model: "llama3", pool: "p"},
		{id: "r2", endpoint: "local", model: "llama3", pool: "p"}},
		map[string]string{"p": "concurrency = 1\n"})
	h := enginetest.New(t, roster, approvers("r1", "r2"), enginetest.WithRand(constReader(0)))
	now := h.Clock.Now().UTC()
	err := h.Store.Tx(func(tx *journal.Tx) error {
		return tx.RecordCooldown(journal.Cooldown{
			ScopeKey: "origin:http://localhost:11435|cred:", Identity: "origin:http://localhost:11435|cred:",
			Model: journal.WholeScopeModel, NotBefore: now.Add(time.Hour), Cause: "throttled", ObservedAt: now,
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "r2 sent past the cooling r1", func() bool { return len(h.Adapters["r2"].Calls()) == 1 })
	suspendRow(t, h, "local2", "llama3", "operator")
	h.Engine.FlushSuspended()
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "reviewer_failed:r1:suspended")
	if n := len(h.Adapters["r1"].Calls()); n != 0 {
		t.Fatalf("r1 calls = %d, want 0", n)
	}
}

// A suspension is not in the manifest and never makes an unprobed
// participant usable.
func TestASuspensionChangesNoManifestHash(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, authorScript())
	before, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	manifestBefore := h.Engine.Hello().ManifestHash
	suspendRow(t, h, "local", "llama2", "quota")
	after, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	if before.RosterHash != after.RosterHash {
		t.Fatalf("roster hash changed: %s -> %s", before.RosterHash, after.RosterHash)
	}
	manifestAfter := h.Engine.Hello().ManifestHash
	if manifestBefore == nil || manifestAfter == nil || *manifestBefore != *manifestAfter {
		t.Fatalf("manifest hash changed: %v -> %v", manifestBefore, manifestAfter)
	}
}

// An unprobed participant on a healthy member is refused as v5 refuses it, and
// a suspension elsewhere does not make it usable.
func TestAnUnprobedParticipantStaysUnprobedUnderASuspension(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, authorScript(), enginetest.SkipProbe("author"))
	suspendRow(t, h, "local", "llama3", "operator")
	if got := healthStateOf(t, h, "author"); got != "unprobed" {
		t.Fatalf("state = %q, want unprobed", got)
	}
	_, err := h.Engine.Submit(soloReq("s1"))
	_ = wantRefusal(t, err, wire.ErrorCodeUnprobed)
	suspendRow(t, h, "local", "*", "quota")
	if got := healthStateOf(t, h, "author"); got != "unprobed" {
		t.Fatalf("state under a suspended endpoint = %q, want unprobed", got)
	}
}

// A request in flight is not cancelled by a suspension; its result is handled.
func TestASuspensionDoesNotCancelARequestInFlight(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, authorScript(enginetest.Reply("fine")))
	release := h.Hold("author")
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "request in flight", func() bool { return h.Engine.Inflight("author") == 1 })
	suspendRow(t, h, "local", "llama2", "operator")
	h.Engine.FlushSuspended()
	release()
	row := waitEnded(t, h, reply.TurnID)
	if row.TerminalReason != "" && strings.Contains(row.TerminalReason, "failed") {
		t.Fatalf("turn ended %s/%s: the request in flight was cancelled", row.TerminalState, row.TerminalReason)
	}
	if n := authorCalls(h); n != 1 {
		t.Fatalf("calls = %d, want 1", n)
	}
}

// What a client following the events is told is what Status shows.
func wantAnnouncedIsStatus(t *testing.T, h *enginetest.Harness, id, want string) {
	t.Helper()
	got := announcedStates(h, id)
	if len(got) == 0 || got[len(got)-1] != want {
		t.Fatalf("%s announced %v, want last %q", id, got, want)
	}
	if s := healthStateOf(t, h, id); s != want {
		t.Fatalf("%s status %q, want %q", id, s, want)
	}
}

// An exhausted unreachable attempt leaves the rows healthy: the client is told
// idle, not the attempt's failure.
func TestAnExhaustedUnreachableAttemptAnnouncesWhatTheRowsShow(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(0, transport.TransportStatusUnreachable, transport.FailureClassUnreachable)))
	soloTurns(t, h, 1)
	wantAnnouncedIsStatus(t, h, "author", "idle")
}

// A member row suspended through its streak is announced as suspended.
func TestAStreakSuspensionIsAnnounced(t *testing.T) {
	bad := func() fake.Step {
		return statusStep(200, transport.TransportStatusMalformedBody, transport.FailureClassBadResponse)
	}
	h := enginetest.New(t, noRetryRoster, authorScript(bad(), bad(), bad()))
	soloTurns(t, h, 3)
	wantAnnouncedIsStatus(t, h, "author", "bad_response")
}

// A suspended endpoint row is announced for the participants it covers that
// had no result of their own, and a neighbour queued on the endpoint is removed
// by the commit of the result that suspended it.
func TestASuspendedEndpointIsAnnouncedToItsNeighboursAndFlushesTheQueue(t *testing.T) {
	h := enginetest.New(t, noRetryRoster, authorScript(statusStep(401, transport.TransportStatusUnauthorized, transport.FailureClassRejectedConfig)))
	soloTurns(t, h, 1)
	wantAnnouncedIsStatus(t, h, "author", "unauthorized")
	wantAnnouncedIsStatus(t, h, "reviewer", "unauthorized")

	roster := restartRoster([]rpart{author(),
		{id: "r1", endpoint: "local", model: "llama3", pool: "p"},
		{id: "r2", endpoint: "local", model: "llama3", pool: "p"}},
		map[string]string{"p": "concurrency = 1\n"})
	unauthorized := statusStep(401, transport.TransportStatusUnauthorized, transport.FailureClassRejectedConfig)
	scripts := approvers("r1", "r2")
	scripts["r1"], scripts["r2"] = []fake.Step{unauthorized}, []fake.Step{unauthorized}
	h2 := enginetest.New(t, roster, scripts, enginetest.WithRand(constReader(0)))
	reply, err := h2.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"})
	if err != nil {
		t.Fatal(err)
	}
	row := waitEnded(t, h2, reply.TurnID)
	if row.TerminalState != engine.StateIncomplete {
		t.Fatalf("turn ended %s/%s", row.TerminalState, row.TerminalReason)
	}
	if n := len(h2.Adapters["r1"].Calls()) + len(h2.Adapters["r2"].Calls()); n != 1 {
		t.Fatalf("%d reviewer calls, want 1: the queued dispatch must not be sent to the suspended endpoint", n)
	}
	if ep := healthRow(t, h2, "local", "*"); ep.State != journal.HealthSuspended {
		t.Fatalf("endpoint row = %+v", ep)
	}
	// The neighbour that was queued and refused rests at the row's state.
	waitFor(t, "r2 rests at the row's state", func() bool { return healthStateOf(t, h2, "r2") == "unauthorized" })
	wantAnnouncedIsStatus(t, h2, "r2", "unauthorized")
}

// An attempt that a suspension ends while it waits had no result of its own:
// it counts for nothing toward either row's streak.
func TestAWaitingAttemptEndedByASuspensionCountsForNothing(t *testing.T) {
	for _, row := range []string{"llama2", "*"} {
		h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(5000), enginetest.Reply("fine")}},
			enginetest.WithRand(constReader(0)))
		reply, err := h.Engine.Submit(soloReq("s1"))
		if err != nil {
			t.Fatal(err)
		}
		awaitWaits(t, h, 1)
		before := [2]int{healthRow(t, h, "local", "llama2").Streak, healthRow(t, h, "local", "*").Streak}
		suspendRow(t, h, "local", row, "operator")
		h.Engine.FlushSuspended()
		wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "author_failed:http_429")
		after := [2]int{healthRow(t, h, "local", "llama2").Streak, healthRow(t, h, "local", "*").Streak}
		if before != after {
			t.Fatalf("row %q: streaks %v -> %v: the early end counted", row, before, after)
		}
	}
}

// A result that suspends a row ends, at the commit that records it, an
// attempt of another participant waiting for a member the row covers, while
// the turn stays open: the referee's 401 suspends the endpoint row, and the
// reviewer waiting there to retry ends at once with no further call.
func TestAResultThatSuspendsARowEndsANeighboursWait(t *testing.T) {
	unauthorized := statusStep(401, transport.TransportStatusUnauthorized, transport.FailureClassRejectedConfig)
	h := enginetest.New(t, refereeRoster(""), map[string][]fake.Step{
		// The referee runs through the author's adapter: its second step.
		"author":   {enginetest.Reply("the answer"), unauthorized},
		"reviewer": {throttledAfter(5000), enginetest.Reply("APPROVE")},
	}, append(refereeOpts(), enginetest.WithRand(constReader(0)))...)
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"})
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	// The reviewer's 429 put the endpoint under a cooldown the referee would
	// wait out; the clock stays where it is, so it is cleared.
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		_, err := tx.ClearCooldownsByScope(localKey)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	out, err := h.Engine.DispatchReferee(reply.TurnID, "reviewer", "call-1", tools.NameWebFetch, "https://example.com/")
	if err != nil || out.Allow {
		t.Fatalf("referee outcome %+v, err %v, want a deny", out, err)
	}
	if ep := healthRow(t, h, "local", "*"); ep.State != journal.HealthSuspended {
		t.Fatalf("endpoint row = %+v", ep)
	}
	// The clock is not advanced: only the flush can end the wait.
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "reviewer_failed:reviewer:http_429")
	if n := len(h.Adapters["reviewer"].Calls()); n != 1 {
		t.Fatalf("reviewer calls = %d, want 1: no retry goes to a suspended endpoint", n)
	}
}

// A result that suspends a row removes from the queue a neighbour's first
// dispatch on the member it covers, and the neighbour rests at the row's
// state, on the wire as in Status: r1 is in flight and r2 queued behind it
// when the referee's 401 suspends their endpoint.
func TestAQueuedDispatchRemovedByASuspensionAnnouncesTheRowsState(t *testing.T) {
	roster := refereeRosterOver(restartRoster([]rpart{author(),
		{id: "r1", endpoint: "local", model: "llama3", pool: "p"},
		{id: "r2", endpoint: "local", model: "llama3", pool: "p"}},
		map[string]string{"p": "concurrency = 1\n"}), "")
	unauthorized := statusStep(401, transport.TransportStatusUnauthorized, transport.FailureClassRejectedConfig)
	scripts := approvers("r1", "r2")
	// The referee runs through the author's adapter: its second step.
	scripts["author"] = []fake.Step{enginetest.Reply(authorText), unauthorized}
	h := enginetest.New(t, roster, scripts, append(refereeOpts(), enginetest.WithRand(constReader(0)))...)
	release := h.Hold("r1")
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"})
	if err != nil {
		t.Fatal(err)
	}
	waitParticipantState(t, h, "r1", "running")
	waitParticipantState(t, h, "r2", "queued")
	out, err := h.Engine.DispatchReferee(reply.TurnID, "r1", "call-1", tools.NameWebFetch, "https://example.com/")
	if err != nil || out.Allow {
		t.Fatalf("referee outcome %+v, err %v, want a deny", out, err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "reviewer_failed:r2:suspended")
	release()
	if n := len(h.Adapters["r2"].Calls()); n != 0 {
		t.Fatalf("r2 calls = %d, want 0: the queued dispatch must not be sent", n)
	}
	wantAnnouncedIsStatus(t, h, "r2", "unauthorized")
}

// A referee on an endpoint of its own whose endpoint row is suspended is not
// sent a request: the call is denied and its endpoint sees nothing.
func TestNoRefereeRequestToASuspendedEndpoint(t *testing.T) {
	h := enginetest.New(t, remoteRefereeRoster(), map[string][]fake.Step{
		"cloudauthor": {enginetest.Reply("final answer")},
		"refhost":     {allowReply()},
	}, append(refereeOpts(),
		enginetest.WithToolCalls("cloudauthor", transport.TriYes),
		enginetest.WithModelToolCalls("lan", "refmodel", transport.TriYes))...)
	suspendRow(t, h, "lan", "*", "operator")
	release := h.Hold("cloudauthor")
	preset := "cloudweb"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "question", Preset: &preset})
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(reply.TurnID, engine.StateAuthorDispatched)
	out, err := h.Engine.DispatchReferee(reply.TurnID, "cloudauthor", "call-1", tools.NameWebFetch, "https://example.com/")
	release()
	if err != nil || out.Allow || out.Cause != "suspended" {
		t.Fatalf("outcome %+v, err %v, want a deny for the suspension", out, err)
	}
	if n := len(requestsOf(h, "refhost")); n != 0 {
		t.Fatalf("%d requests reached the suspended referee endpoint", n)
	}
}
