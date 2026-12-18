package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
)

// The tool definitions hash, the manifest's bytes and the roster hash of a
// roster granting read and exec, as the tree at 53e40bc, before v5 addendum
// 1's budget task, computed them. No commit of the addendum's milestone
// touches the manifest, the tool definitions or the referee's templates, and
// the addendum hashes no reviewer or author template (section 6), so these are
// the values without the addendum.
const (
	beforeAuthorToolsDefinitionsHash = "67e485e657e36b6b3c249d573f8d7919bea9b440e759e86b35f69dc0374625a1"
	beforeAuthorToolsManifestSHA256  = "f290f14206a8a3b801811c91420ac022def96a2243c5cc4d3981dbc3cd88687f"
	beforeAuthorToolsRosterHash      = "4baa275499d988887083848fc08b0558c998604878e9abce0040e730d6c076fd"
)

func TestBuild_ManifestIsWhatItWasBeforeTheAuthorToolsMilestone(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	roster := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test", RefereeModel: "referee-model"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1", Tools: []string{"read", "exec"}}},
		Pools:         map[string]config.Pool{},
	}
	createTestProbeRun(t, store, "ep1", "m1", 0)
	in := Input{
		Store: store, Roster: roster, RosterPath: "/path/to/roster.toml", RosterFile: []byte("content"),
		EngineVersion: "1.0", StartedAt: time.Unix(1_700_000_000, 0), AdapterVersion: func(config.Participant) string { return "1.0" },
	}
	built, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if string(built.JSON) != string(again.JSON) || built.RosterHash != again.RosterHash {
		t.Error("the same roster built two manifests")
	}
	sum := sha256.Sum256(built.JSON)
	if got := tools.DefinitionsHash(); got != beforeAuthorToolsDefinitionsHash {
		t.Errorf("definitions hash = %s, want %s", got, beforeAuthorToolsDefinitionsHash)
	}
	if got := hex.EncodeToString(sum[:]); got != beforeAuthorToolsManifestSHA256 {
		t.Errorf("manifest sha256 = %s, want %s", got, beforeAuthorToolsManifestSHA256)
	}
	if built.RosterHash != beforeAuthorToolsRosterHash {
		t.Errorf("roster hash = %s, want %s", built.RosterHash, beforeAuthorToolsRosterHash)
	}
}
