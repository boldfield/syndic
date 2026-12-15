package evidence

import (
	"testing"

	"github.com/boldfield/syndic/internal/config"
)

// messagesAdapterVersion is the adapter version string of anthropic_messages_v1
// (v25 delta section 2); the adapter's own constant belongs to MC-06.
const messagesAdapterVersion = "anthropic-messages-v1"

func messagesProfile(promptCache string) config.EndpointProfile {
	p := fixedChatProfile()
	p.Dialect = config.DialectAnthropicMessagesV1
	p.PromptCache = promptCache
	return p
}

func messagesFingerprint(t *testing.T, p config.EndpointProfile) string {
	t.Helper()
	fp, err := ConfigFingerprint(p, "m1", messagesAdapterVersion)
	if err != nil {
		t.Fatalf("ConfigFingerprint: %v", err)
	}
	return fp
}

// Of v25 "Request": a written "5m" and an absent prompt_cache are one fingerprint.
func TestConfigFingerprint_MessagesAbsentPromptCacheEqualsWrittenDefault(t *testing.T) {
	if a, w := messagesFingerprint(t, messagesProfile("")), messagesFingerprint(t, messagesProfile("5m")); a != w {
		t.Errorf("absent %s != written 5m %s", a, w)
	}
}

// Of v25 "Roster": changing prompt_cache changes the fingerprint.
func TestConfigFingerprint_MessagesPromptCacheChangesIt(t *testing.T) {
	off := messagesFingerprint(t, messagesProfile("off"))
	m5 := messagesFingerprint(t, messagesProfile("5m"))
	h1 := messagesFingerprint(t, messagesProfile("1h"))
	if off == m5 || off == h1 || m5 == h1 {
		t.Errorf("settings must differ: off=%s 5m=%s 1h=%s", off, m5, h1)
	}
}

// Of v25 "Roster": a record taken under another dialect does not satisfy the profile.
func TestConfigFingerprint_MessagesDiffersFromOtherDialects(t *testing.T) {
	messages := messagesFingerprint(t, messagesProfile("5m"))
	for _, d := range []string{config.DialectChatCompletionsV1, config.DialectResponsesV1} {
		p := fixedChatProfile()
		p.Dialect = d
		fp, err := ConfigFingerprint(p, "m1", messagesAdapterVersion)
		if err != nil {
			t.Fatal(err)
		}
		if fp == messages {
			t.Errorf("a %s record satisfies a messages profile", d)
		}
	}
}

// PromptCache is not read for the other dialects.
func TestConfigFingerprint_OtherDialectsIgnorePromptCache(t *testing.T) {
	p := fixedChatProfile()
	p.PromptCache = "1h"
	if got := fingerprintOrFail(t, p, "m1"); got != chatFingerprintBeforeEffort {
		t.Errorf("chat fingerprint = %s, want %s", got, chatFingerprintBeforeEffort)
	}
}

// responsesGolden pins a responses_v1 profile's fingerprint as it was before
// the third dialect.
const responsesGolden = "a2b961c25173aef42fd70fbc30a71f9fde5ff5f1136cc156c0ffa1065014bf80"

func TestConfigFingerprint_ResponsesBytesUnchanged(t *testing.T) {
	if got := fingerprintOrFail(t, responsesProfile(nil), "m1"); got != responsesGolden {
		t.Errorf("responses_v1 fingerprint = %s, want %s", got, responsesGolden)
	}
}
