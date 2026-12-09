package server

import (
	"bytes"

	"github.com/boldfield/syndic/internal/wire"
)

// handleConversationHidden answers conversation_hidden (v22 section 2). Like
// conversation_name it reads the body from its own bytes and goes to the
// journal directly, so a read answers in every run state. A request that sets
// is judged in this order, the first refusal being the answer: the request id;
// stopping; the body's id member; the conversation; the hidden member; the
// size of the reply.
func (c *connection) handleConversationHidden(frame wire.Frame) {
	hiddenCount, hiddenValue, hiddenErr := wire.FindMember(frame.Body, "hidden")
	sets := hiddenErr == nil && hiddenCount > 0
	if sets {
		if frame.ID == "" {
			c.sendError("", &wire.Error{Code: wire.ErrorCodeBadRequest})
			return
		}
		if err := c.server.engine.RefuseIfStopping(); err != nil {
			c.respond(frame.ID, "conversation_hidden", nil, err)
			return
		}
	}

	id, ok := conversationNameID(frame.Body)
	if !ok {
		c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
		return
	}
	current, err := c.server.store.ConversationHidden(id)
	if err != nil {
		c.respond(frame.ID, "conversation_hidden", nil, err)
		return
	}
	if !sets {
		c.respond(frame.ID, "conversation_hidden", wire.ConversationHiddenReply{ID: id, Hidden: current.Hidden, Seq: current.Seq}, nil)
		return
	}

	var hidden bool
	switch value := bytes.TrimSpace(hiddenValue); {
	case hiddenCount > 1, string(value) != "true" && string(value) != "false":
		c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
		return
	default:
		hidden = string(value) == "true"
	}

	if hook := c.server.afterHiddenRead; hook != nil {
		hook(frame.ID)
	}
	change, err := c.server.store.ChangeConversationHidden(id, hidden, func(seq int64) bool {
		return replyFits(frame.ID, wire.ConversationHiddenReply{ID: id, Hidden: hidden, Seq: seq})
	})
	if err != nil {
		c.respond(frame.ID, "conversation_hidden", nil, err)
		return
	}
	if change.Declined {
		c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeFrame})
		return
	}
	c.respond(frame.ID, "conversation_hidden", wire.ConversationHiddenReply{ID: id, Hidden: hidden, Seq: change.Seq}, nil)
}
