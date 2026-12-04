package main

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/boldfield/syndic/internal/wire"
)

// runProgress turns the events of one turn into the progress lines of syndic
// run (docs/features/run.md, Output). It holds what a line needs that its
// event does not carry: the participant and phase of each attempt, the name of
// each tool call, and the round. A line names participants, ids, states and
// codes only, never model output, a prompt, tool arguments or tool results.
type runProgress struct {
	turnID string
	// open is whether the turn's turn_submitted event has been seen. Events
	// carry no turn id in most cases, and the engine has one open turn at a
	// time, so everything between turn_submitted and the terminal state is
	// this turn's.
	open     bool
	attempts map[string]attemptInfo
	calls    map[string]string
	round    int
}

type attemptInfo struct{ participant, phase string }

func newRunProgress(turnID string) *runProgress {
	return &runProgress{turnID: turnID, attempts: map[string]attemptInfo{}, calls: map[string]string{}}
}

// line is the progress line for the frame, without its time prefix, or "" when
// the frame has none.
func (p *runProgress) line(f wire.Frame) string {
	if f.Kind == wire.EventKindTurnSubmitted {
		var ev wire.EvTurnSubmitted
		if json.Unmarshal(f.Body, &ev) == nil && ev.TurnID == p.turnID {
			p.open = true
		}
		return ""
	}
	if !p.open {
		return ""
	}
	switch f.Kind {
	case wire.EventKindTurnState:
		var ev wire.EvTurnState
		if json.Unmarshal(f.Body, &ev) != nil || ev.TurnID != p.turnID {
			return ""
		}
		if ev.State == "revision_dispatched" {
			p.round++
			return fmt.Sprintf("round %d", p.round)
		}
		if terminalStates[ev.State] {
			p.open = false
		}
		return "state " + ev.State
	case wire.EventKindAttemptBegun:
		var ev wire.EvAttemptBegun
		if json.Unmarshal(f.Body, &ev) != nil {
			return ""
		}
		p.attempts[ev.AttemptID] = attemptInfo{ev.Participant, ev.Phase}
		return ev.Participant + " " + ev.Phase + " started"
	case wire.EventKindAttemptCompleted:
		var ev wire.EvAttemptCompleted
		if json.Unmarshal(f.Body, &ev) != nil {
			return ""
		}
		a := p.attempts[ev.AttemptID]
		line := a.participant + " " + a.phase + " " + ev.Status
		if ev.TransportStatus != "" && ev.TransportStatus != "ok" {
			line += " " + ev.TransportStatus
		}
		return line
	case wire.EventKindToolCallAccepted:
		var ev struct {
			CallID      string `json:"call_id"`
			Participant string `json:"participant"`
			Name        string `json:"name"`
		}
		if json.Unmarshal(f.Body, &ev) != nil {
			return ""
		}
		p.calls[ev.CallID] = ev.Name
		return ev.Participant + " tool " + ev.Name
	case wire.EventKindToolResult:
		var ev struct {
			CallID    string `json:"call_id"`
			Status    string `json:"status"`
			ErrorCode string `json:"error_code"`
		}
		if json.Unmarshal(f.Body, &ev) != nil {
			return ""
		}
		name, ok := p.calls[ev.CallID]
		if !ok {
			name = "?"
		}
		line := "tool " + name + " " + ev.Status
		if ev.ErrorCode != "" {
			line += " " + ev.ErrorCode
		}
		return line
	case wire.EventKindVerdictRecorded:
		var ev wire.EvVerdictRecorded
		if json.Unmarshal(f.Body, &ev) != nil {
			return ""
		}
		return p.attempts[ev.AttemptID].participant + " " + ev.ValidationStatus
	case wire.EventKindBlockOpened:
		var ev wire.EvBlockOpened
		if json.Unmarshal(f.Body, &ev) != nil {
			return ""
		}
		return "block " + ev.BlockID + " " + ev.Severity
	case wire.EventKindProposalsDispatched:
		return "phase propose"
	case wire.EventKindCritiquesDispatched:
		return "phase critique"
	case wire.EventKindIntegrationDispatched:
		return "phase integrate"
	}
	return ""
}

// progressWriter writes the lines of a turn to w, each prefixed with the time
// since start as [mm:ss] and written whole in one call. A nil progressWriter
// writes nothing.
type progressWriter struct {
	w     io.Writer
	start time.Time
	p     *runProgress
}

func newProgressWriter(w io.Writer, turnID string, start time.Time) *progressWriter {
	return &progressWriter{w: w, start: start, p: newRunProgress(turnID)}
}

// frame writes the line of one event, if it has one.
func (pw *progressWriter) frame(f wire.Frame) {
	if pw == nil {
		return
	}
	l := pw.p.line(f)
	if l == "" {
		return
	}
	s := int(time.Since(pw.start).Seconds())
	_, _ = fmt.Fprintf(pw.w, "[%02d:%02d] %s\n", s/60, s%60, l)
}
