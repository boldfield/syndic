package config

import (
	"slices"
	"strings"
	"testing"
)

func deliberateRoster(mutate func(*Preset)) *Roster {
	r := makeBaseRoster()
	both := []Role{RoleAuthor, RoleReviewer}
	for _, id := range []string{"a", "b", "c", "d"} {
		r.Participants = append(r.Participants, Participant{ID: id, Model: "gpt4", Route: "api", Endpoint: "ep1", EligibleRoles: both, Pool: "default"})
	}
	p := Preset{Mode: ModeDeliberate, Proposers: []string{"a", "b", "c"}, Integrator: "a"}
	if mutate != nil {
		mutate(&p)
	}
	r.Presets["deliberate"] = p
	return r
}

func TestDeliberatePresetValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Preset)
		want   string // empty: accepted
	}{
		{"valid", nil, ""},
		{"min_reviewers zero", func(p *Preset) { p.MinReviewers = intp(0) }, "min_reviewers must be between 1 and"},
		{"min_reviewers above count", func(p *Preset) { p.MinReviewers = intp(3) }, "min_reviewers must be between 1 and"},
		{"min_reviewers equals count", func(p *Preset) { p.MinReviewers = intp(2) }, ""},
		{"non-proposer reviewer accepted", func(p *Preset) { p.RequiredReviewers = []string{"b", "d"} }, ""},
		{"one proposer", func(p *Preset) { p.Proposers = []string{"a"} }, "at least two proposers"},
		{"duplicate proposer", func(p *Preset) { p.Proposers = []string{"a", "b", "b"} }, "listed twice"},
		{"unknown proposer", func(p *Preset) { p.Proposers = []string{"a", "zz"} }, "not a participant"},
		{"no integrator", func(p *Preset) { p.Integrator = "" }, "needs an integrator"},
		{"integrator not a proposer", func(p *Preset) { p.Integrator = "d" }, "not one of the proposers"},
		{"integrator among reviewers", func(p *Preset) { p.RequiredReviewers = []string{"a", "b"} }, "must not be a required reviewer"},
		{"empty reviewers", func(p *Preset) { p.RequiredReviewers = []string{} }, "must not be empty"},
		{"unknown reviewer", func(p *Preset) { p.RequiredReviewers = []string{"zz"} }, "required reviewer \"zz\" is not a participant"},
		{"ineligible required reviewer", func(p *Preset) { p.RequiredReviewers = []string{"author"} }, "reviewer \"author\" is not eligible for reviewer role"},
		{"author refused", func(p *Preset) { p.Author = "a" }, "must not set author"},
		{"ineligible proposer", func(p *Preset) { p.Proposers = []string{"a", "author"} }, "proposer \"author\" is not eligible for reviewer role"},
		{"ineligible integrator", func(p *Preset) { p.Proposers = []string{"reviewer", "b"}; p.Integrator = "reviewer" }, "integrator \"reviewer\" is not eligible for author role"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := deliberateRoster(tt.mutate).Validate()
			if tt.want == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), `preset "deliberate"`) {
				t.Fatalf("Validate() = %v, want %q naming the preset", err, tt.want)
			}
		})
	}
}

func TestProposersRefusedOnOtherModes(t *testing.T) {
	r := makeBaseRoster()
	p := r.Presets["review"]
	p.Proposers = []string{"author", "reviewer"}
	r.Presets["review"] = p
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "valid only with mode deliberate") {
		t.Fatalf("Validate() = %v", err)
	}
	p.Proposers, p.Integrator = []string{}, ""
	r.Presets["review"] = p
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "valid only with mode deliberate") {
		t.Fatalf("explicit empty proposers: Validate() = %v", err)
	}
	p.Proposers, p.Integrator = nil, "author"
	r.Presets["review"] = p
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "valid only with mode deliberate") {
		t.Fatalf("Validate() = %v", err)
	}
}

func TestDefaultPresetMustStillBeReview(t *testing.T) {
	r := deliberateRoster(nil)
	r.DefaultPreset = "deliberate"
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "must have mode review") {
		t.Fatalf("Validate() = %v", err)
	}
}

func TestDeliberateAccessors(t *testing.T) {
	p := Preset{Mode: ModeDeliberate, Proposers: []string{"c", "a", "b"}, Integrator: "a"}
	if got := p.EffectiveRequiredReviewers(); !slices.Equal(got, []string{"c", "b"}) {
		t.Fatalf("default reviewers = %v", got)
	}
	if got := p.ProposersWithoutVote(); len(got) != 1 || got[0] != "a" {
		t.Fatalf("without vote = %v", got)
	}
	if got := p.DeliberateProposers(); !slices.Equal(got, []string{"c", "a", "b"}) {
		t.Fatalf("proposers = %v", got)
	}
	if p.DeliberateIntegrator() != "a" {
		t.Fatalf("integrator = %q", p.DeliberateIntegrator())
	}

	p.RequiredReviewers = []string{"b", "d"}
	if got := p.EffectiveRequiredReviewers(); !slices.Equal(got, []string{"b", "d"}) {
		t.Fatalf("explicit reviewers = %v", got)
	}
	// "d" is no proposer and "a" votes nowhere; "c" is a proposer with no vote.
	if got := p.ProposersWithoutVote(); !slices.Equal(got, []string{"c", "a"}) {
		t.Fatalf("without vote = %v", got)
	}
}

func routeSet(p Preset) map[TextRoute]bool {
	set := map[TextRoute]bool{}
	for _, tr := range p.DeliberateTextRoutes() {
		set[tr] = true
	}
	return set
}

func TestDeliberateTextRoutes(t *testing.T) {
	p := Preset{Mode: ModeDeliberate, Proposers: []string{"a", "b"}, Integrator: "a", RequiredReviewers: []string{"b", "d"}}
	got := routeSet(p)
	want := []TextRoute{
		{"a", "b", TextProposal}, {"b", "a", TextProposal}, {"a", "d", TextProposal}, {"b", "d", TextProposal},
		{"b", "a", TextCritique}, {"a", "b", TextCritique}, {"a", "d", TextCritique}, {"b", "d", TextCritique},
		{"a", "b", TextDisposition}, {"a", "d", TextDisposition},
		{"a", "b", TextCandidate}, {"a", "d", TextCandidate},
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing route %+v", w)
		}
	}
	if len(got) != len(want) || len(p.DeliberateTextRoutes()) != len(want) {
		t.Errorf("got %d routes, want %d: %v", len(p.DeliberateTextRoutes()), len(want), p.DeliberateTextRoutes())
	}
}

func cloudEndpoint(r *Roster, participant string) {
	r.Endpoints = append(r.Endpoints, EndpointProfile{Name: "cloud", Dialect: "chat_completions_v1", DeclaredLocation: "cloud", DeclaredExecution: "remote", DeclaredBilling: "metered", NetworkDependency: "other"})
	for i := range r.Participants {
		if r.Participants[i].ID == participant {
			r.Participants[i].Endpoint = "cloud"
		}
	}
}

func TestDeliberateRoutingPolicy(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Preset)
		to     string
		want   string
	}{
		{"proposal to a proposer", nil, "b", `proposal from "a" to "b"`},
		{"critique to the integrator", nil, "a", `critique from "b" to "a"`},
		{"disposition to a reviewer", func(p *Preset) { p.RequiredReviewers = []string{"d"} }, "d", `disposition from "a" to "d"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := deliberateRoster(tt.mutate)
			r.Policy.LocalOnly = true
			cloudEndpoint(r, tt.to)
			err := r.Validate()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Validate() = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestDeliberateRoutingPolicyPasses(t *testing.T) {
	r := deliberateRoster(func(p *Preset) { p.RequiredReviewers = []string{"b", "d"} })
	r.Policy.LocalOnly = true
	if err := r.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
}

func TestDeliberateRoutingIncludesOutsideReviewer(t *testing.T) {
	r := deliberateRoster(func(p *Preset) { p.RequiredReviewers = []string{"d"} })
	r.Policy.LocalOnly = true
	cloudEndpoint(r, "d")
	err := r.Validate()
	if err == nil || !strings.Contains(err.Error(), `proposal from "b" to "d"`) {
		t.Fatalf("Validate() = %v", err)
	}
}

func TestDeliberateFileEgress(t *testing.T) {
	for _, tools := range []struct {
		name          string
		tools, rtools []string
	}{{"reviewer_tools", nil, []string{"read"}}, {"tools", []string{"read"}, nil}} {
		t.Run(tools.name, func(t *testing.T) {
			r := deliberateRoster(func(p *Preset) {
				p.Tools, p.ReviewerTools = tools.tools, tools.rtools
				p.RequiredReviewers = []string{"b", "d"}
			})
			if err := r.Validate(); err != nil {
				t.Fatalf("local participants: Validate() = %v", err)
			}
			cloudEndpoint(r, "d")
			r.Policy.AllowedDestinations = []string{"cloud"}
			err := r.Validate()
			if err == nil || !strings.Contains(err.Error(), `participant "d"`) || !strings.Contains(err.Error(), "requires file egress") {
				t.Fatalf("Validate() = %v", err)
			}
			r.Tools = &ToolsConfig{FileEgressDestinations: []string{"cloud"}}
			if err := r.Validate(); err != nil {
				t.Fatalf("destination listed: Validate() = %v", err)
			}
		})
	}
}

func TestDeliberateWebParticipantsIncludeIntegrator(t *testing.T) {
	p := deliberateRoster(func(p *Preset) {
		p.ReviewerTools = []string{"web"}
		p.RequiredReviewers = []string{"b", "d"}
	}).Presets["deliberate"]
	if got := p.WebParticipants(); !slices.Contains(got, "a") || !slices.Contains(got, "b") || !slices.Contains(got, "d") {
		t.Fatalf("WebParticipants() = %v, want the integrator, b and d", got)
	}
}

func TestDeliberateWebWithFile(t *testing.T) {
	off := false
	r := deliberateRoster(func(p *Preset) {
		p.Tools = []string{"read"}
		p.ReviewerTools = []string{"web"}
		p.AllowWebWithRead = &off
	})
	got := r.WebWithFileViolation(r.Presets["deliberate"], false)
	if !slices.Contains(got, "a") {
		t.Fatalf("WebWithFileViolation() = %v, want the integrator among them", got)
	}
}

// refereeLines returns the validation lines that refuse web for want of a
// referee model or an api route.
func refereeLines(err error) []string {
	if err == nil {
		return nil
	}
	var out []string
	for _, l := range strings.Split(err.Error(), "\n") {
		if strings.Contains(l, "web tools") {
			out = append(out, l)
		}
	}
	return out
}

func TestDeliberateWebRefereeModel(t *testing.T) {
	// d is a non-proposer on ep2, which names no referee_model.
	withBareEndpoint := func(r *Roster, ids ...string) {
		r.Endpoints = append(r.Endpoints, EndpointProfile{Name: "ep2", Dialect: "chat_completions_v1", DeclaredLocation: "local", DeclaredExecution: "local", DeclaredBilling: "none", NetworkDependency: "none"})
		for i := range r.Participants {
			if slices.Contains(ids, r.Participants[i].ID) {
				r.Participants[i].Endpoint = "ep2"
			}
		}
	}
	tests := []struct {
		name   string
		mutate func(*Preset)
		setup  func(*Roster)
		want   []string // substrings, one per expected line
	}{
		{"integrator tools web, no referee", func(p *Preset) { p.Tools = []string{"web"} },
			func(r *Roster) { withBareEndpoint(r, "a") }, []string{`endpoint "ep2" used by participant "a"`}},
		{"proposer reviewer_tools web, no referee", func(p *Preset) { p.ReviewerTools = []string{"web"}; p.Integrator = "a" },
			func(r *Roster) { withBareEndpoint(r, "b") }, []string{`endpoint "ep2" used by participant "b"`}},
		{"required reviewer written", func(p *Preset) { p.ReviewerTools = []string{"web"}; p.RequiredReviewers = []string{"d"} },
			func(r *Roster) { withBareEndpoint(r, "d") }, []string{`endpoint "ep2" used by participant "d"`}},
		{"both sets, integrator once", func(p *Preset) { p.Tools = []string{"web"}; p.ReviewerTools = []string{"web"} },
			func(r *Roster) { withBareEndpoint(r, "a") }, []string{`participant "a"`}},
		{"cli proposer", func(p *Preset) { p.ReviewerTools = []string{"web"} },
			func(r *Roster) {
				for i := range r.Participants {
					if r.Participants[i].ID == "b" {
						r.Participants[i].Route, r.Participants[i].Endpoint = "cli", ""
					}
				}
			}, []string{`CLI participant "b" cannot have web tools`}},
		{"all referee models present loads", func(p *Preset) {
			p.Tools = []string{"web"}
			p.ReviewerTools = []string{"web"}
			p.RequiredReviewers = []string{"d"}
		},
			nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := deliberateRoster(tt.mutate)
			r.Endpoints[0].RefereeModel = "referee"
			if tt.setup != nil {
				tt.setup(r)
			}
			lines := refereeLines(r.Validate())
			if len(lines) != len(tt.want) {
				t.Fatalf("web lines = %q, want %d", lines, len(tt.want))
			}
			for i, w := range tt.want {
				if !strings.Contains(lines[i], w) || !strings.Contains(lines[i], `preset "deliberate"`) {
					t.Errorf("line %d = %q, want %q", i, lines[i], w)
				}
			}
		})
	}
}
