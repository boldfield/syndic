package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRetrySuspendMinReviewersValidation(t *testing.T) {
	d := func(s time.Duration) *Duration { return &Duration{s} }
	tests := []struct {
		name    string
		mutate  func(*Roster)
		wantErr string // empty: accepted
	}{
		{"defaults accepted", func(r *Roster) {}, ""},
		{"retry.max 0 accepted", func(r *Roster) { r.Retry.Max = intp(0); r.Retry.MaxAfterPossibleWork = intp(0) }, ""},
		{"retry.max negative", func(r *Roster) { r.Retry.Max = intp(-1) }, "retry.max must be at least 0"},
		{"base zero", func(r *Roster) { r.Retry.Base = d(0) }, "retry.base must be positive"},
		{"base positive", func(r *Roster) { r.Retry.Base = d(time.Millisecond) }, ""},
		{"max_delay negative", func(r *Roster) { r.Retry.MaxDelay = d(-time.Second) }, "retry.max_delay must be positive"},
		{"max_delay below base", func(r *Roster) { r.Retry.Base = d(10 * time.Second); r.Retry.MaxDelay = d(time.Second) }, "retry.max_delay must be at least retry.base"},
		{"max_delay equals base", func(r *Roster) { r.Retry.Base = d(time.Second); r.Retry.MaxDelay = d(time.Second) }, ""},
		{"max_server_wait zero", func(r *Roster) { r.Retry.MaxServerWait = d(0) }, "retry.max_server_wait must be positive"},
		{"possible work above max", func(r *Roster) { r.Retry.MaxAfterPossibleWork = intp(4) }, "max_after_possible_work must not exceed retry.max"},
		{"possible work negative", func(r *Roster) { r.Retry.MaxAfterPossibleWork = intp(-1) }, "max_after_possible_work must be at least 0"},
		{"possible work equals max", func(r *Roster) { r.Retry.MaxAfterPossibleWork = intp(3) }, ""},
		{"suspend.after zero", func(r *Roster) { r.Suspend.After = intp(0) }, "suspend.after must be at least 1"},
		{"suspend.after one", func(r *Roster) { r.Suspend.After = intp(1) }, ""},
		{"check_interval zero", func(r *Roster) { r.Suspend.CheckInterval = d(0) }, "suspend.check_interval must be positive"},
		{"check_max_interval negative", func(r *Roster) { r.Suspend.CheckMaxInterval = d(-time.Second) }, "suspend.check_max_interval must be positive"},
		{"check_max below check", func(r *Roster) { r.Suspend.CheckInterval = d(time.Minute); r.Suspend.CheckMaxInterval = d(time.Second) }, "check_max_interval must be at least suspend.check_interval"},
		{"check_max equals check", func(r *Roster) { r.Suspend.CheckInterval = d(time.Minute); r.Suspend.CheckMaxInterval = d(time.Minute) }, ""},
		{"min_reviewers zero", func(r *Roster) { setMin(r, 0) }, "min_reviewers must be between 1 and"},
		{"min_reviewers above count", func(r *Roster) { setMin(r, 2) }, "min_reviewers must be between 1 and"},
		{"min_reviewers equals count", func(r *Roster) { setMin(r, 1) }, ""},
		{"min_reviewers in solo", func(r *Roster) {
			r.Presets["solo"] = Preset{Mode: "solo", Author: "author", MinReviewers: intp(1)}
		}, "min_reviewers has no meaning in solo mode"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := makeBaseRoster()
			r.ApplyDefaults()
			tc.mutate(r)
			err := r.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate = %v, want accepted", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate = %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}

func setMin(r *Roster, n int) {
	p := r.Presets["review"]
	p.MinReviewers = intp(n)
	r.Presets["review"] = p
}

func TestRetrySuspendDefaultsAndWarning(t *testing.T) {
	r := makeBaseRoster()
	r.ApplyDefaults()
	if *r.Retry.Max != 3 || *r.Retry.MaxAfterPossibleWork != 1 || r.Retry.Base.Duration != time.Second ||
		r.Retry.MaxDelay.Duration != 60*time.Second || r.Retry.MaxServerWait.Duration != 120*time.Second ||
		*r.Suspend.After != 3 || r.Suspend.CheckInterval.Duration != 30*time.Second || r.Suspend.CheckMaxInterval.Duration != 10*time.Minute {
		t.Errorf("defaults wrong: %+v %+v", r.Retry, r.Suspend)
	}
	if w := r.Warnings(); len(w) != 0 {
		t.Errorf("Warnings = %v, want none", w)
	}
	r.Retry.Max = intp(0)
	if w := r.Warnings(); len(w) != 1 || !strings.Contains(w[0], "unreachable") {
		t.Errorf("Warnings = %v, want the unreachable warning", w)
	}
}

func TestRetryMaxZeroAloneAccepted(t *testing.T) {
	src, err := os.ReadFile("testdata/example.toml")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "roster.toml")
	body := strings.Replace(string(src), "[retry]\nmax                     = 3\nmax_after_possible_work = 1\n", "[retry]\nmax = 0\n", 1)
	if body == string(src) {
		t.Fatal("example roster's [retry] table not found")
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(); err != nil {
		t.Fatalf("retry.max = 0 alone refused: %v", err)
	}
	if *r.Retry.MaxAfterPossibleWork != 0 {
		t.Errorf("max_after_possible_work = %d, want 0", *r.Retry.MaxAfterPossibleWork)
	}
	if len(r.Warnings()) != 1 {
		t.Errorf("Warnings = %v, want the unreachable warning", r.Warnings())
	}
}
