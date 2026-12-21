package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/local"
)

const clearRoster = `
# The syndic roster defines participants, endpoints, presets, and routing policies
# for managing code review workflows across multiple LLM providers.

# default_preset: the preset mode to use when no other is specified.
# Must reference a preset with mode="review" (the shipped default is review-based).
default_preset = "review"

# deadlines: timeout values for submission and review phases
[deadlines]
attempt     = "300s"
turn        = "900s"
delivery    = "60s"
provisional = true

# budgets: token budgets for costing and admission control
[budgets]
calibration_safety          = 0.75
message_overhead_tokens     = 8
request_overhead_tokens     = 16
context_margin              = 0.10
author_max_output_tokens    = 4096
reviewer_max_output_tokens  = 2048
delivery_max_tokens         = 64
turn_max_estimated_tokens   = 2000000

# engine: engine-wide settings
[engine]
stop_grace = "5s"

# pools: resource pools for scheduling and capacity management
[pools.default]
concurrency             = 1
uncertain_release_after = "0s"

# participants: array of participants (authors and reviewers)
# - id: unique identifier for this participant
# - model: the LLM model this participant uses
# - route: "api" (remote endpoint) or "cli" (local binary)
# - endpoint: for api route, the name of the endpoint profile to use
# - eligible_roles: ["author"] or ["reviewer"] or both
# - pool: resource pool for scheduling
# - context_tokens: assumed context length (used if probe record lacks context_bound)
# - bytes_per_token: calibrated bytes per token (used if probe record lacks calibration)
[[participants]]
id = "author"
model = "llama2"
route = "api"
endpoint = "local"
eligible_roles = ["author"]
pool = "default"
context_tokens = 4096
bytes_per_token = 4.0

[[participants]]
id = "reviewer"
model = "llama2"
route = "api"
endpoint = "local"
eligible_roles = ["reviewer"]
pool = "default"
context_tokens = 4096
bytes_per_token = 4.0

# endpoints: array of endpoint profiles describing remote LLM services
# - name: unique identifier for this endpoint
# - base_url: the service's base URL
# - declared_location: "local", "lan", "corporate", or "cloud"
# - declared_execution: "local", "remote", or "unknown"
# - declared_billing: "none", "flat", "metered", or "unknown"
# - network_dependency: "none", "vpn", or "other"
# - dialect: "chat_completions_v1" (the OpenAI-compatible chat API)
# - models: allowlist of model names this endpoint supports
# - tokens_per_byte_max: required for admission control, no default
[[endpoints]]
name = "local"
base_url = "http://localhost:11434/v1"
declared_location = "local"
declared_execution = "local"
declared_billing = "none"
network_dependency = "none"
dialect = "chat_completions_v1"
models = ["llama2"]
tokens_per_byte_max = 1.0

# presets: named review configurations
# - review: mode requires an author and one or more required reviewers
# - solo: mode allows an author to work alone with no reviewers
[presets.review]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]

[presets.solo]
mode = "solo"
author = "author"
required_reviewers = []

# The participants below are not defined in this file, so the deliberate
# preset is shown commented out.
# [presets.deliberate]
# mode = "deliberate"
# proposers = ["claude", "codex", "muse"]
# integrator = "claude"

[presets.solo.deadlines]
attempt = "150s"

[presets.review.budgets]
reviewer_max_output_tokens = 1024

# quick: quick profiles with preset assignments and budget overrides
[quick.fast]
preset = "solo"
drafts = false
[quick.fast.budgets]
author_max_output_tokens = 2048

# policy: routing policy controlling which endpoints can be used
# - local_only: when true, only endpoints with local execution are allowed
# - allowed_destinations: when local_only=false, remote endpoints must be listed here
[policy]
local_only = true
allowed_destinations = []

[mcp.a]
transport = "stdio"
command = "srv"
state = "persistent"
[mcp.a.tools]
search = "read"

[mcp.b]
transport = "stdio"
command = "srv"
[mcp.b.tools]
search = "read"

[mcp.other]
transport = "stdio"
command = "elsewhere"
[mcp.other.tools]
search = "read"
`

type clearEnv struct {
	t       *testing.T
	roster  string
	journal string
	state   string // persistent root
	store   *journal.Store
	db      *journal.DB
}

func newClearEnv(t *testing.T) *clearEnv {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(dir, "run"))
	if err := os.MkdirAll(filepath.Join(dir, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	paths, err := lockfile.Resolve(os.Getenv, dir)
	if err != nil {
		t.Fatal(err)
	}
	e := &clearEnv{t: t, roster: filepath.Join(dir, "r.toml"), journal: filepath.Join(dir, "j.sqlite"),
		state: filepath.Join(paths.Dir, local.StateSubdir, "persistent")}
	if err := os.WriteFile(e.roster, []byte(clearRoster), 0o600); err != nil {
		t.Fatal(err)
	}
	if e.db, err = journal.Open(e.journal); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.db.Close() })
	e.store = journal.NewStore(e.db)
	return e
}

func (e *clearEnv) run() int {
	return cmdMCPClearProvenance([]string{"--roster", e.roster, "--journal", e.journal, "a"})
}

func (e *clearEnv) mark(dirKey string) string {
	e.t.Helper()
	dest := config.MCPDestination(config.MCPServer{Transport: "stdio", Command: "srv"})
	if err := e.store.Tx(func(tx *journal.Tx) error {
		if err := tx.RecordMCPFileHolding(dest); err != nil {
			return err
		}
		return tx.RecordMCPStateFileHolding("a", dirKey)
	}); err != nil {
		e.t.Fatal(err)
	}
	p := filepath.Join(e.state, dirKey)
	if err := os.MkdirAll(p, 0o700); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "f"), []byte("x"), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *clearEnv) marks() journal.MCPMarks {
	e.t.Helper()
	var m journal.MCPMarks
	if err := e.store.Tx(func(tx *journal.Tx) (err error) { m, err = tx.MCPMarksInForce(); return }); err != nil {
		e.t.Fatal(err)
	}
	return m
}

func (e *clearEnv) start(server string) journal.MCPInstance {
	e.t.Helper()
	var in journal.MCPInstance
	if err := e.store.Tx(func(tx *journal.Tx) (err error) {
		in, err = tx.RecordMCPInstanceStarted(journal.MCPInstanceInput{Server: server, Kind: journal.MCPInstanceRun})
		return
	}); err != nil {
		e.t.Fatal(err)
	}
	return in
}

func (e *clearEnv) events(kind string) int {
	e.t.Helper()
	var n int
	if err := e.db.Conn().QueryRow(`SELECT COUNT(*) FROM events WHERE event_type = ?`, kind).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestClearProvenanceClearsEveryNameAndDeletesDirectories(t *testing.T) {
	e := newClearEnv(t)
	d1, d2 := e.mark("k1"), e.mark("k2")
	if code := e.run(); code != 0 {
		t.Fatalf("code = %d", code)
	}
	for _, d := range []string{d1, d2} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("%s not deleted: %v", d, err)
		}
	}
	if m := e.marks(); len(m.Destinations) != 0 || len(m.Directories) != 0 {
		t.Fatalf("marks in force: %+v", m)
	}
	// Servers a and b share the destination; "other" is untouched.
	if e.events("mcp_provenance_clear_started") != 2 || e.events("mcp_provenance_cleared") != 2 {
		t.Fatalf("records: %d started, %d cleared", e.events("mcp_provenance_clear_started"), e.events("mcp_provenance_cleared"))
	}
}

func TestClearProvenanceRefusedWhileEngineRuns(t *testing.T) {
	e := newClearEnv(t)
	d := e.mark("k1")
	paths, _ := lockfile.Resolve(os.Getenv, t.TempDir())
	l, err := lockfile.Acquire(paths.Lock, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()
	if code := e.run(); code != 5 {
		t.Fatalf("code = %d", code)
	}
	if _, err := os.Stat(d); err != nil {
		t.Fatal("directory deleted")
	}
	if len(e.marks().Destinations) != 1 || e.events("mcp_provenance_clear_started") != 0 {
		t.Fatal("something recorded")
	}
}

func TestClearProvenanceRefusedWhileInstanceUnresolved(t *testing.T) {
	for _, server := range []string{"a", "b"} {
		t.Run(server, func(t *testing.T) {
			e := newClearEnv(t)
			d := e.mark("k1")
			in := e.start(server)
			if code := e.run(); code != 4 {
				t.Fatalf("unresolved, no failure journaled: code = %d", code)
			}
			if _, err := os.Stat(d); err != nil || len(e.marks().Destinations) != 1 || e.events("mcp_provenance_clear_started") != 0 {
				t.Fatal("something deleted or recorded")
			}
			if err := e.store.Tx(func(tx *journal.Tx) error { return tx.RecordMCPContainmentFailure(in.ID, "left") }); err != nil {
				t.Fatal(err)
			}
			if code := e.run(); code != 4 {
				t.Fatalf("containment unverified: code = %d", code)
			}
			if err := e.store.Tx(func(tx *journal.Tx) error { return tx.RecordMCPInstanceEnded(in.ID) }); err != nil {
				t.Fatal(err)
			}
			if code := e.run(); code != 0 {
				t.Fatalf("after the instance ended: code = %d", code)
			}
		})
	}
}

func TestClearProvenanceIgnoresOtherDestination(t *testing.T) {
	e := newClearEnv(t)
	e.mark("k1")
	e.start("other")
	if code := e.run(); code != 0 {
		t.Fatalf("code = %d", code)
	}
}

func TestClearProvenanceFailedDeletionKeepsMarksAndRerunCompletes(t *testing.T) {
	e := newClearEnv(t)
	d1, d2 := e.mark("k1"), e.mark("k2")
	real := mcpRemoveAll
	defer func() { mcpRemoveAll = real }()
	mcpRemoveAll = func(p string) error {
		if p == d2 {
			return errors.New("busy")
		}
		return real(p)
	}
	if code := e.run(); code != 1 {
		t.Fatalf("code = %d", code)
	}
	if m := e.marks(); len(m.Destinations) != 1 || len(m.Directories) != 2 {
		t.Fatalf("marks: %+v", m)
	}
	if e.events("mcp_provenance_cleared") != 0 {
		t.Fatal("second record journaled")
	}
	if _, err := os.Stat(d1); !os.IsNotExist(err) {
		t.Fatal("first directory kept")
	}
	mcpRemoveAll = real
	if code := e.run(); code != 0 {
		t.Fatalf("rerun code = %d", code)
	}
	if m := e.marks(); len(m.Destinations) != 0 || len(m.Directories) != 0 {
		t.Fatalf("marks: %+v", m)
	}
	if _, err := os.Stat(d2); !os.IsNotExist(err) {
		t.Fatal("second directory kept")
	}
}

func TestClearProvenanceStoppedAfterFirstRecordLeavesMarks(t *testing.T) {
	e := newClearEnv(t)
	e.mark("k1")
	if err := e.store.Tx(func(tx *journal.Tx) error {
		for _, s := range []string{"a", "b"} {
			if err := tx.RecordMCPProvenanceClearStarted(s, config.MCPDestination(config.MCPServer{Transport: "stdio", Command: "srv"})); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if m := e.marks(); len(m.Destinations) != 1 || len(m.Directories) != 1 {
		t.Fatalf("marks after the first record: %+v", m)
	}
	if code := e.run(); code != 0 {
		t.Fatalf("rerun code = %d", code)
	}
	if m := e.marks(); len(m.Destinations) != 0 || len(m.Directories) != 0 {
		t.Fatalf("marks: %+v", m)
	}
}

func TestClearProvenanceAbsentDirectoryCountsAsDeleted(t *testing.T) {
	e := newClearEnv(t)
	d := e.mark("k1")
	if err := os.RemoveAll(d); err != nil {
		t.Fatal(err)
	}
	if code := e.run(); code != 0 {
		t.Fatalf("code = %d", code)
	}
}

func TestClearProvenanceUnknownServer(t *testing.T) {
	e := newClearEnv(t)
	if code := cmdMCPClearProvenance([]string{"--roster", e.roster, "--journal", e.journal, "nope"}); code != 2 {
		t.Fatalf("code = %d", code)
	}
}

// TestClearProvenanceCoversBothKeysOfAServer: a mark on the directory under
// v9's key and one on the directory under the unconfined key are both
// cleared (v26 delta, section 6, "Persistent state directories").
func TestClearProvenanceCoversBothKeysOfAServer(t *testing.T) {
	e := newClearEnv(t)
	req := mcp.StateRequest{Server: "a", Kind: mcp.TurnInstance, State: mcp.StatePersistent, Participant: "p", WorkspaceHash: "w"}
	confinedKey, err := mcp.StateKey(req)
	if err != nil {
		t.Fatal(err)
	}
	req.UnconfinedUnderRequired = true
	unconfinedKey, err := mcp.StateKey(req)
	if err != nil {
		t.Fatal(err)
	}
	if confinedKey == unconfinedKey {
		t.Fatal("the two keys are one")
	}
	d1, d2 := e.mark(confinedKey), e.mark(unconfinedKey)
	if code := e.run(); code != 0 {
		t.Fatalf("code = %d", code)
	}
	for _, d := range []string{d1, d2} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("%s not deleted: %v", d, err)
		}
	}
	if m := e.marks(); len(m.Directories) != 0 {
		t.Errorf("marks remain: %+v", m.Directories)
	}
}
