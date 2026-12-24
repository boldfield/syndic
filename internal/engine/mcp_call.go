package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/auth"
	"github.com/boldfield/syndic/internal/mcp/jcs"
	"github.com/boldfield/syndic/internal/referee"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/workspace"
)

// A participant's call to a read tool (v9 delta, section 4, steps 1 and 4,
// "Result" and "Repeatability"; section 3, "Legacy"). The deterministic checks
// run first, and the first refusal ends the call with a tool error naming the
// rule; the attempt continues. After v5's re-check the call is journaled with
// its server identity, pin and revision, sent once, and its reply rendered,
// scrubbed and bounded. Nothing here sends a call twice: not after a timeout,
// a dropped connection, a malformed reply or a reply the engine cannot use.
//
// The pre-send checks (step 2) are mcpPresendCheck; MCPOptions.Preflight runs
// after them. Step 3 is v5's referee: a deny, a timeout, an adapter error and
// a malformed reply each end the call with a tool error and send nothing, and
// a late allow authorizes nothing.

// Tool error codes of an MCP call, each naming the rule that ended it.
const (
	mcpErrNotOffered      = "mcp_not_offered"
	mcpErrArgsMalformed   = "mcp_arguments_malformed"
	mcpErrArgsTooLarge    = "mcp_arguments_too_large"
	mcpErrArgsInvalid     = "mcp_arguments_invalid"
	mcpErrValidationBound = "mcp_validation_bound"
	mcpErrCallLimit       = "mcp_call_limit"
	mcpErrRefereeDenied   = "mcp_referee_denied"
	mcpErrEffectLimit     = "mcp_effect_limit"
	mcpErrNoSuchEffect    = "mcp_no_such_effect"
	mcpErrRefused         = "mcp_refused"
	mcpErrNotAvailableYet = "mcp_by_index_unavailable"
	mcpErrNoTransport     = "mcp_no_transport"
	mcpErrNoIdentity      = "mcp_no_server_identity"
	mcpErrNotSent         = "mcp_not_sent"
	mcpErrResultTooLarge  = "mcp_result_too_large"
	mcpErrServerError     = "mcp_server_error"
	mcpErrInputRequired   = "mcp_input_required"
	mcpErrTaskDeferred    = "mcp_task_deferred"
	mcpErrMalformedReply  = "mcp_malformed_reply"
	mcpErrProtocol        = "mcp_protocol_error"
	mcpErrTransport       = "mcp_transport_error"
	mcpErrTimeout         = "mcp_timeout"
	mcpErrCancelled       = "mcp_cancelled"
	mcpErrMissingScope    = "mcp_missing_scope"
	mcpErrLoginUnusable   = "mcp_login_unusable"
)

// Causes of an abandoned MCP call record.
const (
	mcpAbandonedNotSent = "not_sent"
)

// mcpDefaultMaxCalls, mcpDefaultMaxReviewerCalls and mcpDefaultMaxArgBytes
// are the design's defaults for a roster with no [mcp] table.
const (
	mcpDefaultMaxCalls         = 20
	mcpDefaultMaxReviewerCalls = 10
	mcpDefaultMaxArgBytes      = 16384
	mcpDefaultMaxStringBytes   = 2048
)

// mcpOwnerRun is the owner of a session or instance every participant shares:
// a local server under instance = "run".
const mcpOwnerRun = "run"

// MCPCallRequest is one accepted call handed to the engine's MCP seam.
type MCPCallRequest struct {
	Server string
	Config config.MCPServer
	Tool   string
	// Args are the arguments as canonical JSON.
	Args json.RawMessage
	// Revision is the protocol revision the turn offered the tool under; the
	// call is sent under it and never under the other.
	Revision string
	// Identity is the server's server_identity as the listing was taken.
	Identity string
	// Pin is the pin of the tool's definition for the turn.
	Pin string
	// TurnID and Participant are the turn and the caller.
	TurnID      string
	Participant string
	// SandboxState is the turn's recorded sandbox state (v26 delta, section
	// 4): journal.TurnSandboxNone for a turn recorded none, whose own local
	// instances run unconfined, journal.TurnSandboxRequired for a sandboxed
	// one. At apply it is the turn's state, which the apply instance runs in.
	SandboxState string
	// Owner names who owns the session or instance the call runs in. Under
	// the legacy revision a remote session belongs to one participant for
	// one turn and is never shared with, or resumed for, another owner; a
	// local instance belongs to the same, except that under
	// instance = "run" one instance is shared by everyone and Owner is
	// "run". The seam keys any session it holds by Owner.
	Owner string
	// WorkspaceRoot is the conversation's workspace root, which a
	// persistent state directory is keyed by.
	WorkspaceRoot string
	// Author is, for a call at apply, the author whose turn staged the
	// effect; empty otherwise.
	Author string
	// Workspace, set for a local server with workspace = "scratch", builds
	// the read-only copy of the workspace the instance is given and reports
	// the caller's present overlay.
	Workspace *mcp.WorkspaceSource
}

// mcpSessionOwner is the owner of the session or instance a call by caller in
// turnID runs in (v9 delta, section 3, "Legacy", and section 6,
// "Instances").
func mcpSessionOwner(cfg config.MCPServer, turnID, caller string) string {
	if cfg.Transport == config.MCPTransportStdio && cfg.Instance == config.MCPInstanceRun {
		return mcpOwnerRun
	}
	return "turn:" + turnID + "/" + caller
}

// mcpRawArgs names the MCP tools caller holds in the turn. Their arguments
// are validated by their effect against the pinned schema, not by the
// generic check over the tools' own definitions.
func (e *Engine) mcpRawArgs(t *openTurn, caller string) map[string]bool {
	// The two tools of the index take their arguments as raw JSON (v13 delta,
	// section 4).
	out := map[string]bool{tools.NameMCPDescribe: true, tools.NameMCPCall: true}
	for _, grants := range [][]string{t.eff.Preset.Tools, t.eff.Preset.ReviewerTools} {
		for _, en := range e.mcpEntries(t, grants, caller) {
			out[en.Name] = true
		}
	}
	return out
}

// mcpCallLimit is the bound on caller's MCP calls and the name of the setting
// that imposes it: mcp.max_calls for the author per turn (the integrator in
// integration and revisions), mcp.max_reviewer_calls for anyone else, and the
// integrator in its proposal and critique, per phase or round. e.mu is held.
func (e *Engine) mcpCallLimit(t *openTurn, caller string) (int, string) {
	var m *config.MCPConfig
	if e.roster != nil {
		m = e.roster.MCP
	}
	if t.authorRole(caller) {
		if m != nil && m.MaxCalls != nil {
			return *m.MaxCalls, "mcp.max_calls"
		}
		return mcpDefaultMaxCalls, "mcp.max_calls"
	}
	if m != nil && m.MaxReviewerCalls != nil {
		return *m.MaxReviewerCalls, "mcp.max_reviewer_calls"
	}
	return mcpDefaultMaxReviewerCalls, "mcp.max_reviewer_calls"
}

// mcpMaxArgumentBytes is mcp.max_argument_bytes. e.mu is held.
func (e *Engine) mcpMaxArgumentBytes() int {
	if e.roster != nil && e.roster.MCP != nil && e.roster.MCP.MaxArgumentBytes != nil {
		return *e.roster.MCP.MaxArgumentBytes
	}
	return mcpDefaultMaxArgBytes
}

// mcpMaxStringBytes is mcp.max_string_bytes. e.mu is held.
func (e *Engine) mcpMaxStringBytes() int {
	if e.roster != nil && e.roster.MCP != nil && e.roster.MCP.MaxStringBytes != nil {
		return *e.roster.MCP.MaxStringBytes
	}
	return mcpDefaultMaxStringBytes
}

// mcpPresendCheck is the canary and shape check (v9 delta, section 8) on the
// canonical arguments of a call to the server cfg, against the turn's canary
// set as it stands. It allows every call to a server with file_egress = true.
func (e *Engine) mcpPresendCheck(t *openTurn, cfg config.MCPServer, canon []byte) tools.Verdict {
	if cfg.FileEgress {
		return tools.Verdict{Allowed: true}
	}
	e.mu.Lock()
	maxString := e.mcpMaxStringBytes()
	e.mu.Unlock()
	if t.screener == nil {
		return tools.CheckMCPArguments(canon, nil, maxString)
	}
	return t.screener.CheckMCPArguments(canon, maxString)
}

// mcpCanonicalArguments returns the canonical form of a call's arguments: the
// RFC 8785 bytes of a JSON object with no duplicate member name at any depth.
// Absent arguments are the empty object.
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

// mcpScrub runs the scrub over bytes a server produced, or that quote them,
// with every credential value the engine holds.
func (e *Engine) mcpScrub(b []byte) []byte {
	if e.mcp.Scrub == nil {
		return b
	}
	out, _ := e.mcp.Scrub.ScrubBytes(b)
	return out
}

// mcpToolError journals a tool error against the accepted call and returns
// what the model receives. msg is scrubbed first: a reason may quote a reply.
func (e *Engine) mcpToolError(call journal.ToolCall, lim tools.CallLimit, code string, format string, args ...any) (tools.Result, error) {
	res := tools.FitResult(lim, tools.Result{Content: e.mcpScrub([]byte(fmt.Sprintf(format, args...))), ErrorCode: code}, "")
	if err := e.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordToolResultWith(call.ID, journal.ToolCallError, res.Content, res.ErrorCode, lim.Members())
		return err
	}); err != nil {
		return tools.Result{}, fmt.Errorf("journal result of call %s: %w", call.ID, err)
	}
	return res, nil
}

// mcpEffect is the effect of a call by caller to the offered MCP tool en,
// chosen by the class the operator gave the tool. A read tool may run during
// the turn, so its effect is the call path. An effect tool is staged, never
// sent during the turn (v9 delta, section 5): mcpStageEffect. t.mcp is never changed once built,
// so the class is read without the lock.
func (e *Engine) mcpEffect(fs *workspace.Confined, t *openTurn, caller, attemptID string, en mcp.Entry, hook func(turnID, attemptID, name string)) toolEffect {
	if t.mcp != nil && t.mcp.offered[mcp.Tool{Server: en.Server, Tool: en.Tool}].class == config.MCPClassRead {
		return e.mcpCallEffect(fs, t, caller, attemptID, en, hook, false)
	}
	return e.mcpStageEffect(t, caller, attemptID, en, hook)
}

// mcpChecked is what the deterministic checks of a call establish: the
// offered tool, its server's configuration and the canonical arguments.
type mcpChecked struct {
	offered mcpOffered
	cfg     config.MCPServer
	canon   []byte
}

// mcpRefusal is the tool error a check ends a call with.
type mcpRefusal struct{ code, msg string }

// mcpDeterministicChecks is step 1 of a call by caller to en (v9 delta,
// section 4), shared by a read call and the staging of an effect: the tool is
// offered, the arguments have a canonical form within mcp.max_argument_bytes
// and are valid against the pinned schema, and the caller's call bound is not
// reached; a call within the bound is counted. The first failed check is the
// refusal.
func (e *Engine) mcpDeterministicChecks(t *openTurn, caller string, en mcp.Entry, args json.RawMessage) (mcpChecked, *mcpRefusal) {
	e.mu.Lock()
	var offered mcpOffered
	ok := false
	if t.mcp != nil {
		offered, ok = t.mcp.offered[mcp.Tool{Server: en.Server, Tool: en.Tool}]
	}
	var cfg config.MCPServer
	if e.roster != nil && e.roster.MCP != nil {
		cfg = e.roster.MCP.Servers[en.Server]
	}
	maxArgs := e.mcpMaxArgumentBytes()
	e.mu.Unlock()
	if !ok || offered.schema == nil {
		return mcpChecked{}, &mcpRefusal{mcpErrNotOffered, fmt.Sprintf("tool %s of server %s is not offered to you in this turn", en.Tool, en.Server)}
	}
	canon, err := mcpCanonicalArguments(args)
	if err != nil {
		return mcpChecked{}, &mcpRefusal{mcpErrArgsMalformed, fmt.Sprintf("arguments have no canonical form: %v", err)}
	}
	if len(canon) > maxArgs {
		return mcpChecked{}, &mcpRefusal{mcpErrArgsTooLarge, fmt.Sprintf("arguments are %d bytes in canonical form; at most %d are allowed (mcp.max_argument_bytes)", len(canon), maxArgs)}
	}
	if err := validateMCPArguments(offered.schema, canon); err != nil {
		if errors.Is(err, errMCPValidationBound) {
			return mcpChecked{}, &mcpRefusal{mcpErrValidationBound, fmt.Sprintf("arguments exhaust the bound on validation (%d levels, %d steps)", mcpValidationMaxDepth, mcpValidationMaxSteps)}
		}
		return mcpChecked{}, &mcpRefusal{mcpErrArgsInvalid, fmt.Sprintf("arguments are invalid against the tool's input schema: %v", err)}
	}
	e.mu.Lock()
	limit, rule := e.mcpCallLimit(t, caller)
	over := t.mcpCalls[caller] >= limit
	if !over {
		if t.mcpCalls == nil {
			t.mcpCalls = map[string]int{}
		}
		t.mcpCalls[caller]++
	}
	e.mu.Unlock()
	if over {
		return mcpChecked{}, &mcpRefusal{mcpErrCallLimit, fmt.Sprintf("no more MCP calls are allowed for you: the bound of %d has been reached (%s)", limit, rule)}
	}
	return mcpChecked{offered: offered, cfg: cfg, canon: canon}, nil
}

// mcpCallEffect is the effect of a call by caller to the read tool en. It
// journals its own outcomes against the accepted call, as the other tools do.
// byIndex says the call is one of mcp_call resolved to en: its args are the
// inner arguments, and a schema refusal names mcp_describe.
func (e *Engine) mcpCallEffect(fs *workspace.Confined, t *openTurn, caller, attemptID string, en mcp.Entry, hook func(turnID, attemptID, name string), byIndex bool) toolEffect {
	return func(call journal.ToolCall, lim tools.CallLimit, args json.RawMessage, recheck func() error) (tools.Result, error) {
		if hook != nil {
			hook(t.id, attemptID, call.Name)
			if err := recheck(); err != nil {
				return tools.Result{}, err
			}
		}

		// Step 1: the deterministic checks, in the design's order.
		chk, refusal := e.mcpDeterministicChecks(t, caller, en, args)
		if refusal != nil {
			if byIndex && refusal.code == mcpErrArgsInvalid {
				refusal.msg += mcpSchemaHint
			}
			return e.mcpToolError(call, lim, refusal.code, "%s", refusal.msg)
		}
		offered, cfg, canon := chk.offered, chk.cfg, chk.canon

		if e.mcp.Call == nil {
			return e.mcpToolError(call, lim, mcpErrNoTransport, "no transport reaches server %s", en.Server)
		}
		if offered.identity == "" {
			return e.mcpToolError(call, lim, mcpErrNoIdentity, "server %s has no recorded identity for this turn", en.Server)
		}
		req := MCPCallRequest{
			Server: en.Server, Config: cfg, Tool: en.Tool, Args: canon,
			Revision: offered.revision, Identity: offered.identity, Pin: offered.pin,
			TurnID: t.id, Participant: caller, SandboxState: t.sandboxState,
			Owner:         mcpSessionOwner(cfg, t.id, caller),
			WorkspaceRoot: t.workspace,
		}
		if cfg.Transport == config.MCPTransportStdio && cfg.Workspace == config.MCPWorkspaceScratch {
			req.Workspace = e.mcpWorkspaceSource(fs, t, caller, attemptID)
		}
		// The call's context ends with the turn's deadline and with the turn's
		// reaching any terminal state (section 9).
		ctx, cancel := e.execContext(t)
		defer cancel()

		// Step 2: the pre-send checks. With file_egress = true the operator has
		// accepted the server as a destination for file content and both are
		// skipped. Preflight runs after them.
		if v := e.mcpPresendCheck(t, cfg, canon); !v.Allowed {
			return e.mcpToolError(call, lim, mcpErrRefused, "the call was refused by the %s check: %s", v.Rule, v.Reason)
		}
		if reason, closed := e.mcpLocalGate(cfg); closed {
			return e.mcpToolError(call, lim, mcpErrNotSent, "the call was not sent: %s:%s", execOffGateClosed, reason)
		}
		if e.mcp.Preflight != nil {
			if err := e.mcp.Preflight(ctx, req); err != nil {
				return e.mcpToolError(call, lim, mcpErrRefused, "the call was refused: %v", err)
			}
		}

		// Step 3: the referee.
		out, err := e.dispatchRefereeWith(refereeCall{turnID: t.id, caller: caller, callID: call.ID, name: call.Name, target: string(canon)},
			func(ot *openTurn) ([]transport.Message, error) {
				prior, err := e.priorMCPCalls(ot, caller, call.ID)
				if err != nil {
					return nil, err
				}
				return referee.MCPPromptMessages(referee.MCPPayload{
					UserInput:             ot.input,
					EarlierInputs:         ot.earlierInputs(),
					EarlierInputsMaxBytes: e.refereeEarlierInputsMaxBytes(),
					Call:                  referee.MCPCall{Server: en.Server, Tool: en.Tool, Arguments: string(canon)},
					PriorCalls:            prior,
				}), nil
			}, e.recordRefereeDecision)
		switch {
		case errors.Is(err, errToolAbandoned):
			return tools.Result{}, err
		case err != nil && !errors.Is(err, errRefereeUnavailable):
			return tools.Result{}, fmt.Errorf("referee decision: %w", err)
		}
		if err != nil || !out.allow {
			// The decision was a wait: a call whose step ended meanwhile is
			// abandoned, not refused, whatever the referee answered.
			if rerr := recheck(); rerr != nil {
				return tools.Result{}, rerr
			}
		}
		if err != nil {
			return e.mcpToolError(call, lim, mcpErrRefereeDenied, "the call was not sent: no referee decides it")
		}
		if !out.allow {
			cause := out.cause
			if cause == "" {
				cause = journal.RefereeCauseAnswer
			}
			return e.mcpToolError(call, lim, mcpErrRefereeDenied, "the referee did not allow the call (%s) and it was not sent", cause)
		}

		// Step 4: the re-check, the journal record, then the one send.
		if err := recheck(); err != nil {
			return tools.Result{}, err
		}
		// A server that lets file content into arguments is marked, durably,
		// before the first call is sent to it.
		if err := e.mcpMarkBeforeCall(t, en.Server, req); err != nil {
			return tools.Result{}, fmt.Errorf("journal file-holding mark: %w", err)
		}
		timeout := time.Duration(config.DefaultMCPTimeoutS) * time.Second
		if cfg.TimeoutS != nil {
			timeout = time.Duration(*cfg.TimeoutS) * time.Second
		}
		sctx, scancel := context.WithTimeout(ctx, timeout)
		defer scancel()
		var serving MCPServing
		var openErr error
		if e.mcp.Open != nil {
			serving, openErr = e.mcp.Open(sctx, req)
		}
		if serving.Release != nil {
			defer serving.Release()
		}
		// The call's record names the view of the instance that serves it.
		var view *journal.ExecView
		if v := serving.View; v != nil && openErr == nil {
			view = &journal.ExecView{SnapshotVersion: v.SnapshotVersion, OverlaySHA256: v.OverlaySHA256, ModesSHA256: v.ModesSHA256}
		}
		var rec journal.MCPCall
		if err := e.store.Tx(func(tx *journal.Tx) error {
			var err error
			rec, err = tx.RecordMCPCall(journal.MCPCallInput{
				AttemptID: attemptID, Server: en.Server, Tool: en.Tool, Args: canon,
				RefereeAllowed: true, RefereeReason: out.reason, ServerIdentity: offered.identity,
				PinSHA256: offered.pin, Revision: offered.revision, View: view,
			})
			return err
		}); err != nil {
			return tools.Result{}, fmt.Errorf("journal mcp call: %w", err)
		}
		var reply mcp.CallReply
		switch {
		case openErr != nil:
			reply = mcp.CallReply{Kind: mcp.CallNotSent, Err: openErr}
		case serving.Send != nil:
			reply = serving.Send(sctx)
		default:
			reply = e.mcp.Call(sctx, req)
		}
		e.noteMCPContainment(en.Server, reply)
		timedOut := errors.Is(sctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil
		scancel()
		return e.mcpFinish(t, ctx, call, lim, en.Server, rec.ID, reply, timedOut, recheck)
	}
}

// priorMCPCalls are caller's own MCP calls this turn that precede the call
// callID, as server, tool and arguments only. They come from the journaled
// tool calls, so a call the referee denied or a check refused is among them. A
// call by index is the call of its tool with its inner arguments, from its
// resolved record; a describe and a call that resolved to nothing are not
// among them (v13 delta, section 5). e.mu is held.
func (e *Engine) priorMCPCalls(t *openTurn, caller, callID string) ([]referee.MCPCall, error) {
	var mapping *mcp.Mapping
	if t.mcp != nil {
		mapping = t.mcp.names[caller]
	}
	var prior []referee.MCPCall
	err := e.tx(func(tx *journal.Tx, _ hub.Emit) error {
		recorded, err := tx.ToolCallsByTurn(t.id, caller)
		if err != nil {
			return err
		}
		for _, c := range recorded {
			if c.ID == callID {
				return nil
			}
			var target mcp.Tool
			var argsSHA, canonSHA string
			if c.Name == tools.NameMCPCall {
				r, ok, err := tx.ResolvedCall(c.ID)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
				target, argsSHA, canonSHA = mcp.Tool{Server: r.Server, Tool: r.Tool}, r.ArgsSHA256, r.CanonicalSHA256
			} else {
				if mapping == nil {
					continue
				}
				var ok bool
				if target, ok = mapping.Advertised(c.Name); !ok {
					continue
				}
				argsSHA = c.ArgsSHA256
			}
			var rendered string
			if canonSHA != "" {
				canon, err := tx.Content(canonSHA)
				if err != nil {
					return err
				}
				rendered = string(canon)
			} else {
				args, err := tx.Content(argsSHA)
				if err != nil {
					return err
				}
				rendered = string(args)
				if canon, cerr := mcpCanonicalArguments(args); cerr == nil {
					rendered = string(canon)
				}
			}
			prior = append(prior, referee.MCPCall{Server: target.Server, Tool: target.Tool, Arguments: rendered})
		}
		return nil
	})
	return prior, err
}

// mcpOutcome is how a sent call ended, as the journal and the model see it.
type mcpOutcome struct {
	state   string // journal.MCPStateResult, MCPStateError or MCPStateAbandoned
	code    string // the tool error code, empty for a result
	content []byte
	cause   string // set for an abandoned record only
	// oversize is tools.Result.Oversize of a result over the limit.
	oversize string
}

// mcpQuoteMax bounds the detail of a reply's failure quoted in a tool error:
// a malformed reply or a protocol error carries bytes of the server's
// choosing, and a reason is not a result.
const mcpQuoteMax = 256

// mcpQuote cuts detail to mcpQuoteMax bytes, at a character boundary.
func mcpQuote(detail string) string {
	if len(detail) <= mcpQuoteMax {
		return detail
	}
	cut := mcpQuoteMax
	for cut > 0 && !utf8.RuneStart(detail[cut]) {
		cut--
	}
	return detail[:cut] + " [cut]"
}

// mcpClassify turns a reply into its outcome: the rendered result, or the
// tool error naming what the engine will not use. The engine supplies no
// input to a reply asking for it and polls nothing for a reply deferring to a
// task. A rendered result, the server's or the error it reported, is bounded
// by limit, tools.max_result_bytes, under v5's rule: a larger one is an
// error, not truncated.
func mcpClassify(reply mcp.CallReply, timedOut bool, limit int) mcpOutcome {
	out := mcpOutcome{state: journal.MCPStateError}
	rendered := false
	switch reply.Kind {
	case mcp.CallResult:
		rendered, out.content = true, []byte(reply.Rendered.Text)
	case mcp.CallServerError:
		rendered, out.code, out.content = true, mcpErrServerError, []byte(reply.Rendered.Text)
	case mcp.CallInputRequired:
		out.code, out.content = mcpErrInputRequired, []byte("the server asked for input; the engine supplies none and the call is over")
	case mcp.CallTask:
		out.code, out.content = mcpErrTaskDeferred, []byte("the server deferred its result to a task; the engine polls nothing and the call is over")
	case mcp.CallMalformed:
		out.code, out.content = mcpErrMalformedReply, []byte("the reply could not be used: "+mcpQuote(fmt.Sprint(reply.Err)))
	case mcp.CallProtocolError:
		msg := "no error object"
		if reply.Error != nil {
			msg = mcpQuote(fmt.Sprintf("%d %s", reply.Error.Code, reply.Error.Message))
		}
		out.code, out.content = mcpErrProtocol, []byte("the server answered with a protocol error: "+msg)
	case mcp.CallTransport:
		out.code, out.content = mcpErrTransport, []byte("the call failed in transport and was not sent again: "+mcpQuote(fmt.Sprint(reply.Err)))
	case mcp.CallCancelled:
		if timedOut || errors.Is(reply.Err, context.DeadlineExceeded) {
			out.code, out.content = mcpErrTimeout, []byte("the call timed out and was not sent again")
		} else {
			out.code, out.content = mcpErrCancelled, []byte("the call was cancelled and was not sent again")
		}
	default: // mcp.CallNotSent, or a kind the seam should not return
		out.state, out.cause = journal.MCPStateAbandoned, mcpAbandonedNotSent
		out.code, out.content = mcpErrNotSent, []byte("the call was not sent: "+mcpQuote(fmt.Sprint(reply.Err)))
	}
	if code, msg, ok := mcpLoginFailure(reply.Err); ok {
		out.code, out.content = code, []byte(msg)
	}
	if rendered && len(out.content) > limit {
		out.oversize = fmt.Sprintf("%d bytes", len(out.content))
		out.state, out.code = journal.MCPStateError, mcpErrResultTooLarge
		out.content = []byte(fmt.Sprintf("the result is %d bytes, over the bound of %d (tools.max_result_bytes); it is not truncated", len(out.content), limit))
	}
	if out.code == "" {
		out.state = journal.MCPStateResult
	}
	return out
}

// mcpLoginFailure names a failure of a remote server's login (v9 delta,
// section 7, "Use and refresh"): a reply that the token lacks a scope, naming
// the scope, or a login that cannot be used. The engine requests no further
// scope and opens no login by itself; the text says what the operator does.
func mcpLoginFailure(err error) (code, msg string, ok bool) {
	var scope *auth.MissingScopeError
	switch {
	case errors.As(err, &scope):
		return mcpErrMissingScope, scope.Error() + "; no further scope is requested: set mcp.<server>.scopes and run syndic mcp login", true
	case errors.Is(err, auth.ErrLoginUnusable):
		return mcpErrLoginUnusable, "the server's login cannot be used and the call was not made with it: " + mcpQuote(err.Error()), true
	}
	return "", "", false
}

// mcpFinish journals how a sent call ended, as the MCP call's outcome and as
// the tool call's result, and returns what the model receives. The outcome is
// journaled whatever the step's state, since the call was sent; the result
// reaches the model only if the step is still live. Nothing here sends
// anything.
func (e *Engine) mcpFinish(t *openTurn, ctx context.Context, call journal.ToolCall, lim tools.CallLimit, server, mcpCallID string, reply mcp.CallReply, timedOut bool, recheck func() error) (tools.Result, error) {
	// A result of a file-holding server enters the canary set as it is
	// recorded, before any later pre-send check and whatever becomes of its
	// delivery.
	e.mcpExposeResult(t, server, reply)
	// A call in flight when the turn is cancelled, reaches its deadline or
	// becomes terminal is abandoned: no result is delivered, whatever the
	// reply was, and nothing is sent again (section 9).
	if ctx.Err() != nil {
		return e.mcpAbandon(t, mcpCallID)
	}
	limit := lim.Effective()
	if reply.Kind == mcp.CallResult || reply.Kind == mcp.CallServerError {
		reply.Rendered.Text = string(e.mcpScrub([]byte(reply.Rendered.Text)))
	}
	out := mcpClassify(reply, timedOut, limit)
	out.content = e.mcpScrub(out.content)
	if err := recheck(); err != nil {
		if errors.Is(err, errToolAbandoned) {
			return e.mcpAbandon(t, mcpCallID)
		}
		return tools.Result{}, err
	}
	if err := e.store.Tx(func(tx *journal.Tx) error {
		var body []byte
		if out.state != journal.MCPStateAbandoned {
			body = out.content
		}
		_, err := tx.RecordMCPOutcome(mcpCallID, out.state, body, out.cause)
		return err
	}); err != nil {
		return tools.Result{}, fmt.Errorf("journal outcome of mcp call %s: %w", mcpCallID, err)
	}
	status := journal.ToolCallExecuted
	if out.code != "" {
		status = journal.ToolCallError
	}
	res, status := tools.FitStatus(lim, tools.Result{Content: out.content, ErrorCode: out.code, Oversize: out.oversize}, status, "")
	if err := e.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordToolResultWith(call.ID, status, res.Content, res.ErrorCode, lim.Members())
		return err
	}); err != nil {
		return tools.Result{}, fmt.Errorf("journal result of call %s: %w", call.ID, err)
	}
	return res, nil
}

// mcpAbandon journals a sent call abandoned, with the cause the turn's end
// gives, and ends the step: no result is delivered. A call already journaled
// with an outcome is left as it is.
func (e *Engine) mcpAbandon(t *openTurn, mcpCallID string) (tools.Result, error) {
	cause := e.execAbandonCause(t)
	err := e.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordMCPOutcome(mcpCallID, journal.MCPStateAbandoned, nil, cause)
		return err
	})
	if err != nil && !errors.Is(err, journal.ErrMCPOutcomeRecorded) {
		return tools.Result{}, fmt.Errorf("journal abandoned mcp call %s: %w", mcpCallID, err)
	}
	return tools.Result{}, errToolAbandoned
}
