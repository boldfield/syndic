package engine

import (
	"errors"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// Terminal reasons of a stopping engine. Their turns deliver nothing.
const (
	reasonEngineStop    = "engine_stop"
	reasonEngineRestart = "engine_restart"

	// statusNotSentBudget is the transport status of a delivery the budget
	// refused.
	statusNotSentBudget = statusNotSentPrefix + "budget"

	// statusNotSentTrial is the transport status of a delivery that found a
	// trial it needs owned by another attempt. A delivery never waits.
	statusNotSentTrial = statusNotSentPrefix + "trial"

	// statusNotSentSuspended and statusNotSentRateLimited are the transport
	// statuses of a delivery to a member that is suspended or cooling at
	// delivery time (v10 section 6). Neither is retried and neither waits.
	statusNotSentSuspended   = statusNotSentPrefix + "suspended"
	statusNotSentRateLimited = statusNotSentPrefix + "rate_limited"

	attemptPending = "pending"
)

// deliveryOff is set by tests only.
var deliveryOff bool

// deliverable reports whether a turn that ended in state with reason sends
// terminal deliveries. The turn must have a frozen candidate (t.candidateHash)
// and be a review turn.
func (e *Engine) deliverable(t *openTurn, state, reason string) bool {
	if e.noDelivery || t.mode == modeSolo || t.candidateHash == "" {
		return false
	}
	if reason == reasonEngineStop || reason == reasonEngineRestart {
		return false
	}
	switch state {
	case StateApproved, StateIncomplete, StateOverridden:
		return true
	}
	return false
}

// deliverTerminal is the one entry point of terminal delivery. Once the turn's
// terminal state has committed it hands one delivery per participant that took
// part to the scheduler, then announces verdicts_delivered. Nothing is sent
// for a turn that is not deliverable. A delivery never changes the turn: if
// the journal cannot be read here nothing is sent, and a failed write loses
// only that delivery's record. e.mu is held.
func (e *Engine) deliverTerminal(t *openTurn, state, reason string) {
	if !e.deliverable(t, state, reason) {
		return
	}
	recipients, in, ok := e.deliveryInput(t, state, reason)
	if !ok {
		return
	}
	msgs := prompt.Delivery(in)
	t.delivering = true
	t.deliveryState = state
	// The turn stays registered until every recipient has been scheduled:
	// schedule may start a delivery at once, and one refused on the spot
	// (not_sent:suspended, say) ends in this loop, before the recipients
	// after it are queued or begun. Pruning there would lose a delivery that
	// is still to come. The one pruning for the loop is after it.
	e.deliveries[t.id] = t
	t.schedulingDeliveries = true
	for _, id := range recipients {
		// A scheduling failure drops that one delivery and no other.
		if err := e.schedule(t, id, phaseDelivery, func(rec *dispatch) { e.startDelivery(t, rec, id, msgs) }); err != nil {
			log.Printf("engine: turn %s: delivery to %s not scheduled: %v", t.id, id, err)
		}
	}
	t.schedulingDeliveries = false
	e.pruneDelivery(t)
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		return emit(t.id, wire.EventKindVerdictsDelivered, wire.EvVerdictsDelivered{TurnID: t.id, Recipients: recipients})
	})
	if err != nil {
		log.Printf("engine: turn %s: verdicts_delivered not recorded: %v", t.id, err)
	}
}

// deliveryInput returns the recipients in dispatch order, the author first,
// and what each is sent: the terminal record, each reviewer attempt's output
// in dispatch order, and all blocks with their final state.
func (e *Engine) deliveryInput(t *openTurn, state, reason string) ([]string, prompt.DeliveryInput, bool) {
	attempts, err := e.store.ListAttempts(t.id)
	if err != nil {
		log.Printf("engine: turn %s: no delivery, attempts unreadable: %v", t.id, err)
		return nil, prompt.DeliveryInput{}, false
	}
	allBlocks, err := e.store.AllBlocksForTurn(t.id)
	if err != nil {
		log.Printf("engine: turn %s: no delivery, blocks unreadable: %v", t.id, err)
		return nil, prompt.DeliveryInput{}, false
	}
	in := prompt.DeliveryInput{TerminalState: state, TerminalReason: reason, CandidateHash: t.candidateHash}
	seen := map[string]bool{}
	var recipients []string
	for _, a := range attempts {
		if !seen[a.Participant] {
			seen[a.Participant] = true
			recipients = append(recipients, a.Participant)
		}
		if a.Phase != phaseReview {
			continue
		}
		if text, ok := t.outputs[a.ID]; ok {
			in.ReviewerOutputs = append(in.ReviewerOutputs, prompt.ReviewerOutput{Participant: a.Participant, Output: text})
		}
	}
	if ids, reduced := strings.CutPrefix(reason, reasonApprovedReduced); reduced && state == StateApproved {
		var xs []journal.Excusal
		err := e.tx(func(tx *journal.Tx, _ hub.Emit) error {
			var err error
			xs, err = tx.TurnExcusals(t.id)
			return err
		})
		if err != nil {
			log.Printf("engine: turn %s: no delivery, excusals unreadable: %v", t.id, err)
			return nil, prompt.DeliveryInput{}, false
		}
		in.Excused = approvingRoundExcusals(xs, strings.Split(ids, ","))
	}
	for _, b := range allBlocks {
		in.OpenBlocks = append(in.OpenBlocks, prompt.OpenBlock{
			BlockID:              b.ID,
			State:                b.State,
			Severity:             b.Severity,
			Evidence:             b.Evidence,
			Remedy:               b.Remedy,
			WithdrawnAgainstHash: b.WithdrawnAgainstHash,
		})
	}
	return recipients, in, true
}

// approvingRoundExcusals picks, from the turn's excusals in round and roster
// order, those of the approving round: the latest round in which one of ids
// was excused.
func approvingRoundExcusals(xs []journal.Excusal, ids []string) []prompt.Excused {
	last := -1
	for _, x := range xs {
		if slices.Contains(ids, x.Participant) {
			last = max(last, x.Round)
		}
	}
	var out []prompt.Excused
	for _, x := range xs {
		if x.Round == last {
			out = append(out, prompt.Excused{Participant: x.Participant, Cause: x.Cause})
		}
	}
	return out
}

// startDelivery begins the recipient's delivery attempt, dispatch rec, and
// calls the adapter on its own goroutine. It runs with e.mu held and the pool
// slot taken. A delivery refused by the budget, or one that cannot be begun,
// ends here and hands the slot back.
func (e *Engine) startDelivery(t *openTurn, rec *dispatch, id string, msgs []transport.Message) {
	d, sent, err := e.beginDelivery(t, rec, id, msgs)
	if err != nil || !sent {
		if err == nil {
			// recordNotSent announced the rest the release would.
			e.settleRest(rec)
		}
		e.releaseLocked(rec)
		e.pruneDelivery(t)
		return
	}
	d.rec = rec
	e.markRunning(rec, d.attemptID, phaseDelivery)
	e.armAttemptWith(t, d.attemptID, d.req.Deadline, func() { e.onDeliveryDeadline(t, d) })
	go e.runDelivery(t, d)
}

// beginDelivery records the attempt of dispatch rec in one Tx. When the
// budget refuses it the attempt is begun and completed in that same Tx as
// not_sent:budget and sent is false. e.mu is held.
func (e *Engine) beginDelivery(t *openTurn, rec *dispatch, id string, msgs []transport.Message) (d reviewerDispatch, sent bool, err error) {
	p := e.participantConfig(id)
	maxOut := budget.ClampOutput(*t.eff.Budgets.DeliveryMaxTokens, e.built.Participants[id].OutputBound)
	// The turn's deadline has passed; the delivery has one of its own.
	deadline := e.clock.Now().UTC().Add(t.eff.Deadlines.Delivery.Duration)

	err = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		d, sent = reviewerDispatch{}, false
		turn, err := tx.GetTurn(t.id)
		if err != nil {
			return err
		}
		attemptID, err := e.beginAttempt(tx, journal.AttemptParams{
			TurnID:          t.id,
			Participant:     id,
			Phase:           phaseDelivery,
			Epoch:           turn.Epoch,
			Deadline:        &deadline,
			MaxOutputTokens: maxOut,
		})
		if err != nil {
			return err
		}
		// A delivery never waits: a member that is suspended or cooling, or a
		// trial another attempt owns, ends it as not sent, recorded, and a
		// free trial is taken once the budget admits it.
		notSent := wire.EvAttemptBegun{
			AttemptID:   attemptID,
			Participant: id,
			Phase:       phaseDelivery,
			Epoch:       int64(turn.Epoch),
			Deadline:    deadline.Format(time.RFC3339Nano),
		}
		switch gate := e.refuseSend(tx, id); {
		case errors.Is(gate, errMemberSuspended):
			return e.recordNotSent(tx, emit, t, rec, notSent, statusNotSentSuspended)
		case errors.Is(gate, errScopeCooling):
			return e.recordNotSent(tx, emit, t, rec, notSent, statusNotSentRateLimited)
		case gate != nil:
			return gate
		}
		if err := e.takeTrials(tx, attemptID, false); errors.Is(err, errTrialBusy) {
			return e.recordNotSent(tx, emit, t, rec, notSent, statusNotSentTrial)
		} else if err != nil {
			return err
		}
		// A delivery carries no tool definitions.
		estimated, err := e.reserve(tx, t, id, msgs, nil, maxOut)
		begun := wire.EvAttemptBegun{
			AttemptID:             attemptID,
			Participant:           id,
			Phase:                 phaseDelivery,
			Epoch:                 int64(turn.Epoch),
			Deadline:              deadline.Format(time.RFC3339Nano),
			MaxOutputTokens:       int64(maxOut),
			EstimatedPromptTokens: int64(estimated),
		}
		if _, refused := asRefusal(err); refused {
			return e.recordNotSent(tx, emit, t, rec, begun, statusNotSentBudget)
		}
		if err != nil {
			return err
		}
		// The trial is taken only once the delivery will be sent: one refused
		// by the budget commits, and must leave no owner behind.
		if err := e.takeTrials(tx, attemptID, true); err != nil {
			return err
		}
		if err := tx.SetAttemptEstimate(attemptID, estimated); err != nil {
			return err
		}
		content := []byte(msgs[len(msgs)-1].Content)
		msgID, sum, size, err := tx.AppendMessage(t.id, phaseDelivery, senderEngine, []string{id}, content, nil)
		if err != nil {
			return err
		}
		if err := emit(t.id, wire.EventKindMessageAppended, wire.EvMessageAppended{
			MsgID:   msgID,
			TurnID:  t.id,
			Phase:   phaseDelivery,
			Sender:  senderEngine,
			SHA256:  sum,
			ByteLen: int64(size),
		}); err != nil {
			return err
		}
		if err := emit(t.id, wire.EventKindAttemptBegun, begun); err != nil {
			return err
		}
		if err := emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: id, State: ParticipantRunning}); err != nil {
			return err
		}
		d = reviewerDispatch{
			participant: id,
			attemptID:   attemptID,
			req: transport.CompleteRequest{
				Envelope: transport.AttemptEnvelope{
					Participant:   id,
					TurnID:        t.id,
					Phase:         phaseDelivery,
					Epoch:         turn.Epoch,
					AttemptID:     attemptID,
					CandidateHash: t.candidateHash,
				},
				Model:           p.Model,
				Messages:        msgs,
				MaxOutputTokens: maxOut,
				Deadline:        deadline,
			},
		}
		sent = true
		return nil
	})
	if err != nil {
		return reviewerDispatch{}, false, err
	}
	return d, sent, nil
}

// recordNotSent completes the attempt of dispatch rec, just begun in tx, as
// an error the adapter never saw, and reports the participant's state when
// no other dispatch of its is active (otherActive): what its other dispatches
// give it, else idle. e.mu is held.
func (e *Engine) recordNotSent(tx *journal.Tx, emit hub.Emit, t *openTurn, rec *dispatch, begun wire.EvAttemptBegun, status string) error {
	id := rec.participant
	if err := tx.CompleteAttempt(begun.AttemptID, "", 0, "", string(transport.StatusError), "", status); err != nil {
		return err
	}
	if err := emit(t.id, wire.EventKindAttemptBegun, begun); err != nil {
		return err
	}
	if err := emit(t.id, wire.EventKindAttemptCompleted, wire.EvAttemptCompleted{
		AttemptID:       begun.AttemptID,
		Status:          string(transport.StatusError),
		TransportStatus: status,
	}); err != nil {
		return err
	}
	if e.otherActive(rec) {
		return nil
	}
	state := e.specialState(id)
	if state == "" {
		state = e.activityState(id, func(o *dispatch) bool { return o == rec })
	}
	if state == "" {
		state = ParticipantIdle
	}
	return emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: id, State: state})
}

// runDelivery calls the recipient once and records what came back. The slot is
// given back when Complete has returned and its result is stored. complete
// retries only for a turn that is still open, so a delivery never is.
func (e *Engine) runDelivery(t *openTurn, d reviewerDispatch) {
	res, fail := e.complete(t, d.rec, d.req)
	e.completeDelivery(t, d, res, fail)
	e.release(d.rec)
}

// completeDelivery stores a delivery's result with its status and usage. The
// result is never parsed or gated. A result for an attempt already ended at its
// deadline is late: it only releases the hold when it shows the server
// finished.
func (e *Engine) completeDelivery(t *openTurn, d reviewerDispatch, res transport.CompleteResult, fail *failure) {
	e.mu.Lock()
	defer e.mu.Unlock()

	var late, quarantined, exceeded bool
	var held *hold
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		late, quarantined, exceeded, held = false, false, false, nil
		attempt, err := tx.GetAttempt(d.attemptID)
		if err != nil {
			return err
		}
		if attempt.State != attemptPending {
			late = true
			// A response received as the deadline ended the attempt still
			// has its effect on cooldown.
			if err := e.recordCooldownIn(tx, emit, d.attemptID, cooldownOf(res, fail), nil); err != nil {
				return err
			}
			if err := e.recordHealthIn(tx, emit, d.attemptID, res, fail); err != nil {
				return err
			}
			return e.releaseLateIn(tx, emit, d.attemptID, res)
		}
		accepted, err := tx.AcceptResult(d.attemptID, d.req.Envelope.Epoch, t.deliveryState, outputOf(res))
		if err != nil {
			return err
		}
		if !accepted {
			quarantined = true
			if exceeded, err = e.settleQuarantined(tx, emit, t.id, d.attemptID, res, fail); err != nil {
				return err
			}
			return emitCompleted(emit, t.id, d.attemptID, res, nil)
		}
		if exceeded, err = e.settle(tx, emit, t.id, d.attemptID, res.Usage, true, fail); err != nil {
			return err
		}
		if err := e.recordCompletion(tx, emit, t.id, d.participant, d.attemptID, res, nil); err != nil {
			return err
		}
		held, err = e.failedIn(tx, emit, d.participant, d.attemptID, res, fail)
		if err == nil {
			err = e.announceRest(tx, emit, d.rec, fail)
		}
		return err
	})
	e.attemptDone(t, d.attemptID)
	if err != nil {
		// Nothing durable changed; the attempt stays pending in the journal.
		return
	}
	e.pruneDelivery(t)
	if exceeded {
		e.markExceeded(d.participant)
	}
	if late || quarantined {
		e.lateCommitted(d.attemptID, res)
		return
	}
	e.failedCommitted(d.participant, fail, held)
	e.settleRest(d.rec)
}

// onDeliveryDeadline ends a delivery that is still pending at its deadline:
// the attempt is recorded interrupted with a capacity hold, and the adapter is
// asked to cancel it. The turn is already terminal and is not touched: only
// the attempt, its budget settlement and the hold are committed.
func (e *Engine) onDeliveryDeadline(t *openTurn, d reviewerDispatch) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, pending := t.pending[d.attemptID]; !pending {
		return
	}
	res := transport.CompleteResult{Envelope: d.req.Envelope, Status: transport.StatusInterrupted, TransportStatus: transport.TransportStatusTimeout}
	fail := classifyDispatch(res, nil)
	fail.deadline = true
	res = fail.applyTo(d.req, res)

	var term *terminal
	var exceeded bool
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		term, exceeded = nil, false
		accepted, err := tx.AcceptResult(d.attemptID, d.req.Envelope.Epoch, t.deliveryState, outputOf(res))
		if err != nil || !accepted {
			// Not accepted means the turn's state moved on and the attempt
			// was quarantined by AcceptResult; nothing more to record.
			return err
		}
		if exceeded, err = e.settle(tx, emit, t.id, d.attemptID, nil, true, fail); err != nil {
			return err
		}
		if err := e.recordCompletion(tx, emit, t.id, d.participant, d.attemptID, res, nil); err != nil {
			return err
		}
		h, err := e.failedIn(tx, emit, d.participant, d.attemptID, res, fail)
		if err != nil {
			return err
		}
		if err := tx.SetCancellation(d.attemptID, cancellationRequested); err != nil {
			return err
		}
		if err := emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: d.participant, State: ParticipantCancelling}); err != nil {
			return err
		}
		term = &terminal{holds: []*hold{h}}
		return nil
	})
	if err != nil {
		return
	}
	e.attemptDone(t, d.attemptID)
	e.pruneDelivery(t)
	if exceeded {
		e.markExceeded(d.participant)
	}
	e.commitTerminal(t, term)
	// The turn is already terminal, so commitTerminal settles nothing: what
	// the deadline did to the health rows, a trial given up among them, is
	// settled here, not when the adapter returns.
	e.settleHealth()
	e.launchCancels(term)
}

// pruneDelivery stops tracking a delivering turn once it has no delivery
// begun and none still waiting for a pool slot, so Stop and a reload's
// admission can always find a delivery that is in flight or about to start.
// While deliverTerminal is still scheduling recipients the turn is kept
// whatever its state: deliverTerminal prunes once it has scheduled them all.
// e.mu is held.
func (e *Engine) pruneDelivery(t *openTurn) {
	if !t.delivering || t.schedulingDeliveries || len(t.pending) != 0 {
		return
	}
	for _, p := range e.pools {
		for _, q := range p.queue {
			if q.t == t {
				return
			}
		}
	}
	delete(e.deliveries, t.id)
}
