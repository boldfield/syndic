package evidence

import (
	"testing"

	"github.com/boldfield/syndic/internal/config"
)

func fixedChatProfile() config.EndpointProfile {
	return config.EndpointProfile{
		Name:              "ep1",
		BaseURL:           "http://test",
		DeclaredLocation:  "local",
		DeclaredExecution: "local",
		DeclaredBilling:   "none",
		NetworkDependency: "none",
		Dialect:           config.DialectChatCompletionsV1,
		Models:            []string{"m1"},
	}
}

func fingerprintOrFail(t *testing.T, p config.EndpointProfile, model string) string {
	t.Helper()
	fp, err := ConfigFingerprint(p, model, "openai-v2")
	if err != nil {
		t.Fatalf("ConfigFingerprint: %v", err)
	}
	return fp
}

// chatFingerprintBeforeEffort was computed before the effort joined the
// fingerprint; a chat_completions_v1 profile must still hash to it.
const chatFingerprintBeforeEffort = "2e39b49e047a474964c35899cd52c65bd0f773b4d4b045999cc7b949194944d9"

func TestConfigFingerprint_ChatCompletionsBytesUnchanged(t *testing.T) {
	if got := fingerprintOrFail(t, fixedChatProfile(), "m1"); got != chatFingerprintBeforeEffort {
		t.Errorf("chat_completions_v1 fingerprint = %s, want %s", got, chatFingerprintBeforeEffort)
	}
}

func TestConfigFingerprint_ChatCompletionsIgnoresEffortFields(t *testing.T) {
	p := fixedChatProfile()
	p.ResolvedReasoningEfforts = map[string]string{"m1": "low"}
	if got := fingerprintOrFail(t, p, "m1"); got != chatFingerprintBeforeEffort {
		t.Errorf("fingerprint = %s, want %s", got, chatFingerprintBeforeEffort)
	}
}

func responsesProfile(efforts map[string]string) config.EndpointProfile {
	p := fixedChatProfile()
	p.Dialect = config.DialectResponsesV1
	p.Models = []string{"m1", "m2"}
	p.ResolvedReasoningEfforts = efforts
	return p
}

func TestConfigFingerprint_ResponsesBindsResolvedEffort(t *testing.T) {
	high := fingerprintOrFail(t, responsesProfile(map[string]string{"m1": "high"}), "m1")
	low := fingerprintOrFail(t, responsesProfile(map[string]string{"m1": "low"}), "m1")
	unset := fingerprintOrFail(t, responsesProfile(map[string]string{"m1": "unset"}), "m1")
	if high == low || high == unset || low == unset {
		t.Errorf("efforts must give distinct fingerprints: high=%s low=%s unset=%s", high, low, unset)
	}
	absent := fingerprintOrFail(t, responsesProfile(nil), "m1")
	if absent != high {
		t.Errorf("absent effort should resolve to high: %s != %s", absent, high)
	}
}

func TestConfigFingerprint_OtherModelsEffortDoesNotMatter(t *testing.T) {
	a := fingerprintOrFail(t, responsesProfile(map[string]string{"m1": "high", "m2": "low"}), "m1")
	b := fingerprintOrFail(t, responsesProfile(map[string]string{"m1": "high", "m2": "max"}), "m1")
	if a != b {
		t.Errorf("changing m2's effort changed m1's fingerprint: %s != %s", a, b)
	}
}

func TestConfigFingerprint_RefereeEffortNotInProfile(t *testing.T) {
	p := responsesProfile(map[string]string{"m1": "high"})
	base := fingerprintOrFail(t, p, "m1")
	p.RefereeReasoningEffort = "low"
	if got := fingerprintOrFail(t, p, "m1"); got != base {
		t.Errorf("referee_reasoning_effort changed the fingerprint: %s != %s", got, base)
	}
}

// A record taken under one dialect does not match a profile changed to the
// other, in either direction, at the same adapter version: the fingerprint
// covers the dialect.
func TestConfigFingerprint_ChangingTheDialectChangesIt(t *testing.T) {
	chat := fixedChatProfile()
	responses := chat
	responses.Dialect = config.DialectResponsesV1
	asChat := fingerprintOrFail(t, chat, "m1")
	asResponses := fingerprintOrFail(t, responses, "m1")
	if asChat == asResponses {
		t.Fatal("a profile changed from chat_completions_v1 to responses_v1 keeps its fingerprint")
	}
	back := responses
	back.Dialect = config.DialectChatCompletionsV1
	if got := fingerprintOrFail(t, back, "m1"); got != asChat {
		t.Errorf("a profile changed back to chat_completions_v1 has fingerprint %s, want %s", got, asChat)
	}
}
