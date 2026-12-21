package server_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/wire"
)

// tipRecorder records the requests the server hands the engine's Submit and
// answers each with a refusal, so nothing is admitted.
type tipRecorder struct {
	server.Engine
	mu   sync.Mutex
	seen []wire.SubmitRequest
}

func (e *tipRecorder) Submit(req wire.SubmitRequest) (wire.SubmitReply, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seen = append(e.seen, req)
	return wire.SubmitReply{}, nil
}

func (e *tipRecorder) last(t *testing.T) wire.SubmitRequest {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.seen) == 0 {
		t.Fatal("the engine was not asked")
	}
	return e.seen[len(e.seen)-1]
}

// Section 5 lines 10 and 15 (v28 delta), on the field the server hands the
// engine, with the body sent as raw bytes.
func TestSubmitRequireTipFormReadFromBodyBytes(t *testing.T) {
	h := newHarness(t)
	rec := &tipRecorder{Engine: h.Engine}
	s := serve(t, rec, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	exact := strings.Repeat("a", 256)
	escaped := strings.Repeat(`é`, 128) // 256 bytes decoded, 768 as written
	cases := []struct {
		name  string
		body  string
		fault bool
		tip   *string
	}{
		{"absent", `{"submission_id":"s","input":"x"}`, false, nil},
		{"empty", `{"submission_id":"s","input":"x","require_tip":""}`, false, str("")},
		{"id", `{"submission_id":"s","input":"x","require_tip":"turn-1"}`, false, str("turn-1")},
		{"replacement char", `{"submission_id":"s","input":"x","require_tip":"�"}`, false, str("�")},
		{"number", `{"submission_id":"s","input":"x","require_tip":5}`, true, nil},
		{"null", `{"submission_id":"s","input":"x","require_tip":null}`, true, nil},
		{"257 bytes", `{"submission_id":"s","input":"x","require_tip":"` + exact + `a"}`, true, nil},
		{"256 bytes", `{"submission_id":"s","input":"x","require_tip":"` + exact + `"}`, false, str(exact)},
		{"256 bytes escaped", `{"submission_id":"s","input":"x","require_tip":"` + escaped + `"}`, false, str(strings.Repeat("é", 128))},
		{"lone surrogate", `{"submission_id":"s","input":"x","require_tip":"\ud800"}`, true, nil},
		{"twice", `{"submission_id":"s","input":"x","require_tip":"a","require_tip":"a"}`, true, nil},
		{"twice, one escaped", `{"submission_id":"s","input":"x","require_tip":"a","require_tip":"b"}`, true, nil},
		{"escaped name", `{"submission_id":"s","input":"x","require_tip":"b"}`, false, str("b")},
		{"other letter case", `{"submission_id":"s","input":"x","Require_Tip":"b"}`, false, nil},
	}
	for _, c := range cases {
		r.sendRaw(`"q"`, wire.RequestSubmit, c.body)
		r.read()
		got := rec.last(t)
		if got.RequireTipFault != c.fault {
			t.Errorf("%s: fault = %v, want %v", c.name, got.RequireTipFault, c.fault)
		}
		switch {
		case c.tip == nil && got.RequireTip != nil:
			t.Errorf("%s: tip = %q, want nil", c.name, *got.RequireTip)
		case c.tip != nil && (got.RequireTip == nil || *got.RequireTip != *c.tip):
			t.Errorf("%s: tip = %v, want %q", c.name, got.RequireTip, *c.tip)
		}
	}
}

// A body with no submission_id and require_tip null is bad_request with the
// detail a missing submission_id has: the server's decode answers first.
func TestSubmitMissingSubmissionIDWithNullRequireTip(t *testing.T) {
	h := newHarness(t)
	rec := &tipRecorder{Engine: h.Engine}
	s := serve(t, rec, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	r.sendRaw(`"q"`, wire.RequestSubmit, `{"input":"x","require_tip":null}`)
	f := r.read()
	var e wire.Error
	if f.Type != "error" || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeBadRequest {
		t.Fatalf("answered %s %s", f.Type, f.Body)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.seen) != 0 {
		t.Fatal("the engine was asked")
	}
}
