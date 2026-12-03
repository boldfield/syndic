package openai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/contracttest"
)

// responsesTestBackend is the Responses dialect's backend for the contract
// suite, over httptest.
type responsesTestBackend struct{}

func responsesMessageBody(model, status, incompleteReason, text string) string {
	body := map[string]any{
		"model":  model,
		"status": status,
		"output": []any{
			map[string]any{"type": "reasoning", "encrypted_content": "opaque"},
			map[string]any{
				"type":   "message",
				"status": "completed",
				"content": []any{
					map[string]any{"type": "output_text", "text": text},
				},
			},
		},
		"usage": map[string]any{"input_tokens": 10, "output_tokens": 5},
	}
	if incompleteReason != "" {
		body["incomplete_details"] = map[string]any{"reason": incompleteReason}
	}
	encoded, _ := json.Marshal(body)
	return string(encoded)
}

func (responsesTestBackend) Setup(t *testing.T, cse contracttest.Case) contracttest.Fixture {
	const secret = "super-secret-token"
	var primaryHits, foreignHits atomic.Int32

	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		foreignHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(responsesMessageBody("contract-model", "completed", "", "should not be reached")))
	}))
	t.Cleanup(foreign.Close)

	// The deadline case waits for the client to give up, not for a timer.
	release := make(chan struct{})

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		if r.URL.Path != "/responses" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch cse {
		case contracttest.Success:
			_, _ = w.Write([]byte(responsesMessageBody("contract-model", "completed", "", "This is the response.")))
		case contracttest.DeadlineExceeded:
			select {
			case <-r.Context().Done():
			case <-release:
			}
		case contracttest.MalformedBody:
			_, _ = w.Write([]byte(`{"invalid": "json"`))
		case contracttest.ConnectionReset:
			hj, ok := w.(http.Hijacker)
			if !ok {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = conn.Close()
		case contracttest.Truncated:
			_, _ = w.Write([]byte(responsesMessageBody("contract-model", "incomplete", "max_output_tokens", "Response was truncated.")))
		case contracttest.Refused:
			_, _ = w.Write([]byte(responsesMessageBody("contract-model", "incomplete", "content_filter", "I cannot respond to this.")))
		case contracttest.AuthFailure:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error": "unauthorized"}`))
		case contracttest.ServerError:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error": "internal server error"}`))
		case contracttest.IdentityMismatch:
			_, _ = w.Write([]byte(responsesMessageBody("different-model", "completed", "", "Response from different model.")))
		case contracttest.RedirectOtherHost:
			http.Redirect(w, r, foreign.URL+"/responses", http.StatusFound)
		case contracttest.SecretEcho:
			_, _ = w.Write([]byte(responsesMessageBody("contract-model", "completed", "", "The secret is: "+secret)))
		}
	}))
	t.Cleanup(primary.Close)
	// Cleanups run last-in first-out: the handler is released before Close waits for it.
	t.Cleanup(func() { close(release) })

	profile := config.EndpointProfile{
		Name:         "test",
		BaseURL:      primary.URL,
		Auth:         &config.SecretRef{Source: "env", Name: "test-secret"},
		ExtraHeaders: map[string]config.SecretRef{},
		Dialect:      config.DialectResponsesV1,
	}

	expected := transport.Expected{
		Identity:      transport.NewUnknownIdentity(),
		ReportedModel: "contract-model",
	}
	if cse == contracttest.SecretEcho {
		expected.ReportedModel = "different-model"
	}

	return contracttest.Fixture{
		Adapter:     NewResponsesAdapter(profile, &mockResolver{secret: secret}),
		Secret:      secret,
		Expected:    expected,
		PrimaryHits: func() int { return int(primaryHits.Load()) },
		ForeignHits: func() int { return int(foreignHits.Load()) },
	}
}

func TestContractResponses(t *testing.T) {
	contracttest.Run(t, responsesTestBackend{})
}

func TestResponsesAdapterVersion(t *testing.T) {
	if ResponsesAdapterVersion != "openai-responses-v1" {
		t.Fatalf("ResponsesAdapterVersion = %q", ResponsesAdapterVersion)
	}
	if AdapterVersion != "openai-v2" {
		t.Fatalf("AdapterVersion = %q", AdapterVersion)
	}
}

func responsesRequestFor(model string, bound int) transport.CompleteRequest {
	return transport.CompleteRequest{
		Envelope: transport.AttemptEnvelope{
			Participant: "p", TurnID: "t", Phase: "ph", Epoch: 1,
			AttemptID: "a1", CandidateHash: "h",
		},
		Model:           model,
		Messages:        []transport.Message{{Role: "user", Content: "hi"}},
		MaxOutputTokens: bound,
		Deadline:        time.Now().Add(5 * time.Second),
	}
}

// captureServer records the body of each request it receives and answers
// with answer.
func captureServer(t *testing.T, path string, answer string) (*httptest.Server, func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var seen []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		seen = append(seen, body)
		mu.Unlock()
		if r.URL.Path != path {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(server.Close)
	return server, func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), seen...)
	}
}

func TestResponsesRequestCarriesResolvedEffortOfItsModel(t *testing.T) {
	server, bodies := captureServer(t, "/responses", responsesMessageBody("m", "completed", "", "ok"))
	profile := config.EndpointProfile{
		Name:    "e",
		BaseURL: server.URL,
		Dialect: config.DialectResponsesV1,
		ResolvedReasoningEfforts: map[string]string{
			"participant-model": "low",
			"referee-model":     "xhigh",
			"quiet-model":       "unset",
		},
	}
	adapter := NewResponsesAdapter(profile, &mockResolver{})

	cases := []struct {
		model      string
		wantEffort string // empty: no reasoning key
	}{
		{"participant-model", "low"},
		{"referee-model", "xhigh"},
		{"quiet-model", ""},
		{"unlisted-model", config.DefaultReasoningEffort},
	}
	for _, tc := range cases {
		if _, err := adapter.Complete(context.Background(), responsesRequestFor(tc.model, 100)); err != nil {
			t.Fatalf("%s: %v", tc.model, err)
		}
	}
	got := bodies()
	if len(got) != len(cases) {
		t.Fatalf("server saw %d requests, want %d", len(got), len(cases))
	}
	for i, tc := range cases {
		body := got[i]
		if body["model"] != tc.model {
			t.Fatalf("request %d model = %v, want %s", i, body["model"], tc.model)
		}
		reasoning, present := body["reasoning"]
		if tc.wantEffort == "" {
			if present {
				t.Errorf("%s: reasoning = %v, want absent", tc.model, reasoning)
			}
			continue
		}
		m, _ := reasoning.(map[string]any)
		if len(m) != 1 || m["effort"] != tc.wantEffort {
			t.Errorf("%s: reasoning = %v, want {effort: %s}", tc.model, reasoning, tc.wantEffort)
		}
	}
}

func TestResponsesBoundBelowSixteenIsNotSent(t *testing.T) {
	server, bodies := captureServer(t, "/responses", responsesMessageBody("m", "completed", "", "ok"))
	adapter := NewResponsesAdapter(config.EndpointProfile{Name: "e", BaseURL: server.URL, Dialect: config.DialectResponsesV1}, &mockResolver{})

	beforeSendCalled := false
	req := responsesRequestFor("m", 15)
	req.BeforeSend = func(*transport.CompleteRequest) error {
		beforeSendCalled = true
		return nil
	}
	result, err := adapter.Complete(context.Background(), req)
	if !errors.Is(err, transport.ErrNotSent) {
		t.Fatalf("err = %v, want ErrNotSent", err)
	}
	if beforeSendCalled {
		t.Error("BeforeSend was called")
	}
	if len(bodies()) != 0 {
		t.Errorf("server saw %d requests, want 0", len(bodies()))
	}
	_ = result

	// The minimum itself is sent.
	if _, err := adapter.Complete(context.Background(), responsesRequestFor("m", 16)); err != nil {
		t.Fatalf("bound 16: %v", err)
	}
	if len(bodies()) != 1 {
		t.Errorf("server saw %d requests, want 1", len(bodies()))
	}
}

func TestResponsesUnrecognizedItemBesideVerdictIsErrorWithRawKept(t *testing.T) {
	answer := `{"model":"m","status":"completed","output":[` +
		`{"type":"message","content":[{"type":"output_text","text":"VERDICT: approve"}]},` +
		`{"type":"computer_call","id":"x"}]}`
	server, _ := captureServer(t, "/responses", answer)
	adapter := NewResponsesAdapter(config.EndpointProfile{Name: "e", BaseURL: server.URL, Dialect: config.DialectResponsesV1}, &mockResolver{})

	result, err := adapter.Complete(context.Background(), responsesRequestFor("m", 100))
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != transport.StatusError {
		t.Errorf("Status = %q, want error", result.Status)
	}
	if result.NativeFinish != "completed:unrecognized" {
		t.Errorf("NativeFinish = %q", result.NativeFinish)
	}
	if result.RawOutput != answer {
		t.Errorf("RawOutput = %q, want the body kept", result.RawOutput)
	}
}

func TestResponsesUnusableBodiesAreMalformed(t *testing.T) {
	for name, answer := range map[string]string{
		"no status": `{"model":"m","output":[]}`,
		"no output": `{"model":"m","status":"completed"}`,
		"not json":  `nope`,
	} {
		t.Run(name, func(t *testing.T) {
			server, _ := captureServer(t, "/responses", answer)
			adapter := NewResponsesAdapter(config.EndpointProfile{Name: "e", BaseURL: server.URL, Dialect: config.DialectResponsesV1}, &mockResolver{})
			result, err := adapter.Complete(context.Background(), responsesRequestFor("m", 100))
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != transport.StatusError || result.TransportStatus != transport.TransportStatusMalformedBody {
				t.Errorf("Status = %q, TransportStatus = %q", result.Status, result.TransportStatus)
			}
			if result.RawOutput != answer {
				t.Errorf("RawOutput = %q", result.RawOutput)
			}
		})
	}
}

func TestResponsesResultFieldsAndUsage(t *testing.T) {
	const secret = "super-secret-token"
	answer := `{"model":"reported","status":"completed","output":[` +
		`{"type":"message","content":[{"type":"output_text","text":"a "},{"type":"output_text","text":"` + secret + `"}]},` +
		`{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{\"k\":\"` + secret + `\"}"}` +
		`],"usage":{"input_tokens":7,"output_tokens":3}}`
	server, _ := captureServer(t, "/responses", answer)
	profile := config.EndpointProfile{
		Name: "e", BaseURL: server.URL, Dialect: config.DialectResponsesV1,
		Auth: &config.SecretRef{Source: "env", Name: "test-secret"},
	}
	adapter := NewResponsesAdapter(profile, &mockResolver{secret: secret})

	result, err := adapter.Complete(context.Background(), responsesRequestFor("m", 100))
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != transport.StatusToolCalls || result.NativeFinish != "completed:function_call" {
		t.Errorf("Status = %q, NativeFinish = %q", result.Status, result.NativeFinish)
	}
	if result.ReportedModel != "reported" {
		t.Errorf("ReportedModel = %q", result.ReportedModel)
	}
	if strings.Contains(result.Text, secret) || strings.Contains(result.RawOutput, secret) {
		t.Errorf("secret leaked: text %q raw %q", result.Text, result.RawOutput)
	}
	if len(result.ToolCalls) != 1 {
		t.Fatalf("ToolCalls = %v", result.ToolCalls)
	}
	call := result.ToolCalls[0]
	if call.ID != "call_1" || call.Type != "function" || call.Function.Name != "lookup" || strings.Contains(call.Function.Arguments, secret) {
		t.Errorf("call = %+v", call)
	}
	if result.Usage == nil || result.Usage.Prompt != 7 || result.Usage.Completion != 3 {
		t.Errorf("Usage = %+v", result.Usage)
	}
	usage, err := adapter.Usage(context.Background())
	if err != nil || usage.Prompt != 7 || usage.Completion != 3 {
		t.Errorf("adapter Usage() = %+v, %v", usage, err)
	}
}

func TestResponsesProbeIsNotBuilt(t *testing.T) {
	adapter := NewResponsesAdapter(config.EndpointProfile{Name: "e", Dialect: config.DialectResponsesV1}, &mockResolver{})
	_, err := adapter.Probe(context.Background(), "e", "m", transport.ProbeOptions{})
	if err == nil || !strings.Contains(err.Error(), "not built") {
		t.Fatalf("err = %v", err)
	}
}

func TestChatCompletionsRequestNeverCarriesReasoning(t *testing.T) {
	server, bodies := captureServer(t, "/chat/completions",
		`{"model":"m","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	// Even a profile that holds resolved efforts sends no reasoning field.
	profile := config.EndpointProfile{
		Name: "e", BaseURL: server.URL, Dialect: config.DialectChatCompletionsV1,
		MaxTokensField:           "max_tokens",
		ResolvedReasoningEfforts: map[string]string{"m": "high"},
	}
	adapter := New(profile, &mockResolver{})
	req := responsesRequestFor("m", 100)
	req.Tools = []transport.Tool{{Type: "function", Function: transport.ToolFunction{Name: "f", Parameters: map[string]any{"type": "object"}}}}
	if _, err := adapter.Complete(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got := bodies()
	if len(got) != 1 {
		t.Fatalf("server saw %d requests", len(got))
	}
	if _, present := got[0]["reasoning"]; present {
		t.Errorf("request carries reasoning: %v", got[0]["reasoning"])
	}
}
