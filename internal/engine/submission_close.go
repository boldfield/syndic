package engine

import (
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// CloseSubmission closes submissionID (v24 delta, section 2, "Closing") in one
// transaction under the engine's lock. A close that would write is refused
// stopping or probing and writes nothing; admitted, and closed for an id that
// is already closed, are answered in every state. The time written is the
// engine's clock's.
func (e *Engine) CloseSubmission(submissionID string) (journal.CloseResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var result journal.CloseResult
	err := e.store.Tx(func(tx *journal.Tx) error {
		var err error
		result, err = tx.CloseSubmission(submissionID, e.clock.Now().UTC())
		if err != nil {
			return err
		}
		if result.Outcome != journal.CloseClosedNow {
			return nil
		}
		switch {
		case e.stopping:
			return refusal(wire.ErrorCodeStopping)
		case !e.started && e.runState == "probing":
			return refusal(wire.ErrorCodeProbing)
		}
		return nil
	})
	if err != nil {
		return journal.CloseResult{}, err
	}
	return result, nil
}
