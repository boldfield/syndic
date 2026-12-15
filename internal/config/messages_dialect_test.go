package config

import (
	"strings"
	"testing"
)

func messagesRoster() *Roster {
	r := makeBaseRoster()
	r.Endpoints[0].Dialect = DialectAnthropicMessagesV1
	return r
}

func TestMessagesDialectLoads(t *testing.T) {
	if err := messagesRoster().Validate(); err != nil {
		t.Fatalf("anthropic_messages_v1 roster refused: %v", err)
	}
}

func TestMessagesDialectRefusesMaxTokensField(t *testing.T) {
	r := messagesRoster()
	r.Endpoints[0].MaxTokensField = "max_tokens"
	err := r.Validate()
	if err == nil || !strings.Contains(err.Error(), `endpoint "ep1"`) || !strings.Contains(err.Error(), "max_tokens_field") {
		t.Fatalf("error = %v", err)
	}
}

func TestMessagesDialectRefusesReasoningEffort(t *testing.T) {
	r := messagesRoster()
	r.Participants[0].ReasoningEffort = "high"
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "reasoning_effort") {
		t.Fatalf("participant error = %v", err)
	}
	r = messagesRoster()
	r.Endpoints[0].RefereeReasoningEffort = "high"
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "referee_reasoning_effort") {
		t.Fatalf("referee error = %v", err)
	}
}

func TestPromptCacheEffectiveAndValues(t *testing.T) {
	ep := messagesRoster().Endpoints[0]
	if got := ep.EffectivePromptCache(); got != "5m" {
		t.Fatalf("absent = %q, want 5m", got)
	}
	for _, v := range []string{"off", "5m", "1h"} {
		r := messagesRoster()
		r.Endpoints[0].PromptCache = v
		if err := r.Validate(); err != nil {
			t.Errorf("prompt_cache %q refused: %v", v, err)
		}
		if got := r.Endpoints[0].EffectivePromptCache(); got != v {
			t.Errorf("effective %q = %q", v, got)
		}
	}
	r := messagesRoster()
	r.Endpoints[0].PromptCache = "2h"
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "prompt_cache") {
		t.Fatalf("bad value error = %v", err)
	}
}

func TestPromptCacheRefusedOnOtherDialects(t *testing.T) {
	for _, d := range []string{DialectChatCompletionsV1, DialectResponsesV1} {
		r := makeBaseRoster()
		r.Endpoints[0].Dialect = d
		r.Endpoints[0].PromptCache = "5m"
		if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "prompt_cache") {
			t.Errorf("dialect %s: error = %v", d, err)
		}
	}
}

func TestMessagesDialectRefusesReservedExtraHeaders(t *testing.T) {
	for _, h := range []string{"X-Api-Key", "Anthropic-Version", "content-type", "AUTHORIZATION"} {
		r := messagesRoster()
		r.Endpoints[0].ExtraHeaders = map[string]SecretRef{h: {Source: "env", Name: "X"}}
		if err := r.Validate(); err == nil || !strings.Contains(err.Error(), h) {
			t.Errorf("header %q: error = %v", h, err)
		}
		// The other dialects' extra_headers are checked as today.
		o := makeBaseRoster()
		o.Endpoints[0].ExtraHeaders = map[string]SecretRef{h: {Source: "env", Name: "X"}}
		if err := o.Validate(); err != nil {
			t.Errorf("chat_completions_v1 header %q refused: %v", h, err)
		}
	}
	r := messagesRoster()
	r.Endpoints[0].ExtraHeaders = map[string]SecretRef{"anthropic-beta": {Source: "env", Name: "X"}}
	if err := r.Validate(); err != nil {
		t.Errorf("anthropic-beta refused: %v", err)
	}
}
