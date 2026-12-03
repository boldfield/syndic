package openai

import (
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"testing"

	"github.com/boldfield/syndic/internal/transport"
)

func marshalResponsesBody(t *testing.T, req transport.CompleteRequest, effort string, toolChoice any) map[string]any {
	t.Helper()
	body, err := buildResponsesRequestBody(req, effort, toolChoice)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func assertKeys(t *testing.T, label string, m map[string]any, want ...string) {
	t.Helper()
	sort.Strings(want)
	if got := sortedKeys(m); !reflect.DeepEqual(got, want) {
		t.Errorf("%s keys = %v, want %v", label, got, want)
	}
}

func responsesItems(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	raw, ok := body["input"].([]any)
	if !ok {
		t.Fatalf("input is not an array: %T", body["input"])
	}
	items := make([]map[string]any, len(raw))
	for i, r := range raw {
		items[i] = r.(map[string]any)
	}
	return items
}

func baseResponsesRequest() transport.CompleteRequest {
	return transport.CompleteRequest{
		Model:           "m-1",
		MaxOutputTokens: 256,
		Messages:        []transport.Message{{Role: "user", Content: "hi"}},
	}
}

func TestResponsesBodyKeySetWithoutTools(t *testing.T) {
	body := marshalResponsesBody(t, baseResponsesRequest(), "medium", nil)
	assertKeys(t, "body", body, "model", "input", "max_output_tokens", "store", "stream", "reasoning")
	if body["model"] != "m-1" || body["max_output_tokens"] != float64(256) {
		t.Errorf("unexpected scalars: %v", body)
	}
	if body["store"] != false || body["stream"] != false {
		t.Errorf("store/stream must be written out false: %v", body)
	}
}

func TestResponsesBodyKeySetWithTools(t *testing.T) {
	req := baseResponsesRequest()
	req.Tools = []transport.Tool{{Type: "function", Function: transport.ToolFunction{
		Name: "lookup", Description: "d", Parameters: map[string]interface{}{"type": "object"},
	}}}
	body := marshalResponsesBody(t, req, "low", nil)
	assertKeys(t, "body", body, "model", "input", "max_output_tokens", "store", "stream", "reasoning", "tools")
	tools := body["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools = %v", tools)
	}
	tool := tools[0].(map[string]any)
	assertKeys(t, "tool", tool, "type", "name", "description", "parameters", "strict")
	if tool["type"] != "function" || tool["name"] != "lookup" || tool["strict"] != false {
		t.Errorf("tool = %v", tool)
	}
}

func TestResponsesBodyToolChoiceOnlyWhenGiven(t *testing.T) {
	body := marshalResponsesBody(t, baseResponsesRequest(), "low", "required")
	assertKeys(t, "body", body, "model", "input", "max_output_tokens", "store", "stream", "reasoning", "tool_choice")
	if body["tool_choice"] != "required" {
		t.Errorf("tool_choice = %v", body["tool_choice"])
	}
}

func TestResponsesBodyEffort(t *testing.T) {
	body := marshalResponsesBody(t, baseResponsesRequest(), "high", nil)
	r, ok := body["reasoning"].(map[string]any)
	if !ok {
		t.Fatalf("reasoning missing: %v", body)
	}
	assertKeys(t, "reasoning", r, "effort")
	if r["effort"] != "high" {
		t.Errorf("effort = %v", r["effort"])
	}
	for _, e := range []string{"unset", ""} {
		body := marshalResponsesBody(t, baseResponsesRequest(), e, nil)
		if _, present := body["reasoning"]; present {
			t.Errorf("effort %q: reasoning key must be absent", e)
		}
	}
}

func TestResponsesItemsPerMessageKind(t *testing.T) {
	req := baseResponsesRequest()
	req.Messages = []transport.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "u"},
		{Role: "assistant", Content: "plain"},
		{Role: "assistant", Content: "with calls", ToolCalls: []transport.ToolCall{
			{ID: "c1", Type: "function", Function: transport.ToolCallFunction{Name: "f", Arguments: `{"a":1}`}},
		}},
		{Role: "tool", ToolCallID: "c1", Content: "result"},
	}
	items := responsesItems(t, marshalResponsesBody(t, req, "unset", nil))
	if len(items) != 6 {
		t.Fatalf("items = %v", items)
	}
	for i, role := range []string{"system", "user", "assistant"} {
		assertKeys(t, role, items[i], "role", "content")
		if items[i]["role"] != role {
			t.Errorf("item %d role = %v", i, items[i]["role"])
		}
	}
	assertKeys(t, "assistant with calls", items[3], "role", "content")
	if items[3]["content"] != "with calls" {
		t.Errorf("content = %v", items[3]["content"])
	}
	assertKeys(t, "function_call", items[4], "type", "call_id", "name", "arguments")
	if items[4]["type"] != "function_call" || items[4]["call_id"] != "c1" || items[4]["name"] != "f" || items[4]["arguments"] != `{"a":1}` {
		t.Errorf("function_call = %v", items[4])
	}
	assertKeys(t, "function_call_output", items[5], "type", "call_id", "output")
	if items[5]["type"] != "function_call_output" || items[5]["call_id"] != "c1" || items[5]["output"] != "result" {
		t.Errorf("function_call_output = %v", items[5])
	}
}

func TestResponsesAssistantEmptyContentTwoCalls(t *testing.T) {
	req := baseResponsesRequest()
	req.Messages = []transport.Message{{Role: "assistant", ToolCalls: []transport.ToolCall{
		{ID: "a", Type: "function", Function: transport.ToolCallFunction{Name: "f1", Arguments: "{}"}},
		{ID: "b", Type: "function", Function: transport.ToolCallFunction{Name: "f2", Arguments: "{}"}},
	}}}
	items := responsesItems(t, marshalResponsesBody(t, req, "unset", nil))
	if len(items) != 2 {
		t.Fatalf("items = %v", items)
	}
	for i, id := range []string{"a", "b"} {
		assertKeys(t, "function_call", items[i], "type", "call_id", "name", "arguments")
		if items[i]["type"] != "function_call" || items[i]["call_id"] != id {
			t.Errorf("item %d = %v", i, items[i])
		}
	}
}

func TestResponsesBodyNeverCarriesExcludedFields(t *testing.T) {
	req := baseResponsesRequest()
	req.Tools = []transport.Tool{{Type: "function", Function: transport.ToolFunction{Name: "f"}}}
	req.Messages = append(req.Messages, transport.Message{Role: "assistant", ToolCalls: []transport.ToolCall{
		{ID: "a", Type: "function", Function: transport.ToolCallFunction{Name: "f", Arguments: "{}"}},
	}}, transport.Message{Role: "tool", ToolCallID: "a", Content: "x"})
	for _, effort := range []string{"high", "unset"} {
		body := marshalResponsesBody(t, req, effort, nil)
		for _, k := range []string{"previous_response_id", "include", "instructions", "truncation", "parallel_tool_calls", "background", "conversation", "tool_choice"} {
			if _, present := body[k]; present {
				t.Errorf("body holds %s", k)
			}
		}
		for _, item := range responsesItems(t, body) {
			if item["type"] == "reasoning" {
				t.Errorf("reasoning item sent: %v", item)
			}
			if _, ok := item["id"]; ok {
				t.Errorf("item carries id: %v", item)
			}
			if _, ok := item["status"]; ok {
				t.Errorf("item carries status: %v", item)
			}
		}
	}
}

func TestResponsesBodyRefusals(t *testing.T) {
	low := baseResponsesRequest()
	low.MaxOutputTokens = 15
	badRole := baseResponsesRequest()
	badRole.Messages = []transport.Message{{Role: "developer", Content: "x"}}
	noID := baseResponsesRequest()
	noID.Messages = []transport.Message{{Role: "tool", Content: "x"}}
	for name, req := range map[string]transport.CompleteRequest{"bound below 16": low, "invalid role": badRole, "tool without id": noID} {
		if _, err := buildResponsesRequestBody(req, "low", nil); !errors.Is(err, transport.ErrNotSent) {
			t.Errorf("%s: err = %v, want ErrNotSent", name, err)
		}
	}
	ok := baseResponsesRequest()
	ok.MaxOutputTokens = 16
	if _, err := buildResponsesRequestBody(ok, "low", nil); err != nil {
		t.Errorf("bound 16 refused: %v", err)
	}
}
