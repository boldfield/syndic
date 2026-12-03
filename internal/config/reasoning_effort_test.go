package config

import (
	"strings"
	"testing"
)

func responsesRoster() *Roster {
	r := makeBaseRoster()
	r.Endpoints[0].Dialect = DialectResponsesV1
	return r
}

func TestResponsesDialectLoads(t *testing.T) {
	if err := responsesRoster().Validate(); err != nil {
		t.Fatalf("responses_v1 roster refused: %v", err)
	}
	r := makeBaseRoster()
	r.Endpoints[0].Dialect = "responses_v2"
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "unknown dialect") {
		t.Fatalf("unknown dialect error = %v", err)
	}
	r.Endpoints[0].Dialect = ""
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "empty dialect") {
		t.Fatalf("empty dialect error = %v", err)
	}
}

func TestResponsesDialectRefusesMaxTokensField(t *testing.T) {
	r := responsesRoster()
	r.Endpoints[0].MaxTokensField = "max_tokens"
	err := r.Validate()
	if err == nil || !strings.Contains(err.Error(), `endpoint "ep1"`) || !strings.Contains(err.Error(), "max_tokens_field") {
		t.Fatalf("error = %v", err)
	}
}

func TestReasoningEffortValues(t *testing.T) {
	if len(ReasoningEfforts) != 8 {
		t.Fatalf("ReasoningEfforts = %v", ReasoningEfforts)
	}
	for _, v := range ReasoningEfforts {
		r := responsesRoster()
		r.Participants[0].ReasoningEffort = v
		r.Participants[1].ReasoningEffort = v
		r.Endpoints[0].RefereeReasoningEffort = v
		if err := r.Validate(); err != nil {
			t.Errorf("value %q refused: %v", v, err)
		}
	}
	r := responsesRoster()
	r.Participants[0].ReasoningEffort = "extreme"
	err := r.Validate()
	if err == nil || !strings.Contains(err.Error(), `"author"`) || !strings.Contains(err.Error(), `"extreme"`) {
		t.Fatalf("participant error = %v", err)
	}
	r = responsesRoster()
	r.Endpoints[0].RefereeReasoningEffort = "extreme"
	err = r.Validate()
	if err == nil || !strings.Contains(err.Error(), `"ep1"`) || !strings.Contains(err.Error(), `"extreme"`) {
		t.Fatalf("endpoint error = %v", err)
	}
}

func TestReasoningEffortRefusedUnderChatCompletions(t *testing.T) {
	r := makeBaseRoster()
	r.Participants[0].ReasoningEffort = "low"
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), `participant "author"`) {
		t.Fatalf("participant error = %v", err)
	}
	r = makeBaseRoster()
	r.Endpoints[0].RefereeReasoningEffort = "low"
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), `endpoint "ep1"`) {
		t.Fatalf("endpoint error = %v", err)
	}
}

func TestReasoningEffortMissingEndpointAddsNoSecondError(t *testing.T) {
	r := makeBaseRoster()
	r.Participants[0].Endpoint = "nonexistent"
	r.Participants[0].ReasoningEffort = "low"
	err := r.Validate()
	if err == nil || strings.Contains(err.Error(), "reasoning_effort") {
		t.Fatalf("error = %v", err)
	}
}

func TestEffectiveReasoningEffort(t *testing.T) {
	r := responsesRoster()
	r.ApplyDefaults()
	if r.Participants[0].ReasoningEffort != "" || r.Endpoints[0].RefereeReasoningEffort != "" {
		t.Fatal("ApplyDefaults rewrote an absent effort field")
	}
	if got := r.Participants[0].EffectiveReasoningEffort(r.Endpoints[0]); got != "high" {
		t.Errorf("participant effective = %q", got)
	}
	if got := r.Endpoints[0].EffectiveRefereeReasoningEffort(); got != "high" {
		t.Errorf("referee effective = %q", got)
	}
	r.Participants[0].ReasoningEffort = "unset"
	r.Endpoints[0].RefereeReasoningEffort = "max"
	if got := r.Participants[0].EffectiveReasoningEffort(r.Endpoints[0]); got != "unset" {
		t.Errorf("participant effective = %q", got)
	}
	if got := r.Endpoints[0].EffectiveRefereeReasoningEffort(); got != "max" {
		t.Errorf("referee effective = %q", got)
	}
	chat := makeBaseRoster()
	chat.ApplyDefaults()
	if got := chat.Participants[0].EffectiveReasoningEffort(chat.Endpoints[0]); got != "" {
		t.Errorf("chat participant effective = %q", got)
	}
	if got := chat.Endpoints[0].EffectiveRefereeReasoningEffort(); got != "" {
		t.Errorf("chat referee effective = %q", got)
	}
}

// resolvedRoster is a responses_v1 roster with a local executing endpoint "exec"
// and a participant per entry; each participant sits on ep1 with model gpt4.
func resolvedRoster(efforts ...string) *Roster {
	r := responsesRoster()
	r.Participants = nil
	names := []string{"author", "reviewer"}
	for i, e := range efforts {
		r.Participants = append(r.Participants, Participant{ID: names[i], Model: "gpt4", Route: "api", Endpoint: "ep1", Pool: "default", ReasoningEffort: e})
	}
	r.Participants[0].EligibleRoles = []Role{RoleAuthor}
	if len(r.Participants) > 1 {
		r.Participants[1].EligibleRoles = []Role{RoleReviewer}
	}
	return r
}

func TestReasoningEffortTwoParticipantsDiffer(t *testing.T) {
	r := resolvedRoster("low", "high")
	err := r.Validate()
	for _, want := range []string{`endpoint "ep1"`, `model "gpt4"`, `participant "author": low`, `participant "reviewer": high`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %q in %v", want, err)
		}
	}
	if err := resolvedRoster("low", "low").Validate(); err != nil {
		t.Fatalf("equal efforts refused: %v", err)
	}
}

func TestReasoningEffortParticipantAndRefereeDiffer(t *testing.T) {
	r := resolvedRoster("low", "low")
	r.Endpoints[0].RefereeModel = "gpt4"
	r.Endpoints[0].RefereeReasoningEffort = "max"
	err := r.Validate()
	if err == nil || !strings.Contains(err.Error(), `referee of endpoint "ep1": max`) || !strings.Contains(err.Error(), `participant "author": low`) {
		t.Fatalf("error = %v", err)
	}
	r.Endpoints[0].RefereeReasoningEffort = "low"
	if err := r.Validate(); err != nil {
		t.Fatalf("equal efforts refused: %v", err)
	}
}

func TestReasoningEffortTwoModelsMayDiffer(t *testing.T) {
	r := resolvedRoster("low", "high")
	r.Participants[1].Model = "other"
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := r.ReasoningEffort("ep1", "gpt4"); got != "low" {
		t.Errorf("gpt4 = %q", got)
	}
	if got := r.ReasoningEffort("ep1", "other"); got != "high" {
		t.Errorf("other = %q", got)
	}
}

func TestReasoningEffortTwoProfilesOneExecutingEndpoint(t *testing.T) {
	r := resolvedRoster("low", "low")
	r.Endpoints = append(r.Endpoints,
		EndpointProfile{Name: "exec", Dialect: DialectResponsesV1, DeclaredLocation: "local", DeclaredExecution: "local", DeclaredBilling: "none", NetworkDependency: "none", RefereeReasoningEffort: "medium"},
		EndpointProfile{Name: "a", Dialect: DialectChatCompletionsV1, DeclaredLocation: "local", DeclaredExecution: "local", DeclaredBilling: "none", NetworkDependency: "none", RefereeModel: "ref", RefereeEndpoint: "exec"},
		EndpointProfile{Name: "b", Dialect: DialectChatCompletionsV1, DeclaredLocation: "local", DeclaredExecution: "local", DeclaredBilling: "none", NetworkDependency: "none", RefereeModel: "ref", RefereeEndpoint: "exec"},
	)
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := r.ReasoningEffort("exec", "ref"); got != "medium" {
		t.Errorf("exec/ref = %q", got)
	}
	r.Participants = append(r.Participants, Participant{ID: "third", Model: "ref", Route: "api", Endpoint: "exec", Pool: "default", ReasoningEffort: "low", EligibleRoles: []Role{RoleReviewer}})
	err := r.Validate()
	for _, want := range []string{`endpoint "exec"`, `model "ref"`, `participant "third": low`, `referee of endpoint "a": medium`, `referee of endpoint "b": medium`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %q in %v", want, err)
		}
	}
}

func TestReasoningEffortUnnamedPairAndOtherDialects(t *testing.T) {
	r := resolvedRoster("low")
	if got := r.ReasoningEffort("ep1", "unnamed"); got != "high" {
		t.Errorf("unnamed = %q", got)
	}
	if got := r.ReasoningEffort("missing", "gpt4"); got != "" {
		t.Errorf("missing endpoint = %q", got)
	}
	chat := makeBaseRoster()
	if got := chat.ReasoningEffort("ep1", "gpt4"); got != "" {
		t.Errorf("chat = %q", got)
	}
}

func TestReasoningEffortRefereeOnEndpointWithoutParticipants(t *testing.T) {
	r := responsesRoster()
	r.Endpoints = append(r.Endpoints,
		EndpointProfile{Name: "exec", Dialect: DialectResponsesV1, DeclaredLocation: "local", DeclaredExecution: "local", DeclaredBilling: "none", NetworkDependency: "none", RefereeReasoningEffort: "xhigh"})
	r.Endpoints[0].RefereeModel = "ref"
	r.Endpoints[0].RefereeEndpoint = "exec"
	r.Endpoints[0].RefereeReasoningEffort = "none" // the naming profile's own value is not used
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := r.ReasoningEffort("exec", "ref"); got != "xhigh" {
		t.Errorf("resolved = %q", got)
	}
}

func TestReasoningEffortIndependentOfOrderAndMatchesProfile(t *testing.T) {
	build := func(reverse bool) *Roster {
		r := resolvedRoster("low", "low")
		r.Endpoints = append(r.Endpoints,
			EndpointProfile{Name: "exec", Dialect: DialectResponsesV1, DeclaredLocation: "local", DeclaredExecution: "local", DeclaredBilling: "none", NetworkDependency: "none", RefereeReasoningEffort: "medium", Models: []string{"listed"}})
		r.Endpoints[0].RefereeModel = "ref"
		r.Endpoints[0].RefereeEndpoint = "exec"
		if reverse {
			r.Participants[0], r.Participants[1] = r.Participants[1], r.Participants[0]
			r.Endpoints[0], r.Endpoints[1] = r.Endpoints[1], r.Endpoints[0]
		}
		r.ApplyDefaults()
		return r
	}
	for _, reverse := range []bool{false, true} {
		r := build(reverse)
		if err := r.Validate(); err != nil {
			t.Fatal(err)
		}
		for _, pair := range [][3]string{{"ep1", "gpt4", "low"}, {"exec", "ref", "medium"}, {"exec", "listed", "high"}, {"ep1", "none-named", "high"}} {
			if got := r.ReasoningEffort(pair[0], pair[1]); got != pair[2] {
				t.Errorf("reverse=%v roster %v = %q", reverse, pair, got)
			}
			for _, ep := range r.Endpoints {
				if ep.Name == pair[0] {
					if got := ep.ReasoningEffort(pair[1]); got != pair[2] {
						t.Errorf("reverse=%v profile %v = %q", reverse, pair, got)
					}
				}
			}
		}
	}
}

func TestEndpointProfileReasoningEffortWithoutLoader(t *testing.T) {
	ep := EndpointProfile{Name: "x", Dialect: DialectResponsesV1}
	if got := ep.ReasoningEffort("m"); got != "high" {
		t.Errorf("responses = %q", got)
	}
	if got := (EndpointProfile{Dialect: DialectChatCompletionsV1}).ReasoningEffort("m"); got != "" {
		t.Errorf("chat = %q", got)
	}
}

func TestRefereeExecutionEndpoint(t *testing.T) {
	if got := (EndpointProfile{Name: "a"}).RefereeExecutionEndpoint(); got != "a" {
		t.Errorf("got %q", got)
	}
	if got := (EndpointProfile{Name: "a", RefereeEndpoint: "b"}).RefereeExecutionEndpoint(); got != "b" {
		t.Errorf("got %q", got)
	}
}
