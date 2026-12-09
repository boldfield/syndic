package engine_test

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// coolModel records a cooldown of the endpoint local's key, for model, ending
// at at.
func coolModel(t *testing.T, h *enginetest.Harness, endpointKey, model string, at time.Time) {
	t.Helper()
	err := h.Store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordCooldownReport(journal.Cooldown{
			ScopeKey: endpointKey, Identity: endpointKey, Model: model,
			NotBefore: at, Cause: "throttled", ObservedAt: h.Clock.Now().UTC(),
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

const local2Key = "origin:http://localhost:11435|cred:"

// A submit whose author is suspended is refused author_unavailable with the
// cause, and no turn is created.
func TestSubmitRefusedForASuspendedAuthor(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, authorScript(enginetest.Reply("fine")))
	suspendRow(t, h, "local", "llama2", "quota")
	_, err := h.Engine.Submit(soloReq("s1"))
	we := wantRefusal(t, err, wire.ErrorCodeAuthorUnavailable)
	if we.Participant == nil || *we.Participant != "author" || we.Cause == nil || *we.Cause != "quota" {
		t.Fatalf("refusal = %+v", we)
	}
	if _, found, _ := h.Store.FindSubmission("s1"); found {
		t.Fatal("a refused submit created a turn")
	}
	if n := authorCalls(h); n != 0 {
		t.Fatalf("%d calls to a suspended author", n)
	}
}

// A submit whose author's cooldown ends after the turn's deadline, or is
// unbounded, is refused rate_limited and creates no turn.
func TestSubmitRefusedForAnAuthorCoolingPastTheDeadline(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, authorScript(enginetest.Reply("fine")))
	at := h.Clock.Now().UTC().Add(time.Hour)
	coolModel(t, h, localKey, journal.WholeScopeModel, at)
	_, err := h.Engine.Submit(soloReq("s1"))
	we := wantRefusal(t, err, wire.ErrorCodeAuthorUnavailable)
	if we.Cause == nil || *we.Cause != "rate_limited" || we.Until == nil || *we.Until != at.Format(time.RFC3339Nano) {
		t.Fatalf("refusal = %+v", we)
	}
	if _, found, _ := h.Store.FindSubmission("s1"); found {
		t.Fatal("a refused submit created a turn")
	}
}

// A submit whose author's cooldown ends before the turn's deadline is
// accepted and waits for it.
func TestSubmitAcceptedForAnAuthorCoolingWithinTheDeadline(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, authorScript(enginetest.Reply("fine")))
	coolModel(t, h, localKey, journal.WholeScopeModel, h.Clock.Now().UTC().Add(10*time.Second))
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if n := authorCalls(h); n != 0 {
		t.Fatalf("%d calls before the cooldown ended", n)
	}
	h.Clock.Advance(10 * time.Second)
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
}

// Terminal delivery to a member that is cooling or suspended at delivery time
// is recorded not_sent, never sent and never retried; the others are sent.
func TestDeliveryNotSentToACoolingOrSuspendedMember(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"cooling", "not_sent:rate_limited"},
		{"suspended", "not_sent:suspended"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(engine.EnableDelivery())
			var h *enginetest.Harness
			r2 := verdictStep(func(hash, attempt string) string {
				if tc.name == "cooling" {
					coolModel(t, h, local2Key, journal.WholeScopeModel, h.Clock.Now().UTC().Add(time.Hour))
				} else {
					suspendRow(t, h, "local2", "*", "quota")
				}
				return fake.VerdictApprove(hash, attempt)
			})
			scripts := map[string][]fake.Step{
				"author": {enginetest.Reply(authorText), ack()},
				"r1":     {approveStep(), ack()},
				"r2":     {r2, ack()},
			}
			h = enginetest.New(t, twoScopeReviewers(), scripts)
			turnID := submitReview(t, h, "s1")
			wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
			got := waitDeliveries(t, h, turnID, 3)
			for _, a := range got {
				ts := ""
				if a.TransportStatus != nil {
					ts = *a.TransportStatus
				}
				if (a.Participant == "r2") != (ts == tc.want) {
					t.Fatalf("delivery to %s has transport status %q", a.Participant, ts)
				}
			}
			if n := len(deliveryCalls(h, "r2")); n != 0 {
				t.Fatalf("r2 adapter called %d times for a delivery", n)
			}
			if n := len(deliveryCalls(h, "r1")); n != 1 {
				t.Fatalf("r1 delivery calls = %d, want 1", n)
			}
		})
	}
}

// A referee cooling past the calling attempt's deadline denies without a
// dispatch; one whose cooldown ends first is waited for.
func TestRefereeCoolingDeniesOrWaits(t *testing.T) {
	for _, k := range heldKinds() {
		hh := startHeld(t, heldSetup{scripts: map[string][]fake.Step{"author": stepScript(k, []heldCall{callHeld})}})
		coolModel(t, hh.Harness, localKey, "refmodel", hh.Clock.Now().UTC().Add(time.Hour))
		turnID := hh.submit(t, k, "s1")
		hh.settle(t, turnID)
		ds := hh.decisions(t, k, turnID)
		if len(ds) != 1 || ds[0].verdict != journal.RefereeDeny || ds[0].reason != "referee_unavailable" {
			t.Fatalf("%s: decisions %+v, want one deny with reason referee_unavailable", k.name, ds)
		}
		if n := len(refereeAttempts(t, hh.Harness, turnID)); n != 0 {
			t.Fatalf("%s: %d referee requests sent while cooling", k.name, n)
		}
	}
	for _, k := range heldKinds() {
		hh := startHeld(t, heldSetup{scripts: map[string][]fake.Step{"author": stepScript(k, []heldCall{callAllowed})}})
		coolModel(t, hh.Harness, localKey, "refmodel", hh.Clock.Now().UTC().Add(10*time.Second))
		turnID := hh.submit(t, k, "s1")
		time.Sleep(100 * time.Millisecond)
		if n := len(refereeAttempts(t, hh.Harness, turnID)); n != 0 {
			t.Fatalf("%s: %d referee requests sent before the cooldown ended", k.name, n)
		}
		hh.Clock.Advance(10 * time.Second)
		wantStep(t, hh, k, turnID, 0, []heldCall{callAllowed})
		hh.settle(t, turnID)
	}
}

// A cooldown that begins after the referee's gate has read, and before the
// Tx that begins its request, stops that send: the request waits.
func TestRefereeCooldownAfterGateStopsSend(t *testing.T) {
	for _, k := range heldKinds() {
		hh := startHeld(t, heldSetup{scripts: map[string][]fake.Step{"author": stepScript(k, []heldCall{callAllowed})}})
		var fired atomic.Bool
		hh.Engine.SetBeforeRefereeBeginHook(func() {
			if fired.Swap(true) {
				return
			}
			coolModel(t, hh.Harness, localKey, "refmodel", hh.Clock.Now().UTC().Add(10*time.Second))
		})
		turnID := hh.submit(t, k, "s1")
		for i := 0; i < 200 && !fired.Load(); i++ {
			time.Sleep(10 * time.Millisecond)
		}
		if !fired.Load() {
			t.Fatalf("%s: the hook never ran", k.name)
		}
		if n := len(refereeAttempts(t, hh.Harness, turnID)); n != 0 {
			t.Fatalf("%s: %d referee requests sent into a cooldown", k.name, n)
		}
		hh.Clock.Advance(10 * time.Second)
		wantStep(t, hh, k, turnID, 0, []heldCall{callAllowed})
		hh.settle(t, turnID)
	}
}
