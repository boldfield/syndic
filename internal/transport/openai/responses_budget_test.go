package openai

import (
	"encoding/json"
	"testing"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

// The prompt-byte count of the responses_v1 dialect equals the bytes the
// request builder renders for the counted parts (v16 delta, section 7).
func TestResponsesPromptBytesMatchRenderedRequest(t *testing.T) {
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
	msgs := []transport.Message{
		{Role: "system", Content: "be brief"},
		{Role: "user", Content: "do the thing"},
	}
	for _, id := range []string{"call_1", "call_2", "call_3"} {
		calls = append(calls, transport.ToolCall{ID: id, Type: "function", Function: transport.ToolCallFunction{Name: "search", Arguments: `{"q":"` + id + `"}`}})
	}
	msgs = append(msgs, transport.Message{Role: "assistant", Content: "looking", ToolCalls: calls})
	for _, c := range calls {
		msgs = append(msgs, transport.Message{Role: "tool", ToolCallID: c.ID, Content: "result of " + c.ID})
	}

	body, err := buildResponsesRequestBody(transport.CompleteRequest{Model: "m", Messages: msgs, Tools: tools, MaxOutputTokens: 100}, "", nil)
	if err != nil {
		t.Fatal(err)
	}

	want := 0
	for _, item := range body["input"].([]map[string]any) {
		switch item["type"] {
		case "function_call":
			want += mustLen(t, item)
		case "function_call_output":
			want += len(item["call_id"].(string)) + len(item["output"].(string))
		default:
			want += len(item["content"].(string))
		}
	}
	want += mustLen(t, body["tools"])

	if got := budget.PromptBytesFor(config.DialectResponsesV1, msgs, tools); got != want {
		t.Fatalf("PromptBytesFor(responses_v1) = %d, rendered request carries %d", got, want)
	}
	if chat := budget.PromptBytes(msgs, tools); chat == want {
		t.Fatalf("Chat Completions count %d unexpectedly equals the responses count", chat)
	}
}

func mustLen(t *testing.T, v any) int {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return len(b)
}
