package engine

import "slices"

// openTurns is the registry of open turns (v17 delta, section 1): every turn
// that is not yet terminal, in submission order. A turn enters it where it
// is admitted and leaves it where its terminal commits. Owned by Engine.mu.
type openTurns []*openTurn

// openLocked records t as open: it enters the registry. e.mu is held.
func (e *Engine) openLocked(t *openTurn) {
	e.turns = append(e.turns, t)
}

// closeLocked records that t is no longer open: it leaves the registry. The
// vacated slot is cleared so the backing array does not keep the ended turn
// alive. e.mu is held.
func (e *Engine) closeLocked(t *openTurn) {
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

// onlyOpen is the registry's only turn, or nil when it is empty. It is for
// facts of one turn while the engine admits one turn at a time. e.mu is held.
func (e *Engine) onlyOpen() *openTurn {
	if len(e.turns) == 0 {
		return nil
	}
	return e.turns[0]
}
