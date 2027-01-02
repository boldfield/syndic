package engine

import "slices"

// dispatch is the engine's record of one request to one participant for one
// turn: queued for a pool slot, or holding one. The table of them replaces the
// maps keyed by participant, which are sound only while a participant works in
// one turn (v17 section 3, "Dispatches own their bookkeeping"). Ending one
// dispatch changes its record and no other.
type dispatch struct {
	// attemptID is the dispatch's attempt, empty until one begins.
	attemptID   string
	t           *openTurn
	participant string
	// phase names what the attempt is for, empty until one begins.
	phase string
	// queued: waiting for a slot. Otherwise the dispatch holds one.
	queued bool
	// running: the attempt has begun and its result is not yet handled.
	running bool
	// unrested: the participant was reported running or queued for this
	// dispatch and not yet at rest: its result was handled while another
	// dispatch of the participant held a slot or queued, or it was granted a
	// slot from the queue and has not begun an attempt. Its release reports
	// the rest state unless a remaining dispatch of the participant owes it
	// too (releaseLocked).
	unrested bool
	// seq is the dispatch's place in arrival order. A dispatch given back to
	// its pool's queue keeps it.
	seq uint64
}

// addDispatch adds a record to the table. e.mu is held.
func (e *Engine) addDispatch(t *openTurn, participant string, queued bool, attemptID, phase string) *dispatch {
	e.dispatchSeq++
	d := &dispatch{t: t, participant: participant, queued: queued, phase: phase, seq: e.dispatchSeq}
	e.dispatches = append(e.dispatches, d)
	e.setAttempt(d, attemptID)
	return d
}

// setAttempt gives d its attempt and indexes it by the attempt's id. e.mu is
// held.
func (e *Engine) setAttempt(d *dispatch, attemptID string) {
	if d.attemptID != "" {
		delete(e.byAttempt, d.attemptID)
	}
	d.attemptID = attemptID
	if attemptID == "" {
		return
	}
	if e.byAttempt == nil {
		e.byAttempt = map[string]*dispatch{}
	}
	e.byAttempt[attemptID] = d
}

// removeDispatch takes d out of the table. e.mu is held.
func (e *Engine) removeDispatch(d *dispatch) {
	if d.attemptID != "" && e.byAttempt[d.attemptID] == d {
		delete(e.byAttempt, d.attemptID)
	}
	for i, x := range e.dispatches {
		if x == d {
			// slices.Delete clears the vacated element, so the table does
			// not keep a removed record, or its turn, reachable.
			e.dispatches = slices.Delete(e.dispatches, i, i+1)
			return
		}
	}
}

// attemptDispatch is the record of the attempt's dispatch, nil when it has
// none. e.mu is held.
func (e *Engine) attemptDispatch(attemptID string) *dispatch {
	if attemptID == "" {
		return nil
	}
	return e.byAttempt[attemptID]
}

// launched is the dispatch of turn t to the participant whose start is
// running now and has begun no attempt, nil when there is none. A start runs
// with e.mu held and can launch another dispatch in turn, as when it ends the
// turn and a terminal delivery goes to the same participant; each launch
// names its own record while its start runs. e.mu is held.
func (e *Engine) launched(t *openTurn, participant string) *dispatch {
	d := e.launching
	if d == nil || d.t != t || d.participant != participant || d.attemptID != "" || d.queued {
		return nil
	}
	return d
}

// findDispatch is the first record, in arrival order, that match accepts.
func (e *Engine) findDispatch(match func(*dispatch) bool) *dispatch {
	for _, d := range e.dispatches {
		if match(d) {
			return d
		}
	}
	return nil
}

// slotOf is the slot-holding dispatch of the attempt, or with an empty
// attemptID the dispatch of turn t to the participant whose start is running
// (launched); nil when there is none. e.mu is held.
func (e *Engine) slotOf(t *openTurn, participant, attemptID string) *dispatch {
	if attemptID == "" {
		return e.launched(t, participant)
	}
	if d := e.attemptDispatch(attemptID); d != nil && !d.queued {
		return d
	}
	return nil
}

// dropSlot removes the slot-holding dispatch slotOf names and returns it, nil
// when there is none. e.mu is held.
func (e *Engine) dropSlot(t *openTurn, participant, attemptID string) *dispatch {
	d := e.slotOf(t, participant, attemptID)
	if d != nil {
		e.removeDispatch(d)
	}
	return d
}

// endRunning marks that the result of the attempt's dispatch has been
// handled; it keeps its slot until released. Unless that result took the
// participant to rest (lastInflight), its rest is still owed. e.mu is held.
func (e *Engine) endRunning(attemptID string) {
	if d := e.attemptDispatch(attemptID); d != nil && d.running {
		d.running = false
		d.unrested = !e.lastInflight(d.participant)
	}
}

// phaseOf is the phase of the attempt's dispatch, empty when it has none.
// e.mu is held.
func (e *Engine) phaseOf(attemptID string) string {
	if d := e.attemptDispatch(attemptID); d != nil {
		return d.phase
	}
	return ""
}

// survivingState is the state of a participant whose dispatches of turn t
// and of the turns of ending leave, when its rows would have it idle: another
// turn's dispatch of it outlives them, running or queued, so it is not idle.
// e.mu is held.
func (e *Engine) survivingState(t *openTurn, participant, rest string, ending map[*openTurn]bool) string {
	if rest != ParticipantIdle {
		return rest
	}
	switch {
	case e.otherDispatch(t, participant, true, ending):
		return ParticipantRunning
	case e.otherDispatch(t, participant, false, ending):
		return ParticipantQueued
	}
	return rest
}

// otherDispatch reports whether the participant has a dispatch outside turn t
// and the turns of ending that is queued (or, with running, running). e.mu is
// held.
func (e *Engine) otherDispatch(t *openTurn, participant string, running bool, ending map[*openTurn]bool) bool {
	return e.findDispatch(func(d *dispatch) bool {
		return d.t != t && !ending[d.t] && d.participant == participant && (d.running && running || d.queued && !running)
	}) != nil
}

// inflight is the number of dispatches of the participant holding a slot, in
// any turn. e.mu is held.
func (e *Engine) inflight(participant string) int {
	n := 0
	for _, d := range e.dispatches {
		if d.participant == participant && !d.queued {
			n++
		}
	}
	return n
}

// runningAny reports whether any dispatch of the participant is running, in
// any turn. e.mu is held.
func (e *Engine) runningAny(participant string) bool {
	return e.findDispatch(func(d *dispatch) bool { return d.participant == participant && d.running }) != nil
}

// queuedAny reports whether any dispatch of the participant is queued, in any
// turn. e.mu is held.
func (e *Engine) queuedAny(participant string) bool {
	return e.findDispatch(func(d *dispatch) bool { return d.participant == participant && d.queued }) != nil
}
