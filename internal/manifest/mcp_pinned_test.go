package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
)

// The manifest's bytes and the roster hash of a roster with an MCP grant, a
// referee model and MCP run records, as the tree at 365275a8, before v13's
// deferral keys, computed them.
const (
	beforeDeferralManifestSHA256 = "77d6f16b63b421f2c000fe5269b0915e62ba15cc6af5c594f533290d666595b7"
	beforeDeferralRosterHash     = "674537e5d72cdc40de4984d7abe08e2175b750317e6e07ba2a9c585b24e41312"
)

func TestBuild_MCPManifestIsWhatItWasBeforeDeferral(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	roster := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test", RefereeModel: "referee-model"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1", Tools: []string{"read", "mcp:docs"}}},
		Pools:         map[string]config.Pool{},
	}
	createTestProbeRun(t, store, "ep1", "m1", 0)
	built, err := Build(Input{
		Store: store, Roster: roster, RosterPath: "/path/to/roster.toml", RosterFile: []byte("content"),
		EngineVersion: "1.0", StartedAt: time.Unix(1_700_000_000, 0), AdapterVersion: func(config.Participant) string { return "1.0" },
		MCP: &MCP{PinFileSHA256: "abc123", Servers: map[string]MCPServer{
			"docs":  {Revision: "2025-06-18"},
			"other": {Detail: "listing failed"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(built.JSON)
	if got := hex.EncodeToString(sum[:]); got != beforeDeferralManifestSHA256 {
		t.Errorf("manifest sha256 = %s, want %s", got, beforeDeferralManifestSHA256)
	}
	if built.RosterHash != beforeDeferralRosterHash {
		t.Errorf("roster hash = %s, want %s", built.RosterHash, beforeDeferralRosterHash)
	}
}

func TestManifestRecordsAnEmptyDeferralList(t *testing.T) {
	m := buildDeferredManifest(t, deferredTestRoster([]string{}, nil))
	if _, ok := m["mcp_deferred_tool_definitions_hash"]; !ok {
		t.Error("an empty mcp_deferred list is recorded without the second hash")
	}
}
