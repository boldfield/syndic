package engine_test

import (
	"bytes"
	"encoding/json"
	"log"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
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

func TestToolLoadSilentWithoutToolsOrWhenFitting(t *testing.T) {
	bounds := []enginetest.Option{
		enginetest.WithContextBound("author", 1048576),
		enginetest.WithContextBound("reviewer", 1048576),
	}
	_, logged := startLog(t, enginetest.RosterTOML, nil, bounds...)
	if lines := toolLoadLines(logged); len(lines) != 0 {
		t.Fatalf("roster without tools logged %q", lines)
	}
	fitting := withPresetTools(t, enginetest.RosterTOML, "review", []string{tools.GroupRead}, []string{tools.GroupRead})
	fitting += "\n[tools]\nmax_calls_per_turn = 5\nmax_reviewer_calls = 5\n"
	h, logged := startLog(t, fitting, nil, bounds...)
	if lines := toolLoadLines(logged); len(lines) != 0 {
		t.Fatalf("fitting limits logged %q", lines)
	}
	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(st); bytes.Contains(b, []byte("tool results")) {
		t.Fatalf("status carries a warning: %s", b)
	}
}

// A warned roster refuses nothing: its turn is admitted and runs as before.
func TestToolLoadWarnedRosterTurnRuns(t *testing.T) {
	roster := withPresetTools(t, enginetest.RosterTOML, "solo", []string{tools.GroupRead}, nil)
	h, logged := startLog(t, roster, map[string][]fake.Step{"author": {enginetest.Reply(authorText)}},
		enginetest.WithContextBound("author", 1048576), enginetest.WithToolCalls("author", transport.TriYes))
	if len(toolLoadLines(logged)) != 1 {
		t.Fatalf("expected one warning, log %q", logged)
	}
	if _, err := toolSubmit(h, "solo"); err != nil {
		t.Fatalf("submit under a warned roster: %v", err)
	}
}
