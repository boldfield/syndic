package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

func messagesBudgetFixture() ([]transport.Message, []transport.Tool) {
	var tools []transport.Tool
	for _, name := range []string{"read_file", "search", "list_dir"} {
		tools = append(tools, transport.Tool{Type: "function", Function: transport.ToolFunction{
			Name:        name,
			Description: "does " + name + " \"quoted\" <&>",
			Parameters: map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{"path": map[string]interface{}{"type": "string"}},
			},
		}})
	}
	var calls []transport.ToolCall
	for _, id := range []string{"call_1", "call_2", "call_3"} {
		calls = append(calls, transport.ToolCall{ID: id, Type: "function", Function: transport.ToolCallFunction{
			Name: "search", Arguments: "{ \"q\" : \"" + id + "<\\u00e9\" }",
		}})
	}
	msgs := []transport.Message{
		{Role: "system", Content: "be brief"},
		{Role: "user", Content: "do the thing"},
		{Role: "assistant", Content: "looking", ToolCalls: calls},
	}
	for _, c := range calls {
		msgs = append(msgs, transport.Message{Role: "tool", ToolCallID: c.ID, Content: "result of " + c.ID})
	}
	return msgs, tools
}

// The prompt-byte count of anthropic_messages_v1 equals the bytes the adapter
// sends for the counted parts (v25 delta, section 8; section 9, "Admission"):
// three definitions, an assistant message with content and three calls, and
// their three results, sent through the adapter to a server the test controls
// and counted from the body as the server received it. Markers are not
// counted, so the count is the same with prompt_cache on.
func TestMessagesPromptBytesMatchRenderedRequest(t *testing.T) {
	msgs, tools := messagesBudgetFixture()
	count := budget.PromptBytesFor(config.DialectAnthropicMessagesV1, msgs, tools)
	for _, promptCache := range []string{config.PromptCacheOff, config.PromptCache5m} {
		var received []byte
		var header http.Header
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			received, _ = io.ReadAll(r.Body)
			header = r.Header.Clone()
			_, _ = w.Write([]byte(messagesOKBody(`"end_turn"`, `{"type":"text","text":"done"}`, "")))
		}))
		p := messagesProfile(srv.URL, true)
		p.PromptCache = promptCache
		a := NewMessagesAdapter(p, &mockResolver{secret: messagesSecret})
		res, err := a.Complete(context.Background(), transport.CompleteRequest{Model: "claude-x", Messages: msgs, Tools: tools, MaxOutputTokens: 100})
		srv.Close()
		if err != nil || res.HTTPStatus != 200 || res.TransportStatus != transport.TransportStatusOK || res.Status != transport.StatusComplete || res.Text != "done" {
			t.Fatalf("%s: result = %+v, err = %v", promptCache, res, err)
		}
		for k, want := range map[string]string{"X-Api-Key": messagesSecret, "Anthropic-Version": "2023-06-01", "Content-Type": "application/json"} {
			if header.Get(k) != want {
				t.Fatalf("%s: %s = %q, want %q", promptCache, k, header.Get(k), want)
			}
		}
		marker := cacheControlMember(promptCache)
		marked := bytes.Contains(received, []byte(`"cache_control"`))
		if marked != (marker != "") {
			t.Fatalf("%s: markers in body = %v", promptCache, marked)
		}
		// The counted parts, with each marker member removed.
		body := received
		if marker != "" {
			body = bytes.ReplaceAll(received, []byte(marker), nil)
		}
		if want := renderedPromptBytes(t, body); count != want {
			t.Fatalf("%s: PromptBytesFor(anthropic_messages_v1) = %d, the server received %d", promptCache, count, want)
		}
		for _, c := range msgs[2].ToolCalls {
			if !bytes.Contains(body, []byte(`"input":`+c.Function.Arguments+`}`)) {
				t.Fatalf("%s: stored arguments of %s are not in the body byte for byte", promptCache, c.ID)
			}
		}
	}
	if chat := budget.PromptBytes(msgs, tools); chat == count {
		t.Fatalf("chat_completions_v1 count equals this dialect's (%d)", count)
	}
}

// renderedPromptBytes counts section 8's four items in a sent body: text
// content, each tool_use block as sent, each tool_result's ID and content,
// and the tools array as sent.
func renderedPromptBytes(t *testing.T, body []byte) int {
	t.Helper()
	var sent struct {
		System   []map[string]json.RawMessage `json:"system"`
		Messages []struct {
			Content []json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(body, &sent); err != nil {
		t.Fatal(err)
	}
	str := func(raw json.RawMessage) string {
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	var calls, results int
	n := len(sent.Tools)
	for _, b := range sent.System {
		n += len(str(b["text"]))
	}
	for _, m := range sent.Messages {
		for _, raw := range m.Content {
			var b map[string]json.RawMessage
			if err := json.Unmarshal(raw, &b); err != nil {
				t.Fatal(err)
			}
			switch str(b["type"]) {
			case "text":
				n += len(str(b["text"]))
			case "tool_use":
				calls++
				n += len(raw) // the block as sent
			case "tool_result":
				results++
				n += len(str(b["tool_use_id"])) + len(str(b["content"]))
			}
		}
	}
	if calls != 3 || results != 3 {
		t.Fatalf("body carries %d calls and %d results, want 3 and 3", calls, results)
	}
	return n
}

// A request one byte under the bound is admitted and one over refused, the
// boundary placed by this dialect's count, with earlier allowance lines
// counted at their content length.
func TestMessagesAdmissionBoundary(t *testing.T) {
	msgs, tools := messagesBudgetFixture()
	before := budget.PromptBytesFor(config.DialectAnthropicMessagesV1, msgs, tools)
	var lineBytes int
	for _, n := range []int{41, 133, 96} {
		line := strings.Repeat("x", n)
		lineBytes += len(line)
		msgs = append(msgs, transport.Message{Role: "user", Content: line})
	}
	o := budget.Overheads{MessageTokens: 4, RequestTokens: 7}
	bytes := budget.PromptBytesFor(config.DialectAnthropicMessagesV1, msgs, tools)
	if bytes != before+lineBytes {
		t.Fatalf("count %d, want %d plus the lines' content length %d", bytes, before, lineBytes)
	}
	const maxOut = 50
	tokens := budget.RequestAdmissionTokensFor(config.DialectAnthropicMessagesV1, msgs, tools, 1, o)
	if want := bytes + len(msgs)*o.MessageTokens + o.RequestTokens; tokens != want {
		t.Fatalf("admission %d, want %d (one token per byte, overhead per engine message)", tokens, want)
	}
	if !budget.Fits(tokens, maxOut, tokens+maxOut) || budget.Fits(tokens, maxOut, tokens+maxOut-1) {
		t.Fatal("the boundary is not at this dialect's count")
	}
	// The same messages under the other dialect sit at another boundary.
	chat := budget.RequestAdmissionTokensFor(config.DialectChatCompletionsV1, msgs, tools, 1, o)
	if chat == tokens {
		t.Fatal("the dialects count the same")
	}
}
