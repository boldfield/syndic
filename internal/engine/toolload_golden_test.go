package engine_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
)

var updateToolLoadGolden = flag.Bool("update-toolload-golden", false, "rewrite the tool-load golden files")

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
// goldens captured on the build before the warning existed. Run with
// -update-toolload-golden to rewrite them.
func TestToolLoadSilentWithoutToolsOrWhenFitting(t *testing.T) {
	bounds := []enginetest.Option{
		enginetest.WithContextBound("author", 1048576),
		enginetest.WithContextBound("reviewer", 1048576),
	}
	fitting := withPresetTools(t, enginetest.RosterTOML, "review", []string{tools.GroupRead}, []string{tools.GroupRead})
	fitting += "\n[tools]\nmax_calls_per_turn = 5\nmax_reviewer_calls = 5\n"
	for name, roster := range map[string]string{"no_tools": enginetest.RosterTOML, "fitting_limits": fitting} {
		t.Run(name, func(t *testing.T) {
			h, logged := startLog(t, roster, nil, bounds...)
			if lines := toolLoadLines(logged); len(lines) != 0 {
				t.Fatalf("logged %q", lines)
			}
			manifest, status := surfaces(t, h)
			for kind, got := range map[string][]byte{"manifest": manifest, "status": status} {
				path := filepath.Join("testdata", "toolload_"+name+"_"+kind+".golden")
				if *updateToolLoadGolden {
					if err := os.WriteFile(path, got, 0o644); err != nil {
						t.Fatal(err)
					}
					continue
				}
				want, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want) {
					t.Fatalf("%s differs from %s:\n%s\n%s", kind, path, got, want)
				}
			}
		})
	}
}
