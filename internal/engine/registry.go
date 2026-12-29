package engine

import "slices"

// openTurns is the registry of open turns (v17 delta, section 1): every turn
// that is not yet terminal, in submission order. A turn enters it where e.open
// is set and leaves it where e.open is cleared, so while the engine admits one
// turn e.open is its only entry or the registry is empty. Owned by Engine.mu.
type openTurns []*openTurn

// openLocked records t as open: it enters the registry and becomes e.open.
// e.mu is held.
func (e *Engine) openLocked(t *openTurn) {
	e.open = t
	e.turns = append(e.turns, t)
}

// closeLocked records that t is no longer open: it leaves the registry, and
// e.open is cleared when it is t. The vacated slot is cleared so the backing
// array does not keep the ended turn alive. e.mu is held.
func (e *Engine) closeLocked(t *openTurn) {
	if e.open == t {
		e.open = nil
	}
	for i, o := range e.turns {
		if o == t {
			e.turns = slices.Delete(e.turns, i, i+1)
			return
		}
	}
}

// isOpen reports whether t is in the registry of open turns. e.mu is held.
func (e *Engine) isOpen(t *openTurn) bool {
	if t == nil {
		return false
	}
	for _, o := range e.turns {
		if o == t {
			return true
		}
	}
	return false
}

// openByID returns the open turn with the given id, or nil when no turn of
// that id is in the registry: a terminal turn, or one the engine never
// admitted. e.mu is held.
func (e *Engine) openByID(id string) *openTurn {
	for _, o := range e.turns {
		if o.id == id {
			return o
		}
	}
	return nil
}
