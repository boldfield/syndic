package engine

import (
	"fmt"
	"slices"
	"strings"

	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// Terminal reasons of v10 delta section 5.
const (
	reasonReviewersUnavailable = "reviewers_unavailable:"
	reasonApprovedReduced      = "approved_reduced:"
)

// excusalAllowed reports whether the turn's preset sets min_reviewers below
// its full set of required reviewers, the only case in which a reviewer may be
// left out (v10 delta section 5; V7).
func (t *openTurn) excusalAllowed() bool {
	m := t.eff.Preset.MinReviewers
	return m != nil && *m < len(t.required)
}

// minReviewers is the fewest reviewers that may approve the turn.
func (t *openTurn) minReviewers() int {
	if m := t.eff.Preset.MinReviewers; m != nil {
		return *m
	}
	return len(t.required)
}

// reviewing is the number of required reviewers not excused in the current
// round.
func (t *openTurn) reviewing() int { return len(t.required) - len(t.excused) }

// excusedIDs are the reviewers excused in the current round, in roster order.
func (t *openTurn) excusedIDs() []string {
	var ids []string
	for _, id := range t.required {
		if _, ok := t.excused[id]; ok {
			ids = append(ids, id)
		}
	}
	return ids
}

// floorBroken is the floor check of v10 delta section 5: the reviewers not
// excused in the current round number fewer than min_reviewers. It returns the
// terminal reason when so. It is the check before a round is dispatched and
// the one to run after every excusal during a round.
func (t *openTurn) floorBroken() (reason string, broken bool) {
	n, min := t.reviewing(), t.minReviewers()
	if n >= min {
		return "", false
	}
	return fmt.Sprintf("%s%d/%d", reasonReviewersUnavailable, n, min), true
}

// approvedReason is the terminal reason of an approving round.
func (t *openTurn) approvedReason() string {
	ids := t.excusedIDs()
	if len(ids) == 0 {
		return reasonAllApproved
	}
	return reasonApprovedReduced + strings.Join(ids, ",")
}

// excuseIn records the excusal of a reviewer from the current round: its row,
// its event and the turn's in-memory set. The set is changed only once the Tx
// has committed, by the caller, through applyExcusal. e.mu is held.
func (e *Engine) excuseIn(tx *journal.Tx, emit hub.Emit, t *openTurn, participant, cause string, attemptID *string) error {
	if err := tx.RecordExcusal(journal.Excusal{TurnID: t.id, Round: t.round, Participant: participant, Cause: cause, AttemptID: attemptID, Position: slices.Index(t.required, participant)}); err != nil {
		return err
	}
	return emit(t.id, wire.EventKindReviewerExcused, wire.EvReviewerExcused{
		TurnID: t.id, Round: t.round, Participant: participant, Cause: cause, AttemptID: attemptID,
	})
}

// applyExcusal makes a committed excusal part of the turn's round. e.mu is
// held.
func (t *openTurn) applyExcusal(participant, cause string) {
	if t.excused == nil {
		t.excused = map[string]string{}
	}
	t.excused[participant] = cause
}

// unavailableBefore is the cause for which a reviewer is excused before the
// round is dispatched, or empty when it is not: suspended, whatever the
// cause; or cooling with a cooldown that is unbounded or ends at or after the
// turn's deadline. A member in trial is not excused, and neither is one whose
// cooldown ends before the deadline. Reviewers with an open item are never
// excused; open items are I-25's, so until then none has one. e.mu is held.
func (e *Engine) unavailableBefore(tx *journal.Tx, t *openTurn, participant string) (string, error) {
	pc := e.participantConfig(participant)
	row, suspended, err := e.suspendedRow(tx, pc.Endpoint, pc.Model)
	if err != nil {
		return "", err
	}
	if suspended {
		return "suspended:" + row.Cause, nil
	}
	cd, cooling, err := e.coolingUntil(tx, pc.Endpoint, pc.Model)
	if err != nil {
		return "", err
	}
	trial := false
	for _, m := range []string{"", pc.Model} {
		r, err := tx.GetHealthRow(pc.Endpoint, m)
		if err != nil {
			return "", err
		}
		trial = trial || r.State == journal.HealthTrial
	}
	if trial {
		return "", nil
	}
	if cooling && (cd.Unbounded || !cd.NotBefore.Before(t.turnDeadline)) {
		return "cooldown", nil
	}
	return "", nil
}

// excuseBeforeDispatch decides, for each required reviewer, whether it is
// excused before the round is dispatched, and records each excusal in one Tx.
// It changes nothing when the preset does not allow excusal. e.mu is held.
func (e *Engine) excuseBeforeDispatch(t *openTurn) error {
	if !t.excusalAllowed() {
		return nil
	}
	causes := map[string]string{}
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		clear(causes)
		for _, id := range t.required {
			if _, done := t.excused[id]; done {
				continue
			}
			cause, err := e.unavailableBefore(tx, t, id)
			if err != nil {
				return err
			}
			if cause == "" {
				continue
			}
			if err := e.excuseIn(tx, emit, t, id, cause, nil); err != nil {
				return err
			}
			causes[id] = cause
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range t.required {
		if cause, ok := causes[id]; ok {
			t.applyExcusal(id, cause)
		}
	}
	return nil
}

// emitTurnState emits a turn_state event carrying the turn's excusals, read
// from turn_excusals, so every state shows what the live turn showed.
func emitTurnState(tx *journal.Tx, emit hub.Emit, turnID, state string, reason *string) error {
	excused, err := ExcusalsWire(tx, turnID)
	if err != nil {
		return err
	}
	return emit(turnID, wire.EventKindTurnState, wire.EvTurnState{TurnID: turnID, State: state, Reason: reason, Excused: excused})
}

// ExcusalsWire reads the turn's excusals from turn_excusals, in round and then
// roster order, as the turn reply and turn_state carry them.
func ExcusalsWire(tx *journal.Tx, turnID string) ([]wire.Excusal, error) {
	xs, err := tx.TurnExcusals(turnID)
	if err != nil {
		return nil, err
	}
	var out []wire.Excusal
	for _, x := range xs {
		out = append(out, wire.Excusal{Participant: x.Participant, Cause: x.Cause, Round: x.Round})
	}
	return out, nil
}
