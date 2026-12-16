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
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

type sentRequest struct {
	header http.Header
	path   string
	body   []byte
}

// messagesServer records each request it receives and answers 200 with an
// empty JSON object.
func messagesServer(t *testing.T) (*httptest.Server, *[]sentRequest) {
	t.Helper()
	var got []sentRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, sentRequest{header: r.Header.Clone(), path: r.URL.Path, body: b})
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func messagesProfile(url string, withAuth bool) config.EndpointProfile {
	p := config.EndpointProfile{Name: "m", BaseURL: url, Dialect: config.DialectAnthropicMessagesV1}
	if withAuth {
		p.Auth = &config.SecretRef{Source: "env", Name: "test-secret"}
	}
	return p
}

func msgReq(messages ...transport.Message) transport.CompleteRequest {
	return transport.CompleteRequest{Model: "claude-x", MaxOutputTokens: 100, Messages: messages}
}

func user(s string) transport.Message { return transport.Message{Role: "user", Content: s} }
func toolMsg(id, s string) transport.Message {
	return transport.Message{Role: "tool", ToolCallID: id, Content: s}
}
func call(id, name, args string) transport.ToolCall {
	return transport.ToolCall{ID: id, Type: "function", Function: transport.ToolCallFunction{Name: name, Arguments: args}}
}

func decodeBody(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("body is not JSON: %v\n%s", err, b)
	}
	return m
}

func TestMessagesHeaders(t *testing.T) {
	srv, got := messagesServer(t)
	p := messagesProfile(srv.URL, true)
	p.ExtraHeaders = map[string]config.SecretRef{"X-Extra": {Source: "env", Name: "test-secret"}}
	a := NewMessagesAdapter(p, &mockResolver{secret: "sk-123"})
	_, _ = a.Complete(context.Background(), msgReq(user("hi")))
	if len(*got) != 1 {
		t.Fatalf("requests = %d", len(*got))
	}
	r := (*got)[0]
	if r.path != "/messages" {
		t.Errorf("path = %q", r.path)
	}
	for k, want := range map[string]string{"X-Api-Key": "sk-123", "Anthropic-Version": "2023-06-01", "Content-Type": "application/json", "X-Extra": "sk-123"} {
		if r.header.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, r.header.Get(k), want)
		}
	}
	if _, ok := r.header["Authorization"]; ok {
		t.Error("Authorization header sent")
	}
	if _, ok := r.header["Anthropic-Beta"]; ok {
		t.Error("anthropic-beta header sent")
	}
}

func TestMessagesNoAuthSendsNoAPIKey(t *testing.T) {
	srv, got := messagesServer(t)
	a := NewMessagesAdapter(messagesProfile(srv.URL, false), &mockResolver{})
	_, _ = a.Complete(context.Background(), msgReq(user("hi")))
	r := (*got)[0]
	if _, ok := r.header["X-Api-Key"]; ok {
		t.Error("x-api-key sent without auth")
	}
	if _, ok := r.header["Authorization"]; ok {
		t.Error("Authorization sent")
	}
	if r.header.Get("Anthropic-Version") != "2023-06-01" {
		t.Error("anthropic-version missing")
	}
}

func TestMessagesBodyMembers(t *testing.T) {
	srv, got := messagesServer(t)
	a := NewMessagesAdapter(messagesProfile(srv.URL, true), &mockResolver{secret: "s"})
	req := msgReq(transport.Message{Role: "system", Content: "one"}, transport.Message{Role: "system", Content: "two"}, user("hi"))
	req.Tools = []transport.Tool{{Type: "function", Function: transport.ToolFunction{Name: "t", Description: "d", Parameters: map[string]interface{}{"type": "object"}}}}
	_, _ = a.Complete(context.Background(), req)
	body := decodeBody(t, (*got)[0].body)
	assertKeys(t, "body", body, "model", "max_tokens", "stream", "system", "messages", "tools")
	if body["stream"] != false || body["model"] != "claude-x" || body["max_tokens"] != float64(100) {
		t.Errorf("scalar members wrong: %v", body)
	}
	sys := body["system"].([]any)
	if len(sys) != 2 || sys[0].(map[string]any)["text"] != "one" || sys[1].(map[string]any)["text"] != "two" {
		t.Errorf("system = %v", sys)
	}
	tool := body["tools"].([]any)[0].(map[string]any)
	assertKeys(t, "tool", tool, "name", "description", "input_schema")
}

func TestMessagesNoToolsNoSystemOmitsMembers(t *testing.T) {
	srv, got := messagesServer(t)
	a := NewMessagesAdapter(messagesProfile(srv.URL, true), &mockResolver{secret: "s"})
	_, _ = a.Complete(context.Background(), msgReq(user("hi")))
	assertKeys(t, "body", decodeBody(t, (*got)[0].body), "model", "max_tokens", "stream", "messages")
}

func TestMessagesPreSendFailures(t *testing.T) {
	cases := map[string]transport.CompleteRequest{
		"system after user":      msgReq(user("a"), transport.Message{Role: "system", Content: "s"}),
		"first is assistant":     msgReq(transport.Message{Role: "assistant", Content: "a"}),
		"no message after lead":  msgReq(transport.Message{Role: "system", Content: "s"}),
		"no messages":            msgReq(),
		"empty user":             msgReq(user("")),
		"empty assistant":        msgReq(user("a"), transport.Message{Role: "assistant"}),
		"array arguments":        msgReq(user("a"), transport.Message{Role: "assistant", ToolCalls: []transport.ToolCall{call("c", "n", `[1]`)}}),
		"not json arguments":     msgReq(user("a"), transport.Message{Role: "assistant", ToolCalls: []transport.ToolCall{call("c", "n", `{"a":`)}}),
		"empty arguments":        msgReq(user("a"), transport.Message{Role: "assistant", ToolCalls: []transport.ToolCall{call("c", "n", ``)}}),
		"trailing garbage":       msgReq(user("a"), transport.Message{Role: "assistant", ToolCalls: []transport.ToolCall{call("c", "n", `{} x`)}}),
		"tool without id":        msgReq(user("a"), toolMsg("", "r")),
		"output bound below one": {Model: "m", MaxOutputTokens: 0, Messages: []transport.Message{user("a")}},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			srv, got := messagesServer(t)
			a := NewMessagesAdapter(messagesProfile(srv.URL, true), &mockResolver{secret: "s"})
			_, err := a.Complete(context.Background(), req)
			if !errors.Is(err, transport.ErrNotSent) {
				t.Errorf("err = %v, want ErrNotSent", err)
			}
			if len(*got) != 0 {
				t.Error("a request was sent")
			}
		})
	}
}

func nativeShape(t *testing.T, body []byte) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, m := range decodeBody(t, body)["messages"].([]any) {
		out = append(out, m.(map[string]any))
	}
	return out
}

func blockTypes(msg map[string]any) []string {
	var types []string
	for _, b := range msg["content"].([]any) {
		types = append(types, b.(map[string]any)["type"].(string))
	}
	return types
}

func TestGroupMessagesToolResultsFirst(t *testing.T) {
	_, native, err := GroupMessages([]transport.Message{
		user("q"),
		{Role: "assistant", ToolCalls: []transport.ToolCall{call("1", "n", `{}`), call("2", "n", `{}`), call("3", "n", `{}`)}},
		toolMsg("1", "r1"), toolMsg("2", "r2"), toolMsg("3", "r3"), user("next"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(native) != 3 || native[1].Role != "assistant" || native[2].Role != "user" {
		t.Fatalf("native = %+v", native)
	}
	var got []string
	for _, b := range native[2].Blocks {
		got = append(got, b.Type+":"+b.ToolUseID+b.Text)
	}
	if strings.Join(got, ",") != "tool_result:1,tool_result:2,tool_result:3,text:next" {
		t.Errorf("blocks = %v", got)
	}
}

func TestGroupMessagesUserBetweenToolsStillResultsFirst(t *testing.T) {
	_, native, err := GroupMessages([]transport.Message{
		user("q"),
		{Role: "assistant", ToolCalls: []transport.ToolCall{call("1", "n", `{}`), call("2", "n", `{}`)}},
		toolMsg("1", "r1"), user("between"), toolMsg("2", "r2"),
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range native[2].Blocks {
		got = append(got, b.Type+":"+b.ToolUseID+b.Text)
	}
	if strings.Join(got, ",") != "tool_result:1,tool_result:2,text:between" {
		t.Errorf("blocks = %v", got)
	}
}

func TestMessagesAssistantWithCallsOnlyHasNoTextBlock(t *testing.T) {
	srv, got := messagesServer(t)
	a := NewMessagesAdapter(messagesProfile(srv.URL, true), &mockResolver{secret: "s"})
	_, _ = a.Complete(context.Background(), msgReq(user("q"),
		transport.Message{Role: "assistant", ToolCalls: []transport.ToolCall{call("1", "a", `{}`), call("2", "b", `{}`)}}))
	msgs := nativeShape(t, (*got)[0].body)
	if strings.Join(blockTypes(msgs[1]), ",") != "tool_use,tool_use" {
		t.Errorf("types = %v", blockTypes(msgs[1]))
	}
	assertKeys(t, "tool_use", msgs[1]["content"].([]any)[0].(map[string]any), "type", "id", "name", "input")
}

func TestMessagesAssistantTextThenCalls(t *testing.T) {
	_, native, err := GroupMessages([]transport.Message{user("q"),
		{Role: "assistant", Content: "thinking out loud", ToolCalls: []transport.ToolCall{call("1", "a", `{}`)}}})
	if err != nil {
		t.Fatal(err)
	}
	if b := native[1].Blocks; len(b) != 2 || b[0].Type != BlockText || b[1].Type != BlockToolUse {
		t.Errorf("blocks = %+v", b)
	}
}

func TestMessagesInputIsStoredBytes(t *testing.T) {
	for _, args := range []string{
		"{ \"a\" :  1 ,\n\t\"b\":[ 1, 2 ] }",
		`{"html":"<b>&</b>"}`,
		`{"u":"é<"}`,
		`{"escaped":"\u003cb\u003e"}`,
		`{"e":"\u00e9 \ud83d\ude00 \/ \u0026"}`,
		`{"z":1,"a":2,"m":{"y":1,"b":2}}`,
		` {"lead":1} `,
	} {
		t.Run(args, func(t *testing.T) {
			srv, got := messagesServer(t)
			a := NewMessagesAdapter(messagesProfile(srv.URL, true), &mockResolver{secret: "s"})
			_, _ = a.Complete(context.Background(), msgReq(user("q"),
				transport.Message{Role: "assistant", ToolCalls: []transport.ToolCall{call("c1", "n", args)}}, toolMsg("c1", "r")))
			if len(*got) != 1 {
				t.Fatalf("requests = %d", len(*got))
			}
			if !bytes.Contains((*got)[0].body, []byte(`"input":`+args+`}`)) {
				t.Errorf("input bytes not found verbatim in body:\n%s", (*got)[0].body)
			}
			decodeBody(t, (*got)[0].body)
		})
	}
}

func TestMessagesNeverSendsThinking(t *testing.T) {
	srv, got := messagesServer(t)
	a := NewMessagesAdapter(messagesProfile(srv.URL, true), &mockResolver{secret: "s"})
	// An earlier raw output holding thinking blocks is not part of a message.
	_, _ = a.Complete(context.Background(), msgReq(user("q"),
		transport.Message{Role: "assistant", Content: "a"}, user("again")))
	if bytes.Contains((*got)[0].body, []byte("thinking")) {
		t.Errorf("body mentions thinking: %s", (*got)[0].body)
	}
	if bytes.Contains((*got)[0].body, []byte("is_error")) || bytes.Contains((*got)[0].body, []byte("cache_control")) {
		t.Errorf("body holds a member it should not: %s", (*got)[0].body)
	}
}

func TestMessagesAdapterVersion(t *testing.T) {
	if MessagesAdapterVersion != "anthropic-messages-v1" {
		t.Errorf("version = %q", MessagesAdapterVersion)
	}
}

// A response holding thinking blocks leaves no trace in the next request: the
// request built from the first result's text and calls, sent to the server,
// holds no thinking block.
func TestMessagesNextRequestHasNoThinkingAfterThinkingResponse(t *testing.T) {
	var bodies [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, b)
		if len(bodies) == 1 {
			_, _ = w.Write([]byte(`{"model":"claude-x","stop_reason":"tool_use","content":[` +
				`{"type":"thinking","thinking":"secret","signature":"sig"},{"type":"redacted_thinking","data":"zz"},` +
				`{"type":"text","text":"looking"},{"type":"tool_use","id":"c1","name":"one","input":{"k":1}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	a := NewMessagesAdapter(messagesProfile(srv.URL, true), &mockResolver{secret: "s"})
	first := msgReq(user("q"))
	first.Tools = sampleTools()
	res, err := a.Complete(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.RawOutput, "thinking") || len(res.ToolCalls) != 1 {
		t.Fatalf("first response did not hold thinking and a call: %+v", res)
	}
	second := msgReq(user("q"),
		transport.Message{Role: "assistant", Content: res.Text, ToolCalls: res.ToolCalls},
		toolMsg(res.ToolCalls[0].ID, "result"))
	second.Tools = sampleTools()
	_, _ = a.Complete(context.Background(), second)
	if len(bodies) != 2 {
		t.Fatalf("requests = %d", len(bodies))
	}
	for i, b := range bodies {
		if bytes.Contains(b, []byte("thinking")) || bytes.Contains(b, []byte("signature")) {
			t.Errorf("request %d holds thinking: %s", i+1, b)
		}
	}
}
