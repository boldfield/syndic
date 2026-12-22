package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
)

// The manifest's bytes and the roster hash of a validated roster with two configured
// MCP servers, grants to their tools, referee models and MCP run records, as the tree at 365275a8, before v13's
// deferral keys, computed them.
const (
	beforeDeferralManifestSHA256 = "a11e6a0957f90b9187874d4dc5f199252ffa88d248020f75284dd19771dbfcdd"
	beforeDeferralRosterHash     = "db62e264d651cd76bcd90d1ceb78f373af57ccd448142ff257ecc77ca40c0ca2"
)

// preDeferralRoster is the shared deferred-tools roster with the two v13 keys,
// mcp_deferred and max_tool_definitions, removed: a roster as it was before.
func preDeferralRoster(t *testing.T) (*config.Roster, []byte) {
	t.Helper()
	file, err := os.ReadFile("../config/testdata/deferred-tools.toml")
	if err != nil {
		t.Fatal(err)
	}
	var kept [][]byte
	for _, line := range bytes.Split(file, []byte("\n")) {
		if bytes.HasPrefix(line, []byte("mcp_deferred ")) || bytes.HasPrefix(line, []byte("max_tool_definitions ")) {
			continue
		}
		kept = append(kept, line)
	}
	file = bytes.Join(kept, []byte("\n"))
	roster, err := config.Parse(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := roster.Validate(); err != nil {
		t.Fatal(err)
	}
	return roster, file
}

func TestBuild_MCPManifestIsWhatItWasBeforeDeferral(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	roster, file := preDeferralRoster(t)
	createTestProbeRun(t, store, "local", "claude-opus", 0)
	createTestProbeRun(t, store, "local", "claude-sonnet", 0)
	createTestProbeRun(t, store, "trusted", "gpt-4", 0)
	built, err := Build(Input{
		Store: store, Roster: roster, RosterPath: "/path/to/roster.toml", RosterFile: file,
		EngineVersion: "1.0", StartedAt: time.Unix(1_700_000_000, 0), AdapterVersion: func(config.Participant) string { return "1.0" },
		MCP: &MCP{PinFileSHA256: "abc123", Servers: map[string]MCPServer{
			"docs":    {Revision: "2025-06-18"},
			"tickets": {Detail: "listing failed"},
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

// An empty mcp_deferred list is a preset naming the key: the preset renders
// it as [] and the manifest records the second hash with it.
func TestManifestRecordsAnEmptyDeferralList(t *testing.T) {
	m := buildDeferredManifest(t, deferredTestRoster([]string{}, nil))
	var h string
	if err := json.Unmarshal(m["mcp_deferred_tool_definitions_hash"], &h); err != nil || h != tools.DeferredDefinitionsHash() {
		t.Errorf("mcp_deferred_tool_definitions_hash = %s", m["mcp_deferred_tool_definitions_hash"])
	}
	rm, err := rosterToMap(deferredTestRoster([]string{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	got, err := canonicalJSON(rm)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte(`"mcp_deferred":[]`)) {
		t.Errorf("preset does not render the empty list explicitly: %s", got)
	}
}
