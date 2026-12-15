package openai

import (
	"context"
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

func TestChatCompletionsCachedTokens(t *testing.T) {
	for _, tc := range cachedTokensCases() {
		t.Run(tc.name, func(t *testing.T) {
			details := ""
			if tc.details != "" {
				details = `,"prompt_tokens_details":` + tc.details
			}
			server, _ := captureServer(t, "/chat/completions",
				`{"model":"m","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],`+
					`"usage":{"prompt_tokens":1500,"completion_tokens":7`+details+`}}`)
			adapter := New(config.EndpointProfile{Name: "e", BaseURL: server.URL, Dialect: config.DialectChatCompletionsV1, MaxTokensField: "max_tokens"}, &mockResolver{})
			result, err := adapter.Complete(context.Background(), responsesRequestFor("m", 100))
			if err != nil {
				t.Fatal(err)
			}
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
			server, _ := captureServer(t, "/responses",
				`{"model":"m","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],`+
					`"usage":{"input_tokens":1500,"output_tokens":7`+details+`}}`)
			adapter := NewResponsesAdapter(config.EndpointProfile{Name: "e", BaseURL: server.URL, Dialect: config.DialectResponsesV1}, &mockResolver{})
			result, err := adapter.Complete(context.Background(), responsesRequestFor("m", 100))
			if err != nil {
				t.Fatal(err)
			}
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
