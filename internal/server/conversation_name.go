package server

import (
	"encoding/json"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// handleConversationName answers conversation_name (v21 section 2). It reads
// the body from its own bytes, not through decode, and goes to the journal
// directly, so a read answers in every run state. A request that sets or
// removes is judged in this order, the first refusal being the answer: the
// request id; stopping; the body's id member; the conversation; the name
// member and its text; the size of the reply.
func (c *connection) handleConversationName(frame wire.Frame) {
	nameCount, nameValue, nameErr := wire.FindMember(frame.Body, "name")
	changes := nameErr == nil && nameCount > 0
	if changes {
		if frame.ID == "" {
			c.nameError("", &wire.Error{Code: wire.ErrorCodeBadRequest})
			return
		}
		if err := c.server.engine.RefuseIfStopping(); err != nil {
			c.nameRespond(frame.ID, nil, err)
			return
		}
		if hook := c.server.afterNameStop; hook != nil {
			hook(frame.ID)
		}
	}

	id, ok := conversationNameID(frame.Body)
	if !ok {
		c.nameError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
		return
	}
	current, err := c.server.store.ConversationName(id)
	if err != nil {
		c.nameRespond(frame.ID, nil, err)
		return
	}
	if !changes {
		c.sendNameReply(frame.ID, id, current)
		return
	}

	var name *string
	if nameCount > 1 {
		c.invalidName(frame.ID, wire.NameReasonMalformed)
		return
	}
	text, remove, reason := wire.JudgeName(nameValue)
	if reason != "" {
		c.invalidName(frame.ID, reason)
		return
	}
	if !remove {
		name = &text
	}

	if hook := c.server.afterNameRead; hook != nil {
		hook(frame.ID)
	}
	change, err := c.server.store.ChangeConversationName(id, name, func(seq int64) bool {
		return replyFits(frame.ID, wire.ConversationNameReply{ID: id, Name: name, Seq: seq})
	})
	if err != nil {
		c.nameRespond(frame.ID, nil, err)
		return
	}
	if change.Declined {
		c.nameError(frame.ID, &wire.Error{Code: wire.ErrorCodeFrame})
		return
	}
	// Written or not, the journal's own comparison made the name now the one
	// asked for; the earlier read may be stale.
	c.sendNameReply(frame.ID, id, journal.ConversationName{Name: name, Seq: change.Seq})
}

// sendNameReply sends the reply of a request that stores nothing more. A reply
// that does not fit is answered frame by the writer, and the connection is
// closed where that does not fit either.
func (c *connection) sendNameReply(requestID, id string, name journal.ConversationName) {
	c.nameRespond(requestID, wire.ConversationNameReply{ID: id, Name: name.Name, Seq: name.Seq}, nil)
}

// nameError and nameRespond answer a conversation_name request, unless the
// test seam withholds the answer; the seam is asked once the request has been
// carried through, so it also says when that was.
func (c *connection) nameError(requestID string, e *wire.Error) {
	if hook := c.server.withholdName; hook != nil && hook(requestID) {
		return
	}
	c.sendError(requestID, e)
}

func (c *connection) nameRespond(requestID string, body any, err error) {
	if hook := c.server.withholdName; hook != nil && hook(requestID) {
		return
	}
	c.respond(requestID, "conversation_name", body, err)
}

func (c *connection) invalidName(requestID, reason string) {
	c.nameError(requestID, &wire.Error{Code: wire.ErrorCodeInvalidName, Reason: &reason})
}

// conversationNameID finds the body's id member from its own bytes: exactly
// one member whose key is id, a JSON string. The text it holds is the id
// looked up, by an exact match.
func conversationNameID(body []byte) (string, bool) {
	count, value, err := wire.FindMember(body, "id")
	if err != nil || count != 1 || len(value) == 0 || value[0] != '"' {
		return "", false
	}
	var id string
	if err := json.Unmarshal(value, &id); err != nil {
		return "", false
	}
	return id, true
}
