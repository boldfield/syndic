package engine_test

import (
	"slices"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/wire"
)

// statusRoster extends the deliberate roster with two more participants
// that may propose, review and integrate, and one deliberate preset.
func statusRoster(preset string) string {
	toml := deliberateRoster("")
	for _, id := range []string{"third", "outsider"} {
		toml += `
[[participants]]
id = "` + id + `"
model = "llama3"
route = "api"
endpoint = "local"
eligible_roles = ["author", "reviewer"]
pool = "default"
accept_unknown_truncation = true
`
	}
	return toml + "\n[presets.status]\nmode = \"deliberate\"\n" + preset
}

func statusPreset(t *testing.T, roster, name string) wire.DeliberatePreset {
	t.Helper()
	h := enginetest.New(t, roster, nil)
	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range st.Deliberate {
		if d.Preset == name {
			return d
		}
	}
	t.Fatalf("no deliberate entry for %q in %+v", name, st.Deliberate)
	return wire.DeliberatePreset{}
}

func partsOf(d wire.DeliberatePreset, id string) []string {
	for _, p := range d.Parts {
		if p.Participant == id {
			return p.Parts
		}
	}
	return nil
}

func TestParticipantsDeliberateParts(t *testing.T) {
	t.Run("default reviewers", func(t *testing.T) {
		d := statusPreset(t, statusRoster("proposers = [\"author\", \"reviewer\"]\nintegrator = \"author\"\n"), "status")
		if !d.OneNonAuthorReviewer || !slices.Equal(d.CriticsWithoutVote, []string{"author"}) {
			t.Fatalf("got %+v", d)
		}
		if got := partsOf(d, "author"); !slices.Equal(got, []string{"proposer", "integrator"}) {
			t.Errorf("author parts %v", got)
		}
		if got := partsOf(d, "reviewer"); !slices.Equal(got, []string{"proposer", "required_reviewer"}) {
			t.Errorf("reviewer parts %v", got)
		}
	})
	t.Run("two outside reviewers", func(t *testing.T) {
		d := statusPreset(t, statusRoster("proposers = [\"author\", \"reviewer\"]\nintegrator = \"author\"\nrequired_reviewers = [\"third\", \"outsider\"]\n"), "status")
		if d.OneNonAuthorReviewer {
			t.Fatalf("got %+v", d)
		}
		if got := partsOf(d, "third"); !slices.Equal(got, []string{"required_reviewer"}) {
			t.Errorf("third parts %v", got)
		}
		if !slices.Equal(d.CriticsWithoutVote, []string{"author", "reviewer"}) {
			t.Errorf("critics without vote %v", d.CriticsWithoutVote)
		}
	})
	t.Run("one explicit reviewer among three proposers", func(t *testing.T) {
		d := statusPreset(t, statusRoster("proposers = [\"author\", \"reviewer\", \"third\"]\nintegrator = \"author\"\nrequired_reviewers = [\"third\"]\n"), "status")
		if !d.OneNonAuthorReviewer || !slices.Equal(d.CriticsWithoutVote, []string{"author", "reviewer"}) {
			t.Fatalf("got %+v", d)
		}
	})
	t.Run("projection only for the open turn's preset", func(t *testing.T) {
		roster := statusRoster("proposers = [\"author\", \"reviewer\"]\nintegrator = \"author\"\n") +
			"\n[presets.other]\nmode = \"deliberate\"\nproposers = [\"author\", \"reviewer\"]\nintegrator = \"author\"\n"
		h := enginetest.New(t, roster, nil)
		before, err := h.Engine.Status()
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range before.Deliberate {
			if len(d.Phases) != 0 {
				t.Fatalf("no open turn, but %s has phases %+v", d.Preset, d.Phases)
			}
		}
		release := h.Hold("author")
		name := "status"
		if _, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q", Preset: &name}); err != nil {
			t.Fatal(err)
		}
		st, err := h.Engine.Status()
		if err != nil {
			t.Fatal(err)
		}
		want, err := h.Engine.ProjectBudget("status", "q")
		if err != nil {
			t.Fatal(err)
		}
		seen := 0
		for _, d := range st.Deliberate {
			switch d.Preset {
			case "status":
				seen++
				if len(d.Phases) == 0 || !slices.Equal(phaseNames(d.Phases), phaseNames(want.Phases)) {
					t.Errorf("status phases %v, want %v", phaseNames(d.Phases), phaseNames(want.Phases))
				}
			case "other":
				seen++
				if len(d.Phases) != 0 {
					t.Errorf("other preset got phases %+v", d.Phases)
				}
			}
		}
		if seen != 2 {
			t.Fatalf("saw %d presets in %+v", seen, st.Deliberate)
		}
		release()
	})
}

func phaseNames(ps []wire.PhaseEstimate) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Phase+":"+p.Participant)
	}
	return out
}
