package server

import (
	"github.com/boldfield/syndic/internal/wire"
)

// handlePreset answers preset (v24 delta, section 4). It reads the body from
// its own bytes and judges the form before the engine's state: name present, a
// well-formed string, not given twice; every failure is bad_request in every
// state. Null is not a string.
func (c *connection) handlePreset(frame wire.Frame) {
	name, detail, ok := judgePresetForm(frame)
	if !ok {
		e := &wire.Error{Code: wire.ErrorCodeBadRequest}
		if detail != "" {
			e.Detail = &detail
		}
		c.sendError(frame.ID, e)
		return
	}
	reply, err := c.server.engine.DescribePreset(name)
	c.respond(frame.ID, "preset", reply, err)
}

func judgePresetForm(frame wire.Frame) (name, detail string, ok bool) {
	idTooLong := !wire.RequestIDWithinBound(frame.ID)
	members, err := wire.ReadMembers(frame.Body, false, "name")
	if err != nil || !members["name"].Present || idTooLong {
		return "", wire.FormDetail(idTooLong, ""), false
	}
	name, err = wire.WellFormedString(members["name"].Raw)
	if err != nil {
		return "", "", false
	}
	return name, "", true
}
