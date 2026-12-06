package manifest

import (
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
)

const retryRosterTOML = `default_preset = "review"

[[endpoints]]
name = "ep1"
base_url = "http://test"

[[participants]]
id = "p1"
model = "m1"
endpoint = "ep1"

[[participants]]
id = "p2"
model = "m1"
endpoint = "ep1"

[presets.review]
mode = "review"
author = "p1"
required_reviewers = ["p2"]

[retry]
max = 3
`

// retryManifest loads the roster text from a file and returns the manifest a
// run built from it would freeze, and that manifest's hash.
func retryManifest(t *testing.T, store *journal.Store, text string, mutate func(*config.Roster)) (map[string]any, [32]byte) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "roster.toml")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	roster, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(roster)
	}
	built, err := Build(Input{
		Store: store, Roster: roster, RosterPath: "/path/to/roster.toml", RosterFile: []byte(text),
		EngineVersion: "1.0", StartedAt: time.Unix(1700000000, 0), AdapterVersion: func(config.Participant) string { return "1.0" },
	})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(built.JSON, &m); err != nil {
		t.Fatal(err)
	}
	return m, sha256.Sum256(built.JSON)
}

// The [retry] and [suspend] settings and min_reviewers are frozen in the
// manifest: loading one roster twice gives one hash, and rosters differing
// only in retry.max, or in any other of these settings, give different ones.
func TestRetrySuspendFrozenInManifest(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	createTestProbeRun(t, store, "ep1", "m1", 0)

	m, base := retryManifest(t, store, retryRosterTOML, nil)
	if _, again := retryManifest(t, store, retryRosterTOML, nil); again != base {
		t.Fatal("loading the same roster twice changed the manifest hash")
	}
	roster := m["roster"].(map[string]any)
	wantRetry := map[string]any{"max": 3.0, "max_after_possible_work": 1.0, "base": "1s", "max_delay": "1m0s", "max_server_wait": "2m0s"}
	wantSuspend := map[string]any{"after": 3.0, "check_interval": "30s", "check_max_interval": "10m0s"}
	for key, want := range map[string]map[string]any{"retry": wantRetry, "suspend": wantSuspend} {
		got, _ := roster[key].(map[string]any)
		if len(got) != len(want) {
			t.Errorf("roster.%s = %v, want %v", key, got, want)
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("roster.%s.%s = %v, want %v", key, k, got[k], v)
			}
		}
	}

	// The same file but for retry.max; the frozen roster, and not only the
	// file's hash, differs.
	text := strings.Replace(retryRosterTOML, "max = 3", "max = 2", 1)
	m2, h := retryManifest(t, store, text, nil)
	if h == base {
		t.Error("rosters differing only in retry.max give the same manifest hash")
	}
	if got := m2["roster"].(map[string]any)["retry"].(map[string]any)["max"]; got != 2.0 {
		t.Errorf("frozen retry.max = %v, want 2", got)
	}

	d := func(v time.Duration) *config.Duration { return &config.Duration{Duration: v} }
	n := func(v int) *int { return &v }
	for name, mutate := range map[string]func(*config.Roster){
		"retry.max":                     func(r *config.Roster) { r.Retry.Max = n(2) },
		"retry.max_after_possible_work": func(r *config.Roster) { r.Retry.MaxAfterPossibleWork = n(0) },
		"retry.base":                    func(r *config.Roster) { r.Retry.Base = d(2 * time.Second) },
		"retry.max_delay":               func(r *config.Roster) { r.Retry.MaxDelay = d(time.Minute + time.Second) },
		"retry.max_server_wait":         func(r *config.Roster) { r.Retry.MaxServerWait = d(time.Minute) },
		"suspend.after":                 func(r *config.Roster) { r.Suspend.After = n(4) },
		"suspend.check_interval":        func(r *config.Roster) { r.Suspend.CheckInterval = d(time.Minute) },
		"suspend.check_max_interval":    func(r *config.Roster) { r.Suspend.CheckMaxInterval = d(time.Hour) },
	} {
		t.Run(name, func(t *testing.T) {
			if _, h := retryManifest(t, store, retryRosterTOML, mutate); h == base {
				t.Errorf("changing %s left the manifest hash unchanged", name)
			}
		})
	}

	// min_reviewers against the same reviewers with it absent.
	twoReviewers := func(min *int) func(*config.Roster) {
		return func(r *config.Roster) {
			r.Participants = append(r.Participants, config.Participant{ID: "p3", Model: "m1", Endpoint: "ep1"})
			p := r.Presets["review"]
			p.RequiredReviewers = []string{"p2", "p3"}
			p.MinReviewers = min
			r.Presets["review"] = p
		}
	}
	_, absent := retryManifest(t, store, retryRosterTOML, twoReviewers(nil))
	_, one := retryManifest(t, store, retryRosterTOML, twoReviewers(n(1)))
	if absent == one {
		t.Error("changing min_reviewers left the manifest hash unchanged")
	}
}

// The endpoint scope settings are frozen in the manifest.
func TestEndpointScopeFrozenInManifest(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	createTestProbeRun(t, store, "ep1", "m1", 0)

	_, base := retryManifest(t, store, retryRosterTOML, nil)
	scope := "org"
	m, h := retryManifest(t, store, retryRosterTOML, func(r *config.Roster) {
		r.Endpoints[0].RateLimitScope = &scope
		r.Endpoints[0].RateLimitPerModel = true
		r.Endpoints[0].BadGateway = config.BadGatewayServerFault
	})
	if h == base {
		t.Error("scope settings left the manifest hash unchanged")
	}
	ep := m["roster"].(map[string]any)["endpoints"].([]any)[0].(map[string]any)
	if ep["rate_limit_scope"] != "org" || ep["rate_limit_per_model"] != true || ep["bad_gateway"] != "server_fault" {
		t.Errorf("frozen endpoint = %v", ep)
	}
	for name, mutate := range map[string]func(*config.Roster){
		"rate_limit_scope":     func(r *config.Roster) { r.Endpoints[0].RateLimitScope = &scope },
		"rate_limit_per_model": func(r *config.Roster) { r.Endpoints[0].RateLimitPerModel = true },
		"bad_gateway":          func(r *config.Roster) { r.Endpoints[0].BadGateway = config.BadGatewayServerFault },
	} {
		if _, h := retryManifest(t, store, retryRosterTOML, mutate); h == base {
			t.Errorf("changing %s left the manifest hash unchanged", name)
		}
	}
}
