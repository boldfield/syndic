package engine

import (
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/verdict"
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

// excusedIDsWith are the reviewers excused in the current round, in roster
// order, with participant counted among them, for the decision that follows
// its excusal, made before the excusal is applied.
func (t *openTurn) excusedIDsWith(participant string) []string {
	var ids []string
	for _, id := range t.required {
		if _, ok := t.excused[id]; ok || id == participant {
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
	return t.floorBrokenWith("")
}

// floorBrokenWith is floorBroken with participant counted as excused.
func (t *openTurn) floorBrokenWith(participant string) (reason string, broken bool) {
	n, min := t.reviewing(), t.minReviewers()
	if _, done := t.excused[participant]; participant != "" && !done {
		n--
	}
	if n >= min {
		return "", false
	}
	return fmt.Sprintf("%s%d/%d", reasonReviewersUnavailable, n, min), true
}

// approvedReason is the terminal reason of an approving round.
func (t *openTurn) approvedReason() string { return t.approvedReasonWith("") }

// approvedReasonWith is approvedReason with participant counted as excused.
func (t *openTurn) approvedReasonWith(participant string) string {
	ids := t.excusedIDsWith(participant)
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
// excused; excuseBeforeDispatch ends the turn for one. e.mu is held.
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

// openItemReason is the terminal reason of the participant's open item, or
// ok false when it has none (v10 delta section 5): one of its blocks is open,
// or its most recent qualifying verdict in the turn is a revision request. It
// is read from the turn's rows, so it holds across a revision's clearing of the
// round and across a restart.
func openItemReason(tx *journal.Tx, t *openTurn, participant string) (reason string, ok bool, err error) {
	blocks, err := tx.ReviewerOpenBlocks(t.id, participant)
	if err != nil {
		return "", false, err
	}
	if len(blocks) > 0 {
		return reasonBlock + blocks[0].ID, true, nil
	}
	status, found, err := tx.LatestQualifyingVerdict(t.id, participant)
	if err != nil {
		return "", false, err
	}
	if found && status == string(verdict.RevisionRequest) {
		return reasonRevision + participant, true, nil
	}
	return "", false, nil
}

// firstOpenItem is the reason of the first open item among the required
// reviewers, in roster order.
func firstOpenItem(tx *journal.Tx, t *openTurn) (reason string, ok bool, err error) {
	for _, id := range t.required {
		if reason, ok, err = openItemReason(tx, t, id); err != nil || ok {
			return reason, ok, err
		}
	}
	return "", false, nil
}

// excusalOrItem reports whether a reviewer that cannot review is handled by
// section 5: its preset allows excusal, or it has an open item that ends the
// turn. e.mu is held.
func (e *Engine) excusalOrItem(t *openTurn, participant string) bool {
	if t.excusalAllowed() {
		return true
	}
	open := false
	_ = e.tx(func(tx *journal.Tx, _ hub.Emit) error {
		_, ok, err := openItemReason(tx, t, participant)
		open = ok
		return err
	})
	return open
}

// excuseBeforeDispatch decides, for each required reviewer, whether it is
// excused before the round is dispatched, and records each excusal in one Tx.
// A reviewer with an open item that cannot review is never excused: the first
// such in roster order ends the turn, and its reason is returned with nothing
// recorded. It changes nothing else when the preset does not allow excusal.
// e.mu is held.
func (e *Engine) excuseBeforeDispatch(t *openTurn) (itemReason string, err error) {
	causes := map[string]string{}
	err = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		clear(causes)
		itemReason = ""
		if t.round > 0 {
			for _, id := range t.required {
				cause, err := e.unavailableBefore(tx, t, id)
				if err != nil {
					return err
				}
				if cause == "" {
					continue
				}
				if r, open, err := openItemReason(tx, t, id); err != nil {
					return err
				} else if open {
					itemReason = r
					return nil
				}
			}
		}
		if !t.excusalAllowed() {
			return nil
		}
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
	if err != nil || itemReason != "" {
		return itemReason, err
	}
	for _, id := range t.required {
		if cause, ok := causes[id]; ok {
			t.applyExcusal(id, cause)
		}
	}
	return "", nil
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

// excusableClass reports whether a reviewer attempt that finally fails in the
// class is excused in the round: the classes of the last row of v10 delta
// section 5's table. local, rejected_request and bad_response never are.
func excusableClass(c transport.FailureClass) bool {
	switch c {
	case transport.FailureClassUnreachable, transport.FailureClassThrottled, transport.FailureClassServerFault,
		transport.FailureClassUncertain, transport.FailureClassQuota, transport.FailureClassRejectedConfig:
		return true
	}
	return false
}

// failureExcusal is the cause for which a reviewer attempt that finally failed
// is excused: failed:<class>:<transport_status>. ok is false for a failure
// that is not excused: one of another class, or the engine's own deadline.
func failureExcusal(f *failure) (cause string, ok bool) {
	if f == nil || f.deadline {
		return "", false
	}
	class := effectiveClass(f)
	if !excusableClass(class) {
		return "", false
	}
	return fmt.Sprintf("failed:%s:%s", class, f.transportStatus), true
}

// afterExcusal decides what follows the excusal of participant from the
// round, which is not yet applied to the turn: the floor, then the approval
// the remaining reviewers may already give, then the revision a loop starts
// once every remaining reviewer has its result. e.mu is held.
func (e *Engine) afterExcusal(tx *journal.Tx, t *openTurn, participant string) (state, reason string, revise bool, err error) {
	if r, broken := t.floorBrokenWith(participant); broken {
		return StateIncomplete, r, false, nil
	}
	approvable, err := e.approvable(tx, t, participant)
	if err != nil {
		return "", "", false, err
	}
	if approvable {
		return StateApproved, t.approvedReasonWith(participant), false, nil
	}
	if t.loopEnabled() && e.resultsComplete(t, participant) {
		if t.roundsRemain() {
			return "", "", true, nil
		}
		return StateIncomplete, reasonRoundsExhausted, false, nil
	}
	return "", "", false, nil
}

// approvable reports whether every reviewer not excused has a valid approve on
// the candidate, counting just, and no open item stands (v10 delta section 5,
// Approval).
func (e *Engine) approvable(tx *journal.Tx, t *openTurn, just string) (bool, error) {
	if !e.allApproved(t, just) {
		return false, nil
	}
	_, open, err := firstOpenItem(tx, t)
	return !open, err
}

// suspendedCause is the cause of the suspension that stops a send to the
// participant. ok is false when none does. e.mu is held.
func (e *Engine) suspendedCause(participant string) (cause string, ok bool) {
	if e.roster == nil {
		return "", false
	}
	pc := e.participantConfig(participant)
	_ = e.tx(func(tx *journal.Tx, _ hub.Emit) error {
		row, found, err := e.suspendedRow(tx, pc.Endpoint, pc.Model)
		if found {
			cause, ok = row.Cause, true
		}
		return err
	})
	return cause, ok
}

// coolingPastDeadline reports whether the cooldown in force for the
// participant is unbounded or ends at or after the turn's deadline. e.mu is
// held.
func (e *Engine) coolingPastDeadline(t *openTurn, participant string) bool {
	c, ok := e.scopeCooling(participant)
	return ok && (c.Unbounded || !c.NotBefore.Before(t.turnDeadline))
}

// continuationBlock is the cause for which a reviewer's continuation after a
// tool step cannot be sent: suspended, whatever the cause, which wins when the
// reviewer is also cooling; or cooling past the deadline. e.mu is held.
func (e *Engine) continuationBlock(t *openTurn, participant string) (cause string, ok bool) {
	if c, suspended := e.suspendedCause(participant); suspended {
		return "suspended:" + c, true
	}
	if e.coolingPastDeadline(t, participant) {
		return "cooldown", true
	}
	return "", false
}

// excuseReviewer excuses a reviewer from the current round outside the Tx of
// a result, then runs what follows: the floor, an approval or a revision.
// unbegun is set when no request of the reviewer's review was sent. e.mu is
// held.
func (e *Engine) excuseReviewer(t *openTurn, participant, cause string, attemptID *string, unbegun bool) {
	var term *terminal
	var state, reason string
	var revise, itemEnd bool
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		term, state, reason, revise, itemEnd = nil, "", "", false, false
		// A reviewer with an open item is never excused.
		if r, open, err := openItemReason(tx, t, participant); err != nil {
			return err
		} else if open {
			itemEnd = true
			term, err = e.endIn(tx, emit, t, StateIncomplete, r)
			state, reason = StateIncomplete, r
			return err
		}
		if err := e.excuseIn(tx, emit, t, participant, cause, attemptID); err != nil {
			return err
		}
		var err error
		if state, reason, revise, err = e.afterExcusal(tx, t, participant); err != nil {
			return err
		}
		if state != "" {
			var err error
			term, err = e.endIn(tx, emit, t, state, reason)
			return err
		}
		// An excusal of the last reviewer left to dispatch completes the
		// dispatch of the round.
		if unbegun && t.reviewersBegun > 0 && t.reviewersBegun == t.reviewing()-1 {
			excused, err := ExcusalsWire(tx, t.id)
			if err != nil {
				return err
			}
			return emit(t.id, wire.EventKindTurnState, wire.EvTurnState{TurnID: t.id, State: StateReviewersDispatched, Excused: excused})
		}
		return nil
	})
	if err != nil {
		failureReason := reasonReviewerFailed + participant + ":error"
		log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
		e.finishLocked(t, StateIncomplete, failureReason)
		return
	}
	if !itemEnd {
		t.applyExcusal(participant, cause)
	}
	if state != "" {
		e.commitTerminal(t, term)
		e.launchCancels(term)
		e.deliverTerminal(t, state, reason)
		return
	}
	if revise {
		e.startRevision(t)
	}
}
