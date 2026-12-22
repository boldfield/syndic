package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"

	"github.com/boldfield/syndic/internal/transport"
)

// The names of the two built-in tools a request carries when it offers MCP
// tools by index (v13 delta, section 4).
const (
	NameMCPDescribe = "mcp_describe"
	NameMCPCall     = "mcp_call"
)

// deferredCanonical is the two definitions of the v13 delta's section 4. They
// are not members of canonical, so DefinitionsHash does not cover them; they
// have the hash of their own below. It is never handed out.
var deferredCanonical = []transport.Tool{
	function("", NameMCPDescribe,
		"Return the definition of a tool that is available to you by index: its description and the JSON Schema of its arguments. `server` and `tool` name the tool as listed in the index. Nothing is sent to the server and nothing is staged. You need not call this before `mcp_call`, but the definition tells you what `arguments` the tool takes. If no such tool is available to this request, the call returns an error that says so.",
		schema(map[string]interface{}{
			"server": property("string", "Name of the MCP server, as listed in the index."),
			"tool":   property("string", "Name of the tool on that server, as listed in the index."),
		}, "server", "tool"),
	).tool,
	function("", NameMCPCall,
		"Call a tool that is available to you by index, exactly as if you had called the tool by name with these arguments: the same checks apply, the same limits count, and an effect tool is staged for review rather than run. `server` and `tool` name the tool as listed in the index. `arguments` is the JSON object of arguments the tool takes; omit it when the tool takes none. If the arguments are not valid for the tool, the error says what is wrong; call `mcp_describe` to read the tool's definition. If no such tool is available to this request, the call returns an error that says so.",
		schema(map[string]interface{}{
			"server":    property("string", "Name of the MCP server, as listed in the index."),
			"tool":      property("string", "Name of the tool on that server, as listed in the index."),
			"arguments": property("object", "The arguments of the tool, as a JSON object. Optional."),
		}, "server", "tool"),
	).tool,
}

// DeferredDefinitions returns copies of mcp_describe and mcp_call, in that
// order, for a request that carries the index.
func DeferredDefinitions() []transport.Tool {
	out := make([]transport.Tool, 0, len(deferredCanonical))
	for _, t := range deferredCanonical {
		out = append(out, cloneTool(t))
	}
	return out
}

var (
	deferredOnce  sync.Once
	deferredBytes []byte
	deferredHash  string
)

func initDeferred() {
	deferredOnce.Do(func() {
		b, err := transport.CanonicalToolsJSON(deferredCanonical)
		if err != nil {
			panic(fmt.Sprintf("tools: encode deferred definitions: %v", err))
		}
		sum := sha256.Sum256(b)
		deferredBytes = b
		deferredHash = hex.EncodeToString(sum[:])
	})
}

// DeferredCanonicalJSON returns the canonical encoding, as CanonicalJSON
// defines it, of mcp_describe and mcp_call: the bytes DeferredDefinitionsHash
// is computed over.
func DeferredCanonicalJSON() []byte {
	initDeferred()
	return append([]byte(nil), deferredBytes...)
}

// DeferredDefinitionsHash returns the lowercase hex SHA-256 of
// DeferredCanonicalJSON. It is separate from DefinitionsHash, which does not
// cover these two definitions.
func DeferredDefinitionsHash() string {
	initDeferred()
	return deferredHash
}
