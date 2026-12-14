package server_test

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/wire"
)

// stateEngine answers every close that would write as an engine in the state
// of err does, and counts the closes it was asked for.
type stateEngine struct {
	server.Engine
	err    error
	closes atomic.Int64
}

func (e *stateEngine) CloseSubmission(string) (journal.CloseResult, error) {
	e.closes.Add(1)
	return journal.CloseResult{}, e.err
}

// submissionRequest sends a submission frame with the body's bytes under the
// request id and returns the reply or error frame.
func (r *rawConn) submissionRequest(requestID, body string) wire.Frame {
	r.t.Helper()
	idJSON, _ := json.Marshal(requestID)
	r.sendRaw(string(idJSON), wire.RequestSubmission, body)
	return r.read()
}

func (r *rawConn) wantBadRequest(requestID, body, detail string) {
	r.t.Helper()
	f := r.submissionRequest(requestID, body)
	var e wire.Error
	if f.Type != "error" || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeBadRequest {
		r.t.Fatalf("submission %.100s answered %s %.200s, want bad_request", body, f.Type, f.Body)
	}
	got := ""
	if e.Detail != nil {
		got = *e.Detail
	}
	if detail != "" && got != detail {
		r.t.Fatalf("submission %.100s: detail %q, want %q", body, got, detail)
	}
}

func (r *rawConn) wantOutcome(requestID, body, outcome string) wire.SubmissionReply {
	r.t.Helper()
	f := r.submissionRequest(requestID, body)
	var reply wire.SubmissionReply
	if f.Type != "reply" || json.Unmarshal(f.Body, &reply) != nil || reply.Outcome != outcome {
		r.t.Fatalf("submission %.100s answered %s %.200s, want %s", body, f.Type, f.Body, outcome)
	}
	return reply
}

// Form before state (v24 delta, section 1): a failure of form is bad_request
// while the engine runs, while it is probing and while it is stopping, and
// the engine is never asked to close. Section 6, 13a.
func TestSubmissionFormBeforeState(t *testing.T) {
	longID := strings.Repeat("x", 257)
	forms := []struct{ name, body, detail string }{
		{"no submission_id", `{}`, ""},
		{"null submission_id", `{"submission_id":null,"close":true}`, ""},
		{"number", `{"submission_id":5,"close":true}`, ""},
		{"empty", `{"submission_id":"","close":true}`, ""},
		{"case is not folded", `{"Submission_ID":"A","close":true}`, ""},
		{"lone surrogate", `{"submission_id":"\ud800","close":true}`, ""},
		{"too long", `{"submission_id":"` + longID + `","close":true}`, wire.DetailSubmissionIDTooLong},
		{"repeated", `{"submission_id":"A","submission_id":"A","close":true}`, ""},
		{"repeated in another spelling", `{"submission_id":"A","\u0073ubmission_id":"B","close":true}`, ""},
		{"close repeated", `{"submission_id":"A","close":true,"close":true}`, ""},
		{"close false", `{"submission_id":"A","close":false}`, ""},
		{"close a string", `{"submission_id":"A","close":"true"}`, ""},
		{"close a number", `{"submission_id":"A","close":1}`, ""},
		{"close null", `{"submission_id":"A","close":null}`, ""},
		{"not an object", `["A"]`, ""},
	}
	states := []struct {
		name string
		err  error
	}{
		{"running", nil},
		{"probing", &wire.Error{Code: wire.ErrorCodeProbing}},
		{"stopping", &wire.Error{Code: wire.ErrorCodeStopping}},
	}
	for _, state := range states {
		t.Run(state.name, func(t *testing.T) {
			h := newHarness(t)
			eng := &stateEngine{Engine: h.Engine, err: state.err}
			s := serve(t, eng, h.Store, h.Hub)
			r := s.raw()
			r.hello()
			for _, form := range forms {
				r.wantBadRequest("f", form.body, form.detail)
			}
			// A request id of 129 bytes is request_id_too_long, with a repeated
			// member as well.
			over := strings.Repeat("r", 129)
			r.wantBadRequest(over, `{"submission_id":"A","submission_id":"B","close":true}`, wire.DetailRequestIDTooLong)
			r.wantBadRequest(over, `{"submission_id":"A"}`, wire.DetailRequestIDTooLong)
			if n := eng.closes.Load(); n != 0 {
				t.Fatalf("the engine was asked to close %d times for a body of bad form", n)
			}
			// Nothing of A or B was closed: both are unknown, and the lookups
			// are answered in every state.
			r.wantOutcome("l1", `{"submission_id":"A"}`, wire.SubmissionUnknown)
			r.wantOutcome("l2", `{"submission_id":"B"}`, wire.SubmissionUnknown)
			// A member that is none of the request's is ignored.
			r.wantOutcome("l3", `{"submission_id":"A","Close":true,"extra":[1,{"submission_id":2}]}`, wire.SubmissionUnknown)
			if eng.closes.Load() != 0 {
				t.Fatal("an ignored member made a close")
			}
		})
	}
}

// A close that would write is refused with the engine's state, through the
// server; a lookup is answered.
func TestSubmissionCloseRefusedByState(t *testing.T) {
	for _, code := range []string{wire.ErrorCodeProbing, wire.ErrorCodeStopping} {
		h := newHarness(t)
		eng := &stateEngine{Engine: h.Engine, err: &wire.Error{Code: code}}
		s := serve(t, eng, h.Store, h.Hub)
		r := s.raw()
		r.hello()
		r.sendRaw(`"c"`, wire.RequestSubmission, `{"submission_id":"A","close":true}`)
		r.wantError(code)
		r.wantOutcome("l", `{"submission_id":"A"}`, wire.SubmissionUnknown)
	}
}

// A close by the real engine is answered with its time, a second close with
// the first one's, and the reply carries submission_id as it was decoded.
func TestSubmissionCloseThroughEngine(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	first := r.wantOutcome("c1", `{"submission_id":"A","close":true}`, wire.SubmissionClosed)
	if first.ClosedAt == "" || first.SubmissionID != "A" {
		t.Fatalf("close reply = %+v", first)
	}
	if again := r.wantOutcome("c2", `{"close":true,"submission_id":"A"}`, wire.SubmissionClosed); again.ClosedAt != first.ClosedAt {
		t.Fatalf("second close at %s, want %s", again.ClosedAt, first.ClosedAt)
	}
	// The id is reported as it was decoded.
	if got := r.wantOutcome("c3", `{"submission_id":"café"}`, wire.SubmissionUnknown); got.SubmissionID != "café" {
		t.Fatalf("submission_id = %q", got.SubmissionID)
	}
}
