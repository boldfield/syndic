package engine

import (
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// Terminal reasons of a deliberate turn (v8 delta section 2, "Failure").
const (
	reasonProposalFailed = "proposal_failed:"
	reasonCritiqueFailed = "critique_failed:"
	// An integration attempt that fails acceptance or the gate, does not
	// complete or is late; a malformed envelope.
	reasonIntegrationFailed    = "integration_failed:"
	reasonIntegrationMalformed = "integration_malformed:"
)

// startProposals begins a deliberate turn: it journals proposals_dispatched,
// sets the phase and hands one proposal dispatch per proposer to the
// scheduler, in roster order. Each runs when its pool has room and queues
// otherwise. e.mu is held.
func (e *Engine) startProposals(t *openTurn) {
	t.proposers = t.eff.Preset.DeliberateProposers()
	t.proposals = make([]string, len(t.proposers))
	t.proposalAttempts = map[string]string{}
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := tx.SetDeliberationPhase(t.id, journal.PhasePropose); err != nil {
			return err
		}
		return emit(t.id, journal.EventProposalsDispatched, map[string]any{"turn_id": t.id})
	})
	if err != nil {
		failureReason := reasonProposalFailed + t.proposers[0] + ":error"
		log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
		e.finishLocked(t, StateIncomplete, failureReason)
		return
	}
	for i, id := range t.proposers {
		if !e.isOpen(t) {
			return
		}
		if err := e.schedule(t, id, phaseProposal, func() { e.startProposer(t, i) }); err != nil {
			e.finishLocked(t, StateIncomplete, reasonProposalFailed+id)
			return
		}
	}
}

// startProposer begins the proposer's attempt and calls the adapter on its
// own goroutine. It runs with e.mu held and the pool slot taken.
func (e *Engine) startProposer(t *openTurn, i int) {
	id := t.proposers[i]
	req, err := e.dispatchProposer(t, id, nil)
	if err != nil {
		if e.requeueCooling(t, id, err, func() { e.startProposer(t, i) }) {
			return
		}
		if r, ok := asRefusal(err); ok {
			e.finishBudget(t, r)
		} else {
			e.finishLocked(t, StateIncomplete, reasonProposalFailed+id)
		}
		e.releaseLocked(t, id, "")
		return
	}
	go e.runProposer(t, i, req)
}

// startProposerStep begins the proposer's attempt that follows an executed
// lookup step and calls the adapter on its own goroutine. It runs with e.mu
// held and the pool slot taken.
func (e *Engine) startProposerStep(t *openTurn, i int, step *reviewerStep) {
	id := t.proposers[i]
	req, err := e.dispatchProposer(t, id, step)
	if err != nil {
		if e.requeueCooling(t, id, err, func() { e.startProposerStep(t, i, step) }) {
			return
		}
		if r, ok := asRefusal(err); ok {
			e.finishBudget(t, r)
		} else {
			failureReason := reasonProposalFailed + id + ":" + failStatus(err)
			log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
			e.finishLocked(t, StateIncomplete, failureReason)
		}
		e.releaseLocked(t, id, "")
		return
	}
	go e.runProposer(t, i, req)
}

// runProposer calls the proposer, handles its result and gives back the pool
// slot. An accepted lookup step keeps the slot while its calls run.
func (e *Engine) runProposer(t *openTurn, i int, req transport.CompleteRequest) {
	id := t.proposers[i]
	res, fail := e.complete(t, id, req)
	if e.completeProposal(t, i, req, res, fail) {
		e.executePhaseStep(t, roleProposer, id, reasonProposalFailed, req, res, func(step *reviewerStep) {
			e.startProposerStep(t, i, step)
		})
		return
	}
	e.release(t, id, req.Envelope.AttemptID)
}

// executePhaseStep runs the accepted lookup step of a proposer or a critic
// with its pool slot still taken and e.mu not held, as executeReviewerStep
// does for a reviewer, and hands its next attempt, carrying the results, to
// the scheduler through next. The calls count against the participant's bound
// for the phase, and no other participant sees them. A step that cannot run
// ends the turn with reason, the phase's failure reason, and the participant.
func (e *Engine) executePhaseStep(t *openTurn, role carrierRole, id, reason string, req transport.CompleteRequest, res transport.CompleteResult, next func(*reviewerStep)) {
	e.mu.Lock()
	remaining := e.reviewerCallsRemaining(t, id)
	hook := e.beforeEffect
	var patterns []string
	if e.roster != nil && e.roster.Tools != nil {
		patterns = e.roster.Tools.ProtectedPaths
	}
	e.mu.Unlock()

	out, err := e.performToolStep(t, role, id, req, req.Envelope.AttemptID, res, remaining, patterns, hook)

	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.isOpen(t) {
		e.releaseLocked(t, id, req.Envelope.AttemptID)
		return
	}
	switch {
	case err == nil && out.refusal != nil:
		e.finishBudget(t, out.refusal)
	case errors.Is(err, errToolStepIDs):
		e.finishLocked(t, StateIncomplete, reason+id+":tool_call_ids")
	case err != nil:
		failureReason := reason + id + ":error"
		log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
		e.finishLocked(t, StateIncomplete, failureReason)
	case out.ended != "":
		e.finishLocked(t, StateIncomplete, reason+id+":tool_step:"+out.ended)
	default:
		if t.reviewerCalls == nil {
			t.reviewerCalls = map[string]int{}
		}
		t.reviewerCalls[id] += out.used
		e.releaseLocked(t, id, req.Envelope.AttemptID)
		step := &reviewerStep{prior: req, res: res, out: out}
		if err := e.schedule(t, id, req.Envelope.Phase, func() { next(step) }); err != nil {
			failureReason := reason + id + ":error"
			log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
			e.finishLocked(t, StateIncomplete, failureReason)
		}
		return
	}
	e.releaseLocked(t, id, req.Envelope.AttemptID)
}

// phaseRequest returns the messages of a proposer's or critic's attempt and
// the text journaled as its request. The first attempt of a phase carries the
// phase's prompt, first, journaled as firstRequest; one that follows a lookup
// step carries the earlier messages of this participant's own attempt, the
// step and its results, so nothing of an earlier phase and nothing of another
// participant. boundSpent adds the statement that no further lookups are
// available, sent with no definitions; after a step, the allowance statement
// or the allowance line follows instead where they apply.
func (e *Engine) phaseRequest(first []transport.Message, firstRequest string, step *reviewerStep, boundSpent bool) ([]transport.Message, string, error) {
	msgs, request := first, firstRequest
	if step != nil {
		var err error
		if msgs, request, err = e.toolStepMessages(step.prior, step.res, step.out, false); err != nil {
			return nil, "", err
		}
	}
	var tail string
	if step != nil {
		tail = stepTail(step.out, boundSpent, proposalLimitStatement, proposalAllowanceStatement)
	} else if boundSpent {
		tail = proposalLimitStatement
	}
	if tail != "" {
		msgs = append(msgs[:len(msgs):len(msgs)], transport.Message{Role: "user", Content: tail})
		request += tail + "\n"
	}
	return msgs, request, nil
}

// stepPrior is the request a continuation continues, nil for a first request.
func stepPrior(step *reviewerStep) *transport.CompleteRequest {
	if step == nil {
		return nil
	}
	return &step.prior
}

// resetReviewerCounts starts every participant's lookup counts from zero: a
// proposal, a critique and each round of final review count separately.
func (t *openTurn) resetReviewerCounts() {
	t.reviewerCalls = nil
	t.execCalls = nil
	t.mcpCalls = nil
}

// dispatchProposer records the request message and the proposer's attempt,
// reserves its budget and emits its state, in one transaction. The request is
// the proposal prompt, or with step the earlier messages and the results of
// the proposer's own executed lookups, and offers the definitions of the
// preset's reviewer_tools until the proposer's bound for the phase is
// reached. e.mu is held.
func (e *Engine) dispatchProposer(t *openTurn, id string, step *reviewerStep) (transport.CompleteRequest, error) {
	p := e.participantConfig(id)
	maxOut := budget.ClampOutput(*t.eff.Budgets.ProposerMaxOutputTokens, e.built.Participants[id].OutputBound)
	deadline := e.attemptDeadline(t)
	defs, boundSpent, err := e.reviewerToolDefs(t, id)
	if err != nil {
		return transport.CompleteRequest{}, err
	}
	if step != nil && step.out.limited {
		defs = nil
	}
	var first []transport.Message
	var retry *retryTurnContext
	if step == nil {
		var pm []transport.Message
		if pm, err = prompt.Proposal(t.history, t.input, e.rand); err != nil {
			return transport.CompleteRequest{}, err
		}
		first, err = prompt.AppendAttachments(pm, t.input, t.attachments, e.rand)
		if err != nil {
			return transport.CompleteRequest{}, err
		}
		// A retry turn's every proposer carries the same context after the
		// request; a continuation keeps it through the earlier messages.
		first = t.retryContext.applyTo(first)
		retry = t.retryContext
	}
	msgs, request, err := e.phaseRequest(first, t.input, step, boundSpent)
	if err != nil {
		return transport.CompleteRequest{}, err
	}
	if msgs, err = e.withMCPIndex(t, mcpSetReviewerTools, t.eff.Preset.ReviewerTools, id, stepPrior(step), msgs, defs); err != nil {
		return transport.CompleteRequest{}, err
	}
	sender := senderUser
	if step != nil {
		sender = senderEngine
	}

	var req transport.CompleteRequest
	var attemptID string
	err = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := e.refuseSend(tx, id); err != nil {
			return err
		}
		turn, err := tx.GetTurn(t.id)
		if err != nil {
			return err
		}
		estimated, err := e.reserve(tx, t, id, msgs, defs, maxOut)
		if err != nil {
			return err
		}
		msgID, sum, size, err := tx.AppendMessage(t.id, phaseProposal, sender, []string{id}, []byte(request), nil)
		if err != nil {
			return err
		}
		if err := emit(t.id, wire.EventKindMessageAppended, wire.EvMessageAppended{
			MsgID:   msgID,
			TurnID:  t.id,
			Phase:   phaseProposal,
			Sender:  sender,
			SHA256:  sum,
			ByteLen: int64(size),
		}); err != nil {
			return err
		}
		if err := appendRetryTurnMessages(tx, emit, t.id, phaseProposal, []string{id}, retry); err != nil {
			return err
		}
		attemptID, err = e.beginSend(tx, journal.AttemptParams{
			TurnID:                t.id,
			Participant:           id,
			Phase:                 phaseProposal,
			Epoch:                 turn.Epoch,
			Deadline:              &deadline,
			MaxOutputTokens:       maxOut,
			EstimatedPromptTokens: estimated,
		})
		if err != nil {
			return err
		}
		if err := emit(t.id, wire.EventKindAttemptBegun, wire.EvAttemptBegun{
			AttemptID:             attemptID,
			Participant:           id,
			Phase:                 phaseProposal,
			Epoch:                 int64(turn.Epoch),
			Deadline:              deadline.Format(time.RFC3339Nano),
			MaxOutputTokens:       int64(maxOut),
			EstimatedPromptTokens: int64(estimated),
		}); err != nil {
			return err
		}
		if err := emit("", wire.EventKindParticipantState, wire.EvParticipantState{
			Participant: id,
			State:       ParticipantRunning,
		}); err != nil {
			return err
		}
		req = transport.CompleteRequest{
			Envelope: transport.AttemptEnvelope{
				Participant: id,
				TurnID:      t.id,
				Phase:       phaseProposal,
				Epoch:       turn.Epoch,
				AttemptID:   attemptID,
			},
			Model:           p.Model,
			Messages:        msgs,
			Tools:           defs,
			MaxOutputTokens: maxOut,
			Deadline:        deadline,
		}
		return nil
	})
	if err != nil {
		return transport.CompleteRequest{}, err
	}
	t.proposalAttempts[attemptID] = id
	e.markRunning(t, id, attemptID, phaseProposal)
	e.armAttempt(t, attemptID, deadline)
	return req, nil
}

// completeProposal runs accept and gate for a proposer's result and records
// its text as the proposal. The first reply that carries no tool call
// completes it: no verdict parser runs on it, no envelope is expected and
// there is no repair. A reply that carries calls to a request that offered
// definitions is an accepted lookup step, which it reports for the caller to
// execute. A result that fails acceptance or the gate, does not complete or
// carries a call to a request that offered none ends the turn proposal_failed.
// When every proposal is recorded, proposals_complete is journaled.
func (e *Engine) completeProposal(t *openTurn, i int, req transport.CompleteRequest, res transport.CompleteResult, fail *failure) (step bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	id := t.proposers[i]
	attemptID := req.Envelope.AttemptID
	gate := transport.CheckResult(req, res, e.built.Participants[id].Expected)
	isStep := gate == nil && fail == nil && transport.IsToolStep(res) && len(req.Tools) > 0
	// A call in the reply to a request that offered no definitions is not a
	// completion.
	failed := gate != nil || fail != nil || (transport.IsToolStep(res) && !isStep)

	var quarantined, exceeded, complete bool
	var term *terminal
	var held *hold
	var endReason string
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		quarantined, exceeded, complete, term, held, endReason, step = false, false, false, nil, nil, "", false
		accepted, err := e.acceptResult(tx, t, attemptID, req.Envelope.Epoch, outputOf(res))
		if err != nil {
			return err
		}
		if !accepted {
			quarantined = true
			if exceeded, err = e.settleQuarantined(tx, emit, t.id, attemptID, res, fail); err != nil {
				return err
			}
			return emitCompleted(emit, t.id, attemptID, res, nil)
		}
		if exceeded, err = e.settle(tx, emit, t.id, attemptID, res.Usage, true, fail); err != nil {
			return err
		}
		if err := e.recordCompletion(tx, emit, t.id, id, attemptID, res, gate); err != nil {
			return err
		}
		if held, err = e.failedIn(tx, emit, id, attemptID, res, fail); err != nil {
			return err
		}
		if err := e.announceRest(tx, emit, id, fail, e.lastInflight(id)); err != nil {
			return err
		}
		if isStep {
			step = true
			return nil
		}
		if failed {
			endReason = reasonProposalFailed + id
			term, err = e.endIn(tx, emit, t, StateIncomplete, endReason)
			return err
		}
		if err := tx.SetAttemptText(attemptID, res.Text); err != nil {
			return err
		}
		if _, err := tx.RecordProposal(journal.DeliberationItemInput{
			TurnID:         t.id,
			Participant:    id,
			RosterPosition: i,
			AttemptID:      attemptID,
			Label:          fmt.Sprintf("proposal %d", i+1),
			Content:        []byte(res.Text),
		}); err != nil {
			return err
		}
		if t.proposalsDone+1 < len(t.proposers) {
			return nil
		}
		complete = true
		if err := emit(t.id, journal.EventProposalsComplete, map[string]any{"turn_id": t.id}); err != nil {
			return err
		}
		return nil
	})
	e.attemptDone(t, attemptID)
	if err == nil && exceeded {
		e.markExceeded(id)
	}
	if err != nil {
		e.finishLocked(t, StateIncomplete, reasonProposalFailed+id)
		return
	}
	if quarantined {
		e.lateCommitted(attemptID, res)
		return
	}
	e.failedCommitted(t, id, fail, held)
	e.endRunning(attemptID)
	if step {
		return true
	}
	if !failed {
		t.proposals[i] = res.Text
		t.proposalsDone++
	}
	if failed {
		e.commitTerminal(t, term)
		e.launchCancels(term)
		return
	}
	if complete {
		e.startCritiques(t)
	}
	return false
}

// startCritiques begins the critique phase: it journals critiques_dispatched,
// sets the phase and hands one critique dispatch per proposer to the
// scheduler, in roster order. e.mu is held.
func (e *Engine) startCritiques(t *openTurn) {
	t.critiques = make([]string, len(t.proposers))
	t.critiqueAttempts = map[string]string{}
	t.resetReviewerCounts()
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := tx.SetDeliberationPhase(t.id, journal.PhaseCritique); err != nil {
			return err
		}
		return emit(t.id, journal.EventCritiquesDispatched, map[string]any{"turn_id": t.id})
	})
	if err != nil {
		failureReason := reasonCritiqueFailed + t.proposers[0] + ":error"
		log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
		e.finishLocked(t, StateIncomplete, failureReason)
		return
	}
	for i, id := range t.proposers {
		if !e.isOpen(t) {
			return
		}
		if err := e.schedule(t, id, phaseCritique, func() { e.startCritic(t, i) }); err != nil {
			e.finishLocked(t, StateIncomplete, reasonCritiqueFailed+id)
			return
		}
	}
}

// startCritic begins the critic's attempt and calls the adapter on its own
// goroutine. It runs with e.mu held and the pool slot taken.
func (e *Engine) startCritic(t *openTurn, i int) {
	id := t.proposers[i]
	req, err := e.dispatchCritic(t, i, nil)
	if err != nil {
		if e.requeueCooling(t, id, err, func() { e.startCritic(t, i) }) {
			return
		}
		if r, ok := asRefusal(err); ok {
			e.finishBudget(t, r)
		} else {
			e.finishLocked(t, StateIncomplete, reasonCritiqueFailed+id)
		}
		e.releaseLocked(t, id, "")
		return
	}
	go e.runCritic(t, i, req)
}

// startCriticStep begins the critic's attempt that follows an executed lookup
// step and calls the adapter on its own goroutine. It runs with e.mu held and
// the pool slot taken.
func (e *Engine) startCriticStep(t *openTurn, i int, step *reviewerStep) {
	id := t.proposers[i]
	req, err := e.dispatchCritic(t, i, step)
	if err != nil {
		if e.requeueCooling(t, id, err, func() { e.startCriticStep(t, i, step) }) {
			return
		}
		if r, ok := asRefusal(err); ok {
			e.finishBudget(t, r)
		} else {
			failureReason := reasonCritiqueFailed + id + ":" + failStatus(err)
			log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
			e.finishLocked(t, StateIncomplete, failureReason)
		}
		e.releaseLocked(t, id, "")
		return
	}
	go e.runCritic(t, i, req)
}

// runCritic calls the critic, handles its result and gives back the pool slot.
// An accepted lookup step keeps the slot while its calls run.
func (e *Engine) runCritic(t *openTurn, i int, req transport.CompleteRequest) {
	id := t.proposers[i]
	res, fail := e.complete(t, id, req)
	if e.completeCritique(t, i, req, res, fail) {
		e.executePhaseStep(t, roleCritic, id, reasonCritiqueFailed, req, res, func(step *reviewerStep) {
			e.startCriticStep(t, i, step)
		})
		return
	}
	e.release(t, id, req.Envelope.AttemptID)
}

// dispatchCritic records the request message and the critic's attempt,
// reserves its budget and emits its state, in one transaction. The request
// carries every proposal, complete, or with step the earlier messages and the
// results of the critic's own executed lookups, and offers the definitions of
// the preset's reviewer_tools until the critic's bound for the phase is
// reached. e.mu is held.
func (e *Engine) dispatchCritic(t *openTurn, i int, step *reviewerStep) (transport.CompleteRequest, error) {
	id := t.proposers[i]
	p := e.participantConfig(id)
	maxOut := budget.ClampOutput(*t.eff.Budgets.CritiqueMaxOutputTokens, e.built.Participants[id].OutputBound)
	deadline := e.attemptDeadline(t)
	defs, boundSpent, err := e.reviewerToolDefs(t, id)
	if err != nil {
		return transport.CompleteRequest{}, err
	}
	if step != nil && step.out.limited {
		defs = nil
	}
	var first []transport.Message
	var firstRequest string
	if step == nil {
		if first, err = prompt.Critique(t.history, t.input, t.proposals, i, e.rand); err != nil {
			return transport.CompleteRequest{}, err
		}
		if first, err = prompt.AppendAttachments(first, t.input, t.attachments, e.rand); err != nil {
			return transport.CompleteRequest{}, err
		}
		firstRequest = first[len(first)-1].Content
	}
	msgs, request, err := e.phaseRequest(first, firstRequest, step, boundSpent)
	if err != nil {
		return transport.CompleteRequest{}, err
	}
	if msgs, err = e.withMCPIndex(t, mcpSetReviewerTools, t.eff.Preset.ReviewerTools, id, stepPrior(step), msgs, defs); err != nil {
		return transport.CompleteRequest{}, err
	}
	sender := senderUser
	if step != nil {
		sender = senderEngine
	}

	var req transport.CompleteRequest
	var attemptID string
	err = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := e.refuseSend(tx, id); err != nil {
			return err
		}
		turn, err := tx.GetTurn(t.id)
		if err != nil {
			return err
		}
		estimated, err := e.reserve(tx, t, id, msgs, defs, maxOut)
		if err != nil {
			return err
		}
		msgID, sum, size, err := tx.AppendMessage(t.id, phaseCritique, sender, []string{id}, []byte(request), nil)
		if err != nil {
			return err
		}
		if err := emit(t.id, wire.EventKindMessageAppended, wire.EvMessageAppended{
			MsgID:   msgID,
			TurnID:  t.id,
			Phase:   phaseCritique,
			Sender:  sender,
			SHA256:  sum,
			ByteLen: int64(size),
		}); err != nil {
			return err
		}
		attemptID, err = e.beginSend(tx, journal.AttemptParams{
			TurnID:                t.id,
			Participant:           id,
			Phase:                 phaseCritique,
			Epoch:                 turn.Epoch,
			Deadline:              &deadline,
			MaxOutputTokens:       maxOut,
			EstimatedPromptTokens: estimated,
		})
		if err != nil {
			return err
		}
		if err := emit(t.id, wire.EventKindAttemptBegun, wire.EvAttemptBegun{
			AttemptID:             attemptID,
			Participant:           id,
			Phase:                 phaseCritique,
			Epoch:                 int64(turn.Epoch),
			Deadline:              deadline.Format(time.RFC3339Nano),
			MaxOutputTokens:       int64(maxOut),
			EstimatedPromptTokens: int64(estimated),
		}); err != nil {
			return err
		}
		if err := emit("", wire.EventKindParticipantState, wire.EvParticipantState{
			Participant: id,
			State:       ParticipantRunning,
		}); err != nil {
			return err
		}
		req = transport.CompleteRequest{
			Envelope: transport.AttemptEnvelope{
				Participant: id,
				TurnID:      t.id,
				Phase:       phaseCritique,
				Epoch:       turn.Epoch,
				AttemptID:   attemptID,
			},
			Model:           p.Model,
			Messages:        msgs,
			Tools:           defs,
			MaxOutputTokens: maxOut,
			Deadline:        deadline,
		}
		return nil
	})
	if err != nil {
		return transport.CompleteRequest{}, err
	}
	t.critiqueAttempts[attemptID] = id
	e.markRunning(t, id, attemptID, phaseCritique)
	e.armAttempt(t, attemptID, deadline)
	return req, nil
}

// completeCritique is completeProposal for a critic: the first reply with no
// tool call is the critique, with no parser and no repair, and a reply with
// calls to a request that offered definitions is a lookup step it reports. A
// result that fails acceptance or the gate, does not complete or carries a
// call to a request that offered none ends the turn critique_failed. When
// every critique is recorded, critiques_complete is journaled and integration
// begins.
func (e *Engine) completeCritique(t *openTurn, i int, req transport.CompleteRequest, res transport.CompleteResult, fail *failure) (step bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	id := t.proposers[i]
	attemptID := req.Envelope.AttemptID
	gate := transport.CheckResult(req, res, e.built.Participants[id].Expected)
	isStep := gate == nil && fail == nil && transport.IsToolStep(res) && len(req.Tools) > 0
	failed := gate != nil || fail != nil || (transport.IsToolStep(res) && !isStep)

	var quarantined, exceeded, complete bool
	var term *terminal
	var held *hold
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		quarantined, exceeded, complete, term, held, step = false, false, false, nil, nil, false
		accepted, err := e.acceptResult(tx, t, attemptID, req.Envelope.Epoch, outputOf(res))
		if err != nil {
			return err
		}
		if !accepted {
			quarantined = true
			if exceeded, err = e.settleQuarantined(tx, emit, t.id, attemptID, res, fail); err != nil {
				return err
			}
			return emitCompleted(emit, t.id, attemptID, res, nil)
		}
		if exceeded, err = e.settle(tx, emit, t.id, attemptID, res.Usage, true, fail); err != nil {
			return err
		}
		if err := e.recordCompletion(tx, emit, t.id, id, attemptID, res, gate); err != nil {
			return err
		}
		if held, err = e.failedIn(tx, emit, id, attemptID, res, fail); err != nil {
			return err
		}
		if err := e.announceRest(tx, emit, id, fail, e.lastInflight(id)); err != nil {
			return err
		}
		if isStep {
			step = true
			return nil
		}
		if failed {
			term, err = e.endIn(tx, emit, t, StateIncomplete, reasonCritiqueFailed+id)
			return err
		}
		if err := tx.SetAttemptText(attemptID, res.Text); err != nil {
			return err
		}
		if _, err := tx.RecordCritique(journal.DeliberationItemInput{
			TurnID:         t.id,
			Participant:    id,
			RosterPosition: i,
			AttemptID:      attemptID,
			Label:          fmt.Sprintf("critique %d", i+1),
			Content:        []byte(res.Text),
		}); err != nil {
			return err
		}
		if t.critiquesDone+1 < len(t.proposers) {
			return nil
		}
		complete = true
		if err := emit(t.id, journal.EventCritiquesComplete, map[string]any{"turn_id": t.id}); err != nil {
			return err
		}
		return nil
	})
	e.attemptDone(t, attemptID)
	if err == nil && exceeded {
		e.markExceeded(id)
	}
	if err != nil {
		e.finishLocked(t, StateIncomplete, reasonCritiqueFailed+id)
		return
	}
	if quarantined {
		e.lateCommitted(attemptID, res)
		return
	}
	e.failedCommitted(t, id, fail, held)
	e.endRunning(attemptID)
	if step {
		return true
	}
	if !failed {
		t.critiques[i] = res.Text
		t.critiquesDone++
	}
	if failed {
		e.commitTerminal(t, term)
		e.launchCancels(term)
		return
	}
	if complete {
		e.startIntegration(t)
	}
	return false
}
