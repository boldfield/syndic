package engine_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/wire"
)

func wantRequireTipRefusal(t *testing.T, err error) {
	t.Helper()
	we := wantRefusal(t, err, wire.ErrorCodeBadRequest)
	if we.Detail == nil || *we.Detail != wire.DetailRequireTip {
		t.Fatalf("detail = %v, want require_tip", we.Detail)
	}
}

// Section 5 line 10 (v28 delta): a wrong form is bad_request/require_tip,
// writes nothing, and is answered before deduplication; a well-formed member
// changes nothing else.
func TestRequireTipFaultRefusedBeforeDeduplication(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
	first, err := h.Engine.Submit(soloIn("s1", "q", nil))
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(first.TurnID, engine.StateSoloComplete)
	counts := tableCounts(t, h)

	bad := soloIn("fresh", "q", nil)
	bad.RequireTipFault = true
	_, err = h.Engine.Submit(bad)
	wantRequireTipRefusal(t, err)

	dup := soloIn("s1", "q", nil)
	dup.RequireTipFault = true
	_, err = h.Engine.Submit(dup)
	wantRequireTipRefusal(t, err)
	wantUnchanged(t, h, counts)

	// Missing submission_id is answered first.
	none := soloIn("", "q", nil)
	none.RequireTipFault = true
	_, err = h.Engine.Submit(none)
	we := wantRefusal(t, err, wire.ErrorCodeBadRequest)
	if we.Detail == nil || *we.Detail != "submission_id_required" {
		t.Fatalf("detail = %v", we.Detail)
	}

}

// Line 10: an engine that is probing answers probing to a faulty member.
func TestRequireTipFaultDuringProbingIsProbing(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	eng := env.newEngine(nil)
	var submitErr error
	once := sync.Once{}
	env.spies["author"].onProbe = func(string) {
		once.Do(func() {
			_, submitErr = eng.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q", RequireTipFault: true})
		})
	}
	if err := eng.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })
	var we *wire.Error
	if !errors.As(submitErr, &we) || we.Code != wire.ErrorCodeProbing {
		t.Fatalf("submit during probing = %v, want probing", submitErr)
	}
}
