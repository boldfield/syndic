package engine

import (
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
)

// MCP tools offered by index (v13 delta, sections 2 to 4). The deferred tools
// of a request are the MCP tools that are eligible for the turn, granted by
// the tool set of that request and of a server the preset defers. A request
// that carries tool definitions and whose set holds one carries the two
// built-in definitions and the index, in a user-role message of its own, and
// provider definitions for the tools that are not deferred.

// mcpDeferredEntries are the deferred tools of the request answered for caller
// under the tool set groups, in index order. e.mu is held.
func (e *Engine) mcpDeferredEntries(t *openTurn, groups []string, caller string) []mcp.Entry {
	var out []mcp.Entry
	for _, en := range e.mcpEntries(t, groups, caller) {
		if en.ByIndex {
			out = append(out, en)
		}
	}
	return out
}

// errMCPIndexLinesChanged refuses a request whose index would differ from the
// index earlier requests of the turn carried for the same tool set. That
// happens only when the scrub list gained a credential value that occurs in a
// description after the lines were first built: sending the earlier lines
// would send the value, and sending scrubbed lines would change them within
// the turn (v13 delta, section 3). Nothing is sent.
var errMCPIndexLinesChanged = errors.New("mcp index: a credential value the engine now holds occurs in the index's lines, which cannot change within the turn; the request is not sent")

// The tool sets a request is built under (v13 delta, section 2): the author's
// or integrator's tools and a reviewer's, proposer's or critic's
// reviewer_tools. They are distinct sets even when they grant the same tools.
const (
	mcpSetTools         = "tools"
	mcpSetReviewerTools = "reviewer_tools"
)

// mcpIndexLines are the index's lines for the deferred tools of the request
// answered for caller under groups, built from the turn's pins and scrubbed
// with every credential value the engine holds now. e.mu is held.
func (e *Engine) mcpIndexLines(t *openTurn, groups []string, caller string) ([]string, error) {
	entries := e.mcpDeferredEntries(t, groups, caller)
	if len(entries) == 0 {
		return nil, nil
	}
	deferred := make([]mcp.DeferredTool, 0, len(entries))
	for _, en := range entries {
		o := t.mcp.offered[mcp.Tool{Server: en.Server, Tool: en.Tool}]
		deferred = append(deferred, mcp.DeferredTool{Server: o.server, Tool: o.tool, Class: o.class, Definition: o.bytes})
	}
	return mcp.IndexLines(deferred, e.mcp.Scrub)
}

// mcpSetKey names the tool set of the request answered for caller under
// groups: the set's name and every tool it grants the request, direct or by
// index. e.mu is held.
func (e *Engine) mcpSetKey(t *openTurn, set string, groups []string, caller string) string {
	var key strings.Builder
	key.WriteString(set + "\x00")
	for _, en := range e.mcpEntries(t, groups, caller) {
		mark := "d"
		if en.ByIndex {
			mark = "i"
		}
		key.WriteString(en.Server + "\x00" + en.Tool + "\x00" + mark + "\x00")
	}
	return key.String()
}

// mcpSentIndexLines are mcpIndexLines for a request that is sent. They are the
// same bytes in every request of the turn for one tool set: the first request
// sent for a set records its lines, and lines that would differ from them are
// refused with errMCPIndexLinesChanged. Only a request of the same set is
// compared: another set's lines, built before the scrub list grew, fix nothing
// for it. e.mu is held.
func (e *Engine) mcpSentIndexLines(t *openTurn, set string, groups []string, caller string) ([]string, error) {
	lines, err := e.mcpIndexLines(t, groups, caller)
	if err != nil || lines == nil {
		return lines, err
	}
	key := e.mcpSetKey(t, set, groups, caller)
	if first, ok := t.mcp.indexLines[key]; ok {
		if !slices.Equal(first, lines) {
			return nil, errMCPIndexLinesChanged
		}
		return first, nil
	}
	if t.mcp.indexLines == nil {
		t.mcp.indexLines = map[string][]string{}
	}
	t.mcp.indexLines[key] = lines
	return lines, nil
}

// mcpDeferredDefs are the two built-in definitions, mcp_describe and mcp_call,
// when the request answered for caller under groups holds a deferred tool. e.mu
// is held.
func (e *Engine) mcpDeferredDefs(t *openTurn, groups []string, caller string) []transport.Tool {
	if len(e.mcpDeferredEntries(t, groups, caller)) == 0 {
		return nil
	}
	return tools.DeferredDefinitions()
}

// carriesMCPIndex reports whether a request with these definitions carries the
// index: it carries the two built-in tools exactly when it carries the index.
func carriesMCPIndex(defs []transport.Tool) bool {
	return slices.ContainsFunc(defs, func(d transport.Tool) bool { return d.Function.Name == tools.NameMCPCall })
}

// withMCPIndex returns msgs for a request that carries defs, with the index
// in a user-role message of its own, first among the engine-written user-role
// content: after any leading system messages. prior, when set, is the request
// msgs continues; its index, if it carried one, is replaced, so the lines are
// the same and the delimiter is this request's. A request whose defs do not
// carry the index carries none. set names the tool set groups grants; under
// the author's set the message placed is kept as t.authorIndex. e.mu is held.
func (e *Engine) withMCPIndex(t *openTurn, set string, groups []string, caller string, prior *transport.CompleteRequest, msgs []transport.Message, defs []transport.Tool) ([]transport.Message, error) {
	if prior != nil {
		msgs = dropMCPIndex(msgs, prior.Tools)
	}
	if set == mcpSetTools {
		t.authorIndex = nil
	}
	if !carriesMCPIndex(defs) {
		return msgs, nil
	}
	lines, err := e.mcpSentIndexLines(t, set, groups, caller)
	if err != nil {
		return nil, err
	}
	block, err := prompt.MCPIndex(lines, e.rand)
	if err != nil {
		return nil, err
	}
	if set == mcpSetTools {
		t.authorIndex = &block
	}
	return insertMCPIndex(msgs, block), nil
}

// speculativeMCPIndex is withMCPIndex for a request the engine renders only to
// price and never sends: its delimiter is a stand-in no line holds, so the
// engine's random source is not drawn from, and the lines it carries are not
// recorded as the set's.
func (e *Engine) speculativeMCPIndex(t *openTurn, groups []string, caller string, msgs []transport.Message, defs []transport.Tool) ([]transport.Message, error) {
	if !carriesMCPIndex(defs) {
		return msgs, nil
	}
	lines, err := e.mcpIndexLines(t, groups, caller)
	if err != nil {
		return nil, err
	}
	return insertIndexFrom(lines, standInReader(standInDelimiter(nil, lines...)), msgs)
}

// insertIndexFrom builds the index message of lines, drawing its delimiter
// from rnd, and places it in msgs.
func insertIndexFrom(lines []string, rnd io.Reader, msgs []transport.Message) ([]transport.Message, error) {
	block, err := prompt.MCPIndex(lines, rnd)
	if err != nil {
		return nil, err
	}
	return insertMCPIndex(msgs, block), nil
}

// insertMCPIndex places the index message after the leading system messages.
func insertMCPIndex(msgs []transport.Message, block transport.Message) []transport.Message {
	at := 0
	for at < len(msgs) && msgs[at].Role == "system" {
		at++
	}
	out := make([]transport.Message, 0, len(msgs)+1)
	out = append(out, msgs[:at]...)
	out = append(out, block)
	return append(out, msgs[at:]...)
}

// dropMCPIndex returns msgs without the index, when the request they belong to
// carried it, which its definitions tell. The index is the first message after
// the leading system messages.
func dropMCPIndex(msgs []transport.Message, defs []transport.Tool) []transport.Message {
	if !carriesMCPIndex(defs) {
		return msgs
	}
	at := 0
	for at < len(msgs) && msgs[at].Role == "system" {
		at++
	}
	if at >= len(msgs) {
		return msgs
	}
	out := make([]transport.Message, 0, len(msgs)-1)
	out = append(out, msgs[:at]...)
	return append(out, msgs[at+1:]...)
}

// mcpProjectionIndex is the index message and the two built-in definitions a
// request under the tool set of preset p is projected to carry, before the
// turn's listing exists: a line for every roster-allowed deferred tool of the
// set that the pin file holds, an upper bound on what dispatch renders
// (v13 delta, section 3, "Projection"). The delimiter is a stand-in of the
// length of a drawn one that no line holds. A set with no such tool gets none.
func (e *Engine) mcpProjectionIndex(p config.Preset, set []string, snap *mcp.Snapshot) (*transport.Message, []transport.Tool, error) {
	if e.roster == nil || snap == nil {
		return nil, nil, nil
	}
	deferred, _ := e.roster.MCPToolsSplit(p, set)
	var list []mcp.DeferredTool
	for _, r := range deferred {
		def, _, ok := snap.Lookup(r.Server, r.Tool)
		if !ok {
			continue
		}
		list = append(list, mcp.DeferredTool{Server: r.Server, Tool: r.Tool, Class: r.Class, Definition: def})
	}
	if len(list) == 0 {
		return nil, nil, nil
	}
	lines, err := mcp.IndexLines(list, e.mcp.Scrub)
	if err != nil {
		return nil, nil, err
	}
	block, err := prompt.MCPIndex(lines, standInReader(standInDelimiter(nil, lines...)))
	if err != nil {
		return nil, nil, err
	}
	return &block, tools.DeferredDefinitions(), nil
}
