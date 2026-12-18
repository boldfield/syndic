package server

import (
	"bytes"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/wire"
)

// handleConversationSandbox answers conversation_sandbox (v26 delta, section
// 3). The form is judged first, from the body's own bytes, in every state; the
// refusals that follow are the engine's, in the order the delta gives.
func (c *connection) handleConversationSandbox(frame wire.Frame) {
	req, detail, ok := judgeConversationSandboxForm(frame)
	if !ok {
		e := &wire.Error{Code: wire.ErrorCodeBadRequest}
		if detail != "" {
			e.Detail = &detail
		}
		c.sendError(frame.ID, e)
		return
	}
	reply, err := c.server.engine.ConversationSandbox(req)
	c.respond(frame.ID, "conversation_sandbox", reply, err)
}

// judgeConversationSandboxForm is step 1: the request id not empty and within
// its bound; id present, a well-formed string and not null; opt_out absent or
// a JSON boolean; neither name given twice. A member of another name is
// ignored.
func judgeConversationSandboxForm(frame wire.Frame) (req engine.ConversationSandboxChange, detail string, ok bool) {
	idTooLong := !wire.RequestIDWithinBound(frame.ID)
	fail := func() (engine.ConversationSandboxChange, string, bool) {
		return engine.ConversationSandboxChange{}, wire.FormDetail(idTooLong, ""), false
	}
	members, err := wire.ReadMembers(frame.Body, false, "id", "opt_out")
	if err != nil || frame.ID == "" || idTooLong {
		return fail()
	}
	idMember := members["id"]
	if !idMember.Present {
		return fail()
	}
	id, err := wire.WellFormedString(idMember.Raw)
	if err != nil {
		return fail()
	}
	req.ID = id
	if m := members["opt_out"]; m.Present {
		switch string(bytes.TrimSpace(m.Raw)) {
		case "true":
			t := true
			req.OptOut = &t
		case "false":
			f := false
			req.OptOut = &f
		default:
			return fail()
		}
	}
	return req, "", true
}
