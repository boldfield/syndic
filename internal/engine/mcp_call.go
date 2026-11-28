package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/jcs"
	"github.com/boldfield/syndic/internal/tools"
)

// A participant's call to a read tool (v9 delta, section 4, steps 1 and 4,
// "Result" and "Repeatability"). The deterministic checks run first, and the
// first refusal ends the call with a tool error naming the rule; the attempt
// continues. The call is then journaled with its server identity, pin and
// revision, sent once, and its reply rendered, scrubbed and bounded. The
// pre-send checks and the referee are other tasks': until they merge, the
// call path is reachable only through MCPOptions.Preflight, which tests set.

// Tool error codes of an MCP call, each naming the rule that ended it.
const (
	mcpErrNotOffered       = "mcp_not_offered"
	mcpErrArgsMalformed    = "mcp_arguments_malformed"
	mcpErrArgsTooLarge     = "mcp_arguments_too_large"
	mcpErrArgsInvalid      = "mcp_arguments_invalid"
	mcpErrValidationBound  = "mcp_validation_bound"
	mcpErrCallLimit        = "mcp_call_limit"
	mcpErrRefereeMissing   = "mcp_referee_unavailable"
	mcpErrPreflight        = "mcp_refused"
	mcpErrNoTransport      = "mcp_no_transport"
	mcpErrNoIdentity       = "mcp_no_server_identity"
	mcpErrNotSent          = "mcp_not_sent"
	mcpErrResultTooLarge   = "mcp_result_too_large"
	mcpErrServerError      = "mcp_server_error"
	mcpErrInputRequired    = "mcp_input_required"
	mcpErrTaskDeferred     = "mcp_task_deferred"
	mcpErrMalformedReply   = "mcp_malformed_reply"
	mcpErrProtocol         = "mcp_protocol_error"
	mcpErrTransport        = "mcp_transport_error"
	mcpErrTimeout          = "mcp_timeout"
	mcpErrCancelled        = "mcp_cancelled"
	mcpAbandonedNoSend     = "not_sent"
	mcpDefaultMaxCalls     = 20
	mcpDefaultMaxRevCalls  = 10
	mcpDefaultMaxArgsBytes = 16384
)

// MCPCallRequest is one call handed to the engine's MCP seam.
type MCPCallRequest struct {
	Server string
	Config config.MCPServer
	Tool   string
	// Args are the canonical arguments.
	Args json.RawMessage
	// Revision is the protocol revision the turn offered the tool under.
	Revision string
	// Identity is the server_identity of the listing.
	Identity string
	TurnID   string
	// Participant is the caller.
	Participant string
	// Owner names who owns any session or instance the call runs in: under
	// the legacy revision a remote session belongs to one participant for one
	// turn, and a local one to the same unless the server's instance is
	// "run", when it is shared and Owner is "run". It is never shared by two
	// participants otherwise.
	Owner string
}

// mcpSessionOwner is the owner of the session or instance a call of caller
// runs in.
func mcpSessionOwner(cfg config.MCPServer, turnID, caller string) string {
	if cfg.Transport == config.MCPTransportStdio && cfg.Instance == config.MCPInstanceRun {
		return "run"
	}
	return "turn:" + turnID + "/" + caller
}

// mcpRawArgs names the MCP tools the caller holds in the turn, whose
// arguments their effect validates.
func (e *Engine) mcpRawArgs(t *openTurn, caller string) map[string]bool {
	var out map[string]bool
	for _, grants := range [][]string{t.eff.Preset.Tools, t.eff.Preset.ReviewerTools} {
		for _, en := range e.mcpEntries(t, grants, caller) {
			if out == nil {
				out = map[string]bool{}
			}
			out[en.Name] = true
		}
	}
	return out
}

// mcpCallLimit is the bound on caller's MCP calls: mcp.max_calls for the
// author per turn, mcp.max_reviewer_calls for another participant per round.
// e.mu is held.
func (e *Engine) mcpCallLimit(t *openTurn, caller string) int {
	limit, set := mcpDefaultMaxCalls, e.roster != nil && e.roster.MCP != nil
	if caller != t.author {
		limit = mcpDefaultMaxRevCalls
		if set && e.roster.MCP.MaxReviewerCalls != nil {
			limit = *e.roster.MCP.MaxReviewerCalls
		}
	} else if set && e.roster.MCP.MaxCalls != nil {
		limit = *e.roster.MCP.MaxCalls
	}
	return limit
}

// mcpMaxArgumentBytes is mcp.max_argument_bytes.
func (e *Engine) mcpMaxArgumentBytes() int {
	if e.roster != nil && e.roster.MCP != nil && e.roster.MCP.MaxArgumentBytes != nil {
		return *e.roster.MCP.MaxArgumentBytes
	}
	return mcpDefaultMaxArgsBytes
}

// mcpCanonicalArguments returns the canonical form of a call's arguments: a
// JSON object with no duplicate member name, written by RFC 8785. Empty
// arguments are the empty object.
func mcpCanonicalArguments(raw json.RawMessage) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return []byte("{}"), nil
	}
	canon, err := jcs.Canonicalize(raw)
	if err != nil {
		return nil, err
	}
	if len(canon) == 0 || canon[0] != '{' {
		return nil, errors.New("arguments must be a JSON object")
	}
	return canon, nil
}

// mcpCallEffect is the effect of a call to the MCP tool en by caller. It
// journals its own outcomes against the accepted call, as the other tools do.
func (e *Engine) mcpCallEffect(t *openTurn, caller, attemptID string, en mcp.Entry, hook func(turnID, attemptID, name string)) toolEffect {
	return func(call journal.ToolCall, args json.RawMessage, recheck func() error) (tools.Result, error) {
		if hook != nil {
			hook(t.id, attemptID, call.Name)
			if err := recheck(); err != nil {
				return tools.Result{}, err
			}
		}
		toolError := func(code, format string, a ...any) (tools.Result, error) {
			msg := []byte(fmt.Sprintf(format, a...))
			msg = e.mcpScrub(msg)
			err := e.store.Tx(func(tx *journal.Tx) error {
				_, err := tx.RecordToolResult(call.ID, journal.ToolCallError, msg, code)
				return err
			})
			if err != nil {
				return tools.Result{}, fmt.Errorf("journal result of call %s: %w", call.ID, err)
			}
			return tools.Result{Content: msg, ErrorCode: code}, nil
		}

		// Step 1: the deterministic checks.
		e.mu.Lock()
		offered, ok := mcpOffered{}, false
		if t.mcp != nil {
			offered, ok = t.mcp.offered[mcp.Tool{Server: en.Server, Tool: en.Tool}]
		}
		var cfg config.MCPServer
		if e.roster != nil && e.roster.MCP != nil {
			cfg = e.roster.MCP.Servers[en.Server]
		}
		maxArgs := e.mcpMaxArgumentBytes()
		e.mu.Unlock()
		if !ok {
			return toolError(mcpErrNotOffered, "tool %s/%s is not offered to you in this turn", en.Server, en.Tool)
		}
		canon, err := mcpCanonicalArguments(args)
		if err != nil {
			return toolError(mcpErrArgsMalformed, "arguments have no canonical form: %v", err)
		}
		if len(canon) > maxArgs {
			return toolError(mcpErrArgsTooLarge, "arguments are %d bytes in canonical form; at most %d (mcp.max_argument_bytes)", len(canon), maxArgs)
		}
		if err := validateMCPArguments(offered.bytes, canon); err != nil {
			if errors.Is(err, errMCPValidationBound) {
				return toolError(mcpErrValidationBound, "arguments exhaust the bound on validation (depth %d, steps %d)", mcpValidationMaxDepth, mcpValidationMaxSteps)
			}
			return toolError(mcpErrArgsInvalid, "arguments are invalid against the tool's input schema: %v", err)
		}
		e.mu.Lock()
		if t.mcpCalls == nil {
			t.mcpCalls = map[string]int{}
		}
		limit := e.mcpCallLimit(t, caller)
		over := t.mcpCalls[caller] >= limit
		if !over {
			t.mcpCalls[caller]++
		}
		e.mu.Unlock()
		if over {
			return toolError(mcpErrCallLimit, "no more than %d MCP calls are allowed for you (mcp.max_calls)", limit)
		}

		// Steps 2 and 3 belong to other tasks; their seam is Preflight.
		if e.mcp.Preflight == nil {
			return toolError(mcpErrRefereeMissing, "MCP tool calls are not available: no referee decides them")
		}
		if e.mcp.Call == nil {
			return toolError(mcpErrNoTransport, "no transport to server %q", en.Server)
		}
		if offered.identity == "" {
			return toolError(mcpErrNoIdentity, "server %q has no identity for this turn", en.Server)
		}
		req := MCPCallRequest{
			Server: en.Server, Config: cfg, Tool: en.Tool, Args: canon,
			Revision: offered.revision, Identity: offered.identity,
			TurnID: t.id, Participant: caller,
			Owner: mcpSessionOwner(cfg, t.id, caller),
		}
		ctx, cancel := e.turnContext(t)
		defer cancel()
		if err := e.mcp.Preflight(ctx, req); err != nil {
			return toolError(mcpErrPreflight, "the call was refused: %v", err)
		}

		// Step 4: the re-check, then the journal, then the send.
		if err := recheck(); err != nil {
			return tools.Result{}, err
		}
		var rec journal.MCPCall
		err = e.store.Tx(func(tx *journal.Tx) error {
			var err error
			rec, err = tx.RecordMCPCall(journal.MCPCallInput{
				AttemptID: attemptID, Server: en.Server, Tool: en.Tool, Args: canon,
				RefereeAllowed: true, ServerIdentity: offered.identity,
				PinSHA256: offered.pin, Revision: offered.revision,
			})
			return err
		})
		if err != nil {
			return tools.Result{}, fmt.Errorf("journal mcp call: %w", err)
		}
		timeout := time.Duration(config.DefaultMCPTimeoutS) * time.Second
		if cfg.TimeoutS != nil {
			timeout = time.Duration(*cfg.TimeoutS) * time.Second
		}
		sctx, scancel := context.WithTimeout(ctx, timeout)
		defer scancel()
		reply := e.mcp.Call(sctx, req)
		timedOut := errors.Is(sctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil
		return e.mcpFinish(call, rec.ID, reply, timedOut)
	}
}

// mcpScrub removes every credential value the engine holds from b.
func (e *Engine) mcpScrub(b []byte) []byte {
	if e.mcp.Scrub == nil {
		return b
	}
	out, _ := e.mcp.Scrub.ScrubBytes(b)
	return out
}

// mcpFinish journals how a sent call ended, both as the MCP call's outcome and
// as the tool call's result, and returns what the model receives. Nothing
// here sends anything.
func (e *Engine) mcpFinish(call journal.ToolCall, mcpCallID string, reply mcp.CallReply, timedOut bool) (tools.Result, error) {
	limit := e.maxResultBytes()
	if limit <= 0 {
		limit = tools.DefaultMaxResultBytes
	}
	var (
		state   = journal.MCPStateError
		code    string
		content []byte
		cause   string
	)
	switch reply.Kind {
	case mcp.CallResult:
		content = []byte(reply.Rendered.Text)
	case mcp.CallServerError:
		code, content = mcpErrServerError, []byte(reply.Rendered.Text)
	case mcp.CallInputRequired:
		code, content = mcpErrInputRequired, []byte("the server asked for input; none can be supplied and the call is over")
	case mcp.CallTask:
		code, content = mcpErrTaskDeferred, []byte("the server deferred its result to a task; nothing polls it and the call is over")
	case mcp.CallMalformed:
		code, content = mcpErrMalformedReply, []byte(fmt.Sprintf("the reply was malformed: %v", reply.Err))
	case mcp.CallProtocolError:
		msg := ""
		if reply.Error != nil {
			msg = fmt.Sprintf("%d %s", reply.Error.Code, reply.Error.Message)
		}
		code, content = mcpErrProtocol, []byte("the server answered with an error: "+msg)
	case mcp.CallTransport:
		code, content = mcpErrTransport, []byte(fmt.Sprintf("the call failed in transport and was not sent again: %v", reply.Err))
	case mcp.CallCancelled:
		if timedOut || errors.Is(reply.Err, context.DeadlineExceeded) {
			code, content = mcpErrTimeout, []byte("the call timed out and was not sent again")
		} else {
			code, content = mcpErrCancelled, []byte("the call was cancelled")
		}
	default: // mcp.CallNotSent, or a kind the seam should not return
		code, content, state, cause = mcpErrNotSent, []byte(fmt.Sprintf("the call was not sent: %v", reply.Err)), journal.MCPStateAbandoned, mcpAbandonedNoSend
	}
	content = e.mcpScrub(content)
	if len(content) > limit {
		code = mcpErrResultTooLarge
		content = []byte(fmt.Sprintf("the result is %d bytes; at most %d (tools.max_result_bytes) and it is not truncated", len(content), limit))
	}
	if code == "" {
		state = journal.MCPStateResult
	}
	status := journal.ToolCallExecuted
	if code != "" {
		status = journal.ToolCallError
	}
	err := e.store.Tx(func(tx *journal.Tx) error {
		var body []byte
		if state != journal.MCPStateAbandoned {
			body = content
		}
		if _, err := tx.RecordMCPOutcome(mcpCallID, state, body, cause); err != nil {
			return err
		}
		_, err := tx.RecordToolResult(call.ID, status, content, code)
		return err
	})
	if err != nil {
		return tools.Result{}, fmt.Errorf("journal outcome of mcp call %s: %w", mcpCallID, err)
	}
	return tools.Result{Content: content, ErrorCode: code}, nil
}
