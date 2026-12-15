package openai

import (
	"encoding/json"

	"github.com/boldfield/syndic/internal/transport"
)

// maxNativeFinishValueBytes is the cut applied to each server string placed in
// an `other:` native finish (v16 delta section 4, "Native finish").
const maxNativeFinishValueBytes = 64

// parsedResponsesBody is a 2xx body of the Responses dialect read into the
// transport contract's fields.
type parsedResponsesBody struct {
	Status       transport.CompletionStatus
	NativeFinish string
	Text         string
	ToolCalls    []transport.ToolCall
	Model        string
	Usage        *transport.Usage
}

// parseResponsesBody reads a 2xx body. usable is false when the body is not
// JSON, has no string `status`, or has no `output` array; the caller treats
// that as the Chat Completions adapter treats a body with no choices.
func parseResponsesBody(raw []byte) (parsed parsedResponsesBody, usable bool) {
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return parsedResponsesBody{}, false
	}
	status, ok := top["status"].(string)
	if !ok {
		return parsedResponsesBody{}, false
	}
	output, ok := top["output"].([]any)
	if !ok {
		return parsedResponsesBody{}, false
	}

	if model, ok := top["model"].(string); ok {
		parsed.Model = model
	}
	parsed.Usage = responsesUsage(top["usage"])
	if parsed.Usage != nil {
		parsed.Usage.CacheRead = readCachedTokens(raw, "input_tokens_details")
	}
	if parsed.Usage != nil {
		parsed.Usage.CacheRead = readCachedTokens(raw, "input_tokens_details")
	}

	reason, hasReason := incompleteReason(top["incomplete_details"])
	scan := scanResponsesOutput(output)

	switch {
	case status == "incomplete" && hasReason && reason == "max_output_tokens":
		parsed.Status, parsed.NativeFinish = transport.StatusTruncated, "incomplete:max_output_tokens"
		parsed.Text = scan.text
	case status == "incomplete" && hasReason && reason == "content_filter":
		parsed.Status, parsed.NativeFinish = transport.StatusRefused, "incomplete:content_filter"
		parsed.Text = scan.text
	case status != "completed":
		parsed.Status = transport.StatusError
		parsed.NativeFinish = otherNativeFinish(status, reason, hasReason)
		parsed.Text = scan.text
	case scan.unrecognizedOrMalformed:
		// Rule 4. The delta does not say whether text survives; none is
		// returned, as no call is.
		parsed.Status, parsed.NativeFinish = transport.StatusError, "completed:unrecognized"
	case scan.refusal:
		parsed.Status, parsed.NativeFinish = transport.StatusRefused, "completed:refusal"
		parsed.Text = scan.text
	case len(scan.calls) > 0:
		parsed.Status, parsed.NativeFinish = transport.StatusToolCalls, "completed:function_call"
		parsed.Text = scan.text
		parsed.ToolCalls = scan.calls
	default:
		parsed.Status, parsed.NativeFinish = transport.StatusComplete, "completed"
		parsed.Text = scan.text
	}
	return parsed, true
}

// responsesOutputScan is what one pass over `output` finds. text and calls
// come only from well-formed items; the caller decides which of them to use.
type responsesOutputScan struct {
	text                    string
	calls                   []transport.ToolCall
	refusal                 bool
	unrecognizedOrMalformed bool
}

func scanResponsesOutput(output []any) responsesOutputScan {
	var scan responsesOutputScan
	for _, rawItem := range output {
		item, ok := rawItem.(map[string]any)
		if !ok {
			scan.unrecognizedOrMalformed = true
			continue
		}
		itemType, ok := item["type"].(string)
		if !ok {
			scan.unrecognizedOrMalformed = true
			continue
		}
		switch itemType {
		case "reasoning":
			// Recognized by type alone; nothing else in it is examined.
		case "message":
			text, refusal, wellFormed := readMessageItem(item)
			if !wellFormed {
				scan.unrecognizedOrMalformed = true
				continue
			}
			scan.text += text
			scan.refusal = scan.refusal || refusal
		case "function_call":
			call, wellFormed := readFunctionCallItem(item)
			if !wellFormed {
				scan.unrecognizedOrMalformed = true
				continue
			}
			scan.calls = append(scan.calls, call)
		default:
			scan.unrecognizedOrMalformed = true
		}
	}
	return scan
}

// itemStatusOK reports whether an item's own `status`, if present, is
// `completed`. A present null or non-string is not.
func itemStatusOK(item map[string]any) bool {
	v, present := item["status"]
	if !present {
		return true
	}
	s, ok := v.(string)
	return ok && s == "completed"
}

// readMessageItem returns the concatenated output_text of a message and
// whether it holds a refusal part. wellFormed is false when the message or any
// of its parts is not well formed or a part has an unrecognized type; the
// text of a message that is not well formed is not returned.
func readMessageItem(item map[string]any) (text string, refusal bool, wellFormed bool) {
	if !itemStatusOK(item) {
		return "", false, false
	}
	parts, ok := item["content"].([]any)
	if !ok {
		return "", false, false
	}
	for _, rawPart := range parts {
		part, ok := rawPart.(map[string]any)
		if !ok {
			return "", false, false
		}
		partType, ok := part["type"].(string)
		if !ok {
			return "", false, false
		}
		switch partType {
		case "output_text":
			s, ok := part["text"].(string)
			if !ok {
				return "", false, false
			}
			text += s
		case "refusal":
			if _, ok := part["refusal"].(string); !ok {
				return "", false, false
			}
			refusal = true
		default:
			return "", false, false
		}
	}
	return text, refusal, true
}

func readFunctionCallItem(item map[string]any) (transport.ToolCall, bool) {
	if !itemStatusOK(item) {
		return transport.ToolCall{}, false
	}
	callID, ok1 := item["call_id"].(string)
	name, ok2 := item["name"].(string)
	arguments, ok3 := item["arguments"].(string)
	if !ok1 || !ok2 || !ok3 || callID == "" || name == "" || arguments == "" {
		return transport.ToolCall{}, false
	}
	return transport.ToolCall{
		ID:   callID,
		Type: "function",
		Function: transport.ToolCallFunction{
			Name:      name,
			Arguments: arguments,
		},
	}, true
}

// incompleteReason returns incomplete_details.reason when it is a string.
func incompleteReason(details any) (reason string, ok bool) {
	m, isMap := details.(map[string]any)
	if !isMap {
		return "", false
	}
	reason, ok = m["reason"].(string)
	return reason, ok
}

// otherNativeFinish builds the rule 3 string. Only the JSON encoding of the
// two cut strings is appended to the fixed `other:` prefix.
func otherNativeFinish(status, reason string, hasReason bool) string {
	pair := [2]any{truncateUTF8(status, maxNativeFinishValueBytes), nil}
	if hasReason {
		pair[1] = truncateUTF8(reason, maxNativeFinishValueBytes)
	}
	encoded, err := json.Marshal(pair)
	if err != nil {
		// Cannot happen: a string and nil always encode.
		return `other:[null,null]`
	}
	return "other:" + string(encoded)
}

// responsesUsage maps usage.input_tokens and usage.output_tokens; absent or
// non-object usage is no usage.
func responsesUsage(v any) *transport.Usage {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	usage := &transport.Usage{}
	if n, ok := m["input_tokens"].(float64); ok {
		usage.Prompt = int(n)
	}
	if n, ok := m["output_tokens"].(float64); ok {
		usage.Completion = int(n)
	}
	return usage
}
