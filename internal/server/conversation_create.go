package server

import (
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/wire"
)

// handleConversationCreate answers conversation_create (v24 delta, section
// 3). It reads the body from its own bytes and tests step 1, the form, before
// the engine's state and before the journal: every failure is bad_request in
// every state. Steps 2 and 3 are the engine's, in one transaction.
func (c *connection) handleConversationCreate(frame wire.Frame) {
	req, detail, ok := judgeConversationCreateForm(frame)
	if !ok {
		e := &wire.Error{Code: wire.ErrorCodeBadRequest}
		if detail != "" {
			e.Detail = &detail
		}
		c.sendError(frame.ID, e)
		return
	}
	reply, err := c.server.engine.CreateConversation(req)
	c.respond(frame.ID, "conversation_create", reply, err)
}

// judgeConversationCreateForm is step 1: the request id's bound; creation_id
// present, well-formed, non-empty and within 128 bytes; each of from_turn,
// name and workspace absent (or null) or a well-formed string; none of the
// four names given twice; workspace not present with from_turn.
func judgeConversationCreateForm(frame wire.Frame) (req engine.ConversationCreation, detail string, ok bool) {
	idTooLong := !wire.RequestIDWithinBound(frame.ID)
	fail := func() (engine.ConversationCreation, string, bool) {
		return engine.ConversationCreation{}, wire.FormDetail(idTooLong, ""), false
	}
	members, err := wire.ReadMembers(frame.Body, true, "creation_id", "from_turn", "name", "workspace")
	if err != nil {
		return fail()
	}
	// creation_id is required, so a null is the same as a missing member.
	creation := members["creation_id"]
	if !creation.Present {
		return fail()
	}
	creationID, err := wire.WellFormedString(creation.Raw)
	if err != nil || creationID == "" || !wire.CreationIDWithinBound(creationID) {
		return fail()
	}
	optional := func(key string) (*string, bool) {
		m := members[key]
		if !m.Present {
			return nil, true
		}
		s, err := wire.WellFormedString(m.Raw)
		return &s, err == nil
	}
	fromTurn, ok1 := optional("from_turn")
	name, ok2 := optional("name")
	workspace, ok3 := optional("workspace")
	if !ok1 || !ok2 || !ok3 || (workspace != nil && fromTurn != nil) || idTooLong {
		return fail()
	}
	return engine.ConversationCreation{CreationID: creationID, FromTurn: fromTurn, Name: name, Workspace: workspace}, "", true
}
