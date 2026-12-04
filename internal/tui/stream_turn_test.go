package tui

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

func streamFrame(seq int64, kind string, body map[string]any) wire.Frame {
	return wire.Frame{Seq: seq, Kind: kind, Body: evBody(body)}
}

// replayOlderThenOwn feeds an older turn O of another conversation, then the
// new turn N's own first frames.
func replayOlderThenOwn(s State) State {
	frames := []wire.Frame{
		streamFrame(1, wire.EventKindTurnSubmitted, map[string]any{"turn_id": "O", "submission_id": "sO", "conversation_id": "other"}),
		streamFrame(2, wire.EventKindTurnState, map[string]any{"turn_id": "O", "state": "author_running"}),
		streamFrame(3, wire.EventKindMessageAppended, map[string]any{"msg_id": "mO", "turn_id": "O", "phase": "author", "sender": "oldauthor"}),
		streamFrame(4, wire.EventKindAttemptBegun, map[string]any{"attempt_id": "atO", "participant": "oldauthor", "phase": "author"}),
		streamFrame(5, wire.EventKindToolCallAccepted, map[string]any{"call_id": "cO", "attempt_id": "atO", "participant": "oldauthor", "name": "read", "class": "none"}),
		streamFrame(6, wire.EventKindToolResult, map[string]any{"call_id": "cO", "result_id": "rO", "status": "executed", "byte_len": 1}),
		streamFrame(7, wire.EventKindAttemptBegun, map[string]any{"attempt_id": "atOR", "participant": "oldreviewer", "phase": "review"}),
		streamFrame(8, wire.EventKindTurnState, map[string]any{"turn_id": "O", "state": "approved"}),
		streamFrame(9, wire.EventKindTurnSubmitted, map[string]any{"turn_id": "N", "submission_id": "sN", "conversation_id": "mine"}),
		streamFrame(10, wire.EventKindMessageAppended, map[string]any{"msg_id": "mN", "turn_id": "N", "phase": "author", "sender": "newauthor"}),
		streamFrame(11, wire.EventKindAttemptBegun, map[string]any{"attempt_id": "atN", "participant": "newauthor", "phase": "author"}),
		streamFrame(12, wire.EventKindToolCallAccepted, map[string]any{"call_id": "cN", "attempt_id": "atN", "participant": "newauthor", "name": "read", "class": "none"}),
	}
	for _, f := range frames {
		s = apply(s, f)
	}
	return s
}

func checkReplayAttribution(t *testing.T, s State) {
	t.Helper()
	if got := s.Attempts["atO"].TurnID; got != "O" {
		t.Errorf("old attempt turn = %q, want O", got)
	}
	if got := s.ToolCalls["cO"].TurnID; got != "O" {
		t.Errorf("old call turn = %q, want O", got)
	}
	if got := s.Attempts["atOR"].TurnID; got != "O" {
		t.Errorf("old review attempt turn = %q, want O", got)
	}
	if got := s.ToolCalls["cN"].TurnID; got != "N" {
		t.Errorf("new call turn = %q, want N", got)
	}
	n := 0
	for _, c := range s.ToolCalls {
		if c.TurnID == "N" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("turn N has %d calls, want 1", n)
	}
	lines := strings.Join(toolProgressLines(s, "N", 0), "\n")
	if !strings.Contains(lines, "read") || strings.Count(lines, "\n") != 0 {
		t.Errorf("progress for N should be one line, got:\n%s", lines)
	}
	ti := s.Turns["N"]
	for _, r := range ti.Reviewers {
		if r == "oldreviewer" {
			t.Errorf("N's reviewers include the old turn's reviewer: %v", ti.Reviewers)
		}
	}
	if ti.Author != "newauthor" {
		t.Errorf("N's author = %q, want newauthor", ti.Author)
	}
	if o := s.Turns["O"]; o.Author != "oldauthor" || len(o.Reviewers) != 1 || o.Reviewers[0] != "oldreviewer" {
		t.Errorf("O's author/reviewers = %q %v", o.Author, o.Reviewers)
	}
}

func TestReplayedHistoryKeepsItsOwnTurnWhenSubmitReplySetCurrentTurn(t *testing.T) {
	s := NewState()
	s.CurrentTurn = "N"
	s = replayOlderThenOwn(s)
	checkReplayAttribution(t, s)
}

func TestReplayedHistoryKeepsItsOwnTurnWithoutCurrentTurn(t *testing.T) {
	s := replayOlderThenOwn(NewState())
	checkReplayAttribution(t, s)
}

func TestAttemptFallsBackToCurrentTurnWhenStreamNamedNone(t *testing.T) {
	s := NewState()
	s.CurrentTurn = "T"
	s.Turns = map[string]TurnInfo{"T": {ID: "T", ReviewerStates: map[string]string{}}}
	s = apply(s, streamFrame(1, wire.EventKindAttemptBegun, map[string]any{"attempt_id": "at1", "participant": "alice", "phase": "author"}))
	if got := s.Attempts["at1"].TurnID; got != "T" {
		t.Errorf("attempt turn = %q, want T", got)
	}
	if s.StreamTurn != "" {
		t.Errorf("StreamTurn = %q, want empty", s.StreamTurn)
	}
}

func TestToolCallForUnseenAttemptTakesTheStreamTurn(t *testing.T) {
	s := NewState()
	s.CurrentTurn = "T"
	s = apply(s, streamFrame(1, wire.EventKindTurnState, map[string]any{"turn_id": "U", "state": "author_running"}))
	s = apply(s, streamFrame(2, wire.EventKindToolCallAccepted, map[string]any{"call_id": "c1", "attempt_id": "never", "participant": "alice", "name": "read", "class": "none"}))
	if got := s.ToolCalls["c1"].TurnID; got != "U" {
		t.Errorf("call turn = %q, want U", got)
	}
}
