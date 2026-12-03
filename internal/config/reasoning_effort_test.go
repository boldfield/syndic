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
