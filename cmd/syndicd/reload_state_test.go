package main

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// What survives a reload is what survives any restart (v12 delta, section 3,
// step 8): v10's cooldowns and suspensions, with trial ownership cleared as
// recovery clears it, and v9's marks, provenance and persistent server state.

// healthRoster is procRoster with a third model on the endpoint and a
// participant on it that no preset uses.
func healthRoster() string {
	r := strings.Replace(procRoster(), `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "llama4"]`, 1)
	return strings.Replace(r, "[[endpoints]]", `[[participants]]
id = "spare"
model = "llama4"
route = "api"
endpoint = "local"
eligible_roles = ["reviewer"]
pool = "default"
accept_unknown_truncation = true

[[endpoints]]`, 1)
}

// healthRow returns the member_health row of the model on the endpoint local.
func (e *procEnv) healthRow(model string) journal.HealthRow {
	e.t.Helper()
	var row journal.HealthRow
	e.withStore(func(s *journal.Store) error {
		return s.Tx(func(tx *journal.Tx) error {
			rows, err := tx.ListHealthRows()
			for _, r := range rows {
				if r.EndpointName == "local" && r.Model == model {
					row = r
				}
			}
			return err
		})
	})
	return row
}

// cooldowns returns the cooldowns in force.
func (e *procEnv) cooldowns() []journal.Cooldown {
	e.t.Helper()
	var out []journal.Cooldown
	e.withStore(func(s *journal.Store) error {
		return s.Tx(func(tx *journal.Tx) error {
			var err error
			out, err = tx.ListCooldowns(time.Now())
			return err
		})
	})
	return out
}

// startedBody is the body of the nth engine_started.
func startedBody(t *testing.T, e *procEnv, n int) wire.EvEngineStarted {
	t.Helper()
	evs := e.eventsOf(wire.EventKindEngineStarted)
	if len(evs) <= n {
		t.Fatalf("%d engine_started events, want more than %d", len(evs), n)
	}
	var body wire.EvEngineStarted
	if err := json.Unmarshal(evs[n], &body); err != nil {
		t.Fatal(err)
	}
	return body
}

// TestReloadKeepsHealth: a health check in flight at the reload is
// cancelled and records nothing; a cooldown and a suspension in force before
// the reload are in force after it; and the trial a turn owned when the
// reload ended it is owned by no one after it, as recovery leaves a trial.
func TestReloadKeepsHealth(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, healthRoster())
	roster, err := config.Load(e.rosterPath)
	if err != nil {
		t.Fatal(err)
	}
	var ep config.EndpointProfile
	for _, x := range roster.Endpoints {
		if x.Name == "local" {
			ep = x
		}
	}
	now := time.Now().UTC().Truncate(time.Second)
	e.withStore(func(s *journal.Store) error {
		return s.Tx(func(tx *journal.Tx) error {
			// A cooldown of the reviewer's model for a day.
			if err := tx.RecordCooldown(journal.Cooldown{ScopeKey: config.ScopeKey(ep), Identity: config.DerivedIdentity(ep), Model: "llama3",
				NotBefore: now.Add(24 * time.Hour), Cause: "rate_limit", ObservedAt: now}); err != nil {
				return err
			}
			// The spare model suspended, with a check due at once.
			if _, err := tx.SetHealthState("local", "llama4", journal.HealthSuspended, "unreachable", now, 30*time.Second, now); err != nil {
				return err
			}
			// The author's model on trial.
			_, err := tx.SetHealthState("local", "llama2", journal.HealthTrial, "unreachable", now, 30*time.Second, now.Add(time.Hour))
			return err
		})
	})

	p := e.start(procOpts{env: []string{gateEnv(e), procScenarioEnv + "=health"}})
	p.waitStarted()
	// The check of the suspended model is sent and not answered.
	p.waitRole("health-check", 1)
	c := p.dial()
	turn := submitSolo(t, c)
	waitProcTurnState(t, c, turn, "author_dispatched")
	_ = c.Close()
	if owner := e.healthRow("llama2").TrialOwner; owner == "" {
		t.Fatal("the turn's attempt does not own the trial")
	}
	suspended := e.healthRow("llama4")
	cooldowns := e.cooldowns()
	first := startedBody(t, e, 0)
	if suspended.State != journal.HealthSuspended || len(cooldowns) != 1 || len(first.Cooldowns) != 1 || len(first.SuspendedRows) == 0 {
		t.Fatalf("before the reload: suspended %+v, cooldowns %+v, engine_started %+v", suspended, cooldowns, first)
	}

	reply := p.mustReload(true)
	// The check in flight is cancelled by the stop, before the image is
	// replaced: the old image is held at the gate until it has ended.
	p.waitRole("gated", 1)
	ended := p.waitRole("health-check-ended", 1)
	if ended[0].PID != p.pid() || ended[0].Args[0] != context.Canceled.Error() {
		t.Fatalf("the check in flight ended %+v, want cancelled", ended[0])
	}
	if n := len(e.recorded("start")); n != 1 {
		t.Fatalf("%d images started before the check was cancelled, want 1", n)
	}
	handOver(t, e, p, 1)
	p.waitReloaded(reply.ReloadID)

	if n := len(e.eventsOf(wire.EventKindHealthCheck)); n != 0 {
		t.Fatalf("%d health checks recorded; the one in flight was cancelled", n)
	}
	after := e.healthRow("llama4")
	if after.State != suspended.State || after.Cause != suspended.Cause || !after.Since.Equal(suspended.Since) ||
		after.CheckInterval != suspended.CheckInterval || !after.NextCheck.Equal(suspended.NextCheck) {
		t.Fatalf("the suspension changed across the reload: %+v, before %+v", after, suspended)
	}
	if got := e.cooldowns(); !reflect.DeepEqual(got, cooldowns) {
		t.Fatalf("cooldowns %+v after the reload, %+v before", got, cooldowns)
	}
	second := startedBody(t, e, 1)
	if second.ReloadID != reply.ReloadID || !reflect.DeepEqual(second.Cooldowns, first.Cooldowns) || !hasRow(second.SuspendedRows, "llama4", journal.HealthSuspended) {
		t.Fatalf("the reloaded run started with %+v; the first with %+v", second, first)
	}
	if owner := e.healthRow("llama2").TrialOwner; owner != "" {
		t.Fatalf("the trial is owned by %q after the reload", owner)
	}
	// The reloaded run checks the suspended model again.
	p.waitRole("health-check", 2)
	p.stop()
}

func hasRow(rows []wire.EvMemberHealth, model, state string) bool {
	for _, r := range rows {
		if r.Model == model && r.State == state {
			return true
		}
	}
	return false
}

// provenanceRows is the mcp_provenance table, in order.
func (e *procEnv) provenanceRows() []string {
	e.t.Helper()
	var out []string
	err := retryBusy(func() error {
		out = nil
		db, err := journal.Open(e.journalPath)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		rows, err := db.Conn().Query(`SELECT seq, kind, COALESCE(server, ''), COALESCE(destination, ''), COALESCE(directory, ''), recorded_at FROM mcp_provenance ORDER BY seq`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var seq int64
			var kind, server, destination, directory, at string
			if err := rows.Scan(&seq, &kind, &server, &destination, &directory, &at); err != nil {
				return err
			}
			b, _ := json.Marshal([]any{seq, kind, server, destination, directory, at})
			out = append(out, string(b))
		}
		return rows.Err()
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

// tree is every file under dir with its content.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		if d.IsDir() {
			out[rel+"/"] = ""
			return nil
		}
		b, err := os.ReadFile(path)
		out[rel] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestReloadKeepsMCPState: v9's marks, provenance and persistent server
// state are unchanged across a reload.
func TestReloadKeepsMCPState(t *testing.T) {
	t.Parallel()
	e := newChildrenEnv(t)
	stub := config.MCPServer{Transport: "stdio", Command: e.exe, Args: []string{mcpStubArg, e.records}}
	e.withStore(func(s *journal.Store) error {
		return s.Tx(func(tx *journal.Tx) error {
			if err := tx.RecordMCPFileHolding(config.MCPDestination(stub)); err != nil {
				return err
			}
			if err := tx.RecordMCPStateFileHolding("stub", "k1"); err != nil {
				return err
			}
			return tx.RecordMCPProvenanceClearStarted("gone", `["gone-server"]`)
		})
	})
	persistent := filepath.Join(e.paths().Dir, "mcp-state", "persistent")
	if err := os.MkdirAll(filepath.Join(persistent, "k1"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"k1/state.json": `{"kept":true}`, "k1.lock": ""} {
		if err := os.WriteFile(filepath.Join(persistent, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	p := e.start(procOpts{})
	p.waitStarted()
	provenance, files, status := e.provenanceRows(), tree(t, persistent), serverStatus(t, p)
	if len(provenance) != 3 || !status.FileHolding || status.FileHoldingWhy != "destination" {
		t.Fatalf("before the reload: provenance %v, status %+v", provenance, status)
	}
	reply := p.mustReload(false)
	p.waitReloaded(reply.ReloadID)
	if got := e.provenanceRows(); !reflect.DeepEqual(got, provenance) {
		t.Fatalf("provenance %v after the reload, %v before", got, provenance)
	}
	if got := tree(t, persistent); !reflect.DeepEqual(got, files) {
		t.Fatalf("persistent state %v after the reload, %v before", got, files)
	}
	if got := serverStatus(t, p); got.FileHolding != status.FileHolding || got.FileHoldingWhy != status.FileHoldingWhy {
		t.Fatalf("the server after the reload %+v, before %+v", got, status)
	}
	p.stop()
}
