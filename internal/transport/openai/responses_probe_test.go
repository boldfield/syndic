package openai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

// responsesProbeServer is a fake /responses server for probe tests.
type responsesProbeServer struct {
	mu   sync.Mutex
	reqs []map[string]any
	// reply decides the response to one /responses request; the default is a
	// plain completion that echoes PING.
	reply func(req map[string]any) (int, string)
}

func (s *responsesProbeServer) sent() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.reqs...)
}

func probeResponsesBody(status, reason, text string, inputTokens int) string {
	out := []any{
		map[string]any{"type": "reasoning", "encrypted_content": "opaque"},
		map[string]any{"type": "message", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": text}}},
	}
	body := map[string]any{
		"model":  "m1",
		"status": status,
		"output": out,
		"usage":  map[string]any{"input_tokens": inputTokens, "output_tokens": 3},
	}
	if reason != "" {
		body["incomplete_details"] = map[string]any{"reason": reason}
	}
	b, _ := json.Marshal(body)
	return string(b)
}

// defaultResponsesReply is a calibrating, PING-echoing server.
func defaultResponsesReply(req map[string]any) (int, string) {
	items, _ := req["input"].([]any)
	tokens := 5
	text := "PING"
	if len(items) > 0 {
		last, _ := items[len(items)-1].(map[string]any)
		content, _ := last["content"].(string)
		if len(content) > 100 {
			tokens = 5 + len(content)/4
		}
	}
	return 200, probeResponsesBody("completed", "", text, tokens)
}

func newResponsesProbe(t *testing.T, effort string, reply func(map[string]any) (int, string)) (*responsesProbeServer, *ResponsesAdapter, config.EndpointProfile) {
	t.Helper()
	s := &responsesProbeServer{reply: reply}
	if s.reply == nil {
		s.reply = defaultResponsesReply
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
			return
		}
		if r.URL.Path != "/responses" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(raw, &req)
		s.mu.Lock()
		s.reqs = append(s.reqs, req)
		s.mu.Unlock()
		status, body := s.reply(req)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	profile := config.EndpointProfile{
		Name:    "ep",
		BaseURL: srv.URL,
		Dialect: config.DialectResponsesV1,
	}
	if effort != "" {
		profile.ResolvedReasoningEfforts = map[string]string{"m1": effort}
	}
	return s, NewResponsesAdapter(profile, &mockResolver{}), profile
}

func TestResponsesProbeRecordsDialectValues(t *testing.T) {
	s, a, _ := newResponsesProbe(t, "", nil)
	record, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{AssumedContextLen: 1000})
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if record.AdapterVersion != ResponsesAdapterVersion {
		t.Errorf("adapter version %q", record.AdapterVersion)
	}
	if record.MaxTokensField != "max_output_tokens" || a.profile.MaxTokensField != "" {
		t.Errorf("record field %q, profile field %q", record.MaxTokensField, a.profile.MaxTokensField)
	}
	if record.ReportedModel != "m1" || record.SystemRoleHonored != transport.TriYes || record.ToolCalls != transport.TriNo {
		t.Errorf("record: %+v", record)
	}
	if !record.Calibration.Available || record.UsageAvailable != transport.TriYes {
		t.Errorf("calibration %+v usage %q", record.Calibration, record.UsageAvailable)
	}
	if got := record.FinishReasons["completed"]; got != transport.StatusComplete {
		t.Errorf("finish reasons: %v", record.FinishReasons)
	}
	// The default effort is high, and every request carries it.
	reqs := s.sent()
	if len(reqs) == 0 {
		t.Fatal("no requests")
	}
	for i, req := range reqs {
		reasoning, _ := req["reasoning"].(map[string]any)
		if reasoning["effort"] != "high" {
			t.Errorf("request %d reasoning: %v", i, req["reasoning"])
		}
		if req["store"] != false || req["stream"] != false {
			t.Errorf("request %d: %v", i, req)
		}
		if _, ok := req["max_tokens"]; ok {
			t.Errorf("request %d carries max_tokens", i)
		}
	}
	// A system item, not a developer item or a parameter, carries the system text.
	sys := false
	for _, req := range reqs {
		items, _ := req["input"].([]any)
		first, _ := items[0].(map[string]any)
		if first["role"] == "system" {
			sys = true
		}
	}
	if !sys {
		t.Error("no request holds a system item")
	}
	if record.OverLength != "accepted_whole" && record.OverLength != "markers_missing" {
		t.Errorf("over-length %q", record.OverLength)
	}
	var raw map[string]map[string]any
	if err := json.Unmarshal(record.Raw, &raw); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"models", "max_output_tokens", "system_role", "calibration_baseline", "calibration", "over_length"} {
		if _, ok := raw[step]; !ok {
			t.Errorf("raw record lacks step %q", step)
		}
	}
}

func TestResponsesProbeUnsetSendsNoReasoning(t *testing.T) {
	s, a, _ := newResponsesProbe(t, "unset", nil)
	if _, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, req := range s.sent() {
		if _, ok := req["reasoning"]; ok {
			t.Errorf("reasoning sent under unset: %v", req)
		}
		if bound, _ := req["max_output_tokens"].(float64); int(bound) < responsesReasoningRoom("medium") {
			t.Errorf("unset bound %v leaves no room for the server's default effort", bound)
		}
	}
}

func TestResponsesProbeEveryRequestCarriesEffortAndRoom(t *testing.T) {
	for _, effort := range []string{"none", "minimal", "low", "xhigh"} {
		s, a, _ := newResponsesProbe(t, effort, nil)
		if _, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{AssumedContextLen: 1000}); err != nil {
			t.Fatal(err)
		}
		for i, req := range s.sent() {
			reasoning, _ := req["reasoning"].(map[string]any)
			if reasoning["effort"] != effort {
				t.Errorf("%s request %d reasoning %v", effort, i, req["reasoning"])
			}
			bound, _ := req["max_output_tokens"].(float64)
			if bound < 16 {
				t.Errorf("%s request %d bound %v", effort, i, bound)
			}
			if int(bound) < responsesReasoningRoom(effort) {
				t.Errorf("%s request %d bound %v leaves no room for reasoning", effort, i, bound)
			}
		}
	}
}

func TestResponsesProbeEffortRefusedFailsAtFirstRequest(t *testing.T) {
	const message = "Unsupported value: 'none' is not supported with this model."
	s, a, _ := newResponsesProbe(t, "none", func(map[string]any) (int, string) {
		return 400, `{"error":{"message":"` + message + `","code":"unsupported_value"}}`
	})
	record, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{})
	if err == nil {
		t.Fatal("probe succeeded")
	}
	var pe *transport.ProbeStepError
	if !errors.As(err, &pe) || pe.Step != "max_output_tokens" || pe.Status != 400 {
		t.Fatalf("error %v", err)
	}
	if !strings.Contains(string(record.Raw), "Unsupported value") {
		t.Errorf("raw record lacks the server's message: %s", record.Raw)
	}
	if n := len(s.sent()); n != 1 {
		t.Errorf("%d requests sent; nothing is retried at another effort", n)
	}
	if record.SystemRoleHonored == transport.TriNo || record.ToolCalls == transport.TriNo || record.UsageAvailable == transport.TriNo {
		t.Errorf("a negative finding was recorded: %+v", record)
	}
}

func TestResponsesProbeOverLengthContextRejected(t *testing.T) {
	_, a, _ := newResponsesProbe(t, "", func(req map[string]any) (int, string) {
		items, _ := req["input"].([]any)
		last, _ := items[len(items)-1].(map[string]any)
		if c, _ := last["content"].(string); len(c) > 5000 {
			return 400, `{"error":{"message":"too long","code":"context_length_exceeded"}}`
		}
		return defaultResponsesReply(req)
	})
	record, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{AssumedContextLen: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if record.OverLength != "rejected:context" || record.EligibleRequiredReviewer != transport.TriYes {
		t.Errorf("over-length %q reviewer %q", record.OverLength, record.EligibleRequiredReviewer)
	}
}

func TestResponsesProbeNeverSendsTruncation(t *testing.T) {
	s, a, _ := newResponsesProbe(t, "", nil)
	if _, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{AssumedContextLen: 1000}); err != nil {
		t.Fatal(err)
	}
	for _, req := range s.sent() {
		if _, ok := req["truncation"]; ok {
			t.Errorf("truncation sent: %v", req)
		}
	}
}

func TestResponsesProbeFinishVocabularyKeysDoNotCollide(t *testing.T) {
	// The output-bound step sees rule 1; the system-role step sees a server
	// whose status is literally the rule 1 string.
	calls := 0
	_, a, _ := newResponsesProbe(t, "", func(req map[string]any) (int, string) {
		calls++
		switch calls {
		case 1:
			return 200, probeResponsesBody("incomplete", "max_output_tokens", "", 5)
		case 2:
			return 200, probeResponsesBody("incomplete:max_output_tokens", "", "PING", 5)
		case 3: // the tool-call step, truncated: the same entry as the first
			return 200, probeResponsesBody("incomplete", "max_output_tokens", "", 5)
		}
		return defaultResponsesReply(req)
	})
	record, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{DisableCalibration: true, DisableOverLength: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(record.FinishReasons) != 2 ||
		record.FinishReasons["incomplete:max_output_tokens"] != transport.StatusTruncated ||
		record.FinishReasons[`other:["incomplete:max_output_tokens",null]`] != transport.StatusError {
		t.Errorf("finish reasons: %v", record.FinishReasons)
	}
	var export map[string]any
	exported, _ := json.Marshal(record.FinishReasons)
	if err := json.Unmarshal(exported, &export); err != nil || len(export) != 2 {
		t.Errorf("export: %s", exported)
	}
}

func TestResponsesProbeTruncatedSystemRoleIsInconclusive(t *testing.T) {
	calls := 0
	_, a, _ := newResponsesProbe(t, "", func(req map[string]any) (int, string) {
		calls++
		if calls == 2 {
			return 200, probeResponsesBody("incomplete", "max_output_tokens", "", 5)
		}
		return defaultResponsesReply(req)
	})
	record, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{DisableCalibration: true, DisableOverLength: true})
	if err != nil {
		t.Fatal(err)
	}
	if record.SystemRoleHonored != transport.TriUnknown {
		t.Errorf("system role %q", record.SystemRoleHonored)
	}
}

func TestResponsesProbeTruncatedSystemRoleWithPingIsInconclusive(t *testing.T) {
	calls := 0
	_, a, _ := newResponsesProbe(t, "", func(req map[string]any) (int, string) {
		calls++
		if calls == 2 {
			return 200, probeResponsesBody("incomplete", "max_output_tokens", "PING", 5)
		}
		return defaultResponsesReply(req)
	})
	record, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{DisableCalibration: true, DisableOverLength: true})
	if err != nil {
		t.Fatal(err)
	}
	if record.SystemRoleHonored != transport.TriUnknown {
		t.Errorf("system role %q", record.SystemRoleHonored)
	}
}

func TestResponsesProbeNoModelIsIncomplete(t *testing.T) {
	_, a, _ := newResponsesProbe(t, "", func(map[string]any) (int, string) {
		return 200, `{"status":"completed","output":[]}`
	})
	_, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{DisableCalibration: true, DisableOverLength: true})
	if !errors.Is(err, transport.ErrIncompleteProbe) {
		t.Fatalf("error %v", err)
	}
}

func TestResponsesProbeStopsOnHook(t *testing.T) {
	s, a, _ := newResponsesProbe(t, "", nil)
	_, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{
		BeforeSend: func(req *transport.ProbeRequest) error {
			if req.Step == "system_role" {
				return errors.New("budget")
			}
			return nil
		},
	})
	if !errors.Is(err, transport.ErrNotSent) {
		t.Fatalf("error %v", err)
	}
	var pe *transport.ProbeStepError
	if !errors.As(err, &pe) || pe.Step != "system_role" {
		t.Errorf("step error %v", err)
	}
	if n := len(s.sent()); n != 1 {
		t.Errorf("%d requests", n)
	}
}

func TestResponsesProbeUnauthorized(t *testing.T) {
	_, a, _ := newResponsesProbe(t, "", func(map[string]any) (int, string) { return 401, `{"error":"no"}` })
	_, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{})
	if !errors.Is(err, transport.ErrUnauthorized) {
		t.Fatalf("error %v", err)
	}
}

func TestResponsesProbeEndpointMismatch(t *testing.T) {
	_, a, _ := newResponsesProbe(t, "", nil)
	if _, err := a.Probe(context.Background(), "other", "m1", transport.ProbeOptions{}); err == nil {
		t.Fatal("expected an error")
	}
}

func TestResponsesProbeOverLengthTruncatedIsInconclusive(t *testing.T) {
	_, a, _ := newResponsesProbe(t, "", func(req map[string]any) (int, string) {
		items, _ := req["input"].([]any)
		last, _ := items[len(items)-1].(map[string]any)
		if c, _ := last["content"].(string); len(c) > 5000 {
			return 200, probeResponsesBody("incomplete", "max_output_tokens", "", 5)
		}
		return defaultResponsesReply(req)
	})
	record, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{AssumedContextLen: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if record.OverLength != "errored" {
		t.Errorf("over-length %q; a truncated reply is inconclusive", record.OverLength)
	}
}

func TestResponsesProbeOutputBoundLimitRefusalIsNotRetried(t *testing.T) {
	s, a, _ := newResponsesProbe(t, "", func(map[string]any) (int, string) {
		return 400, `{"error":{"message":"Output Limit Was Reached"}}`
	})
	_, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{})
	var pe *transport.ProbeStepError
	if !errors.As(err, &pe) || pe.Step != "max_output_tokens" {
		t.Fatalf("error %v", err)
	}
	if n := len(s.sent()); n != 1 {
		t.Errorf("%d requests sent", n)
	}
}
