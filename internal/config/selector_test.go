package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

func selectorRoster(mutate func(*Roster)) *Roster {
	r := deliberateRoster(nil)
	r.Presets["solo"] = Preset{Mode: "solo", Author: "author", Description: "one model answers"}
	r.Selector = &Selector{
		Model:      "small",
		Endpoint:   "ep1",
		Candidates: []string{"solo", "review", "deliberate"},
		Fallback:   "review",
	}
	if mutate != nil {
		mutate(r)
	}
	return r
}

func TestSelectorLoadsExample(t *testing.T) {
	r, err := Load("testdata/selector.toml")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	s, ok := r.SelectorConfig()
	if !ok || s.Model != "small-model" || len(s.Candidates) != 3 || s.Candidates[2].Mode != ModeDeliberate || s.Candidates[0].Description == "" {
		t.Fatalf("SelectorConfig() = %+v, %v", s, ok)
	}
	if f, _ := r.SelectorFallback(); f != "review" {
		t.Fatalf("fallback = %q", f)
	}
}

func TestSelectorDefaults(t *testing.T) {
	r := selectorRoster(func(r *Roster) { r.Selector.Fallback = "" })
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	s, _ := r.SelectorConfig()
	if s.Timeout != 8*time.Second || s.MaxOutputTokens != 128 || s.Default || s.Context != "input" || s.Pool != "default" || s.Fallback != "review" {
		t.Fatalf("defaults = %+v", s)
	}
	if _, ok := (&Roster{}).SelectorConfig(); ok {
		t.Fatal("selector present without a table")
	}
}

func TestSelectorRefusals(t *testing.T) {
	dur := func(d time.Duration) *Duration { return &Duration{d} }
	tests := []struct {
		name   string
		mutate func(*Roster)
		want   string
	}{
		{"valid", nil, ""},
		{"empty model", func(r *Roster) { r.Selector.Model = "" }, "model is empty"},
		{"unknown endpoint", func(r *Roster) { r.Selector.Endpoint = "nowhere" }, `unknown endpoint "nowhere"`},
		{"unknown pool", func(r *Roster) { r.Selector.Pool = "gone" }, `unknown pool "gone"`},
		{"one candidate", func(r *Roster) { r.Selector.Candidates = []string{"review"} }, "at least 2"},
		{"nine candidates", func(r *Roster) {
			r.Selector.Candidates = []string{"solo", "review", "review", "review", "review", "review", "review", "review", "deliberate"}
		}, "at most 8"},
		{"duplicate candidate", func(r *Roster) { r.Selector.Candidates = []string{"solo", "review", "review"} }, `candidate "review" is listed twice`},
		{"unknown candidate", func(r *Roster) { r.Selector.Candidates = []string{"solo", "review", "huge"} }, `candidate "huge" is not a preset`},
		{"out of mode order", func(r *Roster) { r.Selector.Candidates = []string{"review", "solo", "deliberate"} }, `candidate "solo" (mode solo) follows "review"`},
		{"fallback not a candidate", func(r *Roster) { r.Selector.Fallback = "other" }, `fallback "other" is not a candidate`},
		{"fallback solo", func(r *Roster) { r.Selector.Fallback = "solo" }, `fallback "solo" is solo-mode`},
		{"absent fallback, default not a candidate", func(r *Roster) {
			r.Selector.Fallback = ""
			r.Selector.Candidates = []string{"solo", "deliberate"}
		}, `default_preset "review" is not a candidate`},
		{"bad context", func(r *Roster) { r.Selector.Context = "all" }, `context "all"`},
		{"zero timeout", func(r *Roster) { r.Selector.Timeout = dur(0) }, "not a positive duration"},
		{"negative timeout", func(r *Roster) { r.Selector.Timeout = dur(-time.Second) }, "not a positive duration"},
		{"description over 200 bytes", func(r *Roster) {
			p := r.Presets["solo"]
			p.Description = strings.Repeat("x", 201)
			r.Presets["solo"] = p
		}, `preset "solo": description is 201 bytes`},
		{"solo candidate with exec", func(r *Roster) {
			p := r.Presets["solo"]
			p.Tools = []string{"read", "exec"}
			r.Presets["solo"] = p
		}, `solo-mode candidate "solo" has the exec tool`},
		{"solo candidate with write", func(r *Roster) {
			p := r.Presets["solo"]
			p.Tools = []string{"write"}
			r.Presets["solo"] = p
		}, `solo-mode candidate "solo" has the write tool`},
		{"policy refuses endpoint", func(r *Roster) {
			r.Endpoints = append(r.Endpoints, EndpointProfile{Name: "cloud", Dialect: "chat_completions_v1", DeclaredLocation: "cloud",
				DeclaredExecution: "remote", DeclaredBilling: "flat", NetworkDependency: "none"})
			r.Selector.Endpoint = "cloud"
		}, `endpoint "cloud"`},
		{"policy refuses endpoint under local_only", func(r *Roster) {
			r.Policy.LocalOnly = true
			r.Endpoints = append(r.Endpoints, EndpointProfile{Name: "lan", Dialect: "chat_completions_v1", DeclaredLocation: "lan",
				DeclaredExecution: "remote", DeclaredBilling: "flat", NetworkDependency: "none"})
			r.Selector.Endpoint = "lan"
		}, "local_only policy rejects endpoint \"lan\""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := selectorRoster(tt.mutate).Validate()
			if tt.want == "" {
				if err != nil {
					t.Fatalf("Validate() = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Validate() = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestSelectorUnknownKeyRefusedAtLoad(t *testing.T) {
	dir := t.TempDir()
	src := "default_preset = \"review\"\n[selector]\nmodel = \"m\"\nbogus = 1\n"
	path := dir + "/r.toml"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "selector.bogus") {
		t.Fatalf("Load() = %v", err)
	}
}

func TestNoSelectorLeavesRosterUnchanged(t *testing.T) {
	r := makeBaseRoster()
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.SelectorConfig(); ok {
		t.Fatal("selector present")
	}
}
