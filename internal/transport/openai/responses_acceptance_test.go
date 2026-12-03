package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

// The tests of this file close lines of section 9 of the v16 delta that the
// tests of the earlier tasks left open (docs/acceptance/v16-responses-dialect.md).

func responsesTestAdapter(url string) *ResponsesAdapter {
	return NewResponsesAdapter(config.EndpointProfile{Name: "e", BaseURL: url, Dialect: config.DialectResponsesV1}, &mockResolver{})
}

// A message holding a valid verdict beside a part that has no text, a null
// text or a numeric text is an error, and so is the same part beside a
// well-formed call; a refusal part without a refusal string is an error
// whether its neighbour is a verdict, a call or another refusal.
func TestParseResponsesBodyMalformedPartsAreErrorsWhateverTheirNeighbour(t *testing.T) {
	badText := map[string]map[string]any{
		"no text":      {"type": "output_text"},
		"null text":    {"type": "output_text", "text": nil},
		"numeric text": {"type": "output_text", "text": 3},
	}
	badRefusal := map[string]map[string]any{
		"no refusal":      {"type": "refusal"},
		"null refusal":    {"type": "refusal", "refusal": nil},
		"numeric refusal": {"type": "refusal", "refusal": 3},
	}
	neighbours := map[string][]any{
		"beside a verdict": {msgItem(textPart("VERDICT"))},
		"beside a call":    {callItem()},
		"alone":            {},
	}
	check := func(name string, part map[string]any, output []any) {
		t.Run(name, func(t *testing.T) {
			got, usable := parseResponsesBody(responsesBody(t, map[string]any{"status": "completed", "output": output}))
			if !usable {
				t.Fatal("body unexpectedly unusable")
			}
			if got.Status != transport.StatusError || got.NativeFinish != "completed:unrecognized" || got.Text != "" || len(got.ToolCalls) != 0 {
				t.Fatalf("got status=%q finish=%q text=%q calls=%d, want an error of the unrecognized rule", got.Status, got.NativeFinish, got.Text, len(got.ToolCalls))
			}
		})
	}
	for name, part := range badText {
		check(name+" in the same message as a verdict", part, []any{msgItem(textPart("VERDICT"), part)})
		check(name+" beside a well-formed call", part, []any{msgItem(part), callItem()})
		check(name+" beside a verdict in another message", part, []any{msgItem(textPart("VERDICT")), msgItem(part)})
	}
	for name, part := range badRefusal {
		for where, others := range neighbours {
			check(name+" "+where, part, append([]any{msgItem(part)}, others...))
		}
		check(name+" beside a refusal", part, []any{msgItem(map[string]any{"type": "refusal", "refusal": "no"}, part)})
	}
}

// A reasoning item, whatever its status and fields, changes nothing about the
// status, the finish, the text or the calls, beside a message and beside a
// call.
func TestParseResponsesBodyReasoningItemChangesNothingBesideMessageOrCall(t *testing.T) {
	reasoning := map[string]map[string]any{
		"plain":            {"type": "reasoning"},
		"in progress":      {"type": "reasoning", "status": "in_progress"},
		"unexpected":       {"type": "reasoning", "summary": []any{map[string]any{"x": 1}}, "weird": []any{1, "a"}, "encrypted_content": "zz"},
		"in progress with": {"type": "reasoning", "status": "in_progress", "id": 7, "weird": nil},
	}
	for _, base := range []struct {
		name   string
		output []any
	}{
		{"message", []any{msgItem(textPart("answer"))}},
		{"call", []any{callItem()}},
		{"message and call", []any{msgItem(textPart("answer")), callItem()}},
	} {
		want, _ := parseResponsesBody(responsesBody(t, map[string]any{"status": "completed", "output": base.output}))
		for name, item := range reasoning {
			for where, output := range map[string][]any{
				"before": append([]any{item}, base.output...),
				"after":  append(append([]any{}, base.output...), item),
			} {
				t.Run(base.name+"/"+name+"/"+where, func(t *testing.T) {
					got, usable := parseResponsesBody(responsesBody(t, map[string]any{"status": "completed", "output": output}))
					if !usable {
						t.Fatal("body unexpectedly unusable")
					}
					if got.Status != want.Status || got.NativeFinish != want.NativeFinish || got.Text != want.Text || len(got.ToolCalls) != len(want.ToolCalls) {
						t.Fatalf("got status=%q finish=%q text=%q calls=%d, want %q %q %q %d", got.Status, got.NativeFinish, got.Text, len(got.ToolCalls), want.Status, want.NativeFinish, want.Text, len(want.ToolCalls))
					}
				})
			}
		}
	}
}

// A reasoning item beside a message changes nothing but the raw output: the
// result's raw output holds it.
func TestResponsesResultKeepsTheReasoningItemInTheRawOutputOnly(t *testing.T) {
	answer := `{"model":"m","status":"completed","output":[` +
		`{"type":"reasoning","encrypted_content":"opaque-reasoning-bytes"},` +
		`{"type":"message","status":"completed","content":[{"type":"output_text","text":"the answer"}]}]}`
	server, _ := captureServer(t, "/responses", answer)
	result, err := responsesTestAdapter(server.URL).Complete(context.Background(), responsesRequestFor("m", 100))
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != transport.StatusComplete || result.Text != "the answer" || len(result.ToolCalls) != 0 || result.NativeFinish != "completed" {
		t.Errorf("result %q %q %q calls %d, want the message alone", result.Status, result.NativeFinish, result.Text, len(result.ToolCalls))
	}
	if !strings.Contains(result.RawOutput, "opaque-reasoning-bytes") {
		t.Errorf("raw output %q does not hold the reasoning item", result.RawOutput)
	}
}

// Absent usage is reported unavailable: the result carries none and the
// adapter's Usage says so.
func TestResponsesAbsentUsageIsReportedUnavailable(t *testing.T) {
	server, _ := captureServer(t, "/responses", `{"model":"m","status":"completed","output":[{"type":"message","status":"completed","content":[{"type":"output_text","text":"x"}]}]}`)
	adapter := responsesTestAdapter(server.URL)
	result, err := adapter.Complete(context.Background(), responsesRequestFor("m", 100))
	if err != nil {
		t.Fatal(err)
	}
	if result.Usage != nil {
		t.Errorf("result usage = %+v, want none", result.Usage)
	}
	if usage, err := adapter.Usage(context.Background()); !errors.Is(err, transport.ErrUsageUnavailable) {
		t.Errorf("adapter Usage() = %+v, %v, want ErrUsageUnavailable", usage, err)
	}
}

// Each status the server can report that is not a completion, through the
// adapter: the result is never complete, never passes the gate, and carries a
// status of its own rule.
func TestResponsesAdapterEachNonCompleteStatus(t *testing.T) {
	const model = "m"
	body := func(status, reason string, output ...any) string {
		fields := map[string]any{"model": model, "status": status, "output": append([]any{}, output...)}
		if reason != "" {
			fields["incomplete_details"] = map[string]any{"reason": reason}
		}
		return string(responsesBody(t, fields))
	}
	refusal := msgItem(map[string]any{"type": "refusal", "refusal": "no"})
	for _, c := range []struct {
		name   string
		body   string
		status transport.CompletionStatus
		finish string
	}{
		{"incomplete max_output_tokens", body("incomplete", "max_output_tokens", msgItem(textPart("cut"))), transport.StatusTruncated, "incomplete:max_output_tokens"},
		{"incomplete content_filter", body("incomplete", "content_filter"), transport.StatusRefused, "incomplete:content_filter"},
		{"incomplete another reason", body("incomplete", "max_messages"), transport.StatusError, `other:["incomplete","max_messages"]`},
		{"incomplete no reason", body("incomplete", ""), transport.StatusError, `other:["incomplete",null]`},
		{"failed", body("failed", ""), transport.StatusError, `other:["failed",null]`},
		{"cancelled", body("cancelled", ""), transport.StatusError, `other:["cancelled",null]`},
		{"queued", body("queued", ""), transport.StatusError, `other:["queued",null]`},
		{"in_progress", body("in_progress", ""), transport.StatusError, `other:["in_progress",null]`},
		{"completed with a refusal part", body("completed", "", refusal), transport.StatusRefused, "completed:refusal"},
	} {
		t.Run(c.name, func(t *testing.T) {
			server, _ := captureServer(t, "/responses", c.body)
			req := responsesRequestFor(model, 100)
			result, err := responsesTestAdapter(server.URL).Complete(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != c.status || result.NativeFinish != c.finish {
				t.Fatalf("status %q finish %q, want %q %q", result.Status, result.NativeFinish, c.status, c.finish)
			}
			expected := transport.Expected{Identity: transport.NewUnknownIdentity(), ReportedModel: model}
			if err := transport.CheckResult(req, result, expected); err == nil {
				t.Fatal("a result that is not a completion passed the gate")
			}
		})
	}
}

// A body cut short is not a completion: a 2xx whose JSON ends mid-object is
// malformed with its raw bytes kept, and a connection closed after part of a
// body that declared more is a reset, interrupted.
func TestResponsesAdapterTruncatedBodyAndResetMidBody(t *testing.T) {
	whole := string(responsesBody(t, map[string]any{"model": "m", "status": "completed", "output": []any{msgItem(textPart("a complete answer"))}}))
	cut := whole[:len(whole)/2]

	t.Run("truncated body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(cut))
		}))
		t.Cleanup(server.Close)
		result, err := responsesTestAdapter(server.URL).Complete(context.Background(), responsesRequestFor("m", 100))
		if err != nil {
			t.Fatal(err)
		}
		if result.Status != transport.StatusError || result.TransportStatus != transport.TransportStatusMalformedBody || result.Text != "" || result.RawOutput != cut {
			t.Fatalf("status %q transport %q text %q raw %q, want a malformed body with its bytes kept", result.Status, result.TransportStatus, result.Text, result.RawOutput)
		}
	})

	t.Run("connection reset mid-body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			conn, buf, err := hj.Hijack()
			if err != nil {
				return
			}
			_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 100000\r\n\r\n" + cut)
			_ = buf.Flush()
			_ = conn.Close()
		}))
		t.Cleanup(server.Close)
		req := responsesRequestFor("m", 100)
		result, err := responsesTestAdapter(server.URL).Complete(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if result.Status != transport.StatusInterrupted || result.TransportStatus != transport.TransportStatusReset {
			t.Fatalf("status %q transport %q, want interrupted and reset", result.Status, result.TransportStatus)
		}
		expected := transport.Expected{Identity: transport.NewUnknownIdentity(), ReportedModel: "m"}
		if err := transport.CheckResult(req, result, expected); err == nil {
			t.Fatal("a reset body passed the gate")
		}
	})
}

// No request of the Chat Completions adapter carries a reasoning field, in
// either spelling: not an attempt's, not one of the probe's, whatever efforts
// the profile holds.
func TestChatCompletionsProbeAndCompleteNeverCarryAReasoningField(t *testing.T) {
	p := &probeServer{toolCallsSupport: "yes"}
	p.counts = map[string]int{}
	inner := p.handler()
	var bodies [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		if len(raw) > 0 {
			bodies = append(bodies, raw)
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	adapter := New(config.EndpointProfile{
		Name: "test", BaseURL: srv.URL, Dialect: config.DialectChatCompletionsV1,
		Auth:                     &config.SecretRef{Source: "env", Name: "test-secret"},
		ResolvedReasoningEfforts: map[string]string{"m1": "high"},
	}, &mockResolver{secret: "tok-123"})
	if _, err := adapter.ProbeWithOptions(context.Background(), "test", "m1", transport.ProbeOptions{AssumedContextLen: 131072}); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.Complete(context.Background(), responsesRequestFor("m1", 100)); err != nil {
		t.Fatal(err)
	}
	if len(bodies) < 6 {
		t.Fatalf("%d requests with a body, want the probe's and the attempt's", len(bodies))
	}
	for i, raw := range bodies {
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatalf("request %d: %v", i+1, err)
		}
		for _, key := range []string{"reasoning", "reasoning_effort"} {
			if _, ok := body[key]; ok {
				t.Errorf("request %d carries %q", i+1, key)
			}
		}
	}
}

// A probe whose first request is refused for the effort value records nothing
// as "no": every tri-state finding it holds, bar the cancel observation that
// this dialect never makes, is still "unknown", and the finish vocabulary is
// empty.
func TestResponsesProbeRefusedEffortRecordsNothingAsNo(t *testing.T) {
	_, a, _ := newResponsesProbe(t, "none", func(map[string]any) (int, string) {
		return 400, `{"error":{"message":"Unsupported value: 'none'","code":"unsupported_value"}}`
	})
	record, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{})
	if err == nil {
		t.Fatal("probe succeeded")
	}
	v := reflect.ValueOf(record)
	for i := 0; i < v.NumField(); i++ {
		name := v.Type().Field(i).Name
		if tri, ok := v.Field(i).Interface().(transport.Tri); ok && tri == transport.TriNo && name != "CancelObservable" {
			t.Errorf("%s is %q after a probe that tested nothing", name, tri)
		}
	}
	if len(record.FinishReasons) != 0 {
		t.Errorf("finish vocabulary %v, want none", record.FinishReasons)
	}
	if record.ToolCalls != transport.TriUnknown {
		t.Errorf("tool_calls %q, want unknown", record.ToolCalls)
	}
}
