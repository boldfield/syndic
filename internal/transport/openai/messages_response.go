package openai

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"

	"github.com/boldfield/syndic/internal/transport"
)

// parsedMessagesBody is a 2xx body of the Messages dialect read into the
// transport contract's fields (v25 delta section 4).
type parsedMessagesBody struct {
	Status       transport.CompletionStatus
	NativeFinish string
	Text         string
	ToolCalls    []transport.ToolCall
	Model        string
	Usage        *transport.Usage
}

// messagesScan is what one pass over `content` finds. text and calls come only
// from well-formed blocks; the status rules decide which of them are used.
type messagesScan struct {
	text         string
	calls        []transport.ToolCall
	unrecognized bool
}

// parseMessagesBody reads a 2xx body. usable is false when the body is not a
// JSON object or has no `content` array; the caller treats that as the other
// adapters treat a body with no choices or no output.
func parseMessagesBody(raw []byte) (parsed parsedMessagesBody, usable bool) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return parsedMessagesBody{}, false
	}
	var content []json.RawMessage
	if err := json.Unmarshal(top["content"], &content); err != nil || content == nil {
		return parsedMessagesBody{}, false
	}

	_ = json.Unmarshal(top["model"], &parsed.Model)
	parsed.Usage = messagesUsage(top["usage"])

	stopReason, hasStopReason := rawString(top["stop_reason"])
	scan := scanMessagesContent(content)

	switch {
	case hasStopReason && stopReason == "max_tokens":
		parsed.Status, parsed.NativeFinish = transport.StatusTruncated, "max_tokens"
		parsed.Text = scan.text
	case hasStopReason && stopReason == "refusal":
		parsed.Status, parsed.NativeFinish = transport.StatusRefused, "refusal"
		parsed.Text = scan.text
	case !hasStopReason || (stopReason != "end_turn" && stopReason != "tool_use"):
		parsed.Status, parsed.NativeFinish = transport.StatusError, otherStopReasonFinish(stopReason, hasStopReason)
		parsed.Text = scan.text
	case scan.unrecognized:
		parsed.Status, parsed.NativeFinish = transport.StatusError, "unrecognized"
	case stopReason == "tool_use" && len(scan.calls) > 0:
		parsed.Status, parsed.NativeFinish = transport.StatusToolCalls, "tool_use"
		parsed.Text, parsed.ToolCalls = scan.text, scan.calls
	case stopReason == "end_turn" && len(scan.calls) == 0:
		parsed.Status, parsed.NativeFinish = transport.StatusComplete, "end_turn"
		parsed.Text = scan.text
	default:
		parsed.Status, parsed.NativeFinish = transport.StatusError, "inconsistent:"+stopReason
		parsed.Text, parsed.ToolCalls = scan.text, scan.calls
	}
	return parsed, true
}

// rawString decodes a JSON string; ok is false for an absent, null or
// non-string value.
func rawString(raw json.RawMessage) (s string, ok bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", false
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

// otherStopReasonFinish builds the rule 3 string: `other:` and the JSON
// encoding of the decoded value cut to 64 bytes at a character boundary, or
// `other:null` when the value is absent, null or not a string.
func otherStopReasonFinish(stopReason string, isString bool) string {
	if !isString {
		return "other:null"
	}
	encoded, err := json.Marshal(truncateUTF8(stopReason, maxNativeFinishValueBytes))
	if err != nil {
		// Cannot happen: a string always encodes.
		return "other:null"
	}
	return "other:" + string(encoded)
}

func scanMessagesContent(content []json.RawMessage) messagesScan {
	var scan messagesScan
	for _, rawBlock := range content {
		var block map[string]json.RawMessage
		if err := json.Unmarshal(rawBlock, &block); err != nil || block == nil {
			scan.unrecognized = true
			continue
		}
		blockType, ok := rawString(block["type"])
		if !ok {
			scan.unrecognized = true
			continue
		}
		switch blockType {
		case "thinking", "redacted_thinking":
			// Recognized by type alone; nothing in it takes part.
		case "text":
			text, ok := rawString(block["text"])
			if !ok {
				scan.unrecognized = true
				continue
			}
			scan.text += text
		case "tool_use":
			id, okID := rawString(block["id"])
			name, okName := rawString(block["name"])
			input := bytes.TrimSpace(block["input"])
			if !okID || !okName || id == "" || name == "" || len(input) == 0 || input[0] != '{' {
				scan.unrecognized = true
				continue
			}
			scan.calls = append(scan.calls, transport.ToolCall{
				ID:   id,
				Type: "function",
				Function: transport.ToolCallFunction{
					Name:      name,
					Arguments: string(input),
				},
			})
		default:
			scan.unrecognized = true
		}
	}
	return scan
}

// messagesUsage reads `usage` (v25 delta section 5). It returns nil, which is
// unavailable, when usage is absent or not usable.
func messagesUsage(raw json.RawMessage) *transport.Usage {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil || members == nil {
		return nil
	}
	input, ok := usageCount(members["input_tokens"], false)
	if !ok {
		return nil
	}
	output, ok := usageCount(members["output_tokens"], false)
	if !ok {
		return nil
	}
	created, ok := usageCount(members["cache_creation_input_tokens"], true)
	if !ok {
		return nil
	}
	read, ok := usageCount(members["cache_read_input_tokens"], true)
	if !ok {
		return nil
	}
	prompt, ok := addInt64(input, created)
	if !ok {
		return nil
	}
	if prompt, ok = addInt64(prompt, read); !ok {
		return nil
	}
	if _, ok = addInt64(prompt, output); !ok {
		return nil
	}
	if prompt > math.MaxInt || output > math.MaxInt {
		return nil
	}
	return &transport.Usage{
		Prompt:     int(prompt),
		Completion: int(output),
		CacheRead:  &read,
		CacheWrite: &created,
	}
}

// usageCount reads one usage member as a non-negative integer from its JSON
// text, never through float64. An absent or null member is zero when
// optional and unusable otherwise.
func usageCount(raw json.RawMessage, optional bool) (n int64, ok bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, optional
	}
	if string(raw) == "-0" {
		return 0, true
	}
	if !isPlainDigits(raw) {
		return 0, false
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	return n, err == nil
}

// addInt64 adds two non-negative counts; ok is false when the sum does not
// fit a signed 64-bit integer.
func addInt64(a, b int64) (int64, bool) {
	if a > math.MaxInt64-b {
		return 0, false
	}
	return a + b, true
}
