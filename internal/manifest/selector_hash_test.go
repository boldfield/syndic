package manifest

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/selector"
	"testing"

	"github.com/boldfield/syndic/internal/config"
)

func TestRosterHashCoversSelector(t *testing.T) {
	load := func(mutate func(*config.Roster)) string {
		t.Helper()
		r, err := config.Load("../config/testdata/selector.toml")
		if err != nil {
			t.Fatal(err)
		}
		if mutate != nil {
			mutate(r)
		}
		m, err := rosterToMap(r)
		if err != nil {
			t.Fatal(err)
		}
		h, err := computeRosterHash(m)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	base := load(nil)
	if load(nil) != base {
		t.Fatal("hash is not deterministic")
	}
	changes := map[string]func(*config.Roster){
		"model":       func(r *config.Roster) { r.Selector.Model = "other" },
		"candidates":  func(r *config.Roster) { r.Selector.Candidates = []string{"solo", "review"} },
		"description": func(r *config.Roster) { p := r.Presets["solo"]; p.Description = "changed"; r.Presets["solo"] = p },
		"fallback":    func(r *config.Roster) { r.Selector.Fallback = "deliberate" },
		"pool":        func(r *config.Roster) { r.Selector.Pool = "other" },
	}
	for name, mutate := range changes {
		if load(mutate) == base {
			t.Errorf("changing the selector %s did not change the roster hash", name)
		}
	}
}

func TestRosterHashFollowsSelectorTemplate(t *testing.T) {
	hash := func() string {
		t.Helper()
		r, err := config.Load("../config/testdata/selector.toml")
		if err != nil {
			t.Fatal(err)
		}
		m, err := rosterToMap(r)
		if err != nil {
			t.Fatal(err)
		}
		h, err := computeRosterHash(m)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	base := hash()
	saved := selectorTemplateHash
	defer func() { selectorTemplateHash = saved }()
	selectorTemplateHash = func() string { return "another template" }
	if hash() == base {
		t.Error("changing the selector template did not change the roster hash")
	}
}

func TestBuildRecordsSelector(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	roster, err := config.Load("../config/testdata/selector.toml")
	if err != nil {
		t.Fatal(err)
	}
	roster.Endpoints = []config.EndpointProfile{{Name: "local", BaseURL: "http://test"}}
	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	// No probe record: the selector is recorded, unusable.
	built, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if built.Selector == nil || built.Selector.Usable || built.Selector.Detail != "no_record" {
		t.Fatalf("selector = %+v", built.Selector)
	}
	if built.Selector.TemplateHash != selector.TemplateHash() || built.Selector.Pool != "default" {
		t.Fatalf("selector = %+v", built.Selector)
	}
	if strings.Contains(string(built.JSON), "selector_probe_record") {
		t.Fatal("manifest holds a probe record the selector does not have")
	}

	// A usable record is recorded, with the expected identity, and the
	// roster entry carries the candidates, the fallback and the template.
	createTestProbeRun(t, store, "local", "small-model", 4.0)
	built, err = Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if !built.Selector.Usable {
		t.Fatalf("selector = %+v", built.Selector)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(built.JSON, &m); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"selector_probe_record", "selector_expected"} {
		if _, ok := m[key]; !ok {
			t.Errorf("manifest lacks %s", key)
		}
	}
	var ro struct {
		Selector struct {
			Candidates   []map[string]any `json:"candidates"`
			Fallback     string           `json:"fallback"`
			TemplateHash string           `json:"template_hash"`
		} `json:"selector"`
	}
	if err := json.Unmarshal(m["roster"], &ro); err != nil {
		t.Fatal(err)
	}
	if len(ro.Selector.Candidates) != 3 || ro.Selector.Fallback != "review" || ro.Selector.TemplateHash != selector.TemplateHash() {
		t.Fatalf("roster selector = %+v", ro.Selector)
	}
}
