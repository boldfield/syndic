package server_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/wire"
)

// createEngine answers every creation as an engine in the state of err does
// and records what it was asked for.
type createEngine struct {
	server.Engine
	err error

	mu   sync.Mutex
	asks []engine.ConversationCreation
}

func (e *createEngine) CreateConversation(req engine.ConversationCreation) (wire.ConversationCreateReply, error) {
	e.mu.Lock()
	e.asks = append(e.asks, req)
	e.mu.Unlock()
	return wire.ConversationCreateReply{ConversationID: "c1", Created: true}, e.err
}

func (e *createEngine) asked() []engine.ConversationCreation {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]engine.ConversationCreation(nil), e.asks...)
}

func (r *rawConn) createRequest(requestID, body string) wire.Frame {
	r.t.Helper()
	idJSON, _ := json.Marshal(requestID)
	r.sendRaw(string(idJSON), wire.RequestConversationCreate, body)
	return r.read()
}

func (r *rawConn) wantCreateBadRequest(requestID, body, detail string) {
	r.t.Helper()
	f := r.createRequest(requestID, body)
	var e wire.Error
	if f.Type != "error" || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeBadRequest {
		r.t.Fatalf("conversation_create %.100s answered %s %.200s, want bad_request", body, f.Type, f.Body)
	}
	got := ""
	if e.Detail != nil {
		got = *e.Detail
	}
	if detail != got {
		r.t.Fatalf("conversation_create %.100s: detail %q, want %q", body, got, detail)
	}
}

// Step 1 of section 3, the form, in every state of the engine: each failure
// is bad_request, the engine is never asked, and a body of good form reaches
// the engine whatever it answers (section 6, cases 12 and 13, and the
// carried-from-review line on a lone surrogate).
func TestConversationCreateFormBeforeState(t *testing.T) {
	forms := []struct{ name, body, detail string }{
		{"not an object", `["a"]`, ""},
		{"no creation_id", `{}`, ""},
		{"null creation_id", `{"creation_id":null}`, ""},
		{"number creation_id", `{"creation_id":5}`, ""},
		{"empty creation_id", `{"creation_id":""}`, ""},
		{"creation_id of 129 bytes", `{"creation_id":"` + strings.Repeat("x", 129) + `"}`, ""},
		{"creation_id with a lone surrogate", `{"creation_id":"\ud800"}`, ""},
		{"case is not folded", `{"Creation_ID":"a"}`, ""},
		{"name a number", `{"creation_id":"a","name":5}`, ""},
		{"name an object", `{"creation_id":"a","name":{}}`, ""},
		{"from_turn a number", `{"creation_id":"a","from_turn":1}`, ""},
		{"workspace a bool", `{"creation_id":"a","workspace":true}`, ""},
		{"name with a lone surrogate", `{"creation_id":"a","name":"x\ud800"}`, ""},
		{"name with a lone low surrogate", `{"creation_id":"a","name":"\udc00"}`, ""},
		{"name with a lone surrogate and a line break", `{"creation_id":"a","name":"line\nbreak\ud800"}`, ""},
		{"workspace beside from_turn", `{"creation_id":"a","from_turn":"t","workspace":"/w"}`, ""},
		{"empty workspace beside from_turn", `{"creation_id":"a","from_turn":"t","workspace":""}`, ""},
		{"creation_id twice", `{"creation_id":"a","creation_id":"a"}`, ""},
		{"name twice in two spellings", `{"creation_id":"a","name":"x","\u006eame":"x"}`, ""},
		{"from_turn twice, one null", `{"creation_id":"a","from_turn":null,"from_turn":"t"}`, ""},
		{"workspace twice", `{"creation_id":"a","workspace":"/w","workspace":"/w"}`, ""},
	}
	for _, state := range []struct {
		name string
		err  error
	}{
		{"running", nil},
		{"probing", &wire.Error{Code: wire.ErrorCodeProbing}},
		{"stopping", &wire.Error{Code: wire.ErrorCodeStopping}},
	} {
		t.Run(state.name, func(t *testing.T) {
			h := newHarness(t)
			eng := &createEngine{Engine: h.Engine, err: state.err}
			s := serve(t, eng, h.Store, h.Hub)
			r := s.raw()
			r.hello()
			for _, form := range forms {
				r.wantCreateBadRequest("f", form.body, form.detail)
			}
			// A request id of 129 bytes is request_id_too_long, whatever else
			// is wrong with the body, and for a body that is right.
			over := strings.Repeat("r", 129)
			r.wantCreateBadRequest(over, `{"creation_id":"a"}`, wire.DetailRequestIDTooLong)
			r.wantCreateBadRequest(over, `{"creation_id":"a","creation_id":"b"}`, wire.DetailRequestIDTooLong)
			if got := eng.asked(); len(got) != 0 {
				t.Fatalf("the engine was asked %d times for a body of bad form: %+v", len(got), got)
			}

			// A body of good form is the engine's, with its members as decoded:
			// null is absent, an unknown member is ignored, and nothing is
			// repaired.
			f := r.createRequest("ok", `{"creation_id":"a","name":null,"Name":5,"workspace":"/wé","extra":{"creation_id":1}}`)
			if state.err == nil {
				if f.Type != "reply" {
					t.Fatalf("a form-valid request answered %s %s", f.Type, f.Body)
				}
			} else {
				var e wire.Error
				if f.Type != "error" || json.Unmarshal(f.Body, &e) != nil || e.Code != state.err.(*wire.Error).Code {
					t.Fatalf("a form-valid request answered %s %s, want %v", f.Type, f.Body, state.err)
				}
			}
			got := eng.asked()
			if len(got) != 1 || got[0].CreationID != "a" || got[0].Name != nil || got[0].FromTurn != nil ||
				got[0].Workspace == nil || *got[0].Workspace != "/wé" {
				t.Fatalf("the engine was asked %+v", got)
			}
			// 128 bytes as decoded whose spelling is longer, every character
			// escaped, is accepted; so are a creation_id of 128 bytes and a
			// well-formed pair of surrogates.
			var spelled strings.Builder
			for range 128 {
				spelled.WriteString(`\u0072`)
			}
			idJSON := `"` + spelled.String() + `"`
			r.sendRaw(idJSON, wire.RequestConversationCreate, `{"creation_id":"`+strings.Repeat("c", 128)+`","name":"😀"}`)
			if f := r.read(); state.err == nil && f.Type != "reply" {
				t.Fatalf("a request id spelled at length answered %s %s", f.Type, f.Body)
			}
			if got := eng.asked(); len(got) != 2 || got[1].Name == nil || *got[1].Name != "\U0001F600" {
				t.Fatalf("the engine was asked %+v", got)
			}
		})
	}
}
