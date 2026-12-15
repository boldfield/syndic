package openai

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/boldfield/syndic/internal/transport"
)

// Block types of the Messages dialect's native messages.
const (
	BlockText       = "text"
	BlockToolResult = "tool_result"
	BlockToolUse    = "tool_use"
)

// MessagesBlock is one content block of a native message (v25 delta section
// 3). Which fields are set depends on Type: text holds Text; tool_result holds
// ToolUseID and Content; tool_use holds ID, Name and Input, the call's stored
// arguments, written into the body as those bytes.
type MessagesBlock struct {
	Type      string
	Text      string
	ToolUseID string
	Content   string
	ID        string
	Name      string
	Input     string
}

// MessagesNativeMessage is one message of the request's messages array.
type MessagesNativeMessage struct {
	Role   string // "user" or "assistant"
	Blocks []MessagesBlock
}

// GroupMessages renders the engine's messages as the system text blocks and
// native messages of v25 delta section 3. It is a function of the array alone.
// Anything section 3 says cannot be rendered returns an error wrapping
// transport.ErrNotSent.
func GroupMessages(messages []transport.Message) (system []string, native []MessagesNativeMessage, err error) {
	i := 0
	for ; i < len(messages) && messages[i].Role == "system"; i++ {
		system = append(system, messages[i].Content)
	}
	rest := messages[i:]
	if len(rest) == 0 {
		return nil, nil, fmt.Errorf("%w: no message follows the system messages", transport.ErrNotSent)
	}
	if rest[0].Role != "user" {
		return nil, nil, fmt.Errorf("%w: first message after the system messages has role %q, not user", transport.ErrNotSent, rest[0].Role)
	}

	for i := 0; i < len(rest); {
		if rest[i].Role == "assistant" {
			msg := rest[i]
			i++
			if msg.Content == "" && len(msg.ToolCalls) == 0 {
				return nil, nil, fmt.Errorf("%w: assistant message with no content and no calls", transport.ErrNotSent)
			}
			var blocks []MessagesBlock
			if msg.Content != "" {
				blocks = append(blocks, MessagesBlock{Type: BlockText, Text: msg.Content})
			}
			for _, call := range msg.ToolCalls {
				if !isJSONObject(call.Function.Arguments) {
					return nil, nil, fmt.Errorf("%w: arguments of call %q are not a JSON object", transport.ErrNotSent, call.ID)
				}
				blocks = append(blocks, MessagesBlock{
					Type:  BlockToolUse,
					ID:    call.ID,
					Name:  call.Function.Name,
					Input: call.Function.Arguments,
				})
			}
			native = append(native, MessagesNativeMessage{Role: "assistant", Blocks: blocks})
			continue
		}

		var results, texts []MessagesBlock
		for ; i < len(rest) && rest[i].Role != "assistant"; i++ {
			msg := rest[i]
			switch msg.Role {
			case "user":
				if msg.Content == "" {
					return nil, nil, fmt.Errorf("%w: user message with empty content", transport.ErrNotSent)
				}
				texts = append(texts, MessagesBlock{Type: BlockText, Text: msg.Content})
			case "tool":
				if msg.ToolCallID == "" {
					return nil, nil, fmt.Errorf("%w: tool message with empty ToolCallID", transport.ErrNotSent)
				}
				results = append(results, MessagesBlock{Type: BlockToolResult, ToolUseID: msg.ToolCallID, Content: msg.Content})
			case "system":
				return nil, nil, fmt.Errorf("%w: system message after the leading run", transport.ErrNotSent)
			default:
				return nil, nil, fmt.Errorf("%w: invalid message role: %s", transport.ErrNotSent, msg.Role)
			}
		}
		native = append(native, MessagesNativeMessage{Role: "user", Blocks: append(results, texts...)})
	}
	return system, native, nil
}

// isJSONObject reports whether s is one JSON value and that value is an object.
func isJSONObject(s string) bool {
	b := bytes.TrimLeft([]byte(s), " \t\r\n")
	return len(b) > 0 && b[0] == '{' && json.Valid([]byte(s))
}
