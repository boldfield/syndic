package engine_test

import (
	"bytes"
	"encoding/json"
	"log"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// startLog returns what the engine logged while New started a harness.
func startLog(t *testing.T, roster string, steps map[string][]fake.Step, opts ...enginetest.Option) (*enginetest.Harness, string) {
	t.Helper()
	var buf bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() { log.SetOutput(prevOut); log.SetFlags(prevFlags) }()
	h := enginetest.New(t, roster, steps, opts...)
	return h, buf.String()
}

func toolLoadLines(logged string) []string {
	var out []string
	for _, l := range strings.Split(logged, "\n") {
		if strings.HasPrefix(l, "tools: preset ") {
			out = append(out, l)
		}
	}
	return out
}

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

// surfaces returns the run manifest and the status reply of a started
// harness as bytes, with the fields that differ between any two starts (run
// id, start time, roster path, which the harness places in a fresh directory)
// blanked.
func surfaces(t *testing.T, h *enginetest.Harness) (manifest, status []byte) {
	t.Helper()
	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	run, err := h.Store.GetRun(st.RunID)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(run.Manifest, &m); err != nil {
		t.Fatal(err)
	}
	m["roster_path"] = ""
	if manifest, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	st.RunID, st.RunStartedAt, st.RosterPath = "", "", ""
	status, err = json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	return manifest, status
}

// Rosters that give no tool grant, or whose limits fit, log nothing, and the
// manifest and the participants reply a start produces are byte for byte the
// same on every start of the roster and carry no mention of the load.
func TestToolLoadSilentWithoutToolsOrWhenFitting(t *testing.T) {
	bounds := []enginetest.Option{
		enginetest.WithContextBound("author", 1048576),
		enginetest.WithContextBound("reviewer", 1048576),
	}
	fitting := withPresetTools(t, enginetest.RosterTOML, "review", []string{tools.GroupRead}, []string{tools.GroupRead})
	fitting += "\n[tools]\nmax_calls_per_turn = 5\nmax_reviewer_calls = 5\n"
	for name, roster := range map[string]string{"no tools": enginetest.RosterTOML, "fitting limits": fitting} {
		t.Run(name, func(t *testing.T) {
			h1, logged := startLog(t, roster, nil, bounds...)
			if lines := toolLoadLines(logged); len(lines) != 0 {
				t.Fatalf("logged %q", lines)
			}
			h2, _ := startLog(t, roster, nil, bounds...)
			m1, s1 := surfaces(t, h1)
			m2, s2 := surfaces(t, h2)
			if len(m1) == 0 || len(s1) == 0 {
				t.Fatalf("empty surfaces: manifest %d bytes, status %d bytes", len(m1), len(s1))
			}
			if !bytes.Equal(m1, m2) {
				t.Fatalf("manifest differs between starts")
			}
			if !bytes.Equal(s1, s2) {
				t.Fatalf("participants reply differs between starts:\n%s\n%s", s1, s2)
			}
			for _, b := range [][]byte{m1, s1} {
				if bytes.Contains(b, []byte("tool results")) {
					t.Fatalf("surface carries a warning: %s", b)
				}
			}
		})
	}
}

// A warned roster refuses nothing: its turn is admitted and ends as the same
// roster's turn does when its limits fit.
func TestToolLoadWarnedRosterTurnRuns(t *testing.T) {
	roster := withPresetTools(t, enginetest.RosterTOML, "solo", []string{tools.GroupRead}, nil)
	run := func(roster string, warnings int) *journal.TurnRow {
		h, logged := startLog(t, roster, map[string][]fake.Step{"author": {enginetest.Reply(authorText)}},
			enginetest.WithContextBound("author", 1048576), enginetest.WithToolCalls("author", transport.TriYes))
		if n := len(toolLoadLines(logged)); n != warnings {
			t.Fatalf("expected %d warnings, log %q", warnings, logged)
		}
		reply, err := toolSubmit(h, "solo")
		if err != nil {
			t.Fatalf("submit: %v", err)
		}
		return waitEnded(t, h, reply.TurnID)
	}
	warned := run(roster, 1)
	fitted := run(roster+"\n[tools]\nmax_calls_per_turn = 5\n", 0)
	if warned.TerminalState != fitted.TerminalState || warned.TerminalReason != fitted.TerminalReason {
		t.Fatalf("warned turn ended %q %q, unwarned %q %q",
			warned.TerminalState, warned.TerminalReason, fitted.TerminalState, fitted.TerminalReason)
	}
}
