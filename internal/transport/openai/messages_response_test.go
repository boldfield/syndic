package openai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/contracttest"
)

const messagesSecret = "super-secret-token"

// messagesReply runs one Complete against a server that answers status and
// body, and returns the result.
func messagesReply(t *testing.T, status int, header http.Header, body string) (transport.CompleteResult, *MessagesAdapter, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k, v := range header {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	a := NewMessagesAdapter(messagesProfile(srv.URL, true), &mockResolver{secret: messagesSecret})
	res, err := a.Complete(context.Background(), msgReq(user("hi")))
	return res, a, err
}

func messagesOKBody(stop string, content string, extra string) string {
	return `{"model":"claude-x","stop_reason":` + stop + `,"content":[` + content + `]` + extra + `}`
}

func TestMessagesResponseStatusRules(t *testing.T) {
	text := `{"type":"text","text":"hello"}`
	call1 := `{"type":"tool_use","id":"c1","name":"f","input":{"a":1}}`
	long := strings.Repeat("x", 200)
	multibyte := strings.Repeat("a", 63) + "é" // é crosses byte 64
	tests := []struct {
		name    string
		stop    string
		content string
		status  transport.CompletionStatus
		finish  string
		text    string
		calls   int
	}{
		{"max_tokens with calls", `"max_tokens"`, text + "," + call1, transport.StatusTruncated, "max_tokens", "hello", 0},
		{"refusal with calls", `"refusal"`, text + "," + call1, transport.StatusRefused, "refusal", "hello", 0},
		{"pause_turn", `"pause_turn"`, text, transport.StatusError, `other:"pause_turn"`, "hello", 0},
		{"stop_sequence", `"stop_sequence"`, text, transport.StatusError, `other:"stop_sequence"`, "hello", 0},
		{"null stop", `null`, text, transport.StatusError, "other:null", "hello", 0},
		{"number stop", `7`, text, transport.StatusError, "other:null", "hello", 0},
		{"object stop", `{"a":1}`, text, transport.StatusError, "other:null", "hello", 0},
		{"literal unrecognized", `"unrecognized"`, text, transport.StatusError, `other:"unrecognized"`, "hello", 0},
		{"long stop cut", `"` + long + `"`, text, transport.StatusError, `other:"` + long[:64] + `"`, "hello", 0},
		{"multibyte cut before", `"` + multibyte + `"`, text, transport.StatusError, `other:"` + strings.Repeat("a", 63) + `"`, "hello", 0},
		{"unknown block", `"end_turn"`, text + `,{"type":"server_tool_use"}`, transport.StatusError, "unrecognized", "", 0},
		{"block not an object", `"end_turn"`, text + `,5`, transport.StatusError, "unrecognized", "", 0},
		{"block without type", `"end_turn"`, `{"text":"x"}`, transport.StatusError, "unrecognized", "", 0},
		{"tool_use missing id", `"tool_use"`, `{"type":"tool_use","name":"f","input":{}}`, transport.StatusError, "unrecognized", "", 0},
		{"tool_use empty name", `"tool_use"`, `{"type":"tool_use","id":"c","name":"","input":{}}`, transport.StatusError, "unrecognized", "", 0},
		{"tool_use string input", `"tool_use"`, `{"type":"tool_use","id":"c","name":"f","input":"{}"}`, transport.StatusError, "unrecognized", "", 0},
		{"text without text", `"end_turn"`, `{"type":"text"}`, transport.StatusError, "unrecognized", "", 0},
		{"text null", `"end_turn"`, `{"type":"text","text":null}`, transport.StatusError, "unrecognized", "", 0},
		{"text number", `"end_turn"`, `{"type":"text","text":3}`, transport.StatusError, "unrecognized", "", 0},
		{"empty text well formed", `"end_turn"`, `{"type":"text","text":""}`, transport.StatusComplete, "end_turn", "", 0},
		{"tool_use without call", `"tool_use"`, text, transport.StatusError, "inconsistent:tool_use", "hello", 0},
		{"end_turn beside call", `"end_turn"`, text + "," + call1, transport.StatusError, "inconsistent:end_turn", "hello", 1},
		{"thinking changes nothing", `"end_turn"`, `{"type":"thinking","thinking":"t","signature":"s"},{"type":"redacted_thinking","data":"d","extra":1},` + text, transport.StatusComplete, "end_turn", "hello", 0},
		{"only thinking", `"end_turn"`, `{"type":"thinking"}`, transport.StatusComplete, "end_turn", "", 0},
		{"two text blocks", `"end_turn"`, text + `,{"type":"text","text":" world"}`, transport.StatusComplete, "end_turn", "hello world", 0},
		{"one good one bad call", `"tool_use"`, call1 + `,{"type":"tool_use","id":"c2","name":"g","input":[]}`, transport.StatusError, "unrecognized", "", 0},
		{"max_tokens with null text block", `"max_tokens"`, text + `,{"type":"text","text":null}`, transport.StatusTruncated, "max_tokens", "hello", 0},
		{"tool_use with call", `"tool_use"`, text + "," + call1, transport.StatusToolCalls, "tool_use", "hello", 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw := messagesOKBody(tc.stop, tc.content, "")
			res, _, err := messagesReply(t, 200, nil, raw)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if res.Status != tc.status || res.NativeFinish != tc.finish || res.Text != tc.text || len(res.ToolCalls) != tc.calls {
				t.Fatalf("got status=%s finish=%q text=%q calls=%d; want %s %q %q %d",
					res.Status, res.NativeFinish, res.Text, len(res.ToolCalls), tc.status, tc.finish, tc.text, tc.calls)
			}
			if res.RawOutput != raw {
				t.Fatalf("raw output not kept: %q", res.RawOutput)
			}
			if res.ReportedModel != "claude-x" || res.TransportStatus != transport.TransportStatusOK {
				t.Fatalf("model=%q transport=%q", res.ReportedModel, res.TransportStatus)
			}
		})
	}
}

func TestMessagesResponseCallBytesAndScrub(t *testing.T) {
	input := "{ \"b\" : \"<\\u0041 \\u003c\",\n \"a\":1 }"
	body := messagesOKBody(`"tool_use"`, `{"type":"tool_use","id":"id-`+messagesSecret+`","name":"f","input":`+input+`}`, "")
	res, _, err := messagesReply(t, 200, nil, body)
	if err != nil || res.Status != transport.StatusToolCalls || len(res.ToolCalls) != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	c := res.ToolCalls[0]
	if c.Type != "function" || c.Function.Arguments != input || c.Function.Name != "f" {
		t.Fatalf("call = %+v", c)
	}
	if strings.Contains(c.ID, messagesSecret) || c.ID != "id-"+transport.ScrubMarker {
		t.Fatalf("id not scrubbed: %q", c.ID)
	}

	body = messagesOKBody(`"tool_use"`, `{"type":"tool_use","id":"c","name":"f","input":{"k":"`+messagesSecret+`"}}`, "")
	res, _, _ = messagesReply(t, 200, nil, body)
	if got := res.ToolCalls[0].Function.Arguments; strings.Contains(got, messagesSecret) || got != `{"k":"`+transport.ScrubMarker+`"}` {
		t.Fatalf("arguments = %q", got)
	}
	if strings.Contains(res.RawOutput, messagesSecret) || res.ScrubCount != 1 {
		t.Fatalf("raw=%q count=%d", res.RawOutput, res.ScrubCount)
	}
}

func TestMessagesResponseModelAndFinishNotScrubbed(t *testing.T) {
	body := `{"model":"` + messagesSecret + `","stop_reason":"` + messagesSecret + `","content":[]}`
	res, _, _ := messagesReply(t, 200, nil, body)
	if res.ReportedModel != messagesSecret || res.NativeFinish != `other:"`+messagesSecret+`"` {
		t.Fatalf("model=%q finish=%q", res.ReportedModel, res.NativeFinish)
	}
}

func TestMessagesResponseNoContentArray(t *testing.T) {
	for _, body := range []string{`{"stop_reason":"end_turn"}`, `{"content":null}`, `{"content":"x"}`, `[]`, `null`, `nope`} {
		res, _, err := messagesReply(t, 200, nil, body)
		if err != nil || res.Status != transport.StatusError || res.TransportStatus != transport.TransportStatusMalformedBody {
			t.Fatalf("%s: res=%+v err=%v", body, res, err)
		}
	}
}

func TestMessagesResponseUsage(t *testing.T) {
	i64 := func(v int64) *int64 { return &v }
	tests := []struct {
		name  string
		usage string
		want  *transport.Usage
	}{
		{"all four", `{"input_tokens":10,"cache_creation_input_tokens":20,"cache_read_input_tokens":30,"output_tokens":5}`,
			&transport.Usage{Prompt: 60, Completion: 5, CacheRead: i64(30), CacheWrite: i64(20)}},
		{"cache absent", `{"input_tokens":10,"output_tokens":5}`,
			&transport.Usage{Prompt: 10, Completion: 5, CacheRead: i64(0), CacheWrite: i64(0)}},
		{"cache null", `{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":null,"cache_creation_input_tokens":null}`,
			&transport.Usage{Prompt: 10, Completion: 5, CacheRead: i64(0), CacheWrite: i64(0)}},
		{"beyond float64", `{"input_tokens":9007199254740993,"output_tokens":9007199254740993}`,
			&transport.Usage{Prompt: 9007199254740993, Completion: 9007199254740993, CacheRead: i64(0), CacheWrite: i64(0)}},
		{"output too large", `{"input_tokens":1,"output_tokens":9223372036854775808}`, nil},
		{"sum overflows", `{"input_tokens":9223372036854775807,"cache_read_input_tokens":1,"output_tokens":1}`, nil},
		{"each fits sum not", `{"input_tokens":4611686018427387904,"cache_creation_input_tokens":4611686018427387904,"cache_read_input_tokens":4611686018427387904,"output_tokens":1}`, nil},
		{"empty", `{}`, nil},
		{"no input", `{"output_tokens":5}`, nil},
		{"no output", `{"input_tokens":5}`, nil},
		{"negative input", `{"input_tokens":-1,"output_tokens":5}`, nil},
		{"string input", `{"input_tokens":"1","output_tokens":5}`, nil},
		{"fraction", `{"input_tokens":1.5,"output_tokens":5}`, nil},
		{"exponent", `{"input_tokens":1e3,"output_tokens":5}`, nil},
		{"negative cache", `{"input_tokens":1,"output_tokens":5,"cache_read_input_tokens":-1}`, nil},
		{"string cache", `{"input_tokens":1,"output_tokens":5,"cache_creation_input_tokens":"2"}`, nil},
		{"null usage", `null`, nil},
		{"array usage", `[]`, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, a, err := messagesReply(t, 200, nil, messagesOKBody(`"end_turn"`, `{"type":"text","text":"x"}`, `,"usage":`+tc.usage))
			if err != nil || res.Status != transport.StatusComplete || res.Text != "x" {
				t.Fatalf("status must be unchanged: res=%+v err=%v", res, err)
			}
			got, uerr := a.Usage(context.Background())
			if tc.want == nil {
				if res.Usage != nil || !errors.Is(uerr, transport.ErrUsageUnavailable) {
					t.Fatalf("usage = %+v, err = %v", res.Usage, uerr)
				}
				return
			}
			for _, u := range []*transport.Usage{res.Usage, got} {
				if u == nil || u.Prompt != tc.want.Prompt || u.Completion != tc.want.Completion ||
					u.CacheRead == nil || *u.CacheRead != *tc.want.CacheRead ||
					u.CacheWrite == nil || *u.CacheWrite != *tc.want.CacheWrite {
					t.Fatalf("usage = %+v, want %+v", u, tc.want)
				}
			}
		})
	}
}

func TestMessagesResponseUsageAbsent(t *testing.T) {
	res, a, _ := messagesReply(t, 200, nil, messagesOKBody(`"end_turn"`, ``, ""))
	if res.Usage != nil {
		t.Fatalf("usage = %+v", res.Usage)
	}
	if _, err := a.Usage(context.Background()); !errors.Is(err, transport.ErrUsageUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestMessagesScrubbedArgumentsNotAJSONObjectRefusedWhenSent(t *testing.T) {
	// A secret that is the whole of an object's text leaves `Redacted`, which is
	// not a JSON object; the pre-send rule refuses it.
	srv, got := messagesServer(t)
	a := NewMessagesAdapter(messagesProfile(srv.URL, true), &mockResolver{secret: messagesSecret})
	_, err := a.Complete(context.Background(), msgReq(user("go"),
		transport.Message{Role: "assistant", ToolCalls: []transport.ToolCall{call("c", "f", transport.ScrubMarker)}},
		toolMsg("c", "r")))
	if err == nil || !errors.Is(err, transport.ErrNotSent) || len(*got) != 0 {
		t.Fatalf("err=%v sent=%d", err, len(*got))
	}
}

func TestMessagesErrorBodiesClassifyOnErrorType(t *testing.T) {
	quota := `{"type":"error","error":{"type":"insufficient_quota","message":"m"}}`
	res, _, _ := messagesReply(t, 400, nil, quota)
	plain := `{"type":"error","error":{"type":"invalid_request_error","message":"m"}}`
	res2, _, _ := messagesReply(t, 400, nil, plain)
	if res.FailureClass == res2.FailureClass {
		t.Fatalf("error.type not read: both %q", res.FailureClass)
	}
}

func TestMessagesServerWaitOn429And529(t *testing.T) {
	for _, status := range []int{429, 529} {
		res, _, _ := messagesReply(t, status, http.Header{"Retry-After": {"7"}}, `{"type":"error","error":{"type":"overloaded_error","message":"m"}}`)
		if res.ServerWait.Kind == transport.ServerWaitAbsent {
			t.Fatalf("status %d: retry-after not honoured", status)
		}
		if res.HTTPStatus != status {
			t.Fatalf("http status = %d", res.HTTPStatus)
		}
	}
}

type messagesTestBackend struct{}

func messagesBody(model, stop, text string) string {
	return `{"model":"` + model + `","stop_reason":"` + stop + `","content":[{"type":"thinking","thinking":"t"},{"type":"text","text":"` + text + `"}],"usage":{"input_tokens":10,"output_tokens":5}}`
}

func (messagesTestBackend) Setup(t *testing.T, cse contracttest.Case) contracttest.Fixture {
	var primaryHits, foreignHits atomic.Int32

	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		foreignHits.Add(1)
		_, _ = w.Write([]byte(messagesBody("contract-model", "end_turn", "should not be reached")))
	}))
	t.Cleanup(foreign.Close)

	release := make(chan struct{})
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		if r.URL.Path != "/messages" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch cse {
		case contracttest.Success:
			_, _ = w.Write([]byte(messagesBody("contract-model", "end_turn", "This is the response.")))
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
			_, _ = w.Write([]byte(messagesBody("contract-model", "max_tokens", "Response was truncated.")))
		case contracttest.Refused:
			_, _ = w.Write([]byte(messagesBody("contract-model", "refusal", "I cannot respond to this.")))
		case contracttest.AuthFailure:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`))
		case contracttest.ServerError:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"api_error","message":"internal server error"}}`))
		case contracttest.IdentityMismatch:
			_, _ = w.Write([]byte(messagesBody("different-model", "end_turn", "Response from different model.")))
		case contracttest.RedirectOtherHost:
			http.Redirect(w, r, foreign.URL+"/messages", http.StatusFound)
		case contracttest.SecretEcho:
			_, _ = w.Write([]byte(messagesBody("contract-model", "end_turn", "The secret is: "+messagesSecret)))
		}
	}))
	t.Cleanup(primary.Close)
	t.Cleanup(func() { close(release) })

	profile := config.EndpointProfile{
		Name:         "test",
		BaseURL:      primary.URL,
		Auth:         &config.SecretRef{Source: "env", Name: "test-secret"},
		ExtraHeaders: map[string]config.SecretRef{},
		Dialect:      config.DialectAnthropicMessagesV1,
	}
	expected := transport.Expected{Identity: transport.NewUnknownIdentity(), ReportedModel: "contract-model"}
	if cse == contracttest.SecretEcho {
		expected.ReportedModel = "different-model"
	}
	return contracttest.Fixture{
		Adapter:     NewMessagesAdapter(profile, &mockResolver{secret: messagesSecret}),
		Secret:      messagesSecret,
		Expected:    expected,
		PrimaryHits: func() int { return int(primaryHits.Load()) },
		ForeignHits: func() int { return int(foreignHits.Load()) },
	}
}

func TestContractMessages(t *testing.T) {
	contracttest.Run(t, messagesTestBackend{})
}

// Each failure class from an error body in this dialect's shape
// ({"type":"error","error":{"type":...}}) is classified by name.
func TestMessagesErrorBodiesEachFailureClass(t *testing.T) {
	body := func(errType string) string {
		return `{"type":"error","error":{"type":"` + errType + `","message":"m"}}`
	}
	tests := []struct {
		name   string
		status int
		body   string
		want   transport.FailureClass
	}{
		{"invalid request", 400, body("invalid_request_error"), transport.FailureClassRejectedRequest},
		{"request too large", 413, body("request_too_large"), transport.FailureClassRejectedRequest},
		{"quota", 400, body("insufficient_quota"), transport.FailureClassQuota},
		{"authentication", 401, body("authentication_error"), transport.FailureClassRejectedConfig},
		{"permission", 403, body("permission_error"), transport.FailureClassRejectedConfig},
		{"not found", 404, body("not_found_error"), transport.FailureClassRejectedConfig},
		{"rate limit", 429, body("rate_limit_error"), transport.FailureClassThrottled},
		{"overloaded", 529, body("overloaded_error"), transport.FailureClassThrottled},
		{"api error", 500, body("api_error"), transport.FailureClassServerFault},
		{"bad gateway", 502, body("api_error"), transport.FailureClassUncertain},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, _, _ := messagesReply(t, tc.status, nil, tc.body)
			if res.FailureClass != tc.want {
				t.Errorf("status %d: failure class = %q, want %q", tc.status, res.FailureClass, tc.want)
			}
		})
	}
}
