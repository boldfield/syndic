package openai

import (
	"fmt"

	"github.com/boldfield/syndic/internal/transport"
)

// responsesMinOutputTokens is the documented minimum of max_output_tokens
// (v16 delta, section 3).
const responsesMinOutputTokens = 16

// buildResponsesRequestBody builds the body of the Responses dialect's request
// (v16 delta, section 3) from the engine's request. effort is the resolved
// reasoning effort; "unset" or empty omits the reasoning key. toolChoice is
// written only when non-nil, which only the probe passes.
func buildResponsesRequestBody(req transport.CompleteRequest, effort string, toolChoice any) (map[string]any, error) {
	if req.MaxOutputTokens < responsesMinOutputTokens {
		return nil, fmt.Errorf("%w: max_output_tokens %d is below the minimum of %d", transport.ErrNotSent, req.MaxOutputTokens, responsesMinOutputTokens)
	}

	items := make([]map[string]any, 0, len(req.Messages))
	for _, msg := range req.Messages {
		switch msg.Role {
		case "system", "user":
			items = append(items, map[string]any{"role": msg.Role, "content": msg.Content})
		case "assistant":
			if len(msg.ToolCalls) == 0 || msg.Content != "" {
				items = append(items, map[string]any{"role": "assistant", "content": msg.Content})
			}
			for _, call := range msg.ToolCalls {
				items = append(items, map[string]any{
					"type":      "function_call",
					"call_id":   call.ID,
					"name":      call.Function.Name,
					"arguments": call.Function.Arguments,
				})
			}
		case "tool":
			if msg.ToolCallID == "" {
				return nil, fmt.Errorf("%w: tool message with empty ToolCallID", transport.ErrNotSent)
			}
			items = append(items, map[string]any{
				"type":    "function_call_output",
				"call_id": msg.ToolCallID,
				"output":  msg.Content,
			})
		default:
			return nil, fmt.Errorf("%w: invalid message role: %s", transport.ErrNotSent, msg.Role)
		}
	}

	body := map[string]any{
		"model":             req.Model,
		"input":             items,
		"max_output_tokens": req.MaxOutputTokens,
		"store":             false,
		"stream":            false,
	}
	if effort != "" && effort != "unset" {
		body["reasoning"] = map[string]any{"effort": effort}
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, len(req.Tools))
		for i, tool := range req.Tools {
			tools[i] = map[string]any{
				"type":        "function",
				"name":        tool.Function.Name,
				"description": tool.Function.Description,
				"parameters":  tool.Function.Parameters,
				"strict":      false,
			}
		}
		body["tools"] = tools
	}
	if toolChoice != nil {
		body["tool_choice"] = toolChoice
	}
	return body, nil
}
