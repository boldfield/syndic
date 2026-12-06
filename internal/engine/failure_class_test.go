package engine_test

import (
	"errors"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

func classStep(class transport.FailureClass, ts string, status transport.CompletionStatus) fake.Step {
	s := transportStep(ts, status)
	s.FailureClass = class
	s.ServerWait = transport.ServerWait{Kind: transport.ServerWaitDuration, Millis: 1500}
	s.NoRetry = true
	return s
}

func TestFailureClassOutcomes(t *testing.T) {
	cases := []struct {
		class  transport.FailureClass
		status transport.CompletionStatus
		hold   bool
	}{
		{transport.FailureClassUncertain, transport.StatusInterrupted, true},
		{transport.FailureClassLocal, transport.StatusError, false},
		{transport.FailureClassQuota, transport.StatusError, false},
		{transport.FailureClassRejectedConfig, transport.StatusError, false},
		{transport.FailureClassRejectedRequest, transport.StatusError, false},
		{transport.FailureClassBadResponse, transport.StatusError, false},
		{transport.FailureClassThrottled, transport.StatusError, false},
		{transport.FailureClassServerFault, transport.StatusError, false},
	}
	for _, tc := range cases {
		t.Run(string(tc.class), func(t *testing.T) {
			h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {
				classStep(tc.class, "http_502", tc.status),
			}})
			reply, err := h.Engine.Submit(soloReq("s1"))
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "author_failed:http_502")
			a := attemptRow(t, h, reply.TurnID)
			if a.Status == nil || *a.Status != string(tc.status) {
				t.Fatalf("status = %v, want %q", a.Status, tc.status)
			}
			if _, found := getHold(t, h, a.ID); found != tc.hold {
				t.Fatalf("hold = %v, want %v", found, tc.hold)
			}
			var class string
			var wait int64
			if err := h.DB.Conn().QueryRow(`SELECT failure_class, server_wait_ms FROM attempt_dispatches WHERE attempt_id = ?`, a.ID).Scan(&class, &wait); err != nil {
				t.Fatal(err)
			}
			if class != string(tc.class) || wait != 1500 {
				t.Fatalf("dispatch row = %q, %d", class, wait)
			}
		})
	}
}

func TestResultWithGoErrorKeepsItsClass(t *testing.T) {
	step := classStep(transport.FailureClassQuota, "http_402", transport.StatusError)
	step.Kind, step.TransportStatus, step.Err = fake.StepKindError, "", errors.New("adapter says no")
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {step}})
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "author_failed:adapter_error:adapter says no")
	a := attemptRow(t, h, reply.TurnID)
	if _, found := getHold(t, h, a.ID); found {
		t.Fatal("a quota result with a Go error opened a hold")
	}
	var class string
	var wait int64
	if err := h.DB.Conn().QueryRow(`SELECT failure_class, server_wait_ms FROM attempt_dispatches WHERE attempt_id = ?`, a.ID).Scan(&class, &wait); err != nil {
		t.Fatal(err)
	}
	if class != "quota" || wait != 1500 {
		t.Fatalf("dispatch row = %q, %d", class, wait)
	}
}
