// Package messagesenc writes the two parts of an anthropic_messages_v1
// request that prompt-byte counting measures (v25 delta, section 8): a
// tool_use block and the tools array. The adapter sends these bytes and
// admission counts their length, so both call the one writer.
package messagesenc

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/boldfield/syndic/internal/transport"
)

// WriteJSONValue writes v as encoding/json encodes it.
func WriteJSONValue(buf *bytes.Buffer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("%w: %w", transport.ErrNotSent, err)
	}
	buf.Write(b)
	return nil
}

// WriteToolUse writes one tool_use block. input is the call's stored
// arguments, written as those bytes. cacheControl, when not empty, is the
// block's cache_control member, written last.
func WriteToolUse(buf *bytes.Buffer, id, name, input, cacheControl string) error {
	buf.WriteString(`{"type":"tool_use","id":`)
	if err := WriteJSONValue(buf, id); err != nil {
		return err
	}
	buf.WriteString(`,"name":`)
	if err := WriteJSONValue(buf, name); err != nil {
		return err
	}
	buf.WriteString(`,"input":`)
	buf.WriteString(input)
	buf.WriteString(cacheControl)
	buf.WriteByte('}')
	return nil
}

// WriteTools writes the tools array, each entry {name, description,
// input_schema}. With markLast the last definition ends with marker.
func WriteTools(buf *bytes.Buffer, tools []transport.Tool, markLast bool, marker string) error {
	buf.WriteByte('[')
	for i, tool := range tools {
		if i > 0 {
			buf.WriteByte(',')
		}
		schema := tool.Function.Parameters
		if schema == nil {
			schema = map[string]interface{}{}
		}
		buf.WriteString(`{"name":`)
		if err := WriteJSONValue(buf, tool.Function.Name); err != nil {
			return err
		}
		buf.WriteString(`,"description":`)
		if err := WriteJSONValue(buf, tool.Function.Description); err != nil {
			return err
		}
		buf.WriteString(`,"input_schema":`)
		if err := WriteJSONValue(buf, schema); err != nil {
			return err
		}
		if markLast && i == len(tools)-1 {
			buf.WriteString(marker)
		}
		buf.WriteByte('}')
	}
	buf.WriteByte(']')
	return nil
}
