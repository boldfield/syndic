package engine

import (
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// appendRetryTurnMessages journals a retry turn's two messages (v23 delta
// section 3, "How they are journaled") directly after the request message, in
// order, each with the request message's phase and recipients and the sender
// engine, and announces each with message_appended. A nil context journals
// nothing. It runs in the transaction that journaled the request message.
func appendRetryTurnMessages(tx *journal.Tx, emit hub.Emit, turnID, phase string, recipients []string, c *retryTurnContext) error {
	if c == nil {
		return nil
	}
	for _, content := range []string{c.Answer, c.Note} {
		msgID, sum, size, err := tx.AppendMessage(turnID, phase, senderEngine, recipients, []byte(content), nil)
		if err != nil {
			return err
		}
		if err := emit(turnID, wire.EventKindMessageAppended, wire.EvMessageAppended{
			MsgID:   msgID,
			TurnID:  turnID,
			Phase:   phase,
			Sender:  senderEngine,
			SHA256:  sum,
			ByteLen: int64(size),
		}); err != nil {
			return err
		}
	}
	return nil
}
