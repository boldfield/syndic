package engine

import (
	"fmt"
	"slices"
	"time"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/deliberate"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// startIntegration begins the integration phase: it journals
// integration_dispatched, sets the phase and hands the integrator's dispatch
// to the scheduler. e.mu is held.
func (e *Engine) startIntegration(t *openTurn) {
	// The first review starts every participant's count from zero, and the
	// integrator's per-turn bound from none used.
	t.resetReviewerCounts()
	fail := reasonIntegrationFailed + t.author
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := tx.SetDeliberationPhase(t.id, journal.PhaseIntegrate); err != nil {
			return err
		}
		return emit(t.id, journal.EventIntegrationDispatched, map[string]any{"turn_id": t.id})
	})
	if err != nil {
		e.finishLocked(t, StateIncomplete, fail)
		return
	}
	if err := e.schedule(t, t.author, phaseAuthor, func(d *dispatch) { e.startIntegrator(t, d) }); err != nil {
		e.finishLocked(t, StateIncomplete, fail)
	}
}

// startIntegrator begins the integrator's attempt, dispatch d, and calls the
// adapter on its own goroutine. Its result is handled as an author's in a
// review-mode turn. It runs with e.mu held and the pool slot taken.
func (e *Engine) startIntegrator(t *openTurn, d *dispatch) {
	req, attemptID, err := e.dispatchIntegrator(t, d)
	if err != nil {
		if e.requeueCooling(d, err) {
			return
		}
		if r, ok := asRefusal(err); ok {
			e.finishBudget(t, r)
		} else {
			e.finishLocked(t, StateIncomplete, reasonIntegrationFailed+t.author)
		}
		e.releaseLocked(d)
		return
	}
	go e.runAuthor(t, d, req, attemptID)
}

// dispatchIntegrator builds the integration prompt, which carries every
// proposal and every critique complete, and dispatches it, as dispatch d,
// with the preset's tool definitions. e.mu is held.
func (e *Engine) dispatchIntegrator(t *openTurn, d *dispatch) (transport.CompleteRequest, string, error) {
	own := slices.Index(t.proposers, t.author)
	if own < 0 {
		return transport.CompleteRequest{}, "", fmt.Errorf("integrator %q is not a proposer", t.author)
	}
	msgs, err := prompt.Integration(t.history, t.input, t.proposals, t.critiques, own, e.rand)
	if err != nil {
		return transport.CompleteRequest{}, "", err
	}
	if msgs, err = prompt.AppendAttachments(msgs, t.input, t.attachments, e.rand); err != nil {
		return transport.CompleteRequest{}, "", err
	}
	defs, limited, err := e.authorToolDefs(t)
	if err != nil {
		return transport.CompleteRequest{}, "", err
	}
	request := msgs[len(msgs)-1].Content
	if msgs, err = e.withMCPIndex(t, mcpSetTools, t.eff.Preset.Tools, t.author, nil, msgs, defs); err != nil {
		return transport.CompleteRequest{}, "", err
	}
	if limited {
		msgs = append(msgs, transport.Message{Role: "user", Content: toolLimitStatement})
	}
	t.toolLimited = limited
	t.allowanceLimited = false
	req, attemptID, err := e.dispatchAuthorWith(t, d, msgs, defs, request, StateAuthorDispatched, senderUser, false, accountBuild, nil)
	if err == nil {
		t.integrationAttempt = attemptID
	}
	return req, attemptID, err
}

// deliberationDocument builds the deliberation document for a candidate with
// the given disposition.
func (e *Engine) deliberationDocument(t *openTurn, disposition []byte) ([]byte, error) {
	return deliberate.Document(textBytes(t.proposals), textBytes(t.critiques), disposition)
}

func textBytes(ss []string) [][]byte {
	out := make([][]byte, len(ss))
	for i, s := range ss {
		out[i] = []byte(s)
	}
	return out
}

// bindDeliberation journals the candidate's disposition with its round and
// candidate id, stored by content hash, and sets the deliberation hash the
// candidate hash binds.
func (e *Engine) bindDeliberation(tx *journal.Tx, t *openTurn, attemptID, candidateID string, round int, disposition []byte, hash string) error {
	if _, err := tx.RecordDisposition(journal.DeliberationItemInput{
		TurnID:         t.id,
		Participant:    t.author,
		RosterPosition: slices.Index(t.proposers, t.author),
		AttemptID:      attemptID,
		Content:        disposition,
	}, round, candidateID); err != nil {
		return err
	}
	return tx.SetCandidateDeliberationHash(candidateID, hash)
}

// integrationRepair is the one repair a malformed integration result gets: the
// request it answered and the malformed result.
type integrationRepair struct {
	req       transport.CompleteRequest
	malformed string
}

// repairIntegration gives back the pool slot of the integrator's dispatch d
// and hands its repair to the scheduler. The allowance is one per
// integration attempt: the repair is an attempt that records the one it
// repairs, and a malformed result of such an attempt ends the turn, so a
// revision's integration, a new attempt, has its own.
func (e *Engine) repairIntegration(t *openTurn, d *dispatch) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r := t.integrationRepair
	t.integrationRepair = nil
	e.releaseLocked(d)
	if r == nil || !e.isOpen(t) {
		return
	}
	if err := e.schedule(t, t.author, phaseAuthor, func(next *dispatch) { e.startIntegrationRepair(t, next, *r) }); err != nil {
		e.finishLocked(t, StateIncomplete, reasonIntegrationFailed+t.author)
	}
}

// startIntegrationRepair begins the repair attempt, dispatch d, and calls the
// adapter on its own goroutine. It runs with e.mu held and the pool slot
// taken.
func (e *Engine) startIntegrationRepair(t *openTurn, d *dispatch, r integrationRepair) {
	req, attemptID, err := e.dispatchIntegrationRepair(t, d, r)
	if err != nil {
		if e.requeueCooling(d, err) {
			return
		}
		if ref, ok := asRefusal(err); ok {
			e.finishBudget(t, ref)
		} else {
			e.finishLocked(t, StateIncomplete, reasonIntegrationFailed+t.author)
		}
		e.releaseLocked(d)
		return
	}
	go e.runAuthor(t, d, req, attemptID)
}

// dispatchIntegrationRepair records the repair attempt, dispatch d, which
// carries the original request's messages, the malformed result and the
// repair instruction, offers no tool definitions and has the integration
// bound. It records the attempt it repairs. e.mu is held.
func (e *Engine) dispatchIntegrationRepair(t *openTurn, d *dispatch, r integrationRepair) (transport.CompleteRequest, string, error) {
	p := e.participantConfig(t.author)
	maxOut := budget.ClampOutput(*t.eff.Budgets.IntegratorMaxOutputTokens, e.built.Participants[t.author].OutputBound)
	deadline := e.attemptDeadline(t)
	msgs := prompt.IntegrationRepair(dropMCPIndex(r.req.Messages, r.req.Tools), r.malformed)

	var req transport.CompleteRequest
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := e.refuseSend(tx, t.author); err != nil {
			return err
		}
		turn, err := tx.GetTurn(t.id)
		if err != nil {
			return err
		}
		estimated, err := e.reserve(tx, t, t.author, msgs, nil, maxOut)
		if err != nil {
			return err
		}
		msgID, sum, size, err := tx.AppendMessage(t.id, phaseAuthor, senderEngine, []string{t.author}, []byte(msgs[len(msgs)-1].Content), nil)
		if err != nil {
			return err
		}
		if err := emit(t.id, wire.EventKindMessageAppended, wire.EvMessageAppended{
			MsgID:   msgID,
			TurnID:  t.id,
			Phase:   phaseAuthor,
			Sender:  senderEngine,
			SHA256:  sum,
			ByteLen: int64(size),
		}); err != nil {
			return err
		}
		attemptID, err := e.beginSend(tx, journal.AttemptParams{
			TurnID:                t.id,
			Participant:           t.author,
			Phase:                 phaseAuthor,
			Epoch:                 turn.Epoch,
			Deadline:              &deadline,
			MaxOutputTokens:       maxOut,
			EstimatedPromptTokens: estimated,
			RepairOf:              r.req.Envelope.AttemptID,
		})
		if err != nil {
			return err
		}
		repairOf := r.req.Envelope.AttemptID
		if err := emit(t.id, wire.EventKindAttemptBegun, wire.EvAttemptBegun{
			AttemptID:             attemptID,
			Participant:           t.author,
			Phase:                 phaseAuthor,
			Epoch:                 int64(turn.Epoch),
			Deadline:              deadline.Format(time.RFC3339Nano),
			MaxOutputTokens:       int64(maxOut),
			EstimatedPromptTokens: int64(estimated),
			RepairOf:              &repairOf,
		}); err != nil {
			return err
		}
		if err := emit("", wire.EventKindParticipantState, wire.EvParticipantState{
			Participant: t.author,
			State:       ParticipantRunning,
		}); err != nil {
			return err
		}
		req = transport.CompleteRequest{
			Envelope: transport.AttemptEnvelope{
				Participant: t.author,
				TurnID:      t.id,
				Phase:       phaseAuthor,
				Epoch:       turn.Epoch,
				AttemptID:   attemptID,
			},
			Model:           p.Model,
			Messages:        msgs,
			MaxOutputTokens: maxOut,
			Deadline:        deadline,
		}
		return nil
	})
	if err != nil {
		return transport.CompleteRequest{}, "", err
	}
	t.integrationAttempt = req.Envelope.AttemptID
	e.markRunning(d, req.Envelope.AttemptID, phaseAuthor)
	e.armAttempt(t, req.Envelope.AttemptID, deadline)
	return req, req.Envelope.AttemptID, nil
}
