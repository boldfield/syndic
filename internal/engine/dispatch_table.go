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
}

// addDispatch adds a record to the table. e.mu is held.
func (e *Engine) addDispatch(t *openTurn, participant string, queued bool) *dispatch {
	d := &dispatch{t: t, participant: participant, queued: queued}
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

// dropSlot removes one slot-holding dispatch of turn t to the participant and
// returns it, nil when it has none. A dispatch whose result was handled is
// taken before one still running, so the release of a completed dispatch never
// ends another's. e.mu is held.
func (e *Engine) dropSlot(t *openTurn, participant string) *dispatch {
	d := e.findDispatch(func(d *dispatch) bool {
		return d.t == t && d.participant == participant && !d.queued && !d.running
	})
	if d == nil {
		d = e.findDispatch(func(d *dispatch) bool { return d.t == t && d.participant == participant && !d.queued })
	}
	if d != nil {
		e.removeDispatch(d)
	}
	return d
}

// endRunning marks that the result of turn t's running dispatch to the
// participant has been handled; it keeps its slot until released. e.mu is held.
func (e *Engine) endRunning(t *openTurn, participant string) {
	if d := e.findDispatch(func(d *dispatch) bool { return d.t == t && d.participant == participant && d.running }); d != nil {
		d.running = false
	}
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

// dispatchPhase names the attempt's role in its turn.
func (e *Engine) dispatchPhase(t *openTurn, attemptID string) string {
	switch {
	case t == nil:
		return ""
	case t.delivering:
		return "delivery"
	case t.proposalAttempts[attemptID] != "":
		return "proposal"
	case t.critiqueAttempts[attemptID] != "":
		return "critique"
	case attemptID != "" && attemptID == t.integrationAttempt:
		return "integration"
	}
	return "attempt"
}
