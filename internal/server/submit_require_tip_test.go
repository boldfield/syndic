package server_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/wire"
)

// tipRecorder records the requests the server hands the engine's Submit and
// answers each with a zero reply, so nothing is admitted.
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

func (e *tipRecorder) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.seen)
}

// bs is a backslash, so a JSON escape is written out as the bytes it is.
const bs = "\\"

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
	escaped := strings.Repeat(bs+"u00e9", 128) // 256 bytes decoded, 768 as written
	escaped257 := escaped + bs + "u0061"       // 257 bytes decoded
	cases := []struct {
		name  string
		body  string
		fault bool
		tip   *string
	}{
		{"absent", `{"submission_id":"s","input":"x"}`, false, nil},
		{"empty", `{"submission_id":"s","input":"x","require_tip":""}`, false, str("")},
		{"id", `{"submission_id":"s","input":"x","require_tip":"turn-1"}`, false, str("turn-1")},
		{"replacement char", `{"submission_id":"s","input":"x","require_tip":"` + bs + `ufffd"}`, false, str("\ufffd")},
		{"replacement char literal", `{"submission_id":"s","input":"x","require_tip":"\ufffd"}`, false, str("\ufffd")},
		{"number", `{"submission_id":"s","input":"x","require_tip":5}`, true, nil},
		{"null", `{"submission_id":"s","input":"x","require_tip":null}`, true, nil},
		{"257 bytes", `{"submission_id":"s","input":"x","require_tip":"` + exact + `a"}`, true, nil},
		{"256 bytes", `{"submission_id":"s","input":"x","require_tip":"` + exact + `"}`, false, str(exact)},
		{"256 bytes escaped", `{"submission_id":"s","input":"x","require_tip":"` + escaped + `"}`, false, str(strings.Repeat("\u00e9", 128))},
		{"257 bytes escaped", `{"submission_id":"s","input":"x","require_tip":"` + escaped257 + `"}`, true, nil},
		{"lone surrogate", `{"submission_id":"s","input":"x","require_tip":"\ud800"}`, true, nil},
		{"twice", `{"submission_id":"s","input":"x","require_tip":"a","require_tip":"a"}`, true, nil},
		{"twice, one escaped", `{"submission_id":"s","input":"x","require_tip":"a","require` + bs + `u005ftip":"b"}`, true, nil},
		{"escaped name", `{"submission_id":"s","input":"x","require` + bs + `u005ftip":"b"}`, false, str("b")},
		{"other letter case", `{"submission_id":"s","input":"x","Require_Tip":"b"}`, false, nil},
	}
	for _, c := range cases {
		before := rec.count()
		r.sendRaw(`"q"`, wire.RequestSubmit, c.body)
		r.read()
		if rec.count() != before+1 {
			t.Fatalf("%s: the engine was not asked once", c.name)
		}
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
	r.sendRaw(`"q2"`, wire.RequestSubmit, `{"input":"x"}`)
	f2 := r.read()
	var e2 wire.Error
	if f2.Type != "error" || json.Unmarshal(f2.Body, &e2) != nil {
		t.Fatalf("answered %s %s", f2.Type, f2.Body)
	}
	if e.Detail == nil || e2.Detail == nil || *e.Detail != *e2.Detail || *e.Detail != "missing submission_id" {
		t.Fatalf("detail %v, without the member %v; want missing submission_id", e.Detail, e2.Detail)
	}
}

func errorOf(t *testing.T, f wire.Frame) wire.Error {
	t.Helper()
	var e wire.Error
	if f.Type != "error" || json.Unmarshal(f.Body, &e) != nil {
		t.Fatalf("answered %s %s", f.Type, f.Body)
	}
	return e
}

// writeCounts is the journal's row counts and the adapters' call counts: what
// a refusal must leave as it found it.
func writeCounts(t *testing.T, h *enginetest.Harness) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, table := range []string{"conversations", "turns", "events", "observations", "tool_content"} {
		var n int
		if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		counts[table] = n
	}
	for id, a := range h.Adapters {
		counts["calls "+id] = len(a.Calls())
	}
	return counts
}

// Section 5 line 10 end to end: raw bytes to the real engine on the fake
// adapter. Each wrong form is bad_request/require_tip and writes nothing; a
// body giving the member twice with the id of an admitted turn is
// bad_request and not the stored reply.
func TestSubmitRequireTipFaultAnsweredOnTheWire(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	r.sendRaw(`"a"`, wire.RequestSubmit, `{"submission_id":"admitted","input":"x","preset":"solo"}`)
	f := r.read()
	var reply wire.SubmitReply
	if f.Type == "error" || json.Unmarshal(f.Body, &reply) != nil {
		t.Fatalf("admitting: %s %s", f.Type, f.Body)
	}
	// Let the admitted turn finish, so the baseline is quiescent.
	waitTerminal(t, h, reply.TurnID)
	before := writeCounts(t, h)
	long := strings.Repeat("a", 257)
	for _, c := range []struct{ name, id, member string }{
		{"number", "fresh", `"require_tip":5`},
		{"null", "fresh", `"require_tip":null`},
		{"257 bytes", "fresh", `"require_tip":"` + long + `"`},
		{"lone surrogate", "fresh", `"require_tip":"` + bs + `ud800"`},
		{"twice", "fresh", `"require_tip":"a","require_tip":"a"`},
		{"twice, escaped", "fresh", `"require_tip":"a","require` + bs + `u005ftip":"a"`},
		{"twice, admitted id", "admitted", `"require_tip":"a","require_tip":"a"`},
	} {
		r.sendRaw(`"w"`, wire.RequestSubmit, `{"submission_id":"`+c.id+`","input":"x",`+c.member+`}`)
		e := errorOf(t, r.read())
		if e.Code != wire.ErrorCodeBadRequest || e.Detail == nil || *e.Detail != wire.DetailRequireTip {
			t.Errorf("%s: answered %s %v", c.name, e.Code, e.Detail)
		}
		if got := writeCounts(t, h); !reflect.DeepEqual(got, before) {
			t.Errorf("%s: a refusal wrote: before %v, after %v", c.name, before, got)
		}
	}
}

// Line 1 (v28 delta), through the server and the fake adapter: a submit that
// names the tip is admitted and its turn follows the named one in the
// conversation reply.
func TestSubmitRequireTipTurnFollowsTheNamedOneInTheConversationReply(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	first, err := c.Submit(ctx, soloReq("tip-1"))
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, first.TurnID)

	req := soloReq("tip-2")
	req.ConversationID = &first.ConversationID
	req.RequireTip = &first.TurnID
	second, err := c.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, second.TurnID)

	conv, err := c.Conversation(ctx, first.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, turn := range conv.Turns {
		got = append(got, turn.ID)
	}
	if want := []string{first.TurnID, second.TurnID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("turns = %v, want %v", got, want)
	}
}

// Line 15 (v28 delta), end to end: a body whose member is spelled
// "Require_Tip" is no require_tip, so a stale value there is admitted, and a
// replay with that member removed is the same request with the same reply.
func TestSubmitMiscasedRequireTipIsAdmittedAndReplaysWithoutIt(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	ctx := ctxT(t)

	first, err := s.dial().Submit(ctx, soloReq("miscase-0"))
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, first.TurnID)

	r := s.raw()
	r.hello()
	base := `{"submission_id":"miscase-1","input":"x","preset":"solo","conversation_id":"` + first.ConversationID + `"`
	r.sendRaw(`"a"`, wire.RequestSubmit, base+`,"Require_Tip":"stale"}`)
	admitted := r.read()
	if admitted.Type == "error" {
		t.Fatalf("a mis-cased member was refused: %s", admitted.Body)
	}
	var reply wire.SubmitReply
	if err := json.Unmarshal(admitted.Body, &reply); err != nil || reply.TurnID == "" {
		t.Fatalf("reply = %s, %v", admitted.Body, err)
	}
	waitTerminal(t, h, reply.TurnID)

	r.sendRaw(`"b"`, wire.RequestSubmit, base+`}`)
	replay := r.read()
	if replay.Type != admitted.Type || string(replay.Body) != string(admitted.Body) {
		t.Fatalf("replay = %s %s, want %s %s", replay.Type, replay.Body, admitted.Type, admitted.Body)
	}
}
