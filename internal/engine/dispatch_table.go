package engine

import (
	"slices"

	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// dispatch is one request to one participant for one attempt of one turn
// (v17 delta, section 3, "Dispatches own their bookkeeping"): the unit of
// the engine's record of what is queued, holding a pool slot and running.
// Every queued and every slot-holding request has one, in Engine.dispatches,
// from the moment it is scheduled until its slot is given back. The record
// is passed, as itself, from the pool's grant through the Tx that begins the
// attempt to the handling of its result and its release, so that ending one
// dispatch changes its own record and its pool and nothing of another's: a
// participant may have several at once, for one turn or for several.
type dispatch struct {
	t           *openTurn
	participant string
	// phase is the phase of the request: the one it was scheduled for until
	// the attempt exists, then the attempt's.
	phase string
	// attemptID is the attempt the dispatch sends, empty until the Tx that
	// begins it has committed. A retry of a waiting attempt keeps its record.
	attemptID string
	// seq is the dispatch's place in arrival order. A pool's queue is in seq
	// order, and a dispatch returned to its pool keeps its place in it.
	seq int
	// queued is set while the dispatch waits in its pool's queue; a recorded
	// dispatch that is not queued holds a slot of the pool.
	queued bool
	// running is set once the attempt was begun and reported running.
	running bool
	// announced is set once a participant_state event was emitted on the
	// dispatch's account (queued or running), so that its end is reported.
	announced bool
	// rested is set once the participant's rest was announced on the
	// dispatch's account: by the Tx that handled its result, or by the Tx
	// that dropped it from its queue. Its release then announces nothing.
	rested bool
	// start runs with Engine.mu held once the slot is taken, and must hand
	// the slot back through releaseLocked if it fails to begin the attempt.
	start func(d *dispatch)
	// dropped, when set, runs instead of start if the turn ended while the
	// dispatch queued, with Engine.mu held.
	dropped func()
	// retry marks the dispatch of a waiting attempt's retry. The queue does
	// not pass it over for a cooldown: the check before the send decides
	// whether it waits again or cannot fit (v10 section 2).
	retry bool
}

// addDispatch records d in the table, once. e.mu is held.
func (e *Engine) addDispatch(d *dispatch) {
	if !slices.Contains(e.dispatches, d) {
		e.dispatches = append(e.dispatches, d)
	}
	if d.attemptID != "" {
		e.attemptDispatch[d.attemptID] = d
	}
}

// removeDispatch takes d out of the table and reports whether it was there.
// The vacated element is cleared, so the table keeps neither the dispatch
// nor its turn alive. e.mu is held.
func (e *Engine) removeDispatch(d *dispatch) bool {
	i := slices.Index(e.dispatches, d)
	if i < 0 {
		return false
	}
	e.dispatches = slices.Delete(e.dispatches, i, i+1)
	if d.attemptID != "" && e.attemptDispatch[d.attemptID] == d {
		delete(e.attemptDispatch, d.attemptID)
	}
	return true
}

// dispatchOf is the recorded dispatch of the attempt, or nil when the attempt
// is neither queued for a slot nor holding one. e.mu is held.
func (e *Engine) dispatchOf(attemptID string) *dispatch {
	return e.attemptDispatch[attemptID]
}

// nextDispatchSeq gives the next place in arrival order. e.mu is held.
func (e *Engine) nextDispatchSeq() int {
	e.dispatchSeq++
	return e.dispatchSeq
}

// holders is the number of the participant's dispatches that hold a slot,
// whatever turns they belong to. e.mu is held.
func (e *Engine) holders(participant string) int {
	n := 0
	for _, d := range e.dispatches {
		if d.participant == participant && !d.queued {
			n++
		}
	}
	return n
}

// otherActive reports whether a dispatch of the participant other than d
// holds a slot with its request begun and its rest not yet announced: the
// participant was last reported running on its account, and that dispatch
// reports the participant when its own request ends. A holder whose rest was
// announced (an author inside an accepted tool step) is not active: the
// participant is already at rest on its account, and d's end, not that
// holder's, must report what is left. e.mu is held.
func (e *Engine) otherActive(d *dispatch) bool {
	for _, o := range e.dispatches {
		if o != d && o.participant == d.participant && !o.queued && o.running && !o.rested {
			return true
		}
	}
	return false
}

// lastInflight reports whether the dispatch completing now is the
// participant's only one holding a slot, so its completion takes the
// participant to rest. Dispatches abandoned at a deadline hold their slot
// until Complete returns. e.mu is held.
func (e *Engine) lastInflight(participant string) bool {
	return e.holders(participant) <= 1
}

// participantQueued reports whether any dispatch of the participant waits
// for a slot. e.mu is held.
func (e *Engine) participantQueued(participant string) bool {
	return e.activityState(participant, nil) == ParticipantQueued
}

// participantRunning reports whether any dispatch of the participant holds a
// slot with its request begun and its rest not yet announced. e.mu is held.
func (e *Engine) participantRunning(participant string) bool {
	for _, d := range e.dispatches {
		if d.participant == participant && !d.queued && d.running && !d.rested {
			return true
		}
	}
	return false
}

// activityState is the one state the participant's dispatches give it,
// leaving out those except reports, or empty when none is left: queued when
// one waits for a slot, else running when one holds a slot with its request
// begun and its rest not yet announced. The order is the status report's.
// e.mu is held.
func (e *Engine) activityState(participant string, except func(*dispatch) bool) string {
	running := false
	for _, d := range e.dispatches {
		if d.participant != participant || (except != nil && except(d)) {
			continue
		}
		if d.queued {
			return ParticipantQueued
		}
		if d.running && !d.rested {
			running = true
		}
	}
	if running {
		return ParticipantRunning
	}
	return ""
}

// restStateAfter is the state the participant is announced in once d's
// request has ended: queued while another of its dispatches waits for a
// slot, else what the health rows and the failure show (restState). e.mu is
// held.
func (e *Engine) restStateAfter(tx *journal.Tx, d *dispatch, f *failure) (string, error) {
	if state := e.activityState(d.participant, func(o *dispatch) bool { return o == d }); state == ParticipantQueued {
		return state, nil
	}
	return e.restState(tx, d.participant, f)
}

// announceRest emits the state the participant rests in once d's request has
// ended, in the Tx that handled its result. It emits nothing while another
// of the participant's dispatches is active (otherActive): the participant
// stays running on that one's account, and it reports when its request ends.
// A holder that has already rested does not hold the announcement back: the
// stream would otherwise stay at running after every slot was given back.
// It follows the recording of the attempt's health, which the state reads;
// settleRest marks the record once the Tx committed. e.mu is held.
func (e *Engine) announceRest(tx *journal.Tx, emit hub.Emit, d *dispatch, fail *failure) error {
	if e.otherActive(d) {
		return nil
	}
	state, err := e.restStateAfter(tx, d, fail)
	if err != nil {
		return err
	}
	return emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: d.participant, State: state})
}

// settleRest records, once the Tx that handled d's result committed, whether
// it announced the participant's rest (announceRest did when no other
// dispatch of the participant was active), so that d's release does not
// announce it again. e.mu is held.
func (e *Engine) settleRest(d *dispatch) {
	if !e.otherActive(d) {
		d.rested = true
	}
}

// markRunning records that d's attempt was begun and reported running, by
// the Tx that committed it: the record carries the attempt and its phase
// from here, and is found by the attempt's id. A failure state is not ended
// here: it is the state of the participant's health rows. e.mu is held.
func (e *Engine) markRunning(d *dispatch, attemptID, phase string) {
	if d.attemptID != "" && d.attemptID != attemptID && e.attemptDispatch[d.attemptID] == d {
		delete(e.attemptDispatch, d.attemptID)
	}
	d.attemptID = attemptID
	d.phase = phase
	d.running = true
	d.announced = true
	d.rested = false
	e.attemptDispatch[attemptID] = d
}
