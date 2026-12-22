package engine

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/wire"
)

// The effect phase of an apply (v9 delta, section 5, "Apply" steps 1, 3 and
// 4, "Results"). The engine takes the one eligible effect, journals
// effect_dispatch durably, sends the call once and journals the outcome.
// Anything but done stops the run; after done it goes on to the next. Nothing
// here sends an effect twice, and an apply is charged to no turn's budget.

// mcpDefaultMaxMessageBytes is mcp.max_message_bytes for a roster with no
// [mcp] table: the bound a stored reply is held to.
const mcpDefaultMaxMessageBytes = 4194304

// Rules recorded when an effect is skipped for want of a way to send it.
const (
	effectRuleNoServer    = "server_not_configured"
	effectRuleNoTransport = "no_transport"
)

// Rules recorded when the present run cannot serve an effect of a local
// server in the state its turn had (v26 delta, section 6, "At apply: one more
// check").
const (
	effectRuleOptOutNotPermitted = "sandbox_opt_out_not_permitted"
	effectRuleSandboxUnavailable = "sandbox_not_available"
	effectRuleSandboxUnknown     = "sandbox_state_unknown"
	effectRuleSandboxChanged     = "sandbox_policy_changed"
)

// Crash points of the effect phase, for tests (SetEffectCrashHook).
const (
	// EffectCrashAfterDispatch: effect_dispatch is journaled, nothing sent.
	EffectCrashAfterDispatch = "after_dispatch"
	// EffectCrashAfterSend: the call has been sent, no outcome is journaled.
	EffectCrashAfterSend = "after_send"
	// EffectCrashAfterOutcome: an outcome is journaled, the next effect is
	// not yet dispatched.
	EffectCrashAfterOutcome = "after_outcome"
	// EffectCrashAfterAck: an acknowledgement is journaled, the next effect
	// is not yet dispatched.
	EffectCrashAfterAck = "after_ack"
)

var errEffectCrash = errors.New("engine: stopped at an effect crash point")

// crashAt reports whether a test stopped the engine at the crash point.
func (e *Engine) crashAt(point string) bool {
	return e.effectCrashHook != nil && e.effectCrashHook(point)
}

// mcpMaxMessageBytes is mcp.max_message_bytes. e.mu is not required: the
// roster is read as a snapshot by the caller's start.
func (e *Engine) mcpMaxMessageBytes() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.roster != nil && e.roster.MCP != nil && e.roster.MCP.MaxMessageBytes != nil {
		return *e.roster.MCP.MaxMessageBytes
	}
	return mcpDefaultMaxMessageBytes
}

// Rules recorded when an apply-time check fails.
const (
	effectRuleIdentity     = "server_identity_changed"
	effectRulePinFile      = "pin_changed"
	effectRuleListing      = "listing_failed"
	effectRuleToolAbsent   = "tool_not_listed"
	effectRulePinMismatch  = "definition_pin_mismatch"
	effectRuleCanaryStored = "canary_set_unreadable"
	// A remote server's login is unusable, or its token lacks a scope the
	// listing needs: no usable token exists (v9 delta, section 7).
	effectRuleLoginUnusable = "login_unusable"
	effectRuleMissingScope  = "missing_scope"
)

// parseCanarySet reads the canary set as it is stored with an effect set: a
// JSON array of hex windows (tools.CanarySet.Bytes).
func parseCanarySet(stored []byte) (tools.CanarySet, error) {
	set := tools.CanarySet{}
	if len(stored) == 0 {
		return set, nil
	}
	var hexes []string
	if err := json.Unmarshal(stored, &hexes); err != nil {
		return nil, err
	}
	for _, h := range hexes {
		raw, err := hex.DecodeString(h)
		if err != nil || len(raw) != 16 {
			return nil, fmt.Errorf("bad canary window %q", h)
		}
		var k [16]byte
		copy(k[:], raw)
		set[k] = struct{}{}
	}
	return set, nil
}

// effectApplyChecks is step 2 of an apply, the checks made on the eligible
// effect just before it is sent. It returns the rule that failed, or "" when
// the effect may be sent. The server's present identity, the pin file's pin
// and a listing made now must all still give what was approved, and the
// arguments must pass the pre-send checks against the canary set stored with
// the set. A local server's execution gate and a remote server's login are
// checked by the listing, which a closed gate or a missing token fails.
func (e *Engine) effectApplyChecks(ap effectApply, set journal.EffectSet, eff journal.Effect) (string, string) {
	e.mu.Lock()
	roster := e.roster
	var cfg config.MCPServer
	have := false
	if roster != nil && roster.MCP != nil {
		cfg, have = roster.MCP.Servers[eff.Server]
	}
	e.mu.Unlock()
	if !have {
		return effectRuleNoServer, ""
	}
	if e.mcp.List == nil {
		return effectRuleNoTransport, ""
	}
	// Where the present run cannot give the turn its state, nothing is
	// started for the effect (v26 delta, section 6). Without the server's
	// table above there is no instance to read, so those two rules stay first.
	if rule := e.applySandboxCheck(ap, roster, cfg); rule != "" {
		return rule, ""
	}
	// A local server's effect meets the run's gate in its turn.
	if _, closed := e.mcpLocalGate(cfg); closed {
		return effectRuleGate, ""
	}

	snap, _, err := readMCPPins(roster, e.rosterPath)
	if err != nil || snap == nil {
		return effectRulePinFile, ""
	}
	if _, pin, ok := snap.Lookup(eff.Server, eff.Tool); !ok || pin != eff.PinSHA256 {
		return effectRulePinFile, ""
	}

	timeout := time.Duration(config.DefaultMCPTimeoutS) * time.Second
	if cfg.TimeoutS != nil {
		timeout = time.Duration(*cfg.TimeoutS) * time.Second
	}
	ctx, cancel := e.mcpContext()
	defer cancel()
	lctx, lcancel := context.WithTimeout(ctx, timeout)
	var listed MCPListed
	if e.mcp.ListFor != nil && cfg.Transport == config.MCPTransportStdio {
		// A local server is listed in the state the apply instance will run
		// in. The listing belongs to no turn that is open, so it names none
		// and runs no turn self-test; the one of engine start covers it.
		listed, err = e.mcp.ListFor(lctx, MCPListRequest{
			Server: eff.Server, Config: cfg, Options: mcpListOptions(roster),
			SandboxState: ap.state,
		})
	} else {
		listed, err = e.mcp.List(lctx, eff.Server, cfg, mcpListOptions(roster))
	}
	lcancel()
	if err != nil || listed.Listing == nil {
		// A listing instance that was not confirmed gone closes the run's
		// gate, as a listing made for an offer does.
		if errors.Is(err, mcp.ErrContainmentUnverified) {
			e.closeMCPGate(eff.Server, "containment not confirmed empty")
		}
		switch code, _, _ := mcpLoginFailure(err); code {
		case mcpErrLoginUnusable:
			return effectRuleLoginUnusable, ""
		case mcpErrMissingScope:
			return effectRuleMissingScope, ""
		}
		return effectRuleListing, ""
	}
	if listed.Identity == "" || listed.Identity != eff.ServerIdentity {
		return effectRuleIdentity, ""
	}
	found := false
	for _, lt := range listed.Listing.Tools {
		if lt.Name != eff.Tool {
			continue
		}
		if lt.Definition == nil || lt.Definition.Pin != eff.PinSHA256 {
			return effectRulePinMismatch, ""
		}
		found = true
		break
	}
	if !found {
		return effectRuleToolAbsent, ""
	}

	if !cfg.FileEgress {
		canary, err := parseCanarySet(set.Canary)
		if err != nil {
			return effectRuleCanaryStored, ""
		}
		var args []byte
		if err := e.store.Tx(func(tx *journal.Tx) (err error) {
			args, err = tx.Content(eff.ArgsSHA256)
			return err
		}); err != nil {
			return effectRuleCanaryStored, ""
		}
		e.mu.Lock()
		maxString := e.mcpMaxStringBytes()
		e.mu.Unlock()
		if v := tools.CheckMCPArguments(args, canary, maxString); !v.Allowed {
			return v.Rule, ""
		}
	}
	return "", listed.Revision
}

// applySandboxCheck is the check added at apply for an effect of a local
// server (v26 delta, section 6, "At apply: one more check"): that the present
// run can serve the effect in the state its turn had. It returns the rule that
// failed or "". The conversation's present opt-out is never read; roster is
// the present one.
func (e *Engine) applySandboxCheck(ap effectApply, roster *config.Roster, cfg config.MCPServer) string {
	if cfg.Transport != config.MCPTransportStdio {
		return ""
	}
	return ApplySandboxRule(ap.state, ap.derived, cfg.Instance, roster.ExecSettings())
}

// ApplySandboxRule is the rule section 6's added check fails with for an effect
// of a local server whose instance is as given, staged by a turn whose sandbox
// state is state (derived when the turn is from before the migration), under
// the present roster's exec settings; "" when the check passes. It is the one
// table of the check; the TUI's account of an effect in the apply question is
// held to it by a test.
func ApplySandboxRule(state string, derived bool, instance string, ex config.ExecSettings) string {
	if instance == config.MCPInstanceRun {
		// A turn with a recorded state adds no test: v9's identity check decides.
		if !derived {
			return ""
		}
		switch {
		case state == TurnSandboxUnknown:
			return effectRuleSandboxUnknown
		case (state == journal.TurnSandboxNone) != (ex.Sandbox == config.ExecSandboxNone):
			return effectRuleSandboxChanged
		}
		return ""
	}
	switch state {
	case journal.TurnSandboxNone:
		if ex.Sandbox != config.ExecSandboxNone && !ex.ConversationOptOut {
			return effectRuleOptOutNotPermitted
		}
	case journal.TurnSandboxRequired:
		if ex.Sandbox == config.ExecSandboxNone {
			return effectRuleSandboxUnavailable
		}
	default:
		return effectRuleSandboxUnknown
	}
	return ""
}

// EffectCheckRules sets CheckRule on each pending effect of a local server in
// effects, a turn's records: the rule section 6's check at apply would fail
// with now, by the same table as the check. An effect the check passes, one
// that is not pending and one of a remote server are left as they are.
func (e *Engine) EffectCheckRules(turnID string, effects []wire.EffectResult) {
	if len(effects) == 0 {
		return
	}
	row, err := e.store.GetTurn(turnID)
	if err != nil {
		return
	}
	ap := effectApply{state: SandboxStateOfTurn(e.store, row), derived: row.SandboxState == ""}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.roster == nil || e.roster.MCP == nil {
		return
	}
	for i := range effects {
		if effects[i].State != journal.EffectPending {
			continue
		}
		if cfg, ok := e.roster.MCP.Servers[effects[i].Server]; ok {
			effects[i].CheckRule = e.applySandboxCheck(ap, e.roster, cfg)
		}
	}
}

// EffectRecords is the wire form of a set's effects: each effect's state, the
// failed rule of a skipped one, any acknowledgement, and its arguments, its
// pinned definition and its stored reply as bounded content, a content
// reference when over wire.MaxInlineBytes (v9 delta, section 10).
func EffectRecords(tx *journal.Tx, set journal.EffectSet) ([]wire.EffectResult, error) {
	out := make([]wire.EffectResult, len(set.Effects))
	for i, f := range set.Effects {
		r := wire.EffectResult{
			EffectID: f.ID, Server: f.Server, ServerIdentity: f.ServerIdentity, Tool: f.Tool, Pin: f.PinSHA256,
			State: f.State, Rule: f.SkippedRule, Acknowledged: f.AckState,
		}
		for _, c := range []struct {
			sha string
			dst **wire.BoundedContent
			opt bool
		}{{f.ArgsSHA256, &r.Arguments, false}, {f.PinSHA256, &r.Definition, true}, {f.ReplySHA256, &r.Result, false}} {
			if c.sha == "" {
				continue
			}
			body, err := tx.Content(c.sha)
			if err != nil {
				if c.opt && errors.Is(err, journal.ErrNoSuchContent) {
					continue
				}
				return nil, fmt.Errorf("effect %s content %s: %w", f.ID, c.sha, err)
			}
			bc := wire.NewBoundedContent(c.sha, body)
			*c.dst = &bc
		}
		out[i] = r
	}
	return out, nil
}

// withEffects adds the effect set's present state to a reply, sending nothing.
func (e *Engine) withEffects(turnID string, reply wire.ApplyReply) (wire.ApplyReply, error) {
	var set journal.EffectSet
	var recs []wire.EffectResult
	if err := e.store.Tx(func(tx *journal.Tx) (err error) {
		if set, err = tx.EffectSet(turnID); err != nil {
			return err
		}
		recs, err = EffectRecords(tx, set)
		return err
	}); err != nil {
		return wire.ApplyReply{}, fmt.Errorf("engine: effect set: %w", err)
	}
	return effectsReply(set, recs, reply), nil
}

func effectsReply(set journal.EffectSet, recs []wire.EffectResult, reply wire.ApplyReply) wire.ApplyReply {
	reply.EffectsState = set.State()
	reply.Effects = recs
	if reply.State == "" {
		reply.State = reply.EffectsState
	}
	return reply
}

// stoppingEffect returns the set's stopping effect: the effect that is
// skipped, failed or uncertain and not acknowledged.
func stoppingEffect(set journal.EffectSet) (journal.Effect, bool) {
	for _, f := range set.Effects {
		switch f.State {
		case journal.EffectSkipped, journal.EffectFailed, journal.EffectUncertain:
			if !f.Acknowledged() {
				return f, true
			}
		}
	}
	return journal.Effect{}, false
}

// acknowledgeStopping journals the human's acknowledgement of the stopping
// effect continueAfter names. A set that is no longer stopped at that effect
// is refused and nothing is journaled.
func (e *Engine) acknowledgeStopping(turnID, continueAfter string) error {
	err := e.store.Tx(func(tx *journal.Tx) error {
		set, err := tx.EffectSet(turnID)
		if err != nil {
			return err
		}
		if set.State() != journal.EffectSetStopped {
			return errContinueAfter
		}
		stopping, ok := stoppingEffect(set)
		if !ok || stopping.ID != continueAfter {
			return errContinueAfter
		}
		return tx.AcknowledgeEffect(stopping.ID, stopping.State)
	})
	if errors.Is(err, errContinueAfter) {
		r := notAppliable("continue_after")
		r.TurnID = strPtr(turnID)
		return r
	}
	if err != nil {
		return fmt.Errorf("engine: journal effect acknowledgement: %w", err)
	}
	return nil
}

var errContinueAfter = errors.New("continue_after does not name the stopping effect")

// applyEffects runs the effect phase for turnID and returns the reply with
// the set's state after it. A continueAfter is acknowledged first, unless the
// set is already final. It returns when no effect is eligible or one ends in
// anything but done.
func (e *Engine) applyEffects(row *journal.TurnRow, workspace, continueAfter string, reply wire.ApplyReply) (wire.ApplyReply, error) {
	turnID := row.ID
	// The apply's instances end with the apply, however it ends.
	if end := e.mcp.EndApply; end != nil {
		defer end(turnID)
	}
	ap := effectApply{
		workspace: workspace,
		state:     SandboxStateOfTurn(e.store, row),
		derived:   row.SandboxState == "",
	}
	// The staging author is resolved against the run the turn belongs to, not
	// the roster this engine started with; a deliberate preset's author is its
	// integrator.
	e.mu.Lock()
	eff, effErr := e.manifestEffective(row)
	e.mu.Unlock()
	if effErr == nil {
		ap.author = eff.Preset.Author
		if eff.Preset.Mode == config.ModeDeliberate {
			ap.author = eff.Preset.DeliberateIntegrator()
		}
	}
	if ap.workspace == "" {
		if conv, err := e.store.GetConversation(row.ConversationID); err == nil && conv.Workspace != nil {
			ap.workspace = *conv.Workspace
		}
	}
	if continueAfter != "" {
		var cur journal.EffectSet
		if err := e.store.Tx(func(tx *journal.Tx) (err error) {
			cur, err = tx.EffectSet(turnID)
			return err
		}); err != nil {
			return wire.ApplyReply{}, fmt.Errorf("engine: effect set: %w", err)
		}
		if !journal.EffectSetFinal(cur.State()) {
			if err := e.acknowledgeStopping(turnID, continueAfter); err != nil {
				return wire.ApplyReply{}, err
			}
			if e.crashAt(EffectCrashAfterAck) {
				return wire.ApplyReply{}, errEffectCrash
			}
		}
	}
	for {
		var set journal.EffectSet
		if err := e.store.Tx(func(tx *journal.Tx) (err error) {
			set, err = tx.EffectSet(turnID)
			return err
		}); err != nil {
			return wire.ApplyReply{}, fmt.Errorf("engine: effect set: %w", err)
		}
		eff, ok := set.Eligible()
		if !ok {
			return e.withEffects(turnID, reply)
		}
		stopped, err := e.applyOneEffect(ap, set, eff)
		if err != nil {
			return wire.ApplyReply{}, err
		}
		if stopped {
			return e.withEffects(turnID, reply)
		}
		if e.crashAt(EffectCrashAfterOutcome) {
			return wire.ApplyReply{}, errEffectCrash
		}
	}
}

// effectApply is what an apply's calls carry beyond the effect: the
// conversation's workspace root and the author whose turn staged the effects,
// which key an apply instance's state directory.
type effectApply struct {
	workspace, author string
	// state is the turn's sandbox state, recorded or derived; derived says it
	// is derived because the turn is from before the migration.
	state   string
	derived bool
}

// applyOneEffect checks, dispatches and sends the eligible effect and
// journals its outcome. It reports whether the run stops: true for a skipped
// effect and for any outcome but done.
func (e *Engine) applyOneEffect(ap effectApply, set journal.EffectSet, eff journal.Effect) (bool, error) {
	rule, revision := e.effectApplyChecks(ap, set, eff)
	if rule != "" {
		return true, e.skipEffect(eff.ID, rule)
	}
	e.mu.Lock()
	var cfg config.MCPServer
	have := false
	if e.roster != nil && e.roster.MCP != nil {
		cfg, have = e.roster.MCP.Servers[eff.Server]
	}
	e.mu.Unlock()
	switch {
	case !have:
		return true, e.skipEffect(eff.ID, effectRuleNoServer)
	case e.mcp.Call == nil:
		return true, e.skipEffect(eff.ID, effectRuleNoTransport)
	}

	// The intent to send is journaled durably, in the transaction that checks
	// the effect is still the eligible one, before anything leaves the engine.
	var args []byte
	err := e.store.Tx(func(tx *journal.Tx) error {
		if err := tx.DispatchEffect(eff.ID); err != nil {
			return err
		}
		var err error
		args, err = tx.Content(eff.ArgsSHA256)
		return err
	})
	if errors.Is(err, journal.ErrEffectNotEligible) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("engine: journal effect dispatch: %w", err)
	}
	if e.crashAt(EffectCrashAfterDispatch) {
		return false, errEffectCrash
	}

	timeout := time.Duration(config.DefaultMCPTimeoutS) * time.Second
	if cfg.TimeoutS != nil {
		timeout = time.Duration(*cfg.TimeoutS) * time.Second
	}
	// The call is also cancelled when the engine stops, so no effect call
	// outlives the run.
	base, stop := e.mcpContext()
	defer stop()
	ctx, cancel := context.WithTimeout(base, timeout)
	// The apply instance of a local server runs in the turn's state, which the
	// check passed for; a remote server's call carries none.
	state := ap.state
	if cfg.Transport != config.MCPTransportStdio {
		state = ""
	}
	// The revision is the one the apply-time listing gives; none is made here.
	reply := e.mcp.Call(ctx, MCPCallRequest{
		Server: eff.Server, Config: cfg, Tool: eff.Tool, Args: args, Revision: revision,
		Identity: eff.ServerIdentity, Pin: eff.PinSHA256,
		TurnID: eff.TurnID, Participant: "apply", Owner: "apply:" + eff.TurnID,
		WorkspaceRoot: ap.workspace, Author: ap.author, SandboxState: state,
	})
	cancel()
	e.noteMCPContainment(eff.Server, reply)
	if e.crashAt(EffectCrashAfterSend) {
		return false, errEffectCrash
	}

	state, body := e.effectOutcome(reply)
	err = e.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordEffectOutcome(eff.ID, state, body)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("engine: journal effect outcome: %w", err)
	}
	return state != journal.EffectDone, nil
}

// skipEffect journals an effect skipped by the failed rule.
func (e *Engine) skipEffect(effectID, rule string) error {
	if err := e.store.Tx(func(tx *journal.Tx) error { return tx.MarkEffectSkipped(effectID, rule) }); err != nil {
		return fmt.Errorf("engine: journal skipped effect: %w", err)
	}
	return nil
}

// effectOutcome is the state a sent effect ends in and the reply stored with
// it. A reply the server marked an error, a protocol error and a request for
// input are failed. A timeout, a dropped connection, a malformed reply, a
// reply over the message bound, a deferral to a task and a call that may not
// have left are uncertain and store nothing. A reply is stored whole, scrubbed
// of credentials, whatever its size: the tools' result bound does not apply.
func (e *Engine) effectOutcome(reply mcp.CallReply) (string, []byte) {
	bound := e.mcpMaxMessageBytes()
	// An effect in flight on an instance not confirmed gone is uncertain
	// whatever the reply was: the server may still be running.
	if errors.Is(reply.Err, mcp.ErrContainmentUnverified) || errors.Is(reply.CancelErr, mcp.ErrContainmentUnverified) {
		return journal.EffectUncertain, nil
	}
	// The apply-time listing has found a usable token; one that becomes
	// unusable before the send, or a reply that the token lacks a scope, is
	// known to the engine and is not uncertain. The effect has been
	// dispatched, so it cannot be skipped: it is failed (section 5: a reply
	// the server marked an error), and the stored reply names why. Nothing is
	// sent again and no login is opened.
	if _, msg, ok := mcpLoginFailure(reply.Err); ok {
		return journal.EffectFailed, e.mcpScrub([]byte(msg))
	}
	switch reply.Kind {
	case mcp.CallResult, mcp.CallServerError:
		body := e.mcpScrub([]byte(reply.Rendered.Text))
		if len(body) > bound {
			return journal.EffectUncertain, nil
		}
		if body == nil {
			body = []byte{}
		}
		if reply.Kind == mcp.CallServerError {
			return journal.EffectFailed, body
		}
		return journal.EffectDone, body
	case mcp.CallInputRequired:
		body := e.mcpScrub([]byte("the server asked for input; the engine supplies none and the call is over: " + string(reply.Result)))
		if len(body) > bound {
			return journal.EffectUncertain, nil
		}
		return journal.EffectFailed, body
	case mcp.CallProtocolError:
		msg := "no error object"
		if reply.Error != nil {
			msg = fmt.Sprintf("%d %s", reply.Error.Code, reply.Error.Message)
			if len(reply.Error.Data) > 0 {
				msg += " " + string(reply.Error.Data)
			}
		}
		body := e.mcpScrub([]byte("the server answered with a protocol error: " + msg))
		if len(body) > bound {
			return journal.EffectUncertain, nil
		}
		return journal.EffectFailed, body
	}
	return journal.EffectUncertain, nil
}
