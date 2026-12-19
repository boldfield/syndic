package engine

import (
	"errors"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// ConversationSandboxChange is a conversation_sandbox request whose form has
// been judged (v26 delta, section 3, step 1). A nil OptOut reads.
type ConversationSandboxChange struct {
	ID     string
	OptOut *bool
}

// TurnSandboxState is the sandbox state a turn submitted now would be
// recorded with, from the roster's exec settings and the conversation's
// opt-out (v26 delta, section 4, the table): "none" under sandbox = "none";
// under "required", "none" exactly when the roster's key is true and the
// opt-out is set, and "required" otherwise.
func TurnSandboxState(ex config.ExecSettings, optOut bool) string {
	switch {
	case ex.Sandbox == config.ExecSandboxNone:
		return journal.TurnSandboxNone
	case ex.ConversationOptOut && optOut:
		return journal.TurnSandboxNone
	}
	return journal.TurnSandboxRequired
}

// turnSandbox decides the sandbox state a turn being created in tx is
// recorded with, from the roster's exec settings and the conversation's
// stored opt-out (v26 delta, section 4). notApplied is true under the table's
// last row: sandbox = "required", the key false, and a stored opt-out. A
// conversation created by this submit has no opt-out. e.mu is held.
func (e *Engine) turnSandbox(tx *journal.Tx, convID string) (state string, notApplied bool, err error) {
	cur, err := tx.ConversationSandbox(convID)
	if err != nil {
		return "", false, err
	}
	ex := e.execSettings()
	state = TurnSandboxState(ex, cur.OptOut)
	notApplied = ex.Sandbox == config.ExecSandboxRequired && !ex.ConversationOptOut && cur.OptOut
	return state, notApplied, nil
}

// sandboxReplyMembers are the two members a submit reply carries for a turn
// recorded with state and notApplied: "none" only for none, and nothing for a
// turn recorded before the state existed (empty state).
func sandboxReplyMembers(state string, notApplied bool) (string, bool) {
	if state == journal.TurnSandboxNone {
		return journal.TurnSandboxNone, notApplied
	}
	return "", notApplied
}

// execSettings is the roster's exec settings, the defaults before a roster is
// loaded. e.mu is held.
func (e *Engine) execSettings() config.ExecSettings {
	if e.roster == nil {
		return (*config.ExecConfig)(nil).Settings()
	}
	return e.roster.ExecSettings()
}

// ConversationSandbox serves conversation_sandbox after its form has passed
// (v26 delta, section 3). A set is decided under the engine's lock, the one a
// submit holds while it decides and creates its turn, in the order the
// section gives, and stores nothing when it is refused. A read is refused only
// for a conversation that does not exist.
func (e *Engine) ConversationSandbox(req ConversationSandboxChange) (wire.ConversationSandboxReply, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	ex := e.execSettings()
	reply := func(state journal.ConversationSandbox) wire.ConversationSandboxReply {
		return wire.ConversationSandboxReply{
			ConversationID: req.ID,
			OptOut:         state.OptOut,
			Seq:            state.Seq,
			Permitted:      ex.ConversationOptOut,
			RosterSandbox:  ex.Sandbox,
			NextTurn:       TurnSandboxState(ex, state.OptOut),
		}
	}
	if req.OptOut == nil {
		state, err := e.store.ConversationSandbox(req.ID)
		if err != nil {
			return wire.ConversationSandboxReply{}, sandboxLookupError(err)
		}
		return reply(state), nil
	}
	if e.stopping {
		return wire.ConversationSandboxReply{}, refusal(wire.ErrorCodeStopping)
	}
	optOut := *req.OptOut
	var out wire.ConversationSandboxReply
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if _, err := tx.ConversationSandbox(req.ID); err != nil {
			return sandboxLookupError(err)
		}
		if optOut && !ex.ConversationOptOut {
			return refusal(wire.ErrorCodeSandboxOptOutNotPermitted)
		}
		if e.open != nil {
			row, err := tx.GetTurn(e.open.id)
			if err != nil {
				return err
			}
			if row.ConversationID == req.ID {
				return busyRefusal(busyTurn, e.open.id)
			}
		}
		change, err := tx.ChangeConversationSandbox(req.ID, optOut)
		if err != nil {
			return err
		}
		if change.Written {
			if err := emit("", wire.EventKindConversationSandboxChanged, wire.EvConversationSandboxChanged{
				ConversationID: req.ID, OptOut: optOut, Seq: change.Seq,
			}); err != nil {
				return err
			}
		}
		out = reply(journal.ConversationSandbox{OptOut: optOut, Seq: change.Seq})
		return nil
	})
	if err != nil {
		return wire.ConversationSandboxReply{}, err
	}
	return out, nil
}

// sandboxLookupError is not_found for an id no conversation has, a prefix
// included, and err otherwise.
func sandboxLookupError(err error) error {
	if errors.Is(err, journal.ErrNoSuchContent) {
		return refusal(wire.ErrorCodeNotFound)
	}
	return err
}
