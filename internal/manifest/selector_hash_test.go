package manifest

import (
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
