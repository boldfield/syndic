package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/workspace"
)

// Calls by index (v13 delta, section 4): the shared front half of
// mcp_describe and mcp_call. A call is read in two stages. The envelope is
// read here, on a raw path of its own, before the call is counted; resolving
// is against the deferred tools of the request being answered.

// mcpNotOfferedText is the fixed text of the tool error a call that resolves
// to no tool gets: the same bytes whatever the reason (v13 delta, section 4,
// "Resolving").
const mcpNotOfferedText = "not offered: no such tool is available to this request by index"

// byIndexEnvelope is a call of mcp_describe or mcp_call whose envelope is
// valid: the named server and tool and, for mcp_call, the bytes of arguments
// as received.
type byIndexEnvelope struct {
	server, tool string
	// arguments are the bytes of the arguments member as received; hasArgs
	// says the member was present.
	arguments json.RawMessage
	hasArgs   bool
}

// isByIndexTool reports whether name is one of the two built-in tools of the
// index.
func isByIndexTool(name string) bool {
	return name == tools.NameMCPDescribe || name == tools.NameMCPCall
}

// readByIndexEnvelope reads the arguments of a call of the built-in tool name
// (v13 delta, section 4, "The envelope"): one JSON object with nothing after
// it, no member name twice in it, exactly the stated members with the stated
// types. The value of arguments is only required to be well-formed JSON; it
// is not looked into and its bytes are kept as received.
func readByIndexEnvelope(name, raw string) (byIndexEnvelope, error) {
	var env byIndexEnvelope
	dec := json.NewDecoder(strings.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return env, fmt.Errorf("the arguments are not a JSON object: %v", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return env, errors.New("the arguments are not a JSON object")
	}
	seen := map[string]bool{}
	members := map[string]json.RawMessage{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return env, fmt.Errorf("the arguments are not a JSON object: %v", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return env, errors.New("the arguments are not a JSON object")
		}
		if seen[key] {
			return env, fmt.Errorf("the member %q occurs more than once", key)
		}
		seen[key] = true
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return env, fmt.Errorf("the member %q is not well-formed JSON: %v", key, err)
		}
		members[key] = bytes.TrimSpace(value)
	}
	if _, err := dec.Token(); err != nil {
		return env, fmt.Errorf("the arguments are not a JSON object: %v", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return env, errors.New("the arguments have content after the JSON object")
	}
	allowed := map[string]bool{"server": true, "tool": true}
	if name == tools.NameMCPCall {
		allowed["arguments"] = true
	}
	for key := range members {
		if !allowed[key] {
			return env, fmt.Errorf("unknown member %q", key)
		}
	}
	for _, key := range []string{"server", "tool"} {
		v, ok := members[key]
		if !ok {
			return env, fmt.Errorf("the member %q is missing", key)
		}
		if len(v) == 0 || v[0] != '"' {
			return env, fmt.Errorf("the member %q is not a string", key)
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return env, fmt.Errorf("the member %q is not a string", key)
		}
		if key == "server" {
			env.server = s
		} else {
			env.tool = s
		}
	}
	if v, ok := members["arguments"]; ok {
		env.arguments, env.hasArgs = v, true
	}
	return env, nil
}

// mcpResolveByIndex looks server and tool up among the deferred tools of the
// request answered for caller under groups. It reports false for every reason
// there is no such tool: the server or tool does not exist, is not granted to
// the set, is granted to another set, is not deferred or is not eligible for
// the turn. e.mu is not held.
func (e *Engine) mcpResolveByIndex(t *openTurn, groups []string, caller, server, tool string) (mcp.Entry, mcpOffered, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, en := range e.mcpDeferredEntries(t, groups, caller) {
		if en.Server != server || en.Tool != tool || t.mcp == nil {
			continue
		}
		if o, ok := t.mcp.offered[mcp.Tool{Server: en.Server, Tool: en.Tool}]; ok && len(o.bytes) > 0 {
			return en, o, true
		}
	}
	return mcp.Entry{}, mcpOffered{}, false
}

// mcpByIndexEffect is the effect of mcp_describe and mcp_call for the request
// answered under groups. The envelope was read before the call was counted;
// here the call is resolved. An unresolved call is the tool error
// mcp_not_offered with fixed text and takes one of the role's tool calls.
// mcp_describe is answered from the pin. A resolved mcp_call of a read tool is
// the call of that tool with the inner arguments, through the same path a
// direct call takes (v13 delta, section 4). A resolved
// mcp_call of an effect tool is staged by the author through mcpStageEffect,
// as a direct call is; any other caller gets mcp_not_offered.
func (e *Engine) mcpByIndexEffect(fs *workspace.Confined, t *openTurn, caller string, groups []string, attemptID string, hook func(turnID, attemptID, name string)) toolEffect {
	return func(call journal.ToolCall, lim tools.CallLimit, args json.RawMessage, recheck func() error) (tools.Result, error) {
		if hook != nil {
			hook(t.id, attemptID, call.Name)
			if err := recheck(); err != nil {
				return tools.Result{}, err
			}
		}
		env, err := readByIndexEnvelope(call.Name, string(args))
		if err != nil {
			// The step's check read the same bytes; this is not reached.
			return e.mcpToolError(call, lim, tools.ErrCodeBadArguments, "invalid arguments: %v", err)
		}
		en, offered, ok := e.mcpResolveByIndex(t, groups, caller, env.server, env.tool)
		if !ok {
			return e.mcpNotOfferedResult(call, lim)
		}
		if call.Name == tools.NameMCPDescribe {
			return e.mcpDescribeResult(call, lim, offered)
		}
		if offered.class != config.MCPClassRead {
			// An effect is staged through the path a direct call takes. Only
			// the author stages; for any other caller the tool does not
			// resolve to anything it may call.
			if caller != t.author {
				return e.mcpNotOfferedResult(call, lim)
			}
			return e.mcpStageEffect(t, caller, attemptID, en, nil, true)(call, lim, env.arguments, recheck)
		}
		// The call of the tool: the hook ran above, and the inner arguments
		// are the bytes received, absent when the member was.
		return e.mcpCallEffect(fs, t, caller, attemptID, en, nil, true)(call, lim, env.arguments, recheck)
	}
}

// mcpSchemaHint is the one engine-written sentence a schema refusal of a call
// by index carries after the direct call's diagnostic (v13 delta, section 4).
const mcpSchemaHint = " The tool mcp_describe returns the definition of the tool."

// resolveByIndexRecords reads the calls of a step that are resolved calls by
// index, before anything is journaled: a function call of mcp_call that the
// role is granted, whose envelope is valid and whose tool resolves. It returns
// the resolved record of each by the call's position in the step. A call that
// resolves to nothing, or is refused at the envelope, has none (v13 delta,
// section 5).
func resolveByIndexRecords(calls []transport.ToolCall, granted map[string]transport.Tool, resolve func(server, tool string) bool) map[int]journal.ResolvedCallInput {
	var out map[int]journal.ResolvedCallInput
	if resolve == nil {
		return nil
	}
	for i, c := range calls {
		if c.Type != toolCallType || c.Function.Name != tools.NameMCPCall {
			continue
		}
		if _, ok := granted[c.Function.Name]; !ok {
			continue
		}
		env, err := readByIndexEnvelope(c.Function.Name, c.Function.Arguments)
		if err != nil || !resolve(env.server, env.tool) {
			continue
		}
		rec := journal.ResolvedCallInput{Server: env.server, Tool: env.tool, Args: []byte("{}")}
		if env.hasArgs {
			rec.Args = append([]byte(nil), env.arguments...)
		}
		if canon, err := mcpCanonicalArguments(env.arguments); err == nil {
			rec.Canonical = canon
		}
		if out == nil {
			out = map[int]journal.ResolvedCallInput{}
		}
		out[i] = rec
	}
	return out
}

// mcpResolves reports whether server and tool resolve among the deferred
// tools of the request answered for caller under groups.
func (e *Engine) mcpResolves(t *openTurn, groups []string, caller string) func(server, tool string) bool {
	return func(server, tool string) bool {
		_, _, ok := e.mcpResolveByIndex(t, groups, caller, server, tool)
		return ok
	}
}

// byIndexView returns calls as the readers of the journal see them: a call
// that resolved by index is the call of its tool, under the name a direct call
// of it has and with its inner arguments as received. Any other call is as
// recorded. The slice returned is a copy when anything changed.
func byIndexView(tx *journal.Tx, calls []journal.ToolCall) ([]journal.ToolCall, error) {
	var out []journal.ToolCall
	names := map[string]map[mcp.Tool]string{}
	for i, c := range calls {
		if c.Name != tools.NameMCPCall {
			continue
		}
		r, ok, err := tx.ResolvedCall(c.ID)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		key := c.TurnID + "\x00" + c.Participant
		byTool, seen := names[key]
		if !seen {
			byTool = map[mcp.Tool]string{}
			provided, err := tx.MCPProviderNames(c.TurnID, c.Participant)
			if err != nil {
				return nil, err
			}
			for _, p := range provided {
				byTool[mcp.Tool{Server: p.Server, Tool: p.Tool}] = p.ProviderName
			}
			names[key] = byTool
		}
		if out == nil {
			out = append([]journal.ToolCall(nil), calls...)
		}
		name, ok := byTool[mcp.Tool{Server: r.Server, Tool: r.Tool}]
		if !ok {
			name = r.Server + "/" + r.Tool
		}
		out[i].Name, out[i].ArgsSHA256 = name, r.ArgsSHA256
	}
	if out == nil {
		return calls, nil
	}
	return out, nil
}

// mcpDescribeResult returns the pinned definition of a resolved tool as a tool
// result (v13 delta, section 4, "mcp_describe"). It is answered from the pin:
// no server is contacted, no referee is asked and nothing is staged. The
// bytes are scrubbed as any tool result is and are subject to
// tools.max_result_bytes under v5's rule.
func (e *Engine) mcpDescribeResult(call journal.ToolCall, lim tools.CallLimit, offered mcpOffered) (tools.Result, error) {
	content := e.mcpScrub(append([]byte(nil), offered.bytes...))
	res, status := tools.FitStatus(lim, tools.Result{Content: content}, journal.ToolCallExecuted, "")
	if err := e.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordToolResultWith(call.ID, status, res.Content, res.ErrorCode, lim.Members())
		return err
	}); err != nil {
		return tools.Result{}, fmt.Errorf("journal result of call %s: %w", call.ID, err)
	}
	return res, nil
}

// mcpNotOfferedResult records the fixed answer to a call that resolves to no
// tool. Its bytes are the same whatever the configured limit is: an engine
// answer is delivered above the result limit and is neither fitted nor
// scrubbed (v18 delta, section 2).
func (e *Engine) mcpNotOfferedResult(call journal.ToolCall, lim tools.CallLimit) (tools.Result, error) {
	res := tools.Result{Content: []byte(mcpNotOfferedText), ErrorCode: mcpErrNotOffered}
	if err := e.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordToolResultWith(call.ID, journal.ToolCallError, res.Content, res.ErrorCode, lim.Members())
		return err
	}); err != nil {
		return tools.Result{}, fmt.Errorf("journal result of call %s: %w", call.ID, err)
	}
	return res, nil
}
