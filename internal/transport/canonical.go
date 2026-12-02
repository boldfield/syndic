package transport

import (
	"bytes"
	"encoding/json"
)

// CanonicalToolsJSON returns the canonical JSON encoding of tool definitions:
// a JSON array of the objects {"type": <Type>, "function": {"name": <Name>,
// "description": <Description>, "parameters": <Parameters>}}; encoded by
// encoding/json with object keys sorted bytewise at every level (its ordering
// for maps), no insignificant whitespace, HTML escaping off
// (SetEscapeHTML(false)) and no trailing newline. It is the form the
// definitions hash and the stored request record are computed over.
func CanonicalToolsJSON(tools []Tool) ([]byte, error) {
	arr := make([]map[string]interface{}, 0, len(tools))
	for _, t := range tools {
		arr = append(arr, map[string]interface{}{
			"type": t.Type,
			"function": map[string]interface{}{
				"name":        t.Function.Name,
				"description": t.Function.Description,
				"parameters":  t.Function.Parameters,
			},
		})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(arr); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
