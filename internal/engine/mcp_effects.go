package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
)

// Staging of an author's call to an effect tool (v9 delta, section 5). Nothing
// is sent to the server: the deterministic checks and the pre-send checks run,
// no referee runs, and the call is recorded in the turn's effect list, in call
// order, to run only if the candidate is approved and the human applies it.

// mcpDefaultMaxEffects is mcp.max_effects for a roster with no [mcp] table.
const mcpDefaultMaxEffects = 8

// stagedEffect is one staged effect: the server and its identity, the tool and
// its pin from the turn's pin file, and the arguments as canonical JSON with
// their SHA-256.
type stagedEffect struct {
	ID              string
	Server          string
	ServerIdentity  string
	Tool            string
	Pin             string
	Arguments       []byte
	ArgumentsSHA256 string
}

// stagedEffectsHash is the effects hash the candidate binds: the hash of the
// effects document for the staged list in call order, or "" with none staged.
func stagedEffectsHash(staged []stagedEffect) (string, error) {
	effects := make([]mcp.Effect, len(staged))
	for i, s := range staged {
		effects[i] = mcp.Effect{
			ID: s.ID, Server: s.Server, Identity: s.ServerIdentity,
			Tool: s.Tool, Pin: s.Pin, ArgumentsSHA256: s.ArgumentsSHA256,
		}
	}
	return mcp.EffectsHash(effects)
}

// mcpMaxEffects is mcp.max_effects. e.mu is held.
func (e *Engine) mcpMaxEffects() int {
	if e.roster != nil && e.roster.MCP != nil && e.roster.MCP.MaxEffects != nil {
		return *e.roster.MCP.MaxEffects
	}
	return mcpDefaultMaxEffects
}

// mcpHasEffectTool reports whether caller holds an effect tool in the turn.
// e.mu is held.
func (e *Engine) mcpHasEffectTool(t *openTurn, caller string) bool {
	if t.mcp == nil {
		return false
	}
	for _, grants := range [][]string{t.eff.Preset.Tools, t.eff.Preset.ReviewerTools} {
		for _, en := range e.mcpEntries(t, grants, caller) {
			if t.mcp.offered[mcp.Tool{Server: en.Server, Tool: en.Tool}].class == config.MCPClassEffect {
				return true
			}
		}
	}
	return false
}

// mcpEffectDefs is the definition of unstage_effect when the author holds an
// effect tool, placed after the other engine tools. e.mu is held.
func (e *Engine) mcpEffectDefs(t *openTurn, caller string) []transport.Tool {
	if caller != t.author || !e.mcpHasEffectTool(t, caller) {
		return nil
	}
	def, _, ok := tools.Lookup(tools.NameUnstageEffect)
	if !ok {
		return nil
	}
	return []transport.Tool{def}
}

// mcpStageResult journals an executed result against the accepted call.
func (e *Engine) mcpStageResult(call journal.ToolCall, lim tools.CallLimit, msg string) (tools.Result, error) {
	body := []byte(msg)
	if err := e.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordToolResultWith(call.ID, journal.ToolCallExecuted, body, "", lim.Members())
		return err
	}); err != nil {
		return tools.Result{}, fmt.Errorf("journal result of call %s: %w", call.ID, err)
	}
	return tools.Result{Content: body}, nil
}

// mcpStageRefusal journals the fixed refusal of a staging call whose
// acknowledgement is over the limit in force: nothing was staged. The refusal
// is delivered whatever the limit is.
func (e *Engine) mcpStageRefusal(call journal.ToolCall, lim tools.CallLimit, res tools.Result) (tools.Result, error) {
	if err := e.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordToolResultWith(call.ID, journal.ToolCallError, res.Content, res.ErrorCode, lim.Members())
		return err
	}); err != nil {
		return tools.Result{}, fmt.Errorf("journal result of call %s: %w", call.ID, err)
	}
	return res, nil
}

// mcpStageEffect is the effect of a call by the author to the effect tool en.
func (e *Engine) mcpStageEffect(t *openTurn, caller, attemptID string, en mcp.Entry, hook func(turnID, attemptID, name string), byIndex bool) toolEffect {
	return func(call journal.ToolCall, lim tools.CallLimit, args json.RawMessage, recheck func() error) (tools.Result, error) {
		if hook != nil {
			hook(t.id, attemptID, call.Name)
			if err := recheck(); err != nil {
				return tools.Result{}, err
			}
		}
		if caller != t.author {
			return e.mcpToolError(call, lim, mcpErrNotOffered, "tool %s of server %s is not offered to you in this turn", en.Tool, en.Server)
		}
		chk, refusal := e.mcpDeterministicChecks(t, caller, en, args)
		if refusal != nil {
			if byIndex && refusal.code == mcpErrArgsInvalid {
				refusal.msg += mcpSchemaHint
			}
			return e.mcpToolError(call, lim, refusal.code, "%s", refusal.msg)
		}
		if chk.offered.identity == "" {
			return e.mcpToolError(call, lim, mcpErrNoIdentity, "server %s has no recorded identity for this turn", en.Server)
		}
		if v := e.mcpPresendCheck(t, chk.cfg, chk.canon); !v.Allowed {
			return e.mcpToolError(call, lim, mcpErrRefused, "the call was refused by the %s check: %s", v.Rule, v.Reason)
		}
		if err := recheck(); err != nil {
			return tools.Result{}, err
		}
		sum := sha256.Sum256(chk.canon)
		e.mu.Lock()
		limit := e.mcpMaxEffects()
		if len(t.effects) >= limit {
			e.mu.Unlock()
			return e.mcpToolError(call, lim, mcpErrEffectLimit, "no more effects may be staged: the bound of %d has been reached (mcp.max_effects)", limit)
		}
		id := fmt.Sprintf("e%d", t.effectSeq+1)
		ack := fmt.Sprintf("Staged as %s. Nothing was sent: the call will run only if the candidate is approved and the human applies it. To remove it, call %s with effect_id %q.", id, tools.NameUnstageEffect, id)
		if res, over := tools.FitAcknowledgement(lim, []byte(ack)); over {
			e.mu.Unlock()
			return e.mcpStageRefusal(call, lim, res)
		}
		t.effectSeq++
		t.effects = append(t.effects, stagedEffect{
			ID: id, Server: en.Server, ServerIdentity: chk.offered.identity, Tool: en.Tool,
			Pin: chk.offered.pin, Arguments: chk.canon, ArgumentsSHA256: hex.EncodeToString(sum[:]),
		})
		e.mu.Unlock()
		return e.mcpStageResult(call, lim, ack)
	}
}

// mcpUnstageEffect is the effect of unstage_effect: it removes the staged
// effect with the given id so that it will not run. Ids are not reused.
func (e *Engine) mcpUnstageEffect(t *openTurn, attemptID string, hook func(turnID, attemptID, name string)) toolEffect {
	return func(call journal.ToolCall, lim tools.CallLimit, args json.RawMessage, recheck func() error) (tools.Result, error) {
		if hook != nil {
			hook(t.id, attemptID, call.Name)
			if err := recheck(); err != nil {
				return tools.Result{}, err
			}
		}
		var in struct {
			EffectID string `json:"effect_id"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return e.mcpToolError(call, lim, tools.ErrCodeBadArguments, "invalid arguments: %v", err)
		}
		ack := fmt.Sprintf("Effect %s is removed and will not run.", in.EffectID)
		e.mu.Lock()
		idx := -1
		for i, s := range t.effects {
			if s.ID == in.EffectID {
				idx = i
				break
			}
		}
		if idx < 0 {
			e.mu.Unlock()
			return e.mcpToolError(call, lim, mcpErrNoSuchEffect, "no effect %q is staged", in.EffectID)
		}
		if res, over := tools.FitAcknowledgement(lim, []byte(ack)); over {
			e.mu.Unlock()
			return e.mcpStageRefusal(call, lim, res)
		}
		t.effects = append(t.effects[:idx:idx], t.effects[idx+1:]...)
		e.mu.Unlock()
		return e.mcpStageResult(call, lim, ack)
	}
}

// promptEffects is the staged effect list as a reviewer's request carries it:
// each effect with the pinned definition of its tool and its arguments. The
// definition is the turn's, which is the one the effect's pin names.
func (t *openTurn) promptEffects() []prompt.Effect {
	if len(t.effects) == 0 {
		return nil
	}
	out := make([]prompt.Effect, len(t.effects))
	for i, s := range t.effects {
		var def []byte
		if t.mcp != nil {
			def = t.mcp.offered[mcp.Tool{Server: s.Server, Tool: s.Tool}].bytes
		}
		out[i] = prompt.Effect{ID: s.ID, Server: s.Server, Tool: s.Tool, Definition: def, Arguments: s.Arguments}
	}
	return out
}

// effectInputs is the staged list as the journal stores it.
func (t *openTurn) effectInputs() []journal.EffectInput {
	out := make([]journal.EffectInput, len(t.effects))
	for i, s := range t.effects {
		out[i] = journal.EffectInput{Server: s.Server, ServerIdentity: s.ServerIdentity, Tool: s.Tool, PinSHA256: s.Pin, Args: s.Arguments}
	}
	return out
}

// storeEffectSetIn gives a turn that has become terminal, approved or
// overridden, with staged effects its effect set, with the canary set as it
// now stands (v9 delta, section 5, "After approval"). e.mu is held.
func (e *Engine) storeEffectSetIn(tx *journal.Tx, t *openTurn, state string) error {
	if len(t.effects) == 0 {
		return nil
	}
	switch state {
	case StateApproved, StateOverridden:
	case StateIncomplete:
		// An override acts on a turn that has already left the registry,
		// taking the staged effects and the canary set with it, so an
		// incomplete turn with a candidate stores its set now, as it would be
		// after override.
		turn, err := tx.GetTurn(t.id)
		if err != nil {
			return err
		}
		if turn.CandidateID == "" {
			return nil
		}
	default:
		return nil
	}
	canary := tools.CanarySet{}.Bytes()
	if t.screener != nil {
		canary = t.screener.CanarySet().Bytes()
	}
	if _, err := tx.CreateEffectSet(t.id, canary, t.effectInputs()); err != nil {
		return fmt.Errorf("store effect set: %w", err)
	}
	// The pinned definition of each effect is kept under its pin, so a client
	// reads what was approved after the pin file has changed.
	for _, f := range t.promptEffects() {
		if len(f.Definition) == 0 {
			continue
		}
		if _, err := tx.StoreContent(f.Definition); err != nil {
			return fmt.Errorf("store effect definition: %w", err)
		}
	}
	return nil
}
