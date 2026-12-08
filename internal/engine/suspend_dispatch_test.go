package engine_test

import (
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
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
		reply, err := h.Engine.Submit(soloReq("s1"))
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "author_failed:suspended")
		if n := authorCalls(h); n != 0 {
			t.Fatalf("row %q: %d calls to a suspended member", row, n)
		}
		waitFor(t, "slot given back", func() bool { return h.Engine.Inflight("author") == 0 })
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
	suspendRow(t, h, "local", "llama2", "quota")
	after, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	if before.RosterHash != after.RosterHash {
		t.Fatalf("roster hash changed: %s -> %s", before.RosterHash, after.RosterHash)
	}
}
