package openai

import (
	"encoding/json"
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
// sends for the counted parts (v25 delta, section 8; section 9, "Admission").
func TestMessagesPromptBytesMatchRenderedRequest(t *testing.T) {
	msgs, tools := messagesBudgetFixture()
	body, err := buildMessagesRequestBody(transport.CompleteRequest{Model: "m", Messages: msgs, Tools: tools, MaxOutputTokens: 100}, config.PromptCacheOff)
	if err != nil {
		t.Fatal(err)
	}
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
	want := len(sent.Tools)
	for _, b := range sent.System {
		want += len(str(b["text"]))
	}
	for _, m := range sent.Messages {
		for _, raw := range m.Content {
			var b map[string]json.RawMessage
			if err := json.Unmarshal(raw, &b); err != nil {
				t.Fatal(err)
			}
			switch str(b["type"]) {
			case "text":
				want += len(str(b["text"]))
			case "tool_use":
				want += len(raw) // the block as sent
			case "tool_result":
				want += len(str(b["tool_use_id"])) + len(str(b["content"]))
			}
		}
	}
	// The same rendering located directly in the body bytes.
	if !strings.Contains(string(body), `"input":`+msgs[2].ToolCalls[0].Function.Arguments+`}`) {
		t.Fatal("the stored arguments are not in the body byte for byte")
	}
	if got := budget.PromptBytesFor(config.DialectAnthropicMessagesV1, msgs, tools); got != want {
		t.Fatalf("PromptBytesFor(anthropic_messages_v1) = %d, rendered request carries %d", got, want)
	}
	if chat := budget.PromptBytes(msgs, tools); chat == want {
		t.Fatalf("chat_completions_v1 count equals this dialect's (%d)", want)
	}
}

// A request one byte under the bound is admitted and one over refused, the
// boundary placed by this dialect's count, with earlier allowance lines
// counted at their content length.
func TestMessagesAdmissionBoundary(t *testing.T) {
	msgs, tools := messagesBudgetFixture()
	for i := 0; i < 3; i++ {
		msgs = append(msgs, transport.Message{Role: "user", Content: strings.Repeat("x", 96)})
	}
	o := budget.Overheads{MessageTokens: 4, RequestTokens: 7}
	bytes := budget.PromptBytesFor(config.DialectAnthropicMessagesV1, msgs, tools)
	var lineBytes int
	for _, m := range msgs[len(msgs)-3:] {
		lineBytes += len(m.Content)
	}
	if bytes < lineBytes+budget.PromptBytesFor(config.DialectAnthropicMessagesV1, nil, tools) {
		t.Fatalf("count %d does not include three lines of %d", bytes, lineBytes)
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
