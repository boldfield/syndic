package transport

import (
	"bytes"
	"encoding/json"
)

// CanonicalToolsJSON renders tool definitions in the engine's canonical
// encoding: a JSON array of the definitions in the order given, each rendered
// as the object {"type": <Type>, "function": {"name": <Name>, "description":
// <Description>, "parameters": <Parameters>}}; encoded by encoding/json with
// object keys sorted bytewise at every level (its ordering for maps), no
// insignificant whitespace, HTML escaping off (SetEscapeHTML(false), so "<",
// ">" and "&" are written as themselves) and no trailing newline.
//
// It is the one form the engine hashes tool definitions in: the tools
// package's definitions hash and the journal's record of a request's
// definitions are both computed over it.
func CanonicalToolsJSON(defs []Tool) ([]byte, error) {
	arr := make([]map[string]interface{}, 0, len(defs))
	for _, d := range defs {
		arr = append(arr, map[string]interface{}{
			"type": d.Type,
			"function": map[string]interface{}{
				"name":        d.Function.Name,
				"description": d.Function.Description,
				"parameters":  d.Function.Parameters,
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
