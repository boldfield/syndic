package server

import (
	"time"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// handleSubmission answers submission (v24 delta, section 2). It reads the
// body from its own bytes and tests its form before anything of the engine's
// state or the journal: the request id's bound, then submission_id (present,
// a well-formed non-empty string within its bound, given once), then close.
// Every failure is bad_request in every state. A lookup goes to the journal
// directly and so is answered in every state; a close goes through the engine,
// which holds its lock.
func (c *connection) handleSubmission(frame wire.Frame) {
	submissionID, closing, detail, ok := judgeSubmissionForm(frame)
	if !ok {
		e := &wire.Error{Code: wire.ErrorCodeBadRequest}
		if detail != "" {
			e.Detail = &detail
		}
		c.sendError(frame.ID, e)
		return
	}

	var reply wire.SubmissionReply
	if closing {
		result, err := c.server.engine.CloseSubmission(submissionID)
		if err != nil {
			c.respond(frame.ID, "submission", nil, err)
			return
		}
		reply = wire.SubmissionReply{SubmissionID: submissionID}
		switch result.Outcome {
		case journal.CloseAdmitted:
			reply.Outcome = wire.SubmissionAdmitted
			reply.TurnID = result.TurnID
			reply.ConversationID = result.ConversationID
		default:
			reply.Outcome = wire.SubmissionClosed
			reply.ClosedAt = result.ClosedAt.UTC().Format(time.RFC3339Nano)
		}
		c.respond(frame.ID, "submission", reply, nil)
		return
	}

	var lookup journal.SubmissionLookup
	err := c.server.store.Tx(func(tx *journal.Tx) error {
		var err error
		lookup, err = tx.LookupSubmission(submissionID)
		return err
	})
	if err != nil {
		c.respond(frame.ID, "submission", nil, err)
		return
	}
	reply = wire.SubmissionReply{SubmissionID: submissionID}
	switch lookup.Status {
	case journal.SubmissionAdmitted:
		reply.Outcome = wire.SubmissionAdmitted
		reply.TurnID = lookup.TurnID
		reply.ConversationID = lookup.ConversationID
	case journal.SubmissionClosed:
		reply.Outcome = wire.SubmissionClosed
		reply.ClosedAt = lookup.ClosedAt.UTC().Format(time.RFC3339Nano)
	default:
		reply.Outcome = wire.SubmissionUnknown
	}
	c.respond(frame.ID, "submission", reply, nil)
}

// judgeSubmissionForm tests the form of a submission request. When it is not
// sound, ok is false and detail is the detail of the bad_request, if any.
func judgeSubmissionForm(frame wire.Frame) (submissionID string, closing bool, detail string, ok bool) {
	idTooLong := !wire.RequestIDWithinBound(frame.ID)
	fail := func(other string) (string, bool, string, bool) {
		return "", false, wire.FormDetail(idTooLong, other), false
	}
	members, err := wire.ReadMembers(frame.Body, false, "submission_id", "close")
	if err != nil {
		return fail("")
	}
	idMember := members["submission_id"]
	if !idMember.Present {
		return fail("")
	}
	id, err := wire.WellFormedString(idMember.Raw)
	if err != nil || id == "" {
		return fail("")
	}
	if !wire.SubmissionIDWithinBound(id) {
		return fail(wire.DetailSubmissionIDTooLong)
	}
	if m := members["close"]; m.Present {
		if wire.CloseIsTrue(m.Raw) != nil {
			return fail("")
		}
		closing = true
	}
	if idTooLong {
		return fail("")
	}
	return id, closing, "", true
}
