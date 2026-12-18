package engine_test

import (
	"path/filepath"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
)

const (
	manifestExecSandboxNone     = `{"exec_sandbox":{"backend":"none","config":{},"presets":{},"proxy":false,"notice":"n"}}`
	manifestExecSandboxRequired = `{"exec_sandbox":{"backend":"bwrap","config":{},"presets":{},"proxy":false}}`
	manifestExecSandboxNoBknd   = `{"exec_sandbox":{"backend":null,"config":{},"presets":{},"proxy":false}}`
	manifestWithoutExecSandbox  = `{"roster":{}}`
)

// seedOldTurns writes, as the old schema had them, one turn per manifest
// shape, each with an empty state column; the turn of a run without a
// manifest has a run row whose manifest is empty.
func seedOldTurns(t *testing.T, path string) map[string]string {
	t.Helper()
	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	conn := db.Conn()
	manifests := map[string]string{
		"t-none":     manifestExecSandboxNone,
		"t-required": manifestExecSandboxRequired,
		"t-nobknd":   manifestExecSandboxNoBknd,
		"t-noexec":   manifestWithoutExecSandbox,
		"t-empty":    ``,
		"t-garbage":  `not json`,
	}
	want := map[string]string{
		"t-none": "none", "t-required": "required", "t-nobknd": "unknown",
		"t-noexec": "unknown", "t-empty": "unknown", "t-garbage": "unknown",
	}
	if _, err := conn.Exec(`INSERT INTO conversations (id, workspace) VALUES ('c1', '/ws')`); err != nil {
		t.Fatal(err)
	}
	for id, m := range manifests {
		run := "run-" + id
		if _, err := conn.Exec(`INSERT INTO runs (id, manifest, manifest_hash) VALUES (?, ?, 'mh')`, run, m); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(`INSERT INTO turns (id, run_id, mode, conversation_id) VALUES (?, ?, 'solo', 'c1')`, id, run); err != nil {
			t.Fatal(err)
		}
	}
	return want
}

// A turn from before the migration has the state of its own run's manifest,
// the same on each read and across a reopening of the journal, and its column
// stays empty. A turn with a recorded state has that state whatever its
// run's manifest says.
func TestSandboxStateOfTurnIsDerivedFromTheAdmittingRunsManifestAndNeverWritten(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "j.db")
	want := seedOldTurns(t, path)
	for round := 0; round < 3; round++ {
		db, err := journal.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		store := journal.NewStore(db)
		for id, state := range want {
			row, err := store.GetTurn(id)
			if err != nil {
				t.Fatal(err)
			}
			if got := engine.SandboxStateOfTurn(store, row); got != state {
				t.Errorf("round %d: state of %s = %q; want %q", round, id, got, state)
			}
			var n int
			if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM turns WHERE id = ? AND sandbox_state IS NULL`, id).Scan(&n); err != nil || n != 1 {
				t.Errorf("round %d: %s has a state column written (%d, %v)", round, id, n, err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSandboxStateOfTurnPrefersTheRecordedState(t *testing.T) {
	t.Parallel()
	db, err := journal.Open(filepath.Join(t.TempDir(), "j.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	store := journal.NewStore(db)
	for _, state := range []string{"none", "required"} {
		row := &journal.TurnRow{RunID: "no-such-run", SandboxState: state}
		if got := engine.SandboxStateOfTurn(store, row); got != state {
			t.Errorf("recorded %q read %q", state, got)
		}
	}
	if got := engine.SandboxStateOfTurn(store, &journal.TurnRow{RunID: "no-such-run"}); got != "unknown" {
		t.Errorf("turn of a run that cannot be read = %q; want unknown", got)
	}
}
