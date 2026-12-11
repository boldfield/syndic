package engine

import (
	"errors"
	"fmt"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// retryTurnNotRetryable is the refusal of a retry submit whose source turn is
// not retryable (v23 delta, sections 1 and 2): its state is not incomplete or
// cancelled, or it ended before any candidate was frozen. An open turn has no
// terminal state and reports state:open. It is nil for a retryable turn.
func retryTurnNotRetryable(row *journal.TurnRow) *wire.Error {
	var detail string
	switch {
	case row.TerminalState == "":
		detail = "state:open"
	case row.TerminalState != StateIncomplete && row.TerminalState != StateCancelled:
		detail = "state:" + row.TerminalState
	case row.CandidateID == "":
		detail = "no_candidate"
	default:
		return nil
	}
	refused := refusal(wire.ErrorCodeNotRetryable)
	refused.Detail = strPtr(detail)
	return refused
}

// retryTurnSource tests a retry submit's members in the order of v23 delta
// section 2 and returns the source turn it names. It is called after
// deduplication, stopping, busy and orphaned_holds, and before the preset is
// resolved.
func (e *Engine) retryTurnSource(req wire.SubmitRequest) (*journal.TurnRow, error) {
	if req.Input != "" {
		return nil, retryTurnMemberRefusal("input")
	}
	if len(req.Attachments) > 0 {
		return nil, retryTurnMemberRefusal("attachments")
	}
	row, err := e.store.GetTurn(req.RetryOf)
	switch {
	case errors.Is(err, journal.ErrTurnNotFound):
		unknown := refusal(wire.ErrorCodeNotFound)
		unknown.Detail = strPtr("retry_turn_unknown")
		return nil, unknown
	case err != nil:
		return nil, fmt.Errorf("engine: retry source: %w", err)
	}
	if refused := retryTurnNotRetryable(row); refused != nil {
		return nil, refused
	}
	if req.ConversationID != nil && *req.ConversationID != row.ConversationID {
		return nil, retryTurnMemberRefusal("conversation_id")
	}
	return row, nil
}

func retryTurnMemberRefusal(name string) *wire.Error {
	bad := refusal(wire.ErrorCodeBadRequest)
	bad.Detail = strPtr("retry_member:" + name)
	return bad
}

// retryTurnAttachments returns the source's attachments as a new turn is
// given them: the stored bytes, in the order they are stored (ascending by
// path), each with the executable bit recorded for it. Nothing is read from
// disk.
func retryTurnAttachments(tx *journal.Tx, sourceID string) ([]journal.AttachmentContent, error) {
	stored, err := tx.TurnAttachments(sourceID)
	if err != nil {
		return nil, fmt.Errorf("source attachments: %w", err)
	}
	out := make([]journal.AttachmentContent, 0, len(stored))
	for _, a := range stored {
		ownerExec, err := tx.ObservationOwnerExec(sourceID, a.Path)
		if err != nil {
			return nil, err
		}
		out = append(out, journal.AttachmentContent{Path: a.Path, Content: a.Content, OwnerExec: ownerExec})
	}
	return out, nil
}

// retryTurnHasAttachments reports whether the source carries attachments,
// from its record, before the transaction reads them.
func retryTurnHasAttachments(row *journal.TurnRow) bool {
	return row.AttachmentsHash != "" && row.AttachmentsHash != "none"
}
