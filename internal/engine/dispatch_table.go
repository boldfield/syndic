package engine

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
	// unrested: the participant was reported running for this dispatch and
	// not yet at rest, because when its result was handled another dispatch
	// of the participant held a slot or queued. Its release reports the rest
	// state unless another dispatch is left to.
	unrested bool
}

// addDispatch adds a record to the table. e.mu is held.
func (e *Engine) addDispatch(t *openTurn, participant string, queued bool, attemptID, phase string) *dispatch {
	d := &dispatch{t: t, participant: participant, queued: queued, attemptID: attemptID, phase: phase}
	e.dispatches = append(e.dispatches, d)
	return d
}

// removeDispatch takes d out of the table. e.mu is held.
func (e *Engine) removeDispatch(d *dispatch) {
	for i, x := range e.dispatches {
		if x == d {
			e.dispatches = append(e.dispatches[:i], e.dispatches[i+1:]...)
			return
		}
	}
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

// dropSlot removes the slot-holding dispatch of the attempt and returns it,
// nil when there is none. An empty attemptID names a dispatch of turn t to the
// participant that has not begun an attempt. e.mu is held.
func (e *Engine) dropSlot(t *openTurn, participant, attemptID string) *dispatch {
	var d *dispatch
	if attemptID != "" {
		d = e.findDispatch(func(d *dispatch) bool { return d.attemptID == attemptID && !d.queued })
	} else {
		d = e.findDispatch(func(d *dispatch) bool {
			return d.t == t && d.participant == participant && !d.queued && d.attemptID == ""
		})
	}
	if d != nil {
		e.removeDispatch(d)
	}
	return d
}

// endRunning marks that the result of the attempt's dispatch has been
// handled; it keeps its slot until released. Unless that result took the
// participant to rest (lastInflight), its rest is still owed. e.mu is held.
func (e *Engine) endRunning(attemptID string) {
	if d := e.findDispatch(func(d *dispatch) bool { return d.attemptID == attemptID && d.running }); d != nil {
		d.running = false
		d.unrested = !e.lastInflight(d.participant)
	}
}

// phaseOf is the phase of the attempt's dispatch, empty when it has none.
// e.mu is held.
func (e *Engine) phaseOf(attemptID string) string {
	if d := e.findDispatch(func(d *dispatch) bool { return d.attemptID == attemptID }); d != nil {
		return d.phase
	}
	return ""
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
