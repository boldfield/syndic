package openai

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

// buildMessagesRequestBody builds the body of the Messages dialect's request
// (v25 delta section 3): exactly model, max_tokens, stream, system, messages
// and tools, in that order. It is written by hand because a call's arguments
// go into the body as their stored bytes, and encoding/json compacts and
// HTML-escapes a json.RawMessage it is asked to write.
//
// promptCache is the profile's effective prompt_cache; the markers of section
// 3 are added as the body is written, so no other block's bytes depend on them.
func buildMessagesRequestBody(req transport.CompleteRequest, promptCache string) ([]byte, error) {
	return buildMessagesRequestBodyWithChoice(req, promptCache, "")
}

// buildMessagesRequestBodyWithChoice is buildMessagesRequestBody for the
// probe's tool-call step, the one place a tool_choice is sent (v25 delta
// section 3). toolChoice is the member's JSON value, written after tools;
// empty writes none.
func buildMessagesRequestBodyWithChoice(req transport.CompleteRequest, promptCache, toolChoice string) ([]byte, error) {
	marker := cacheControlMember(promptCache)
	if req.MaxOutputTokens < 1 {
		return nil, fmt.Errorf("%w: max_tokens %d is below the minimum of 1", transport.ErrNotSent, req.MaxOutputTokens)
	}
	system, native, err := GroupMessages(req.Messages)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	buf.WriteString(`{"model":`)
	if err := writeJSONValue(&buf, req.Model); err != nil {
		return nil, err
	}
	fmt.Fprintf(&buf, `,"max_tokens":%d,"stream":false`, req.MaxOutputTokens)

	if len(system) > 0 {
		buf.WriteString(`,"system":[`)
		for i, text := range system {
			if i > 0 {
				buf.WriteByte(',')
			}
			staticMarker := ""
			if i == len(system)-1 {
				staticMarker = marker
			}
			if err := writeMessagesBlock(&buf, MessagesBlock{Type: BlockText, Text: text}, staticMarker); err != nil {
				return nil, err
			}
		}
		buf.WriteByte(']')
	}

	buf.WriteString(`,"messages":[`)
	for i, msg := range native {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString(`{"role":"` + msg.Role + `","content":[`)
		for j, block := range msg.Blocks {
			if j > 0 {
				buf.WriteByte(',')
			}
			tailMarker := ""
			if len(req.Tools) > 0 && i == len(native)-1 && j == len(msg.Blocks)-1 {
				tailMarker = marker
			}
			if err := writeMessagesBlock(&buf, block, tailMarker); err != nil {
				return nil, err
			}
		}
		buf.WriteString(`]}`)
	}
	buf.WriteByte(']')

	if len(req.Tools) > 0 {
		buf.WriteString(`,"tools":[`)
		for i, tool := range req.Tools {
			if i > 0 {
				buf.WriteByte(',')
			}
			schema := tool.Function.Parameters
			if schema == nil {
				schema = map[string]interface{}{}
			}
			buf.WriteString(`{"name":`)
			if err := writeJSONValue(&buf, tool.Function.Name); err != nil {
				return nil, err
			}
			buf.WriteString(`,"description":`)
			if err := writeJSONValue(&buf, tool.Function.Description); err != nil {
				return nil, err
			}
			buf.WriteString(`,"input_schema":`)
			if err := writeJSONValue(&buf, schema); err != nil {
				return nil, err
			}
			if len(system) == 0 && i == len(req.Tools)-1 {
				buf.WriteString(marker)
			}
			buf.WriteByte('}')
		}
		buf.WriteByte(']')
		if toolChoice != "" {
			buf.WriteString(`,"tool_choice":` + toolChoice)
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// writeMessagesBlock writes one block. A tool_use block's input is written as
// the stored bytes. cacheControl, when not empty, is the block's cache_control
// member, written last.
func writeMessagesBlock(buf *bytes.Buffer, b MessagesBlock, cacheControl string) error {
	var err error
	field := func(prefix string, v string) {
		if err != nil {
			return
		}
		buf.WriteString(prefix)
		err = writeJSONValue(buf, v)
	}
	switch b.Type {
	case BlockText:
		buf.WriteString(`{"type":"text"`)
		field(`,"text":`, b.Text)
	case BlockToolResult:
		buf.WriteString(`{"type":"tool_result"`)
		field(`,"tool_use_id":`, b.ToolUseID)
		field(`,"content":`, b.Content)
	case BlockToolUse:
		buf.WriteString(`{"type":"tool_use"`)
		field(`,"id":`, b.ID)
		field(`,"name":`, b.Name)
		buf.WriteString(`,"input":`)
		buf.WriteString(b.Input)
	default:
		return fmt.Errorf("%w: unknown block type %q", transport.ErrNotSent, b.Type)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", transport.ErrNotSent, err)
	}
	buf.WriteString(cacheControl)
	buf.WriteByte('}')
	return nil
}

// cacheControlMember is the member, with its leading comma, that marks a
// block under the given prompt_cache (v25 delta section 3, "Markers"): empty
// under "off" and when there is no setting.
func cacheControlMember(promptCache string) string {
	switch promptCache {
	case config.PromptCache5m:
		return `,"cache_control":{"type":"ephemeral"}`
	case config.PromptCache1h:
		return `,"cache_control":{"type":"ephemeral","ttl":"1h"}`
	}
	return ""
}

func writeJSONValue(buf *bytes.Buffer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("%w: %w", transport.ErrNotSent, err)
	}
	buf.Write(b)
	return nil
}
