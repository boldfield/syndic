package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/evidence"
	"github.com/boldfield/syndic/internal/transport"
)

// probeSeen is one request a Messages probe test server received.
type probeSeen struct {
	method string
	path   string
	header http.Header
	raw    []byte
	body   map[string]any
}

// messagesProbeServer is a fake Anthropic-shaped server for probe tests.
type messagesProbeServer struct {
	mu   sync.Mutex
	seen []probeSeen
	// reply decides the answer to one POST /messages; the default echoes PING
	// and reports a prompt count that grows with the last message's length.
	reply func(req map[string]any) (int, string)
}

func (s *messagesProbeServer) requests() []probeSeen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]probeSeen(nil), s.seen...)
}

func (s *messagesProbeServer) posts() []probeSeen {
	var out []probeSeen
	for _, r := range s.requests() {
		if r.method == http.MethodPost {
			out = append(out, r)
		}
	}
	return out
}

func messagesProbeBody(stopReason string, content []any, inputTokens int) string {
	b, _ := json.Marshal(map[string]any{
		"model":       "m1",
		"role":        "assistant",
		"stop_reason": stopReason,
		"content":     content,
		"usage":       map[string]any{"input_tokens": inputTokens, "output_tokens": 3},
	})
	return string(b)
}

func textContent(text string) []any {
	return []any{map[string]any{"type": "text", "text": text}}
}

func toolUseContent(id string) []any {
	return []any{map[string]any{"type": "tool_use", "id": id, "name": probeToolName, "input": map[string]any{"message": "PROBE"}}}
}

// lastUserText is the text of the last block of the request's last message.
func lastUserText(req map[string]any) string {
	msgs, _ := req["messages"].([]any)
	if len(msgs) == 0 {
		return ""
	}
	last, _ := msgs[len(msgs)-1].(map[string]any)
	blocks, _ := last["content"].([]any)
	if len(blocks) == 0 {
		return ""
	}
	b, _ := blocks[len(blocks)-1].(map[string]any)
	s, _ := b["text"].(string)
	return s
}

func defaultMessagesReply(req map[string]any) (int, string) {
	tokens := 5
	if n := len(lastUserText(req)); n > 100 {
		tokens = 5 + n/4
	}
	return 200, messagesProbeBody("end_turn", textContent("PING"), tokens)
}

func newMessagesProbe(t *testing.T, promptCache string, withAuth bool, reply func(map[string]any) (int, string)) (*messagesProbeServer, *MessagesAdapter) {
	t.Helper()
	s := &messagesProbeServer{reply: reply}
	if s.reply == nil {
		s.reply = defaultMessagesReply
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		s.mu.Lock()
		s.seen = append(s.seen, probeSeen{method: r.Method, path: r.URL.Path, header: r.Header.Clone(), raw: raw, body: body})
		s.mu.Unlock()
		if r.URL.Path == "/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"m1"}],"has_more":false}`))
			return
		}
		status, out := s.reply(body)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(out))
	}))
	t.Cleanup(srv.Close)
	p := messagesProfile(srv.URL, withAuth)
	p.PromptCache = promptCache
	return s, NewMessagesAdapter(p, &mockResolver{secret: "sk-123"})
}

func runMessagesProbe(t *testing.T, a *MessagesAdapter) transport.CapabilityRecord {
	t.Helper()
	record, err := a.Probe(context.Background(), "m", "m1", transport.ProbeOptions{AssumedContextLen: 1000})
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	return record
}

func countMarkers(t *testing.T, raw []byte) int {
	t.Helper()
	return bytes.Count(raw, []byte(`"cache_control"`))
}

// staticMarkerOnSystem reports whether the last system block carries a marker.
func systemMarker(t *testing.T, req map[string]any) (map[string]any, bool) {
	t.Helper()
	system, ok := req["system"].([]any)
	if !ok || len(system) == 0 {
		t.Fatalf("POST without a system array: %v", req)
	}
	last := system[len(system)-1].(map[string]any)
	cc, has := last["cache_control"].(map[string]any)
	return cc, has
}

// Acceptance (section 9, "Request"): no Authorization header on the model
// listing and on each probe step; "Probe": the listing has no body.
func TestMessagesProbeHeadersOnEveryRequest(t *testing.T) {
	s, a := newMessagesProbe(t, "", true, nil)
	runMessagesProbe(t, a)
	reqs := s.requests()
	if len(reqs) < 6 {
		t.Fatalf("only %d requests", len(reqs))
	}
	if reqs[0].method != http.MethodGet || reqs[0].path != "/models" {
		t.Fatalf("first request %s %s", reqs[0].method, reqs[0].path)
	}
	for _, r := range reqs {
		if _, ok := r.header["Authorization"]; ok {
			t.Errorf("%s %s carries Authorization", r.method, r.path)
		}
		if r.header.Get("X-Api-Key") != "sk-123" || r.header.Get("Anthropic-Version") != "2023-06-01" {
			t.Errorf("%s %s headers: %v", r.method, r.path, r.header)
		}
		if _, ok := r.header["Anthropic-Beta"]; ok {
			t.Errorf("%s %s carries anthropic-beta", r.method, r.path)
		}
		if r.method == http.MethodGet && len(r.raw) != 0 {
			t.Errorf("model listing has a body: %q", r.raw)
		}
		if r.header.Get("Content-Type") != "application/json" {
			t.Errorf("%s content-type %q", r.path, r.header.Get("Content-Type"))
		}
	}
}

func TestMessagesProbeWithoutAuthSendsNoAPIKey(t *testing.T) {
	s, a := newMessagesProbe(t, "", false, nil)
	record := runMessagesProbe(t, a)
	for _, r := range s.requests() {
		if _, ok := r.header["X-Api-Key"]; ok {
			t.Errorf("%s %s carries x-api-key", r.method, r.path)
		}
		if _, ok := r.header["Authorization"]; ok {
			t.Errorf("%s %s carries Authorization", r.method, r.path)
		}
		if r.header.Get("Anthropic-Version") != "2023-06-01" {
			t.Errorf("%s %s anthropic-version %q", r.method, r.path, r.header.Get("Anthropic-Version"))
		}
	}
	if record.AuthMode != "none" {
		t.Errorf("auth mode %q", record.AuthMode)
	}
}

// Acceptance ("Request"): the model check sends the same headers and no Authorization.
func TestMessagesCheckModelsHeaders(t *testing.T) {
	s, a := newMessagesProbe(t, "", true, nil)
	out, err := a.CheckModels(context.Background())
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !out.OK || !out.Listed || len(out.Models) != 1 || out.Models[0] != "m1" {
		t.Errorf("check: %+v", out)
	}
	reqs := s.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	r := reqs[0]
	if r.method != http.MethodGet || r.path != "/models" || len(r.raw) != 0 {
		t.Errorf("request %s %s body %q", r.method, r.path, r.raw)
	}
	if _, ok := r.header["Authorization"]; ok {
		t.Error("check carries Authorization")
	}
	if r.header.Get("X-Api-Key") != "sk-123" || r.header.Get("Anthropic-Version") != "2023-06-01" || r.header.Get("Content-Type") != "application/json" {
		t.Errorf("headers %v", r.header)
	}
}

// A listing that says more results exist is not a complete listing.
func TestMessagesCheckModelsIncompleteListing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"}],"has_more":true,"last_id":"m1"}`))
	}))
	t.Cleanup(srv.Close)
	a := NewMessagesAdapter(messagesProfile(srv.URL, true), &mockResolver{secret: "sk-123"})
	out, err := a.CheckModels(context.Background())
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if out.Listed {
		t.Errorf("a page with has_more is a complete listing: %+v", out)
	}
}

// Acceptance ("Probe"): every POST has a system array and carries the static
// marker under 5m and 1h and none under off, the first POST included; both
// tool requests carry the tail marker and no other POST does.
func TestMessagesProbeMarkersByPromptCache(t *testing.T) {
	cases := []struct {
		cache string
		want  map[string]any
	}{
		{"5m", map[string]any{"type": "ephemeral"}},
		{"1h", map[string]any{"type": "ephemeral", "ttl": "1h"}},
		{"off", nil},
	}
	for _, tc := range cases {
		t.Run(tc.cache, func(t *testing.T) {
			// A first response that calls the tool, so both tool requests are sent.
			reply := func(req map[string]any) (int, string) {
				if _, has := req["tools"]; has {
					if strings.Contains(lastBlockType(req), "tool_result") {
						return 200, messagesProbeBody("end_turn", textContent("done"), 5)
					}
					return 200, messagesProbeBody("tool_use", toolUseContent("toolu_1"), 5)
				}
				return defaultMessagesReply(req)
			}
			s, a := newMessagesProbe(t, tc.cache, true, reply)
			record := runMessagesProbe(t, a)
			if record.ToolCalls != transport.TriYes {
				t.Fatalf("tool_calls %q", record.ToolCalls)
			}
			posts := s.posts()
			if len(posts) < 7 {
				t.Fatalf("%d posts", len(posts))
			}
			toolPosts := 0
			for i, r := range posts {
				cc, has := systemMarker(t, r.body)
				if tc.want == nil {
					if has {
						t.Errorf("post %d: marker under off", i)
					}
				} else if !has || !jsonEqual(cc, tc.want) {
					t.Errorf("post %d: static marker %v, want %v", i, cc, tc.want)
				}
				_, hasTools := r.body["tools"]
				wantMarkers := 0
				if tc.want != nil {
					wantMarkers = 1
					if hasTools {
						wantMarkers = 2
					}
				}
				if got := countMarkers(t, r.raw); got != wantMarkers {
					t.Errorf("post %d: %d markers, want %d\n%s", i, got, wantMarkers, r.raw)
				}
				if hasTools {
					toolPosts++
					if tc.want != nil && !lastBlockHasMarker(r.body) {
						t.Errorf("post %d: tail marker is not on the last block", i)
					}
				}
			}
			if toolPosts != 2 {
				t.Errorf("%d tool requests, want 2", toolPosts)
			}
			first, second := posts[2], posts[3]
			if lastBlockType(first.body) != "text" || lastBlockType(second.body) != "tool_result" {
				t.Errorf("tail block types %q and %q", lastBlockType(first.body), lastBlockType(second.body))
			}
		})
	}
}

func lastBlock(req map[string]any) map[string]any {
	msgs, _ := req["messages"].([]any)
	if len(msgs) == 0 {
		return nil
	}
	last, _ := msgs[len(msgs)-1].(map[string]any)
	blocks, _ := last["content"].([]any)
	if len(blocks) == 0 {
		return nil
	}
	b, _ := blocks[len(blocks)-1].(map[string]any)
	return b
}

func lastBlockType(req map[string]any) string {
	t, _ := lastBlock(req)["type"].(string)
	return t
}

func lastBlockHasMarker(req map[string]any) bool {
	_, ok := lastBlock(req)["cache_control"]
	return ok
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// Acceptance ("Probe"): the system role step's system text is the system
// array, and steps without one carry the single-byte block.
func TestMessagesProbeSystemTexts(t *testing.T) {
	s, a := newMessagesProbe(t, "5m", true, nil)
	runMessagesProbe(t, a)
	texts := map[string]int{}
	for _, r := range s.posts() {
		system := r.body["system"].([]any)
		if len(system) != 1 {
			t.Fatalf("system blocks: %v", system)
		}
		texts[system[0].(map[string]any)["text"].(string)]++
	}
	if texts["Reply with the single word PING"] != 1 {
		t.Errorf("system texts: %v", texts)
	}
	if texts["."] != len(s.posts())-1 {
		t.Errorf("system texts: %v", texts)
	}
}

// Acceptance ("Probe"): the output bound is the first POST, max_tokens is the
// record's field and the profile's stays empty.
func TestMessagesProbeRecordsDialectValues(t *testing.T) {
	s, a := newMessagesProbe(t, "", true, nil)
	record := runMessagesProbe(t, a)
	if record.AdapterVersion != "anthropic-messages-v1" {
		t.Errorf("adapter version %q", record.AdapterVersion)
	}
	if record.MaxTokensField != "max_tokens" || a.profile.MaxTokensField != "" {
		t.Errorf("record field %q, profile field %q", record.MaxTokensField, a.profile.MaxTokensField)
	}
	if record.ReportedModel != "m1" || record.SystemRoleHonored != transport.TriYes || record.UsageAvailable != transport.TriYes {
		t.Errorf("record: %+v", record)
	}
	first := s.posts()[0]
	if first.body["max_tokens"] != float64(probeOutputLimit) {
		t.Errorf("first POST max_tokens %v", first.body["max_tokens"])
	}
	if _, has := first.body["tool_choice"]; has {
		t.Error("tool_choice on the output-bound request")
	}
}

// Acceptance ("Probe"): a first POST refused fails the probe at that step,
// whatever the message, and records nothing as no.
func TestMessagesProbeOutputBoundRefusedFailsProbe(t *testing.T) {
	for _, message := range []string{"cache_control is not allowed here", "something unrelated"} {
		t.Run(message, func(t *testing.T) {
			reply := func(map[string]any) (int, string) {
				return 400, `{"type":"error","error":{"type":"invalid_request_error","message":"` + message + `"}}`
			}
			s, a := newMessagesProbe(t, "5m", true, reply)
			record, err := a.Probe(context.Background(), "m", "m1", transport.ProbeOptions{AssumedContextLen: 1000})
			if err == nil {
				t.Fatal("probe succeeded")
			}
			var step *transport.ProbeStepError
			if !errors.As(err, &step) || step.Step != "max_tokens" {
				t.Fatalf("error %v, want a failure at max_tokens", err)
			}
			if len(s.posts()) != 1 {
				t.Errorf("%d posts after a refused first POST", len(s.posts()))
			}
			if record.ToolCalls != transport.TriUnknown || record.SystemRoleHonored != transport.TriUnknown || len(record.ToolRestrictions) != 0 {
				t.Errorf("record carries findings: %+v", record)
			}
			if !strings.Contains(string(record.Raw), message) {
				t.Errorf("server's message not in the raw record: %s", record.Raw)
			}
		})
	}
}

func toolReply(first, second func(req map[string]any) (int, string)) func(map[string]any) (int, string) {
	return func(req map[string]any) (int, string) {
		if _, has := req["tools"]; !has {
			return defaultMessagesReply(req)
		}
		if lastBlockType(req) == "tool_result" {
			return second(req)
		}
		return first(req)
	}
}

func okSecondMessages(map[string]any) (int, string) {
	return 200, messagesProbeBody("end_turn", textContent("done"), 5)
}

func toolPosts(s *messagesProbeServer) []probeSeen {
	var out []probeSeen
	for _, r := range s.posts() {
		if _, has := r.body["tools"]; has {
			out = append(out, r)
		}
	}
	return out
}

// Acceptance ("Probe", tool-call outcomes): yes, and the second request holds
// the first's text and calls, a fixed result per call, no thinking, no tool_choice.
func TestMessagesProbeToolCallsYes(t *testing.T) {
	first := func(map[string]any) (int, string) {
		content := append([]any{map[string]any{"type": "thinking", "thinking": "hmm", "signature": "sig"}}, textContent("calling")...)
		content = append(content, toolUseContent("toolu_1")...)
		content = append(content, toolUseContent("toolu_2")...)
		return 200, messagesProbeBody("tool_use", content, 5)
	}
	s, a := newMessagesProbe(t, "5m", true, toolReply(first, okSecondMessages))
	record := runMessagesProbe(t, a)
	if record.ToolCalls != transport.TriYes {
		t.Fatalf("tool_calls %q", record.ToolCalls)
	}
	tp := toolPosts(s)
	if len(tp) != 2 {
		t.Fatalf("%d tool requests", len(tp))
	}
	if !jsonEqual(tp[0].body["tool_choice"], map[string]any{"type": "tool", "name": probeToolName}) {
		t.Errorf("first tool_choice %v", tp[0].body["tool_choice"])
	}
	second := tp[1]
	if _, has := second.body["tool_choice"]; has {
		t.Error("second request forces a choice")
	}
	if bytes.Contains(second.raw, []byte("thinking")) {
		t.Errorf("second request holds a thinking block: %s", second.raw)
	}
	msgs := second.body["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("messages: %s", second.raw)
	}
	assistant := msgs[1].(map[string]any)["content"].([]any)
	if len(assistant) != 3 || assistant[0].(map[string]any)["text"] != "calling" || assistant[1].(map[string]any)["type"] != "tool_use" {
		t.Errorf("assistant blocks: %v", assistant)
	}
	results := msgs[2].(map[string]any)["content"].([]any)
	if len(results) != 2 {
		t.Fatalf("results: %v", results)
	}
	for i, id := range []string{"toolu_1", "toolu_2"} {
		r := results[i].(map[string]any)
		if r["type"] != "tool_result" || r["tool_use_id"] != id || r["content"] != probeToolResult {
			t.Errorf("result %d: %v", i, r)
		}
	}
	if a.profile.MaxTokensField != "" || record.FinishReasons["tool_use"] != transport.StatusToolCalls || record.FinishReasons["end_turn"] != transport.StatusComplete {
		t.Errorf("finish reasons %v", record.FinishReasons)
	}
	if len(tp[0].raw) == 0 || tp[0].header.Get("X-Api-Key") == "" {
		t.Error("tool request lacks header")
	}
}

// Acceptance ("From review"): a forced first request answered 2xx without a
// call records no; under auto without a call, unknown.
func TestMessagesProbeToolCallsNoAndUnknown(t *testing.T) {
	noCall := func(map[string]any) (int, string) {
		return 200, messagesProbeBody("end_turn", textContent("I will not"), 5)
	}
	s, a := newMessagesProbe(t, "5m", true, toolReply(noCall, okSecondMessages))
	if record := runMessagesProbe(t, a); record.ToolCalls != transport.TriNo || len(toolPosts(s)) != 1 {
		t.Errorf("forced without a call: %q after %d tool requests", record.ToolCalls, len(toolPosts(s)))
	}

	refusedThenNoCall := func(req map[string]any) (int, string) {
		if jsonEqual(req["tool_choice"], map[string]any{"type": "auto"}) {
			return noCall(req)
		}
		return 400, `{"type":"error","error":{"type":"invalid_request_error","message":"tool_choice: type tool is not supported"}}`
	}
	s, a = newMessagesProbe(t, "5m", true, toolReply(refusedThenNoCall, okSecondMessages))
	record := runMessagesProbe(t, a)
	if record.ToolCalls != transport.TriUnknown {
		t.Errorf("auto without a call: %q", record.ToolCalls)
	}
	if len(record.ToolRestrictions) != 1 || record.ToolRestrictions[0] != forcedToolChoiceUnsupported {
		t.Errorf("restrictions %v", record.ToolRestrictions)
	}
	if len(toolPosts(s)) != 2 {
		t.Errorf("%d tool requests", len(toolPosts(s)))
	}
}

// Acceptance ("Probe"): a refused forced choice falls back to auto, records the
// restriction, and the retry differs from the request before it in tool_choice alone.
func TestMessagesProbeForcedChoiceRetryDiffersInToolChoiceAlone(t *testing.T) {
	first := func(req map[string]any) (int, string) {
		if jsonEqual(req["tool_choice"], map[string]any{"type": "auto"}) {
			return 200, messagesProbeBody("tool_use", toolUseContent("toolu_1"), 5)
		}
		return 400, `{"type":"error","error":{"type":"invalid_request_error","message":"tool_choice: type \"tool\" is not supported for this model"}}`
	}
	for _, cache := range []string{"5m", "1h", "off"} {
		s, a := newMessagesProbe(t, cache, true, toolReply(first, okSecondMessages))
		record := runMessagesProbe(t, a)
		if record.ToolCalls != transport.TriYes || len(record.ToolRestrictions) != 1 {
			t.Fatalf("%s: tool_calls %q restrictions %v", cache, record.ToolCalls, record.ToolRestrictions)
		}
		tp := toolPosts(s)
		if len(tp) != 3 {
			t.Fatalf("%s: %d tool requests", cache, len(tp))
		}
		forced := bytes.Replace(tp[0].raw, []byte(`"tool_choice":{"type":"tool","name":"probe_tool"}`), []byte(`"tool_choice":{"type":"auto"}`), 1)
		if !bytes.Equal(forced, tp[1].raw) || bytes.Equal(tp[0].raw, tp[1].raw) {
			t.Errorf("%s: retry differs by more than tool_choice:\n%s\n%s", cache, tp[0].raw, tp[1].raw)
		}
		if _, has := tp[2].body["tool_choice"]; has {
			t.Errorf("%s: continuation sends tool_choice", cache)
		}
	}
}

// Acceptance ("Probe"): calibration sends a one-byte baseline first and only,
// records it and computes with 4095.
func TestMessagesProbeCalibrationBaseline(t *testing.T) {
	reply := func(req map[string]any) (int, string) {
		tokens := 20
		if len(lastUserText(req)) > 100 {
			tokens = 20 + 819 // 4095/819 = 5 bytes per token
		}
		return 200, messagesProbeBody("end_turn", textContent("PING"), tokens)
	}
	s, a := newMessagesProbe(t, "5m", true, reply)
	record := runMessagesProbe(t, a)
	c := record.Calibration
	if !c.Available || c.BaselineBytes != 1 || c.BaselinePromptTokens != 20 || c.ObservedPromptTokens != 839 {
		t.Fatalf("calibration %+v", c)
	}
	if len(calibrationText) != 4096 || c.BytesPerToken != 5 {
		t.Errorf("bytes per token %v for a text of %d bytes", c.BytesPerToken, len(calibrationText))
	}
	var users []string
	for _, r := range s.posts() {
		if text := lastUserText(r.body); text == "." || strings.HasPrefix(text, "The quick brown fox") {
			users = append(users, text)
		}
		if text := lastUserText(r.body); text == "" && r.body["tools"] == nil {
			t.Errorf("empty user text sent: %s", r.raw)
		}
	}
	if len(users) != 2 || users[0] != "." || users[1] != calibrationText {
		t.Errorf("calibration requests: %q", users)
	}
}

func TestMessagesProbeCalibrationUnavailableUsage(t *testing.T) {
	reply := func(req map[string]any) (int, string) {
		return 200, `{"model":"m1","stop_reason":"end_turn","content":[{"type":"text","text":"PING"}]}`
	}
	_, a := newMessagesProbe(t, "5m", true, reply)
	record := runMessagesProbe(t, a)
	if record.Calibration.Available || record.UsageAvailable != transport.TriNo {
		t.Errorf("calibration %+v usage %q", record.Calibration, record.UsageAvailable)
	}
}

// The guard: an observed prompt count not above the baseline's is no calibration.
func TestMessagesProbeCalibrationCountNotAboveBaseline(t *testing.T) {
	for _, observed := range []int{20, 19} {
		reply := func(req map[string]any) (int, string) {
			tokens := 20
			if len(lastUserText(req)) > 100 {
				tokens = observed
			}
			return 200, messagesProbeBody("end_turn", textContent("PING"), tokens)
		}
		_, a := newMessagesProbe(t, "5m", true, reply)
		record := runMessagesProbe(t, a)
		if record.Calibration.Available {
			t.Errorf("observed %d: calibration %+v", observed, record.Calibration)
		}
	}
}

// Section 7 restates v16 section 6's outcomes: only a second 2xx complete
// answer under the expected model is yes; every other answer is unknown.
func TestMessagesProbeToolCallsUnknownOutcomes(t *testing.T) {
	toolFirst := func(map[string]any) (int, string) {
		return 200, messagesProbeBody("tool_use", toolUseContent("toolu_1"), 5)
	}
	wrongModel := func(stop string, content []any) string {
		return strings.Replace(messagesProbeBody(stop, content, 5), `"model":"m1"`, `"model":"other"`, 1)
	}
	noModel := func(stop string, content []any) string {
		return strings.Replace(messagesProbeBody(stop, content, 5), `"model":"m1",`, "", 1)
	}
	cases := map[string]func(map[string]any) (int, string){
		"second http refusal": toolReply(toolFirst, func(map[string]any) (int, string) {
			return 400, `{"type":"error","error":{"type":"invalid_request_error","message":"nope"}}`
		}),
		"second 2xx refusal": toolReply(toolFirst, func(map[string]any) (int, string) {
			return 200, messagesProbeBody("refusal", textContent(""), 5)
		}),
		"second truncated": toolReply(toolFirst, func(map[string]any) (int, string) {
			return 200, messagesProbeBody("max_tokens", textContent("do"), 5)
		}),
		"second wrong model": toolReply(toolFirst, func(map[string]any) (int, string) {
			return 200, wrongModel("end_turn", textContent("done"))
		}),
		"second no model": toolReply(toolFirst, func(map[string]any) (int, string) {
			return 200, noModel("end_turn", textContent("done"))
		}),
		"first truncated": toolReply(func(map[string]any) (int, string) {
			return 200, messagesProbeBody("max_tokens", toolUseContent("toolu_1"), 5)
		}, okSecondMessages),
		"first wrong model": toolReply(func(map[string]any) (int, string) {
			return 200, wrongModel("tool_use", toolUseContent("toolu_1"))
		}, okSecondMessages),
		"first no model": toolReply(func(map[string]any) (int, string) {
			return 200, noModel("tool_use", toolUseContent("toolu_1"))
		}, okSecondMessages),
	}
	for name, reply := range cases {
		t.Run(name, func(t *testing.T) {
			_, a := newMessagesProbe(t, "5m", true, reply)
			record := runMessagesProbe(t, a)
			if record.ToolCalls != transport.TriUnknown {
				t.Errorf("tool_calls %q, want unknown", record.ToolCalls)
			}
		})
	}
}

// The finish vocabulary is keyed by MC-08's encoding: a plain completion, a
// tool step and a truncation are distinct entries, in the record and in the
// redacted export.
func TestMessagesProbeFinishVocabularyInRecordAndExport(t *testing.T) {
	first := func(map[string]any) (int, string) {
		return 200, messagesProbeBody("tool_use", toolUseContent("toolu_1"), 5)
	}
	second := func(map[string]any) (int, string) {
		return 200, messagesProbeBody("max_tokens", textContent("do"), 5)
	}
	_, a := newMessagesProbe(t, "5m", true, toolReply(first, second))
	record := runMessagesProbe(t, a)
	want := map[string]transport.CompletionStatus{
		"end_turn":   transport.StatusComplete,
		"tool_use":   transport.StatusToolCalls,
		"max_tokens": transport.StatusTruncated,
	}
	for k, v := range want {
		if record.FinishReasons[k] != v {
			t.Errorf("record finish %q = %q, want %q (%v)", k, record.FinishReasons[k], v, record.FinishReasons)
		}
	}
	export, err := evidence.Redact(record, a.profile)
	if err != nil {
		t.Fatalf("redact: %v", err)
	}
	for k, v := range want {
		if export.FinishReasons[k] != v {
			t.Errorf("export finish %q = %q, want %q (%v)", k, export.FinishReasons[k], v, export.FinishReasons)
		}
	}
}

// Acceptance ("Probe"): the over-length reply of section 7 is rejected:context,
// and the over-length request is sent under the marker test with the system block.
func TestMessagesProbeOverLengthRejectedContext(t *testing.T) {
	reply := func(req map[string]any) (int, string) {
		if len(lastUserText(req)) > 5000 {
			return 400, `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 300000 tokens > 200000 maximum"}}`
		}
		return defaultMessagesReply(req)
	}
	s, a := newMessagesProbe(t, "5m", true, reply)
	record := runMessagesProbe(t, a)
	if record.OverLength != "rejected:context" || record.EligibleRequiredReviewer != transport.TriYes {
		t.Errorf("over-length %q eligible %q", record.OverLength, record.EligibleRequiredReviewer)
	}
	if !strings.Contains(record.OverLengthDetail, "prompt is too long") {
		t.Errorf("detail %q", record.OverLengthDetail)
	}
	posts := s.posts()
	last := posts[len(posts)-1]
	if _, has := systemMarker(t, last.body); !has {
		t.Error("over-length request lacks the static marker")
	}
}

// A refusal other than the context one is classified by the rule in use.
func TestMessagesProbeOverLengthOtherRefusal(t *testing.T) {
	reply := func(req map[string]any) (int, string) {
		if len(lastUserText(req)) > 5000 {
			return 400, `{"type":"error","error":{"type":"invalid_request_error","message":"bad request"}}`
		}
		return defaultMessagesReply(req)
	}
	_, a := newMessagesProbe(t, "5m", true, reply)
	if record := runMessagesProbe(t, a); record.OverLength != "rejected:other" {
		t.Errorf("over-length %q", record.OverLength)
	}
}

// The tool_choice member is sent nowhere but the tool-call step's first requests.
func TestMessagesProbeToolChoiceOnlyInFirstToolRequest(t *testing.T) {
	first := func(map[string]any) (int, string) {
		return 200, messagesProbeBody("tool_use", toolUseContent("toolu_1"), 5)
	}
	s, a := newMessagesProbe(t, "5m", true, toolReply(first, okSecondMessages))
	runMessagesProbe(t, a)
	n := 0
	for _, r := range s.posts() {
		if _, has := r.body["tool_choice"]; has {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d requests carry tool_choice", n)
	}
}
