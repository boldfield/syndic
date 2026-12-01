package engine

import (
	"errors"
	"fmt"
	"log"

	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// Names carried in the detail of a busy refusal: the engine runs one turn or
// one apply at a time (v5 delta section 6, "Exclusive access"), and the
// refusal says which is open.
const (
	busyTurn  = "turn"
	busyApply = "apply"
)

// busyRefusal is the busy refusal for an open turn or apply.
func busyRefusal(kind, turnID string) *wire.Error {
	busy := refusal(wire.ErrorCodeBusy)
	busy.TurnID = strPtr(turnID)
	busy.Detail = strPtr(kind)
	return busy
}

func notAppliable(detail string) *wire.Error {
	r := refusal(wire.ErrorCodeNotAppliable)
	r.Detail = strPtr(detail)
	return r
}

// changePaths is the wire form of a change set's per-path outcomes.
func changePaths(paths []journal.ChangeSetPath) []wire.ChangePath {
	out := make([]wire.ChangePath, len(paths))
	for i, p := range paths {
		out[i] = wire.ChangePath{Path: p.Path, Outcome: p.Outcome}
	}
	return out
}

// appliable is what a turn offers to apply or discard: its change set, its
// effect set, or both.
type appliable struct {
	row *journal.TurnRow
	cs  *journal.ChangeSet
	fx  *journal.EffectSet
}

// appliableOf returns the turn's row, change set and effect set, or a
// refusal when the turn has neither. e.mu is held.
func (e *Engine) appliableOf(turnID string) (appliable, error) {
	row, err := e.store.GetTurn(turnID)
	switch {
	case errors.Is(err, journal.ErrTurnNotFound):
		r := refusal(wire.ErrorCodeNotFound)
		r.TurnID = strPtr(turnID)
		return appliable{}, r
	case err != nil:
		return appliable{}, fmt.Errorf("engine: get turn: %w", err)
	}
	a := appliable{row: row}
	cs, err := e.store.ChangeSetForTurn(turnID)
	switch {
	case errors.Is(err, journal.ErrNoChangeSet):
	case err != nil:
		return appliable{}, fmt.Errorf("engine: get change set: %w", err)
	default:
		a.cs = &cs
	}
	err = e.store.Tx(func(tx *journal.Tx) error {
		set, err := tx.EffectSet(turnID)
		if err != nil {
			return err
		}
		a.fx = &set
		return nil
	})
	if err != nil && !errors.Is(err, journal.ErrNoEffectSet) {
		return appliable{}, fmt.Errorf("engine: get effect set: %w", err)
	}
	if a.cs == nil && a.fx == nil {
		r := notAppliable("no_change_set")
		r.TurnID = strPtr(turnID)
		return appliable{}, r
	}
	return a, nil
}

// Apply writes an approved or overridden turn's change set to its workspace
// and then runs its effects in order, each once. The engine runs one turn or
// one apply at a time: Apply is refused busy while a turn or another apply is
// open, and Submit while an apply runs, from the first file to the last
// effect. The marker is set and e.mu released before any work, so a
// concurrent request sees it and is refused rather than waiting. Nothing is
// retried or written on its own; an apply on an applied change set writes
// nothing.
func (e *Engine) Apply(turnID string) (wire.ApplyReply, error) {
	return e.ApplyAfter(turnID, "")
}

// ApplyAfter is Apply with the human's continue_after: the id of the stopping
// effect of a stopped effect set, acknowledged before the effect phase goes on
// (v9 delta section 5, "A stopped set"). Naming any other effect is refused
// and nothing is written or sent. On a final set it is ignored.
func (e *Engine) ApplyAfter(turnID, continueAfter string) (wire.ApplyReply, error) {
	e.mu.Lock()
	if err := e.exclusiveCheck(); err != nil {
		e.mu.Unlock()
		return wire.ApplyReply{}, err
	}
	a, err := e.appliableOf(turnID)
	if err != nil {
		e.mu.Unlock()
		return wire.ApplyReply{}, err
	}
	row := a.row
	if row.TerminalState != StateApproved && row.TerminalState != StateOverridden {
		e.mu.Unlock()
		r := notAppliable("not_approved")
		r.TurnID = strPtr(turnID)
		return wire.ApplyReply{}, r
	}
	if a.cs != nil && a.cs.State == journal.ChangeSetDiscarded {
		e.mu.Unlock()
		r := notAppliable("discarded")
		r.TurnID = strPtr(turnID)
		return wire.ApplyReply{}, r
	}
	if continueAfter != "" && a.fx != nil && !journal.EffectSetFinal(a.fx.State()) {
		if stopping, ok := stoppingEffect(*a.fx); a.fx.State() != journal.EffectSetStopped || !ok || stopping.ID != continueAfter {
			e.mu.Unlock()
			r := notAppliable("continue_after")
			r.TurnID = strPtr(turnID)
			return wire.ApplyReply{}, r
		}
	}
	var workspace string
	if a.cs != nil {
		if workspace, err = e.workspaceOf(row); err != nil {
			e.mu.Unlock()
			return wire.ApplyReply{}, err
		}
	}
	e.applying = turnID
	hook := e.beforeApply
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.applying = ""
		e.mu.Unlock()
	}()

	if hook != nil {
		hook(turnID)
	}
	var reply wire.ApplyReply
	if a.cs != nil {
		if reply, err = e.applyChangeSet(turnID, workspace, *a.cs, row.TerminalState == StateOverridden); err != nil {
			return wire.ApplyReply{}, err
		}
	} else {
		reply.Paths = []wire.ChangePath{}
	}
	// The effect phase begins only if there is no change set or its state is
	// now applied; otherwise no effect runs and every effect keeps its state.
	if a.fx != nil && (a.cs == nil || reply.State == journal.ChangeSetApplied) {
		return e.applyEffects(row, workspace, continueAfter, reply)
	}
	if a.fx != nil {
		return e.withEffects(turnID, reply)
	}
	return reply, nil
}

// applyChangeSet is the file phase of an apply (v5 delta section 6).
func (e *Engine) applyChangeSet(turnID, workspace string, cs journal.ChangeSet, overridden bool) (wire.ApplyReply, error) {
	res, err := e.store.ApplyChangeSet(workspace, cs.ID, overridden)
	// The store journals the apply events itself, outside the hub's
	// transaction; hand them to the live subscribers, whatever the outcome.
	if ferr := e.hub.Flush(); ferr != nil && err == nil {
		err = fmt.Errorf("publish apply events: %w", ferr)
	}
	var changed *journal.BaseChangedError
	switch {
	case errors.As(err, &changed):
		r := refusal(wire.ErrorCodeBaseChanged)
		r.TurnID = strPtr(turnID)
		for _, p := range changed.Paths {
			r.Paths = append(r.Paths, p.Path)
		}
		return wire.ApplyReply{}, r
	case errors.Is(err, journal.ErrWorkspaceMissing):
		r := refusal(wire.ErrorCodeWorkspaceMissing)
		r.TurnID = strPtr(turnID)
		return wire.ApplyReply{}, r
	case errors.Is(err, journal.ErrChangeSetState):
		r := notAppliable("state")
		r.TurnID = strPtr(turnID)
		return wire.ApplyReply{}, r
	case err != nil:
		return wire.ApplyReply{}, fmt.Errorf("engine: apply: %w", err)
	}
	return wire.ApplyReply{State: res.State, Paths: changePaths(res.Paths)}, nil
}

// Discard moves an appliable, partial or conflict change set to discarded,
// and an appliable, resumable or stopped effect set with it. It changes no
// path outcome or effect state, never rolls back an applied file and deletes
// nothing: the change set, its bases and diffs stay as the evidence the
// reviewers saw.
func (e *Engine) Discard(turnID string) (wire.DiscardReply, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.exclusiveCheck(); err != nil {
		return wire.DiscardReply{}, err
	}
	if e.open != nil && e.open.id == turnID {
		return wire.DiscardReply{}, busyRefusal(busyTurn, e.open.id)
	}
	a, err := e.appliableOf(turnID)
	if err != nil {
		return wire.DiscardReply{}, err
	}
	csOK := a.cs != nil
	if csOK {
		switch a.cs.State {
		case journal.ChangeSetAppliable, journal.ChangeSetPartial, journal.ChangeSetConflict:
		default:
			csOK = false
		}
	}
	fxOK := a.fx != nil
	if fxOK {
		switch a.fx.State() {
		case journal.EffectSetAppliable, journal.EffectSetResumable, journal.EffectSetStopped:
		default:
			fxOK = false
		}
	}
	if !csOK && !fxOK {
		state := ""
		switch {
		case a.cs != nil:
			state = a.cs.State
		case a.fx != nil:
			state = a.fx.State()
		}
		r := notAppliable(state)
		r.TurnID = strPtr(turnID)
		return wire.DiscardReply{}, r
	}
	err = e.tx(func(tx *journal.Tx, _ hub.Emit) error {
		if csOK {
			if err := tx.DiscardChangeSet(a.cs.ID); err != nil {
				return err
			}
		}
		if fxOK {
			return tx.DiscardEffectSet(turnID)
		}
		return nil
	})
	if errors.Is(err, journal.ErrChangeSetState) {
		return wire.DiscardReply{}, notAppliable("state")
	}
	if err != nil {
		return wire.DiscardReply{}, fmt.Errorf("engine: discard: %w", err)
	}
	reply := wire.DiscardReply{Paths: []wire.ChangePath{}}
	if a.cs != nil {
		after, err := e.store.GetChangeSet(a.cs.ID)
		if err != nil {
			return wire.DiscardReply{}, fmt.Errorf("engine: discard: %w", err)
		}
		reply.State, reply.Paths = after.State, changePaths(after.Paths)
	}
	if a.fx != nil {
		var set journal.EffectSet
		if err := e.store.Tx(func(tx *journal.Tx) (err error) {
			set, err = tx.EffectSet(turnID)
			return err
		}); err != nil {
			return wire.DiscardReply{}, fmt.Errorf("engine: discard: %w", err)
		}
		reply.EffectsState = set.State()
		if a.cs == nil {
			reply.State = reply.EffectsState
		}
	}
	return reply, nil
}

// exclusiveCheck refuses a request that needs the engine to itself while a
// turn or an apply is open. e.mu is held.
func (e *Engine) exclusiveCheck() error {
	switch {
	case !e.started:
		return errors.New("engine: not started")
	case e.stopping:
		return refusal(wire.ErrorCodeStopping)
	case e.applying != "":
		return busyRefusal(busyApply, e.applying)
	case e.open != nil:
		return busyRefusal(busyTurn, e.open.id)
	}
	return nil
}

// workspaceOf returns the workspace of the turn's conversation, or the
// workspace_missing refusal when it has none. e.mu is held.
func (e *Engine) workspaceOf(row *journal.TurnRow) (string, error) {
	conv, err := e.store.GetConversation(row.ConversationID)
	if err != nil {
		return "", fmt.Errorf("engine: get conversation: %w", err)
	}
	if conv.Workspace == nil || *conv.Workspace == "" {
		r := refusal(wire.ErrorCodeWorkspaceMissing)
		r.TurnID = strPtr(row.ID)
		return "", r
	}
	return *conv.Workspace, nil
}

// recoverApplies classifies every apply a crash left unfinished. It records
// each path's outcome and the recovered state in the journal and writes
// nothing to any workspace; the human decides whether to apply again. A
// conversation whose workspace is gone or was never set is left as it is: it
// cannot be classified, and a later apply reports workspace_missing. e.mu is
// held.
func (e *Engine) recoverApplies() error {
	unfinished, err := e.store.UnfinishedApplies()
	if err != nil {
		return fmt.Errorf("list unfinished applies: %w", err)
	}
	for _, u := range unfinished {
		if u.Workspace == "" {
			continue
		}
		res, err := e.store.RecoverApply(u.Workspace, u.ChangeSetID)
		if errors.Is(err, journal.ErrWorkspaceMissing) {
			continue
		}
		if err != nil {
			return fmt.Errorf("recover apply of turn %s: %w", u.TurnID, err)
		}
		log.Printf("engine: recovered unfinished apply of turn %s: change set %s is %s", u.TurnID, u.ChangeSetID, res.State)
	}
	return nil
}
