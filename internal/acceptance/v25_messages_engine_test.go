package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/openai"
)

// These tests run the engine of the Messages dialect (v25 delta section 9,
// "Engine", and "Nothing changes without the new dialect") with the real
// adapter over an httptest server that speaks the dialect. Only the server's
// replies are scripted; the engine's executor runs the permitted calls. No
// test asserts a cache hit: the server is a fake and the tests fix request
// bytes only.

const (
	v25EngineReferee = "refmodel"
	v25EngineFinal   = "the final answer"
	v25CacheRead     = 400
	v25CacheWrite    = 25
)

// v25Request is a request the fake Messages server received.
type v25Request struct {
	Path   string
	Header http.Header
	Body   map[string]any
	Raw    string
}

func (r v25Request) model() string { m, _ := r.Body["model"].(string); return m }

// messages are the request's native messages.
func (r v25Request) messages() []any { l, _ := r.Body["messages"].([]any); return l }

// toolResultIDs are the tool_use_id of every tool_result block in the request.
func (r v25Request) toolResultIDs() []string {
	var ids []string
	for _, m := range r.messages() {
		blocks, _ := m.(map[string]any)["content"].([]any)
		for _, b := range blocks {
			if bm, ok := b.(map[string]any); ok && bm["type"] == "tool_result" {
				id, _ := bm["tool_use_id"].(string)
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// toolResult is the content of the tool_result of the call, and whether there is one.
func (r v25Request) toolResult(callID string) (string, bool) {
	for _, m := range r.messages() {
		blocks, _ := m.(map[string]any)["content"].([]any)
		for _, b := range blocks {
			if bm, ok := b.(map[string]any); ok && bm["type"] == "tool_result" && bm["tool_use_id"] == callID {
				s, _ := bm["content"].(string)
				return s, true
			}
		}
	}
	return "", false
}

// v25Server is a server of the Messages dialect. Each request is answered by
// the brain, which sees every request before it.
type v25Server struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []v25Request
}

func newV25Server(t *testing.T, brain func(s *v25Server, req v25Request) any) *v25Server {
	t.Helper()
	s := &v25Server{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		req := v25Request{Path: r.URL.Path, Header: r.Header.Clone(), Raw: string(raw)}
		if err := json.Unmarshal(raw, &req.Body); err != nil {
			http.Error(w, "not json", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.reqs = append(s.reqs, req)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(brain(s, req))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *v25Server) requestsFor(model string) []v25Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []v25Request
	for _, r := range s.reqs {
		if r.model() == model {
			out = append(out, r)
		}
	}
	return out
}

func (s *v25Server) all() []v25Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]v25Request(nil), s.reqs...)
}

// v25Call is a tool_use block the reply carries.
type v25Call struct{ id, name, args string }

// v25Reply is a successful reply carrying the text and the calls, with cache
// figures, reporting the model the manifest holds.
func v25Reply(text string, calls ...v25Call) any {
	var content []any
	if text != "" {
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	stop := "end_turn"
	for _, c := range calls {
		stop = "tool_use"
		content = append(content, map[string]any{"type": "tool_use", "id": c.id, "name": c.name, "input": json.RawMessage(c.args)})
	}
	return map[string]any{
		"model":       enginetest.DefaultReportedModel,
		"stop_reason": stop,
		"content":     content,
		"usage": map[string]any{
			"input_tokens":                5,
			"cache_creation_input_tokens": v25CacheWrite,
			"cache_read_input_tokens":     v25CacheRead,
			"output_tokens":               3,
		},
	}
}

// v25Brain is a model that searches the web twice, one call per step, and
// then answers; and a referee that decides every call as the verdict says.
func v25Brain(verdict string) func(*v25Server, v25Request) any {
	search := func(q string) string { b, _ := json.Marshal(map[string]string{"query": q}); return string(b) }
	return func(_ *v25Server, req v25Request) any {
		switch {
		case req.model() == v25EngineReferee:
			return v25Reply(verdict + " the query serves the question")
		case len(req.toolResultIDs()) == 0:
			return v25Reply("", v25Call{"c1", tools.NameWebSearch, search("go testing")})
		case len(req.toolResultIDs()) == 1:
			return v25Reply("", v25Call{"c2", tools.NameWebSearch, search("go tables")})
		default:
			return v25Reply(v25EngineFinal)
		}
	}
}

func v25Adapters(t *testing.T, srv *v25Server) enginetest.Option {
	t.Helper()
	return enginetest.WithAdapters(func(_ config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error) {
		ep.BaseURL = srv.URL
		return openai.ForDialect(ep, config.NewEnvFileResolver(t.TempDir()))
	})
}

func v25Roster() string {
	return strings.Replace(refRoster(""), `dialect = "chat_completions_v1"`, `dialect = "anthropic_messages_v1"`, 1)
}

func v25Rig(t *testing.T, verdict string) (*refRig, *v25Server) {
	t.Helper()
	srv := newV25Server(t, v25Brain(verdict))
	n, secrets := newRefNet(t), &refSecrets{}
	opts := append(refOpts(n, secrets), v16FarFuture, v25Adapters(t, srv))
	s := newSuite(t, v25Roster(), nil, opts...)
	return &refRig{suite: s, net: n, secrets: secrets}, srv
}

// v25StripCache returns the value with every cache_control member removed.
func v25StripCache(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			if k != "cache_control" {
				out[k] = v25StripCache(e)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = v25StripCache(e)
		}
		return out
	}
	return v
}

// v25WantContinuation fails unless next stands to prev as the appending
// property states: equal tools and system, and prev's native messages, with
// markers removed, are the first messages of next's, block for block.
func v25WantContinuation(t *testing.T, prev, next v25Request) {
	t.Helper()
	for _, k := range []string{"tools", "system"} {
		if !reflect.DeepEqual(v25StripCache(prev.Body[k]), v25StripCache(next.Body[k])) {
			t.Errorf("%s differ between consecutive requests", k)
		}
	}
	pm, nm := v25StripCache(prev.messages()).([]any), v25StripCache(next.messages()).([]any)
	if len(nm) <= len(pm) {
		t.Fatalf("the next request holds %d messages after %d: nothing was appended", len(nm), len(pm))
	}
	for i := range pm {
		if !reflect.DeepEqual(pm[i], nm[i]) {
			t.Errorf("message %d changed between consecutive requests:\n%v\n%v", i, pm[i], nm[i])
		}
	}
}

// v25WantTailMarker fails unless the last block of the last message carries
// the 5m marker and no other block of the messages does.
func v25WantTailMarker(t *testing.T, req v25Request) {
	t.Helper()
	msgs := req.messages()
	for i, m := range msgs {
		blocks, _ := m.(map[string]any)["content"].([]any)
		for j, b := range blocks {
			_, marked := b.(map[string]any)["cache_control"]
			last := i == len(msgs)-1 && j == len(blocks)-1
			if marked != last {
				t.Errorf("message %d block %d marked = %v, want %v", i, j, marked, last)
			}
		}
	}
}

// A participant on an anthropic_messages_v1 endpoint whose record says
// tool_calls: yes runs a turn with tools through two tool steps; each later
// request stands to the one before as the appending property states, with the
// tail marker on the last block; the server's cache figures reach the journal
// and the turn reply; the referee of the endpoint decides each call.
func TestV25_EngineRunsToolStepsOnMessagesEndpoint(t *testing.T) {
	t.Parallel()
	r, srv := v25Rig(t, "allow")
	turnID := r.refSubmit(t, "webonly", "")
	state, reason := r.refEnd(t, turnID)
	refWantEnd(t, state, reason, engine.StateSoloComplete, "solo_ok")
	tlWantCalls(t, r.tlCalls(t, turnID, "author"),
		[2]string{journal.ToolCallExecuted, ""}, [2]string{journal.ToolCallExecuted, ""})

	author := srv.requestsFor("llama2")
	if len(author) != 3 {
		t.Fatalf("the author sent %d requests, want 3 (two tool steps)", len(author))
	}
	if !strings.HasSuffix(author[0].Path, "/messages") {
		t.Errorf("the author's request went to %q, want /messages", author[0].Path)
	}
	for i, req := range author {
		if req.Header.Get("anthropic-version") == "" || req.Header.Get("Authorization") != "" {
			t.Errorf("request %d headers %v", i+1, req.Header)
		}
		if req.Body["stream"] != false {
			t.Errorf("request %d: stream = %v, want false", i+1, req.Body["stream"])
		}
		if _, ok := req.Body["tools"]; !ok {
			t.Errorf("request %d carries no tools", i+1)
		}
		v25WantTailMarker(t, req)
		if i > 0 {
			v25WantContinuation(t, author[i-1], req)
		}
	}
	for i, id := range []string{"c1", "c2"} {
		out, ok := author[i+1].toolResult(id)
		if !ok || !strings.Contains(out, "EXTRACT-FROM-THE-PROVIDER") {
			t.Errorf("request %d holds output %q (found %v) for %s, want the provider's result", i+2, out, ok, id)
		}
	}

	// The referee decided each call, on the same endpoint.
	if decisions := srv.requestsFor(v25EngineReferee); len(decisions) != 2 || !strings.HasSuffix(decisions[0].Path, "/messages") {
		t.Fatalf("referee requests %d, want two to /messages", len(decisions))
	}
	if ds := refDecisions(t, r.suite); len(ds) != 2 || ds[0]["verdict"] != "allow" {
		t.Fatalf("decisions %+v, want two allows", ds)
	}

	// The cache figures are in the journal and in the turn reply.
	rows, err := r.Store.ListAttempts(turnID)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, row := range rows {
		if row.UsageCacheRead == nil {
			continue
		}
		seen++
		if *row.UsageCacheRead != v25CacheRead || row.UsageCacheWrite == nil || *row.UsageCacheWrite != v25CacheWrite {
			t.Errorf("attempt %s holds cache read %d write %v, want %d and %d", row.ID, *row.UsageCacheRead, row.UsageCacheWrite, v25CacheRead, v25CacheWrite)
		}
	}
	if seen == 0 {
		t.Fatal("no attempt row holds cache figures")
	}
	turn := r.Turn(t, r.Dial(t), turnID)
	replied := 0
	for _, a := range turn.Attempts {
		if a.Usage == nil || a.Usage.CacheReadTokens == nil {
			continue
		}
		replied++
		if *a.Usage.CacheReadTokens != v25CacheRead || a.Usage.CacheWriteTokens == nil || *a.Usage.CacheWriteTokens != v25CacheWrite {
			t.Errorf("reply usage of %s = %+v", a.ID, a.Usage)
		}
	}
	if replied != seen {
		t.Errorf("the reply shows figures on %d attempts, the journal on %d", replied, seen)
	}
}

// The referee of a messages endpoint decides a call: a deny answers it with
// the referee's rule and the call never reaches the provider.
func TestV25_RefereeOfAMessagesEndpointDeniesACall(t *testing.T) {
	t.Parallel()
	r, srv := v25Rig(t, "deny")
	turnID := r.refSubmit(t, "webonly", "")
	r.refEnd(t, turnID)
	calls := r.tlCalls(t, turnID, "author")
	if len(calls) == 0 || calls[0].Status != journal.ToolCallError {
		t.Fatalf("calls %+v, want the first to be refused", calls)
	}
	if _, _, hits := r.net.sent(); hits != 0 {
		t.Fatalf("a denied call reached the provider %d times", hits)
	}
	out, ok := srv.requestsFor("llama2")[1].toolResult("c1")
	if !ok || !strings.Contains(out, tools.RuleReferee) {
		t.Fatalf("the author's next request holds %q (found %v), want the referee's rule", out, ok)
	}
}

// From review: a limited caller's request (tool history in the messages and
// no definitions) is built with tools absent and no tail marker. The test
// fixes the shape only.
func TestV25_LimitedCallerRequestHasNoToolsAndNoTailMarker(t *testing.T) {
	t.Parallel()
	srv := newV25Server(t, func(*v25Server, v25Request) any { return v25Reply("ok") })
	ep := config.EndpointProfile{Name: "m", Dialect: config.DialectAnthropicMessagesV1, BaseURL: srv.URL}
	adapter, version, err := openai.ForDialect(ep, config.NewEnvFileResolver(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if version != "anthropic-messages-v1" {
		t.Errorf("version %q", version)
	}
	_, err = adapter.Complete(context.Background(), transport.CompleteRequest{
		Model:           "m1",
		MaxOutputTokens: 100,
		Deadline:        time.Now().Add(time.Minute),
		Messages: []transport.Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "question"},
			{Role: "assistant", Content: "", ToolCalls: []transport.ToolCall{{ID: "c1", Type: "function", Function: transport.ToolCallFunction{Name: "web_search", Arguments: `{"query":"q"}`}}}},
			{Role: "tool", ToolCallID: "c1", Content: "result"},
		},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	reqs := srv.all()
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	if _, ok := reqs[0].Body["tools"]; ok {
		t.Error("a request with no definitions carries tools")
	}
	if got := strings.Count(reqs[0].Raw, "cache_control"); got != 1 {
		t.Errorf("request holds %d markers, want only the static one on system: %s", got, reqs[0].Raw)
	}
	for i, m := range reqs[0].messages() {
		if strings.Contains(fmt.Sprint(m), "cache_control") {
			t.Errorf("message %d carries a marker", i)
		}
	}
}
