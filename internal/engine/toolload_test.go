package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
)

func TestWorstCaseToolLoad(t *testing.T) {
	// The defaults against a one-million-token context at the default margin.
	l := engine.WorstCaseToolLoadForTest(20, 65536, 0.74, 1048576, 0.1)
	if l.Bytes != 1310720 || l.Tokens != 969933 || l.Bound != 943718 || !l.Exceeds {
		t.Fatalf("defaults: %+v", l)
	}
	fit := engine.WorstCaseToolLoadForTest(10, 65536, 0.74, 1048576, 0.1)
	if fit.Bytes != 655360 || fit.Tokens != 484967 || fit.Exceeds {
		t.Fatalf("fitting limits: %+v", fit)
	}
}

func TestToolLoadWarnedAtStart(t *testing.T) {
	roster := withPresetTools(t, enginetest.RosterTOML, "review", []string{tools.GroupRead}, []string{tools.GroupRead})
	_, logged := startLog(t, roster, nil,
		enginetest.WithContextBound("author", 1048576),
		enginetest.WithContextBound("reviewer", 1000000))
	lines := toolLoadLines(logged)
	// tokens_per_byte_max is 1.0 and the default margin 0.1.
	want := "tools: preset review: 20 calls of 65536 bytes is about 1310720 tokens of tool results; author admits 943718"
	if len(lines) != 1 || lines[0] != want {
		t.Fatalf("lines = %q, want [%q]", lines, want)
	}
}

// A warned roster refuses nothing: its turn is admitted and ends as the same
// roster's turn does when its limits fit, with the same candidate.
func TestToolLoadWarnedRosterTurnRuns(t *testing.T) {
	// Review mode, so the author's reply is frozen as a candidate.
	roster := withPresetTools(t, enginetest.RosterTOML, "review", []string{tools.GroupRead}, nil)
	run := func(roster string, warnings int) (*journal.TurnRow, string) {
		h, logged := startLog(t, roster, reviewScripts(approveStep()),
			enginetest.WithContextBound("author", 1048576), enginetest.WithToolCalls("author", transport.TriYes))
		if n := len(toolLoadLines(logged)); n != warnings {
			t.Fatalf("expected %d warnings, log %q", warnings, logged)
		}
		reply, err := toolSubmit(h, "review")
		if err != nil {
			t.Fatalf("submit: %v", err)
		}
		row := waitEnded(t, h, reply.TurnID)
		if row.TerminalState != "approved" || row.CandidateID == "" {
			t.Fatalf("turn did not complete with a candidate: %+v", row)
		}
		content, _, _, err := h.Store.ContentRange("candidate:"+row.CandidateID, 0, 1<<16)
		if err != nil {
			t.Fatalf("candidate %s: %v", row.CandidateID, err)
		}
		return row, string(content)
	}
	warned, warnedText := run(roster, 1)
	fitted, fittedText := run(roster+"\n[tools]\nmax_calls_per_turn = 5\n", 0)
	if warnedText != authorText || fittedText != authorText {
		t.Fatalf("candidates: warned %q, unwarned %q, want %q", warnedText, fittedText, authorText)
	}
	if warned.TerminalState != fitted.TerminalState || warned.TerminalReason != fitted.TerminalReason {
		t.Fatalf("warned turn ended %q %q, unwarned %q %q",
			warned.TerminalState, warned.TerminalReason, fitted.TerminalState, fitted.TerminalReason)
	}
}

func TestRetryMaxZeroWarnedAtStart(t *testing.T) {
	roster := enginetest.RosterTOML + "\n[retry]\nmax = 0\nmax_after_possible_work = 0\n"
	_, logged := startLog(t, roster, nil)
	if !strings.Contains(logged, "retry.max") || !strings.Contains(logged, "unreachable") {
		t.Fatalf("start log lacks the retry.max = 0 warning: %q", logged)
	}
	_, logged = startLog(t, enginetest.RosterTOML, nil)
	if strings.Contains(logged, "unreachable") {
		t.Fatalf("default roster warned: %q", logged)
	}
}
