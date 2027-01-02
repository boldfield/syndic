package engine

import (
	"errors"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/manifest"
	"github.com/boldfield/syndic/internal/selector"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// phaseSelector is the phase of the selector's attempt and of its request in
// the turn's transcript.
const phaseSelector = journal.PhaseSelector

// The causes a fallback is chosen with when the selector's result is not a
// valid answer (v11 delta, section 4, "Fallback causes"). A transport failure
// names its class after causeTransport.
const (
	causeMalformed       = selector.CauseMalformed
	causeGate            = "gate"
	causeTruncated       = "truncated"
	causeToolCalls       = "tool_calls"
	causeRefused         = "refused"
	causeTransport       = "transport:"
	causeDeadline        = "deadline"
	causeRequestTooLarge = "request_too_large"
	causeHistoryContext  = "history_withheld:context"
	causeUnavailable     = "selector_unavailable:"
	causeUnusable        = "selector_unusable:"
)

// phaseSelecting is the phase_at_cancel of a turn cancelled while it is
// selecting.
const phaseSelecting = "selecting"

// errNoSelectorSend aborts the transaction that would begin the selector's
// request when it turns out the request is not to be sent: the fallback is
// chosen with the cause the caller keeps.
var errNoSelectorSend = errors.New("engine: the selector's request is not sent")

// selectorLabel is the label the selector is scheduled, held and recorded
// under. e.mu is held.
func (e *Engine) selectorLabel() string {
	cfg, _ := e.roster.SelectorConfig()
	return manifest.SelectorLabel(cfg.Endpoint, cfg.Model)
}

// isSelectorSend reports whether participant is the label of the selecting
// turn's selector. e.mu is held.
func (e *Engine) isSelectorSend(t *openTurn, participant string) bool {
	return t.selecting != nil && t.selecting.label != "" && participant == t.selecting.label
}

// sendBudget is the budget constants a send of the turn is reserved under: the
// selector's own, at the roster-level values, or a participant's under the
// turn's preset. e.mu is held.
func (e *Engine) sendBudget(t *openTurn, participant string) (partBudget, string) {
	if e.isSelectorSend(t, participant) {
		return budgetConstants(config.Effective{Budgets: e.roster.Budgets}, participant, e.built.Selector.Participant, e.endpoint(t.selecting.cfg.Endpoint))
	}
	return e.budgetFor(t.eff, participant)
}

// askSelector asks the selector for the selecting turn's preset. It runs on
// its own goroutine after the turn was created, and hands the request to the
// selector's pool: it is dispatched without holding the engine's lock.
func (e *Engine) askSelector(t *openTurn) {
	if hook := e.beforeSelectionHook; hook != nil {
		hook()
	}
	if hook := e.afterSelectionHook; hook != nil {
		defer hook()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	sel := t.selecting
	if !e.isOpen(t) || sel == nil {
		return
	}
	// The deadline is measured from the turn's creation, queue time included.
	sel.stopDeadline = e.clock.AfterFunc(max(sel.deadline.Sub(e.clock.Now()), 0), func() { e.onSelectorDeadline(t) })
	if err := e.schedule(t, sel.label, phaseSelector, func() { e.startSelector(t) }); err != nil {
		e.finishLocked(t, StateIncomplete, reasonSubmitCheck+"internal")
	}
}

// onSelectorDeadline is the deadline of the selector's attempt. The turn's own
// deadline, when it is the earlier or the same, ends the turn choosing nothing;
// otherwise the fallback is chosen and a request that may be outstanding is
// abandoned, leaving a hold on its pool.
func (e *Engine) onSelectorDeadline(t *openTurn) {
	e.mu.Lock()
	defer e.mu.Unlock()
	sel := t.selecting
	if !e.isOpen(t) || sel == nil {
		return
	}
	sel.stopDeadline = nil
	e.selectorDeadlineLocked(t)
}

// selectorDeadlineLocked handles the selector's deadline, which has passed:
// the turn's own deadline, when it has passed too, ends the turn; otherwise
// the fallback is chosen with the cause deadline. e.mu is held.
func (e *Engine) selectorDeadlineLocked(t *openTurn) {
	if e.turnExpired(t) {
		return
	}
	e.chooseFallbackLocked(t, causeDeadline)
}

// startSelector begins the selector's attempt and calls the adapter on its own
// goroutine. It runs with e.mu held and the pool slot taken.
func (e *Engine) startSelector(t *openTurn) {
	label := e.selectorLabel()
	if !e.isOpen(t) || t.selecting == nil {
		e.releaseLocked(t, label, "")
		return
	}
	req, attemptID, cause, err := e.beginSelector(t)
	if err == nil {
		go e.runSelector(t, req, attemptID)
		return
	}
	// Nothing was sent.
	e.releaseLocked(t, label, "")
	switch r, refused := asRefusal(err); {
	case cause != "":
		e.chooseFallbackLocked(t, cause)
	case refused:
		e.finishBudget(t, r)
	default:
		e.finishLocked(t, StateIncomplete, reasonSubmitCheck+"internal")
	}
}

// selectorPrevious is the previous-turn line of the request: the last ended
// turn of the conversation, from the journal.
func selectorPrevious(tx *journal.Tx, conversationID string) (selector.Previous, error) {
	prev, found, err := tx.PreviousEndedTurn(conversationID)
	switch {
	case err != nil:
		return selector.Previous{}, err
	case !found:
		return selector.Previous{Absent: true}, nil
	case prev.NoPreset:
		return selector.Previous{NotSelected: true, State: prev.State}, nil
	}
	return selector.Previous{Preset: prev.Preset, State: prev.State}, nil
}

// beginSelector records the selector's attempt with its request and reserves
// it, in one transaction. The request lists the admissible candidates only,
// is measured again and reserved for what it measures. When the request is not
// to be sent the cause of the fallback is returned with errNoSelectorSend. e.mu
// is held.
func (e *Engine) beginSelector(t *openTurn) (req transport.CompleteRequest, attemptID, cause string, err error) {
	sel := t.selecting
	cfg := sel.cfg
	label := sel.label
	if e.adapters[label] == nil {
		return req, "", causeUnusable + "no_adapter", errNoSelectorSend
	}
	pb, missing := budgetConstants(config.Effective{Budgets: e.roster.Budgets}, label, e.built.Selector.Participant, e.endpoint(cfg.Endpoint))
	if missing != "" {
		return req, "", causeUnusable + missing, errNoSelectorSend
	}
	maxOut := pb.maxOutput(cfg.MaxOutputTokens)
	deadline := sel.deadline
	if !e.clock.Now().Before(deadline) {
		return req, "", causeDeadline, errNoSelectorSend
	}
	var historyBytes []byte
	if cfg.Context == config.SelectorContextHistory {
		_, historyBytes = frozenHistory(t.history)
	}

	err = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		req, attemptID, cause = transport.CompleteRequest{}, "", ""
		skip := func(c string) error {
			cause = c
			return errNoSelectorSend
		}
		if err := e.refuseSend(tx, label); err != nil {
			switch {
			case errors.Is(err, errMemberSuspended):
				return skip(causeUnavailable + "suspended")
			case errors.Is(err, errScopeCooling):
				return skip(causeUnavailable + "rate_limited")
			}
			return err
		}
		turn, err := tx.GetTurn(t.id)
		if err != nil {
			return err
		}
		params := selector.Params{Context: cfg.Context, Input: []byte(t.input), History: historyBytes}
		for _, c := range cfg.Candidates {
			if sel.eval(c.Name).admissible() {
				params.Candidates = append(params.Candidates, selector.Candidate{Name: c.Name, Mode: c.Mode, Description: c.Description})
			}
		}
		if cfg.Context != config.SelectorContextInput {
			if params.Previous, err = selectorPrevious(tx, t.conversationID); err != nil {
				return err
			}
		}
		if params.Delimiter, err = selector.NewDelimiter(e.rand, params.Input, historyBytes); errors.Is(err, selector.ErrDelimiterCollision) {
			return skip(causeUnusable + "delimiter")
		} else if err != nil {
			return err
		}
		rendered, err := selector.Render(params)
		if err != nil {
			return err
		}
		msgs := []transport.Message{{Role: "system", Content: rendered.System}, {Role: "user", Content: rendered.User}}
		estimated, err := reserveWith(tx, t, pb, msgs, nil, maxOut)
		if r, ok := asRefusal(err); ok && r.kind == budgetContext {
			// The request does not fit the selector's context.
			if cfg.Context == config.SelectorContextHistory {
				return skip(causeHistoryContext)
			}
			return skip(causeRequestTooLarge)
		}
		if err != nil {
			return err
		}
		msgID, sum, size, err := tx.AppendMessage(t.id, phaseSelector, senderEngine, []string{label}, []byte(rendered.User), nil)
		if err != nil {
			return err
		}
		if err := emit(t.id, wire.EventKindMessageAppended, wire.EvMessageAppended{
			MsgID:   msgID,
			TurnID:  t.id,
			Phase:   phaseSelector,
			Sender:  senderEngine,
			SHA256:  sum,
			ByteLen: int64(size),
		}); err != nil {
			return err
		}
		attemptID, err = e.beginSend(tx, journal.AttemptParams{
			TurnID:                t.id,
			Participant:           label,
			Phase:                 phaseSelector,
			Epoch:                 turn.Epoch,
			Deadline:              &deadline,
			MaxOutputTokens:       maxOut,
			EstimatedPromptTokens: estimated,
		})
		if err != nil {
			if errors.Is(err, errTrialBusy) {
				return skip(causeUnavailable + "trial_busy")
			}
			return err
		}
		// The request as sent, stored with the attempt, so any selection can
		// be reconstructed.
		if err := tx.WriteRefereeRequest(attemptID, msgs, nil); err != nil {
			return err
		}
		if err := emit(t.id, wire.EventKindAttemptBegun, wire.EvAttemptBegun{
			AttemptID:             attemptID,
			Participant:           label,
			Phase:                 phaseSelector,
			Epoch:                 int64(turn.Epoch),
			Deadline:              deadline.Format(time.RFC3339Nano),
			MaxOutputTokens:       int64(maxOut),
			EstimatedPromptTokens: int64(estimated),
		}); err != nil {
			return err
		}
		if err := emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: label, State: ParticipantRunning}); err != nil {
			return err
		}
		req = transport.CompleteRequest{
			Envelope: transport.AttemptEnvelope{
				Participant: label,
				TurnID:      t.id,
				Phase:       phaseSelector,
				Epoch:       turn.Epoch,
				AttemptID:   attemptID,
			},
			Model:           cfg.Model,
			Messages:        msgs,
			MaxOutputTokens: maxOut,
			Deadline:        deadline,
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errNoSelectorSend) && cause != "" {
			return transport.CompleteRequest{}, "", cause, err
		}
		return transport.CompleteRequest{}, "", "", err
	}
	e.markRunning(t, label, attemptID, phaseSelector)
	t.pending[attemptID] = deadline
	e.calling[attemptID] = true
	sel.attemptID = attemptID
	sel.contextSent = cfg.Context
	return req, attemptID, "", nil
}

// runSelector calls the selector's adapter, handles its result, and gives back
// the pool slot. A failure of a retried class is sent again within the
// attempt's deadline (v10 section 2), each send with its own reservation and
// settlement.
func (e *Engine) runSelector(t *openTurn, req transport.CompleteRequest, attemptID string) {
	res, fail := e.complete(t, req.Envelope.Participant, req)
	e.completeSelector(t, req, attemptID, res, fail)
}

// selectorAnswer judges a result that was accepted: the preset it names and
// its reason, or the cause of the fallback.
func (e *Engine) selectorAnswer(res transport.CompleteResult, fail *failure, gate error, names []string) (preset, reason, cause string) {
	switch {
	case fail != nil:
		class := string(fail.class)
		if fail.class == transport.FailureClassNone || class == "" {
			class = fail.transportStatus
		}
		return "", "", causeTransport + class
	case res.Status == transport.StatusRefused:
		return "", "", causeRefused
	case res.Status == transport.StatusTruncated:
		return "", "", causeTruncated
	case len(res.ToolCalls) > 0 || res.Status == transport.StatusToolCalls:
		return "", "", causeToolCalls
	case gate != nil:
		return "", "", causeGate
	}
	preset, reason, err := selector.ParseAnswer(res.Text, names, nil)
	if err != nil {
		return "", "", causeMalformed
	}
	return preset, reason, ""
}

// completeSelector accepts the selector's result, charges it and either leaves
// selecting with the preset it names or chooses the fallback with the cause,
// in one transaction. A late result is quarantined and changes nothing.
func (e *Engine) completeSelector(t *openTurn, req transport.CompleteRequest, attemptID string, res transport.CompleteResult, fail *failure) {
	e.mu.Lock()
	defer e.mu.Unlock()
	label := req.Envelope.Participant
	// The deadline is judged where the result is accepted, not only by its
	// timer: a result that arrives once the deadline has passed is late
	// however its timer is scheduled, and is quarantined below.
	if sel := t.selecting; sel != nil && e.isOpen(t) && !e.clock.Now().Before(sel.deadline) {
		if sel.stopDeadline != nil {
			sel.stopDeadline()
			sel.stopDeadline = nil
		}
		e.selectorDeadlineLocked(t)
	}
	if t.waitEnded[attemptID] {
		// The attempt ended while waiting; the failure that began the wait was
		// settled already and nothing is outstanding: it is not handled again.
		e.attemptDone(t, attemptID)
		e.releaseLocked(t, label, attemptID)
		return
	}
	sel := t.selecting
	gate := transport.CheckResult(req, res, e.built.Selector.Expected)

	var (
		quarantined, exhausted bool
		held                   *hold
		chosen                 candidateEval
	)
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		quarantined, exhausted, held = false, false, nil
		accepted, err := e.acceptResult(tx, t, attemptID, req.Envelope.Epoch, journal.AttemptOutput{
			RawScrubbed:     res.RawOutput,
			ScrubCount:      res.ScrubCount,
			Identity:        identityString(res.Identity),
			Status:          string(res.Status),
			NativeFinish:    res.NativeFinish,
			TransportStatus: res.TransportStatus,
		})
		if err != nil {
			return err
		}
		if !accepted || sel == nil {
			// Late: the epoch moved on or the turn ended.
			quarantined = true
			_, err = e.settleQuarantined(tx, emit, t.id, attemptID, res, fail)
			return err
		}
		var usage *wire.ReportedUsage
		if res.Usage != nil {
			if err := tx.SetAttemptUsageWithCache(attemptID, res.Usage.Prompt, res.Usage.Completion, res.Usage.CacheRead, res.Usage.CacheWrite); err != nil {
				return err
			}
			prompt, completion := int64(res.Usage.Prompt), int64(res.Usage.Completion)
			usage = &wire.ReportedUsage{PromptTokens: &prompt, CompletionTokens: &completion}
		}
		if _, err := e.settle(tx, emit, t.id, attemptID, res.Usage, true, fail); err != nil {
			return err
		}
		if gate != nil {
			if err := tx.SetAttemptGate(attemptID, gate.Error()); err != nil {
				return err
			}
		}
		if err := emit(t.id, wire.EventKindAttemptCompleted, wire.EvAttemptCompleted{
			AttemptID:       attemptID,
			Status:          string(res.Status),
			ScrubCount:      res.ScrubCount,
			TransportStatus: res.TransportStatus,
			Usage:           usage,
		}); err != nil {
			return err
		}
		if held, err = e.failedIn(tx, emit, label, attemptID, res, fail); err != nil {
			return err
		}
		if held != nil && e.lastInflight(label) {
			if err := emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: label, State: ParticipantUnknown}); err != nil {
				return err
			}
		}
		if fail == nil && res.Text != "" {
			if err := tx.SetAttemptText(attemptID, res.Text); err != nil {
				return err
			}
		}

		preset, reason, cause := e.selectorAnswer(res, fail, gate, sel.offered())
		sel.attemptID, sel.contextSent = attemptID, sel.cfg.Context
		if cause == "" {
			sel.by, sel.cause, sel.reason, sel.chosen = journal.SelectedBySelector, "", reason, preset
		} else {
			sel.by, sel.cause, sel.reason, sel.chosen = journal.SelectedByFallback, cause, "", sel.fallback.name
		}
		chosen = sel.eval(sel.chosen)
		exhausted, err = e.leaveIn(tx, emit, t.id, t.submissionID, t.conversationID, sel, chosen)
		return err
	})
	e.attemptDone(t, attemptID)
	if quarantined && err == nil {
		e.lateCommitted(attemptID, res)
	}
	if err == nil && !quarantined {
		e.failedCommitted(label, fail, held)
	}
	switch {
	case err == nil && !quarantined:
		e.releaseLocked(t, label, attemptID)
		e.enterChosen(t, chosen, exhausted)
	case errors.Is(err, journal.ErrNotSelecting) || quarantined && err == nil:
		// The turn ended or chose while the result was out: nothing is left
		// to choose.
		e.releaseLocked(t, label, attemptID)
	default:
		e.releaseLocked(t, label, attemptID)
		if e.isOpen(t) {
			e.finishLocked(t, StateIncomplete, reasonSubmitCheck+"internal")
		}
	}
}

// chooseFallbackLocked chooses the fallback for the selecting turn with the
// cause, for a selector that has not given an answer. A request that may be
// outstanding is abandoned: it is cancelled, its epoch superseded so that a
// late result is quarantined, and it leaves a hold on its pool that is not
// released to let the fallback's participants run. Whichever of this and a
// terminal transition commits first decides. e.mu is held.
func (e *Engine) chooseFallbackLocked(t *openTurn, cause string) {
	sel := t.selecting
	if sel == nil || !e.isOpen(t) {
		return
	}
	label := sel.label
	var (
		h         *hold
		exhausted bool
		waiting   bool
	)
	ev := sel.fallback
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		h, exhausted, waiting = nil, false, false
		sel.by, sel.cause, sel.reason, sel.chosen = journal.SelectedByFallback, cause, "", sel.fallback.name
		if sel.attemptID == "" {
			// Nothing was sent: a queued request is dropped and its pool told.
			if err := e.reportDroppedIn(tx, emit, t, nil); err != nil {
				return err
			}
		} else if row, err := tx.GetAttempt(sel.attemptID); err != nil {
			return err
		} else if row != nil && row.State == journal.AttemptWaiting {
			// Nothing is at the server: the attempt ends with its last
			// transport status, holds nothing and is not cancelled.
			if _, err := tx.BumpEpoch(t.id); err != nil {
				return err
			}
			if err := e.releaseTrials(tx, sel.attemptID); err != nil {
				return err
			}
			if err := tx.EndWaitingAttempt(sel.attemptID); err != nil {
				return err
			}
			// A retry queued for a slot is dropped with the turn's queue and
			// its pool told, by the dispatches that survive the drop.
			if err := e.reportDroppedIn(tx, emit, t, nil); err != nil {
				return err
			}
			waiting = true
		} else {
			if _, err := tx.BumpEpoch(t.id); err != nil {
				return err
			}
			if err := tx.SetCancellation(sel.attemptID, cancellationRequested); err != nil {
				return err
			}
			var err error
			if h, err = e.holdIn(tx, emit, sel.attemptID, label, e.clock.Now().UTC()); err != nil {
				return err
			}
			if err := emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: label, State: ParticipantCancelling}); err != nil {
				return err
			}
		}
		var err error
		exhausted, err = e.leaveIn(tx, emit, t.id, t.submissionID, t.conversationID, sel, ev)
		return err
	})
	switch {
	case errors.Is(err, journal.ErrNotSelecting):
		// A terminal transition committed first and left nothing to choose.
		return
	case err != nil:
		e.finishLocked(t, StateIncomplete, reasonSubmitCheck+"internal")
		return
	}
	e.dropQueued(t)
	if waiting {
		// The waiting send's goroutine ends at once: it is no longer pending.
		delete(t.pending, sel.attemptID)
		if t.waitEnded == nil {
			t.waitEnded = map[string]bool{}
		}
		t.waitEnded[sel.attemptID] = true
		if wake := t.waking[sel.attemptID]; wake != nil {
			close(wake)
			delete(t.waking, sel.attemptID)
		}
	}
	if h != nil {
		delete(t.pending, sel.attemptID)
		term := &terminal{holds: []*hold{h}}
		e.applyHolds(term)
		e.launchCancels(term)
	}
	e.enterChosen(t, ev, exhausted)
}
