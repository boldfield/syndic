package budget

import (
	"bytes"
	"encoding/json"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/messagesenc"
)

// CallsEncoding is the counted encoding of one assistant message's calls.
type CallsEncoding struct {
	// Each is the encoding of each call, in order: its object in a Chat
	// Completions calls array, or its function_call item for Responses.
	Each [][]byte
	// Array is the whole encoded calls array for Chat Completions, which
	// is what admission counts there. It is nil for Responses, where
	// admission counts the items of Each and nothing between them.
	Array []byte
}

// EncodedCalls returns the counted encoding of calls for the dialect.
// ok is false when a part cannot be encoded, which admission counts as
// math.MaxInt.
func EncodedCalls(dialect string, calls []transport.ToolCall) (enc CallsEncoding, ok bool) {
	if len(calls) == 0 {
		return CallsEncoding{}, true
	}
	if dialect == config.DialectAnthropicMessagesV1 {
		// Each is the tool_use block as the adapter sends it; admission
		// counts the blocks and nothing between them.
		each := make([][]byte, len(calls))
		for i, call := range calls {
			var buf bytes.Buffer
			if err := messagesenc.WriteToolUse(&buf, call.ID, call.Function.Name, call.Function.Arguments, ""); err != nil {
				return CallsEncoding{}, false
			}
			each[i] = buf.Bytes()
		}
		return CallsEncoding{Each: each}, true
	}
	responses := dialect == config.DialectResponsesV1
	each := make([][]byte, len(calls))
	for i, call := range calls {
		var shaped map[string]any
		if responses {
			shaped = map[string]any{
				"type":      "function_call",
				"call_id":   call.ID,
				"name":      call.Function.Name,
				"arguments": call.Function.Arguments,
			}
		} else {
			shaped = map[string]any{
				"id":   call.ID,
				"type": call.Type,
				"function": map[string]any{
					"name":      call.Function.Name,
					"arguments": call.Function.Arguments,
				},
			}
		}
		b, err := json.Marshal(shaped)
		if err != nil {
			return CallsEncoding{}, false
		}
		each[i] = b
	}
	if responses {
		return CallsEncoding{Each: each}, true
	}
	array := append([]byte{'['}, bytes.Join(each, []byte{','})...)
	array = append(array, ']')
	return CallsEncoding{Each: each, Array: array}, true
}

// EncodedTools returns the counted encoding of the definitions array for
// the dialect, nil with no definitions.
func EncodedTools(dialect string, tools []transport.Tool) (encoded []byte, ok bool) {
	if len(tools) == 0 {
		return nil, true
	}
	if dialect == config.DialectAnthropicMessagesV1 {
		var buf bytes.Buffer
		if err := messagesenc.WriteTools(&buf, tools, false, ""); err != nil {
			return nil, false
		}
		return buf.Bytes(), true
	}
	shaped := make([]map[string]any, len(tools))
	for i, tool := range tools {
		if dialect == config.DialectResponsesV1 {
			shaped[i] = map[string]any{
				"type":        "function",
				"name":        tool.Function.Name,
				"description": tool.Function.Description,
				"parameters":  tool.Function.Parameters,
				"strict":      false,
			}
			continue
		}
		shaped[i] = map[string]any{
			"type": tool.Type,
			"function": map[string]any{
				"name":        tool.Function.Name,
				"description": tool.Function.Description,
				"parameters":  tool.Function.Parameters,
			},
		}
	}
	b, err := json.Marshal(shaped)
	if err != nil {
		return nil, false
	}
	return b, true
}
