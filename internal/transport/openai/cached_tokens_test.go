package openai

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

// cachedTokensCases are the details members of the MC-03 acceptance lines;
// want is the cache-read figure, nil for absent.
func cachedTokensCases() []struct {
	name    string
	details string // the text after `"<details>":`, or "" for the member absent
	want    *int64
} {
	i := func(n int64) *int64 { return &n }
	return []struct {
		name    string
		details string
		want    *int64
	}{
		{"present", `{"cached_tokens":1200}`, i(1200)},
		{"zero", `{"cached_tokens":0}`, i(0)},
		{"negative zero", `{"cached_tokens":-0}`, i(0)},
		{"exact beyond float64", `{"cached_tokens":9007199254740993}`, i(9007199254740993)},
		{"max int64", `{"cached_tokens":9223372036854775807}`, i(9223372036854775807)},
		{"overflow", `{"cached_tokens":9223372036854775808}`, nil},
		{"details absent", ``, nil},
		{"details null", `null`, nil},
		{"details string", `"x"`, nil},
		{"details array", `[1]`, nil},
		{"member absent", `{}`, nil},
		{"member null", `{"cached_tokens":null}`, nil},
		{"member string", `{"cached_tokens":"5"}`, nil},
		{"member negative", `{"cached_tokens":-1}`, nil},
		{"member fraction", `{"cached_tokens":1.5}`, nil},
		{"member integral fraction", `{"cached_tokens":1.0}`, nil},
		{"member exponent", `{"cached_tokens":1e2}`, nil},
	}
}

func checkCacheRead(t *testing.T, got *transport.Usage, want *int64) {
	t.Helper()
	if got == nil {
		t.Fatal("no usage")
	}
	if got.CacheWrite != nil {
		t.Errorf("CacheWrite = %d, want absent", *got.CacheWrite)
	}
	switch {
	case want == nil && got.CacheRead != nil:
		t.Errorf("CacheRead = %d, want absent", *got.CacheRead)
	case want != nil && (got.CacheRead == nil || *got.CacheRead != *want):
		t.Errorf("CacheRead = %v, want %d", got.CacheRead, *want)
	}
}

// rawRequest is one request as the server received it.
type rawRequest struct {
	header http.Header
	body   []byte
}

// rawCaptureServer answers every request with answer and records the headers
// and exact body bytes it received.
func rawCaptureServer(t *testing.T, answer string) (*httptest.Server, func() []rawRequest) {
	t.Helper()
	var mu sync.Mutex
	var seen []rawRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r.Body)
		mu.Lock()
		seen = append(seen, rawRequest{header: r.Header.Clone(), body: buf.Bytes()})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(server.Close)
	return server, func() []rawRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]rawRequest(nil), seen...)
	}
}

// requireSameRequest checks a case's request equals the baseline's (the body
// with no details member): the cached count changes no request.
func requireSameRequest(t *testing.T, got, want []rawRequest) {
	t.Helper()
	if len(got) != 1 || len(want) != 1 {
		t.Fatalf("requests = %d, baseline = %d, want 1 each", len(got), len(want))
	}
	if !bytes.Equal(got[0].body, want[0].body) {
		t.Errorf("request body = %s, want %s", got[0].body, want[0].body)
	}
	for _, name := range []string{"Authorization", "Content-Type"} {
		if g, w := got[0].header.Get(name), want[0].header.Get(name); g != w {
			t.Errorf("header %s = %q, want %q", name, g, w)
		}
	}
	if len(got[0].header) != len(want[0].header) {
		t.Errorf("headers = %v, want %v", got[0].header, want[0].header)
	}
}

func TestChatCompletionsCachedTokens(t *testing.T) {
	for _, tc := range cachedTokensCases() {
		t.Run(tc.name, func(t *testing.T) {
			details := ""
			if tc.details != "" {
				details = `,"prompt_tokens_details":` + tc.details
			}
			run := func(details string) (*Adapter, transport.CompleteResult, []rawRequest) {
				server, requests := rawCaptureServer(t,
					`{"model":"m","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],`+
						`"usage":{"prompt_tokens":1500,"completion_tokens":7`+details+`}}`)
				adapter := New(config.EndpointProfile{Name: "e", BaseURL: server.URL, Dialect: config.DialectChatCompletionsV1, MaxTokensField: "max_tokens"}, &mockResolver{})
				result, err := adapter.Complete(context.Background(), responsesRequestFor("m", 100))
				if err != nil {
					t.Fatal(err)
				}
				return adapter, result, requests()
			}
			_, _, baseline := run("")
			adapter, result, requests := run(details)
			requireSameRequest(t, requests, baseline)
			if result.Status != transport.StatusComplete || result.Text != "ok" || result.TransportStatus != transport.TransportStatusOK {
				t.Errorf("Status = %q, Text = %q, TransportStatus = %q", result.Status, result.Text, result.TransportStatus)
			}
			if result.Usage == nil || result.Usage.Prompt != 1500 || result.Usage.Completion != 7 {
				t.Errorf("Usage = %+v", result.Usage)
			}
			checkCacheRead(t, result.Usage, tc.want)
			last, err := adapter.Usage(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			checkCacheRead(t, last, tc.want)
		})
	}
}

func TestResponsesCachedTokens(t *testing.T) {
	for _, tc := range cachedTokensCases() {
		t.Run(tc.name, func(t *testing.T) {
			details := ""
			if tc.details != "" {
				details = `,"input_tokens_details":` + tc.details
			}
			run := func(details string) (*ResponsesAdapter, transport.CompleteResult, []rawRequest) {
				server, requests := rawCaptureServer(t,
					`{"model":"m","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],`+
						`"usage":{"input_tokens":1500,"output_tokens":7`+details+`}}`)
				adapter := NewResponsesAdapter(config.EndpointProfile{Name: "e", BaseURL: server.URL, Dialect: config.DialectResponsesV1}, &mockResolver{})
				result, err := adapter.Complete(context.Background(), responsesRequestFor("m", 100))
				if err != nil {
					t.Fatal(err)
				}
				return adapter, result, requests()
			}
			_, _, baseline := run("")
			adapter, result, requests := run(details)
			requireSameRequest(t, requests, baseline)
			if result.Status != transport.StatusComplete || result.Text != "ok" || result.TransportStatus != transport.TransportStatusOK {
				t.Errorf("Status = %q, Text = %q, TransportStatus = %q", result.Status, result.Text, result.TransportStatus)
			}
			if result.Usage == nil || result.Usage.Prompt != 1500 || result.Usage.Completion != 7 {
				t.Errorf("Usage = %+v", result.Usage)
			}
			checkCacheRead(t, result.Usage, tc.want)
			last, err := adapter.Usage(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			checkCacheRead(t, last, tc.want)
		})
	}
}
