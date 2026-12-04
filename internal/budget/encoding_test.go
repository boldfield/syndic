package budget

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

func encodingTestCalls(n int) []transport.ToolCall {
	all := []transport.ToolCall{
		{ID: "call_1", Type: "function", Function: transport.ToolCallFunction{Name: "read", Arguments: `{"path":"a\"b"}`}},
		{ID: "call_2", Type: "function", Function: transport.ToolCallFunction{Name: "écrire", Arguments: "日本語 <b>&</b>"}},
		{ID: "call_3", Type: "function", Function: transport.ToolCallFunction{Name: "x", Arguments: "line\nbreak\t "}},
	}
	return all[:n]
}

func encodingTestTools(n int) []transport.Tool {
	all := []transport.Tool{
		{Type: "function", Function: transport.ToolFunction{Name: "a", Description: "<d>&", Parameters: map[string]interface{}{"type": "object"}}},
		{Type: "function", Function: transport.ToolFunction{Name: "b", Description: "日本", Parameters: map[string]interface{}{"x": []any{1, "y"}}}},
		{Type: "function", Function: transport.ToolFunction{Name: "c"}},
	}
	return all[:n]
}

func TestEncodedCallsArrayIsJoinedEach(t *testing.T) {
	for n := 0; n <= 3; n++ {
		calls := encodingTestCalls(n)
		enc, ok := EncodedCalls(config.DialectChatCompletionsV1, calls)
		if !ok {
			t.Fatalf("n=%d: not ok", n)
		}
		if n == 0 {
			if enc.Each != nil || enc.Array != nil {
				t.Fatalf("n=0: want zero value, got %+v", enc)
			}
			continue
		}
		want := append([]byte{'['}, bytes.Join(enc.Each, []byte{','})...)
		want = append(want, ']')
		if !bytes.Equal(enc.Array, want) {
			t.Errorf("n=%d: Array %q != joined %q", n, enc.Array, want)
		}
		shaped := make([]map[string]any, n)
		for i, c := range calls {
			shaped[i] = map[string]any{"id": c.ID, "type": c.Type, "function": map[string]any{"name": c.Function.Name, "arguments": c.Function.Arguments}}
		}
		if whole, _ := json.Marshal(shaped); !bytes.Equal(whole, enc.Array) {
			t.Errorf("n=%d: Array %q != json.Marshal of the array %q", n, enc.Array, whole)
		}
		if got := toolCallsBytes(config.DialectChatCompletionsV1, calls); got != len(enc.Array) {
			t.Errorf("n=%d: toolCallsBytes %d != len(Array) %d", n, got, len(enc.Array))
		}
	}
}

func TestEncodedCallsResponses(t *testing.T) {
	for n := 0; n <= 3; n++ {
		calls := encodingTestCalls(n)
		enc, ok := EncodedCalls(config.DialectResponsesV1, calls)
		if !ok || enc.Array != nil || len(enc.Each) != n && n > 0 {
			t.Fatalf("n=%d: ok=%v enc=%+v", n, ok, enc)
		}
		sum := 0
		for i, each := range enc.Each {
			sum += len(each)
			var item map[string]any
			if err := json.Unmarshal(each, &item); err != nil || item["type"] != "function_call" || item["call_id"] != calls[i].ID {
				t.Errorf("n=%d item %d: %q (%v)", n, i, each, err)
			}
		}
		if got := toolCallsBytes(config.DialectResponsesV1, calls); got != sum {
			t.Errorf("n=%d: toolCallsBytes %d != %d", n, got, sum)
		}
	}
}

func TestEncodedToolsMatchesToolsBytes(t *testing.T) {
	for _, dialect := range []string{config.DialectChatCompletionsV1, config.DialectResponsesV1} {
		for n := 0; n <= 3; n++ {
			tools := encodingTestTools(n)
			encoded, ok := EncodedTools(dialect, tools)
			if !ok {
				t.Fatalf("%s n=%d: not ok", dialect, n)
			}
			if n == 0 && encoded != nil {
				t.Fatalf("%s: want nil with no definitions", dialect)
			}
			if got := toolsBytes(dialect, tools); got != len(encoded) {
				t.Errorf("%s n=%d: toolsBytes %d != %d", dialect, n, got, len(encoded))
			}
		}
	}
}

func TestEncodedToolsUnencodable(t *testing.T) {
	tools := []transport.Tool{{Type: "function", Function: transport.ToolFunction{
		Name: "bad", Parameters: map[string]interface{}{"c": make(chan int)},
	}}}
	for _, dialect := range []string{config.DialectChatCompletionsV1, config.DialectResponsesV1} {
		if enc, ok := EncodedTools(dialect, tools); ok || enc != nil {
			t.Errorf("%s: want nil,false; got %q,%v", dialect, enc, ok)
		}
		if got := toolsBytes(dialect, tools); got != math.MaxInt {
			t.Errorf("%s: toolsBytes = %d, want MaxInt", dialect, got)
		}
	}
}
