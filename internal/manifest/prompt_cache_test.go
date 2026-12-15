package manifest

import (
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
)

func messagesRoster(promptCache string) *config.Roster {
	r := effortRoster(config.DialectAnthropicMessagesV1, "", nil)
	r.Endpoints[0].PromptCache = promptCache
	return r
}

// Of v25 "Roster": changing prompt_cache leaves the pair unprobed.
func TestBuild_MessagesPromptCacheChangeLeavesParticipantUnprobed(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	probed := messagesRoster("1h")
	writeProbeRecord(t, store, probed.Endpoints[0])

	built, err := Build(effortInput(store, probed))
	if err != nil {
		t.Fatal(err)
	}
	if p := built.Participants["p1"]; !p.Usable {
		t.Fatalf("at the probed setting: detail=%q", p.Detail)
	}
	built, err = Build(effortInput(store, messagesRoster("off")))
	if err != nil {
		t.Fatal(err)
	}
	if p := built.Participants["p1"]; p.Usable || p.Detail != "fingerprint_mismatch" {
		t.Errorf("at another setting: usable=%v detail=%q", p.Usable, p.Detail)
	}
}

// Of v25 "Roster": a record taken under another dialect does not satisfy the profile.
func TestBuild_RecordOfAnotherDialectDoesNotSatisfyMessagesProfile(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	chat := effortRoster(config.DialectChatCompletionsV1, "", nil)
	writeProbeRecord(t, store, chat.Endpoints[0])
	built, err := Build(effortInput(store, messagesRoster("")))
	if err != nil {
		t.Fatal(err)
	}
	if p := built.Participants["p1"]; p.Usable || p.Detail != "fingerprint_mismatch" {
		t.Errorf("usable=%v detail=%q", p.Usable, p.Detail)
	}
}

func TestRosterToMap_WritesEffectivePromptCacheOnlyForMessages(t *testing.T) {
	for written, want := range map[string]string{"": "5m", "5m": "5m", "off": "off", "1h": "1h"} {
		m, err := rosterToMap(messagesRoster(written))
		if err != nil {
			t.Fatal(err)
		}
		if got := m["endpoints"].([]map[string]interface{})[0]["prompt_cache"]; got != want {
			t.Errorf("written %q: manifest prompt_cache = %v, want %s", written, got, want)
		}
	}
	for _, d := range []string{config.DialectChatCompletionsV1, config.DialectResponsesV1} {
		m, err := rosterToMap(effortRoster(d, "", nil))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := m["endpoints"].([]map[string]interface{})[0]["prompt_cache"]; ok {
			t.Errorf("%s endpoint records prompt_cache", d)
		}
	}
}
