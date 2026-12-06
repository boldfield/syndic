package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// retryRosterTOML is makeBaseRoster as a roster file, with extra appended.
func retryRosterTOML(extra string) string {
	return `default_preset = "review"

[[endpoints]]
name = "ep1"
dialect = "chat_completions_v1"
declared_location = "local"
declared_execution = "local"
declared_billing = "none"
network_dependency = "none"

[[participants]]
id = "author"
model = "gpt4"
route = "api"
endpoint = "ep1"
eligible_roles = ["author"]
pool = "default"

[[participants]]
id = "reviewer"
model = "gpt4"
route = "api"
endpoint = "ep1"
eligible_roles = ["reviewer"]
pool = "default"

[presets.review]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
` + extra
}

func loadRetryRoster(t *testing.T, extra string) *Roster {
	t.Helper()
	path := filepath.Join(t.TempDir(), "roster.toml")
	if err := os.WriteFile(path, []byte(retryRosterTOML(extra)), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return r
}

func TestRetrySuspendDefaults(t *testing.T) {
	r := loadRetryRoster(t, "")
	if err := r.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	if *r.Retry.Max != 3 || *r.Retry.MaxAfterPossibleWork != 1 ||
		r.Retry.Base.Duration != time.Second || r.Retry.MaxDelay.Duration != 60*time.Second ||
		r.Retry.MaxServerWait.Duration != 120*time.Second {
		t.Errorf("retry defaults = %+v", r.Retry)
	}
	if *r.Suspend.After != 3 || r.Suspend.CheckInterval.Duration != 30*time.Second ||
		r.Suspend.CheckMaxInterval.Duration != 10*time.Minute {
		t.Errorf("suspend defaults = %+v", r.Suspend)
	}
	if w := r.Warnings(); len(w) != 0 {
		t.Errorf("Warnings() = %q, want none", w)
	}
	if got := r.Presets["review"].EffectiveMinReviewers(); got != 1 {
		t.Errorf("EffectiveMinReviewers() = %d, want 1", got)
	}
}

// Each rule has a refused roster and an accepted one, each read from a file.
func TestRetrySuspendValidation(t *testing.T) {
	tests := []struct {
		name  string
		extra string
		want  string // empty: accepted
	}{
		{"retry.base positive", "[retry]\nbase = \"500ms\"\n", ""},
		{"retry.base zero", "[retry]\nbase = \"0s\"\n", "retry.base must be positive"},
		{"retry.max_delay positive", "[retry]\nmax_delay = \"2s\"\n", ""},
		{"retry.max_delay negative", "[retry]\nbase = \"1s\"\nmax_delay = \"-1s\"\n", "retry.max_delay must be positive"},
		{"retry.max_server_wait positive", "[retry]\nmax_server_wait = \"1s\"\n", ""},
		{"retry.max_server_wait zero", "[retry]\nmax_server_wait = \"0s\"\n", "retry.max_server_wait must be positive"},
		{"suspend.check_interval positive", "[suspend]\ncheck_interval = \"1s\"\n", ""},
		{"suspend.check_interval zero", "[suspend]\ncheck_interval = \"0s\"\n", "suspend.check_interval must be positive"},
		{"suspend.check_max_interval positive", "[suspend]\ncheck_max_interval = \"30s\"\n", ""},
		{"suspend.check_max_interval zero", "[suspend]\ncheck_interval = \"1s\"\ncheck_max_interval = \"0s\"\n", "suspend.check_max_interval must be positive"},
		{"max_delay equal to base", "[retry]\nbase = \"5s\"\nmax_delay = \"5s\"\n", ""},
		{"max_delay below base", "[retry]\nbase = \"5s\"\nmax_delay = \"4s\"\n", "retry.max_delay must be at least retry.base"},
		{"check_max_interval equal to check_interval", "[suspend]\ncheck_interval = \"1m\"\ncheck_max_interval = \"1m\"\n", ""},
		{"check_max_interval below check_interval", "[suspend]\ncheck_interval = \"1m\"\ncheck_max_interval = \"59s\"\n", "suspend.check_max_interval must be at least suspend.check_interval"},
		{"retry.max 0 alone", "[retry]\nmax = 0\n", ""},
		{"retry.max negative", "[retry]\nmax = -1\nmax_after_possible_work = 0\n", "retry.max must be at least 0"},
		{"max_after_possible_work 0", "[retry]\nmax_after_possible_work = 0\n", ""},
		{"max_after_possible_work equal to retry.max", "[retry]\nmax = 2\nmax_after_possible_work = 2\n", ""},
		{"max_after_possible_work negative", "[retry]\nmax_after_possible_work = -1\n", "retry.max_after_possible_work must be at least 0"},
		{"max_after_possible_work above retry.max", "[retry]\nmax = 2\nmax_after_possible_work = 3\n", "retry.max_after_possible_work must not exceed retry.max"},
		{"suspend.after 1", "[suspend]\nafter = 1\n", ""},
		{"suspend.after 0", "[suspend]\nafter = 0\n", "suspend.after must be at least 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := loadRetryRoster(t, tt.extra).Validate()
			if tt.want == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Validate() = %v, want %q", err, tt.want)
			}
		})
	}
}

// A roster that sets only retry.max = 0 is accepted, with
// max_after_possible_work defaulted to 0, and warned of.
func TestRetryMaxZeroAcceptedWithWarning(t *testing.T) {
	r := loadRetryRoster(t, "[retry]\nmax = 0\n")
	if err := r.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	if *r.Retry.MaxAfterPossibleWork != 0 {
		t.Errorf("max_after_possible_work = %d, want 0", *r.Retry.MaxAfterPossibleWork)
	}
	w := r.Warnings()
	if len(w) != 1 || !strings.Contains(w[0], "retry.max is 0") || !strings.Contains(w[0], "unreachable") {
		t.Fatalf("Warnings() = %q", w)
	}
}

func TestMinReviewersValidation(t *testing.T) {
	two := func(r *Roster) {
		r.Participants = append(r.Participants, Participant{ID: "reviewer2", Model: "gpt4", Route: "api", Endpoint: "ep1", EligibleRoles: []Role{RoleReviewer}, Pool: "default"})
		p := r.Presets["review"]
		p.RequiredReviewers = []string{"reviewer", "reviewer2"}
		r.Presets["review"] = p
	}
	setReview := func(n int) func(*Roster) {
		return func(r *Roster) {
			two(r)
			p := r.Presets["review"]
			p.MinReviewers = &n
			r.Presets["review"] = p
		}
	}
	setSolo := func(n *int) func(*Roster) {
		return func(r *Roster) {
			r.Presets["solo"] = Preset{Mode: "solo", Author: "author", MinReviewers: n}
		}
	}
	one := 1
	tests := []struct {
		name   string
		roster func() *Roster
		want   string
	}{
		{"review absent", func() *Roster { r := makeBaseRoster(); two(r); return r }, ""},
		{"review 1", func() *Roster { r := makeBaseRoster(); setReview(1)(r); return r }, ""},
		{"review equal to reviewers", func() *Roster { r := makeBaseRoster(); setReview(2)(r); return r }, ""},
		{"review 0", func() *Roster { r := makeBaseRoster(); setReview(0)(r); return r }, "min_reviewers is 0"},
		{"review above reviewers", func() *Roster { r := makeBaseRoster(); setReview(3)(r); return r }, "min_reviewers is 3"},
		{"solo absent", func() *Roster { r := makeBaseRoster(); setSolo(nil)(r); return r }, ""},
		{"solo set", func() *Roster { r := makeBaseRoster(); setSolo(&one)(r); return r }, "min_reviewers has no meaning in a solo preset"},
		// The default reviewers of this deliberate preset are b and c.
		{"deliberate 2", func() *Roster { n := 2; return deliberateRoster(func(p *Preset) { p.MinReviewers = &n }) }, ""},
		{"deliberate 0", func() *Roster { n := 0; return deliberateRoster(func(p *Preset) { p.MinReviewers = &n }) }, "min_reviewers is 0"},
		{"deliberate above reviewers", func() *Roster { n := 3; return deliberateRoster(func(p *Preset) { p.MinReviewers = &n }) }, "min_reviewers is 3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.roster().Validate()
			if tt.want == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Validate() = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestMinReviewersFromTOML(t *testing.T) {
	r := loadRetryRoster(t, "min_reviewers = 1\n")
	if err := r.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	if got := r.Presets["review"].EffectiveMinReviewers(); got != 1 {
		t.Errorf("EffectiveMinReviewers() = %d, want 1", got)
	}
}
