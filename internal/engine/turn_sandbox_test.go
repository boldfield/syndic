package engine_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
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
		"t-none": "none", "t-required": "required", "t-nobknd": "required",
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

// noneExecRoster grants exec in a review preset, as sandbox = "none" requires.
var noneExecRoster = refereeRoster(`
[presets.execreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "exec"]

[tools.exec]
sandbox = "none"
`)

// oldTurnOfRun inserts, as the old schema had it, a turn of the run the
// harness's engine started, with an empty state column.
func oldTurnOfRun(t *testing.T, h *enginetest.Harness, turnID string) {
	t.Helper()
	conn := h.DB.Conn()
	if _, err := conn.Exec(`INSERT OR IGNORE INTO conversations (id, workspace) VALUES ('c1', '/ws')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO turns (id, run_id, mode, conversation_id, terminal_state) VALUES (?, ?, 'solo', 'c1', 'solo_complete')`, turnID, h.Engine.Hello().RunID); err != nil {
		t.Fatal(err)
	}
}

// localMCPRoster is a configured local (stdio) MCP server and a preset
// granting its tool; every roster of these tests carries it, so the manifests
// are those of a roster with local servers (v26 delta, section 9).
const localMCPRoster = `
[mcp.loc]
transport = "stdio"
command = "loc-server"
[mcp.loc.tools]
alpha = "read"

[presets.locsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:loc"]
`

// startSandboxEngine starts an engine under the roster and its local server,
// listed by a fake and pinned, on the journal of prev when there is one.
func startSandboxEngine(t *testing.T, prev *enginetest.Harness, roster string, opts []enginetest.Option) *enginetest.Harness {
	t.Helper()
	opts = append(append([]enginetest.Option{}, opts...),
		enginetest.WithMCP(engine.MCPOptions{List: mcpFakeList(client2026, mcpToolJSON("alpha", "searches"))}), enginetest.NoStart())
	if prev != nil {
		prev.Crash()
		opts = append(opts, enginetest.OnJournalOf(prev))
	}
	h := enginetest.New(t, roster+localMCPRoster, nil, opts...)
	mcpPinServers(t, h.RosterPath, []string{"loc"}, mcpToolJSON("alpha", "searches"))
	if err := h.Engine.Start(); err != nil {
		t.Fatal(err)
	}
	return h
}

// stateColumnIsEmpty reports whether the turn's sandbox_state column is NULL.
func stateColumnIsEmpty(t *testing.T, h *enginetest.Harness, turnID string) bool {
	t.Helper()
	var n int
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM turns WHERE id = ? AND sandbox_state IS NULL`, turnID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// manifestRecordsLocalServer fails the test unless the manifest of the
// harness's run records the local server, so that a fixture cannot silently
// lose it.
func manifestRecordsLocalServer(t *testing.T, h *enginetest.Harness) {
	t.Helper()
	run, err := h.Store.GetRun(h.Engine.Hello().RunID)
	if err != nil || run == nil {
		t.Fatalf("run of the harness: %v, %v", run, err)
	}
	var m struct {
		MCP struct {
			Servers map[string]json.RawMessage `json:"servers"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal(run.Manifest, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.MCP.Servers["loc"]; !ok {
		t.Fatalf("the manifest of run %s does not record the local server: %s", h.Engine.Hello().RunID, run.Manifest)
	}
}

// sandboxRosters are the rosters whose runs write the manifests the old turns
// are admitted by; each is started on the journal of the one before.
func sandboxRosters(t *testing.T) []struct {
	turn, want string
	roster     string
	opts       []enginetest.Option
} {
	t.Helper()
	unconfined := sandbox.NewFakeUnconfined(sandbox.FakeScript{})
	return []struct {
		turn, want string
		roster     string
		opts       []enginetest.Option
	}{
		{"t-none", "none", noneExecRoster,
			append(refereeOpts(), enginetest.WithExecFakes(engine.ExecOptions{Shells: []string{fakeShell(t, "bash")}, SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()}}, passingBackend(allCaps), unconfined))},
		{"t-required", "required", execRoster("\n[tools.exec]\nsandbox = \"required\"\n"),
			execOpts(t, passingBackend(allCaps), fakeShell(t, "bash"))},
		// No backend on the host: the writer records the backend as null.
		{"t-nobackend", "required", execRoster("\n[tools.exec]\nsandbox = \"required\"\n"),
			execOpts(t, nil, fakeShell(t, "bash"))},
		// A roster with a local server whose presets grant no exec has no
		// exec_sandbox, whatever its [tools.exec] says.
		{"t-noexec", "unknown", refereeRoster("\n[tools.exec]\nsandbox = \"required\"\n"), refereeOpts()},
	}
}

// Old turns admitted by runs whose manifests the engine wrote under each
// roster read the state of their own run under a present roster of
// "required", again under one of "none", and the column stays empty.
func TestSandboxStateOfOldTurnsAcrossRestartsUnderTheOtherRoster(t *testing.T) {
	var prev *enginetest.Harness
	var want = map[string]string{"t-nomanifest": "unknown"}
	for _, c := range sandboxRosters(t) {
		prev = startSandboxEngine(t, prev, c.roster, c.opts)
		manifestRecordsLocalServer(t, prev)
		oldTurnOfRun(t, prev, c.turn)
		want[c.turn] = c.want
	}
	// A run whose manifest is empty has no setting to give.
	if _, err := prev.DB.Conn().Exec(`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('run-nomanifest', '', 'mh')`); err != nil {
		t.Fatal(err)
	}
	if _, err := prev.DB.Conn().Exec(`INSERT INTO turns (id, run_id, mode, conversation_id, terminal_state) VALUES ('t-nomanifest', 'run-nomanifest', 'solo', 'c1', 'solo_complete')`); err != nil {
		t.Fatal(err)
	}
	// The present rosters: the first has sandbox = "required", the second
	// sandbox = "none"; the state of an old turn is the same under both.
	present := []struct {
		roster string
		opts   []enginetest.Option
	}{
		{execRoster("\n[tools.exec]\nsandbox = \"required\"\n"), execOpts(t, passingBackend(allCaps), fakeShell(t, "bash"))},
		{noneExecRoster, append(refereeOpts(), enginetest.WithExecFakes(engine.ExecOptions{Shells: []string{fakeShell(t, "bash")}, SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()}}, passingBackend(allCaps), sandbox.NewFakeUnconfined(sandbox.FakeScript{})))},
	}
	for round, p := range present {
		h := startSandboxEngine(t, prev, p.roster, p.opts)
		for id, state := range want {
			if !stateColumnIsEmpty(t, h, id) {
				t.Errorf("present roster %d: %s has a state column written before the read", round, id)
			}
			row, err := h.Store.GetTurn(id)
			if err != nil {
				t.Fatal(err)
			}
			if got := engine.SandboxStateOfTurn(h.Store, row); got != state {
				t.Errorf("present roster %d: state of %s = %q; want %q", round, id, got, state)
			}
			if !stateColumnIsEmpty(t, h, id) {
				t.Errorf("present roster %d: %s has a state column written by the read", round, id)
			}
		}
		prev = h
	}
}
