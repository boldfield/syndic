package engine

import (
	"fmt"
	"slices"

	"github.com/boldfield/syndic/internal/deliberate"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/transport"
)

// startIntegration begins the integration phase: it journals
// integration_dispatched, sets the phase and hands the integrator's dispatch
// to the scheduler. e.mu is held.
func (e *Engine) startIntegration(t *openTurn) {
	fail := reasonIntegrationFailed + t.author
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := tx.SetDeliberationPhase(t.id, journal.PhaseIntegrate); err != nil {
			return err
		}
		return tx.EmitDeliberationEvent(t.id, journal.EventIntegrationDispatched)
	})
	if err != nil {
		e.finishLocked(t, StateIncomplete, fail)
		return
	}
	if err := e.schedule(t, t.author, func() { e.startIntegrator(t) }); err != nil {
		e.finishLocked(t, StateIncomplete, fail)
	}
}

// startIntegrator begins the integrator's attempt and calls the adapter on its
// own goroutine. Its result is handled as an author's in a review-mode turn.
// It runs with e.mu held and the pool slot taken.
func (e *Engine) startIntegrator(t *openTurn) {
	req, attemptID, err := e.dispatchIntegrator(t)
	if err != nil {
		if r, ok := asRefusal(err); ok {
			e.finishBudget(t, r)
		} else {
			e.finishLocked(t, StateIncomplete, reasonIntegrationFailed+t.author)
		}
		e.releaseLocked(t.author)
		return
	}
	go e.runAuthor(t, req, attemptID)
}

// dispatchIntegrator builds the integration prompt, which carries every
// proposal and every critique complete, and dispatches it with no tool
// definitions. e.mu is held.
func (e *Engine) dispatchIntegrator(t *openTurn) (transport.CompleteRequest, string, error) {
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
	req, attemptID, err := e.dispatchAuthorWith(t, msgs, nil, msgs[len(msgs)-1].Content, StateAuthorDispatched, senderUser, false)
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
