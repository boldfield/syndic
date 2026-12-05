package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/referee"
	"github.com/boldfield/syndic/internal/tools"
)

// The hashes before the v18 delta, as the tree at the commit before its first
// task computed them.
const (
	beforeV18DefinitionsHash    = "0038179ff905ac13e7b4ed99865610f8f5db06c2ca0b9c26d64ef681e484a9cb"
	beforeV18RefereeHash        = "3bed96c6fb2e7ca6131ce5cbda77d5ab46f1ec354dcc7ab71dbed5f157043d6c"
	beforeV18RefereeCommandHash = "2f642d04ef1b73ef97c5911303931765d45dbc78e1a15f87f1465af811cc9415"
	beforeV18RefereeMCPHash     = "74ae7793c88aac652b0f7b831b196b843947040a48a535ad0c831aad63e7ab9a"
)

// The definitions hash and a run's manifest hash differ from those before the
// delta, in a roster that grants exec and in one that does not; the referee
// templates' hashes are the same.
func TestV18DefinitionsAndManifestHashesChangeAndTheRefereeTemplatesDoNot(t *testing.T) {
	if tools.DefinitionsHash() == beforeV18DefinitionsHash {
		t.Fatal("the definitions hash is what it was before the delta")
	}
	if !bytes.Contains(tools.CanonicalJSON(), []byte(`"max_output_bytes"`)) {
		t.Error("the canonical definitions do not carry max_output_bytes")
	}
	if referee.TemplateHash() != beforeV18RefereeHash || referee.CommandTemplateHash() != beforeV18RefereeCommandHash || referee.MCPTemplateHash() != beforeV18RefereeMCPHash {
		t.Error("a referee template's hash changed")
	}

	for name, groups := range map[string][]string{"exec granted": {"read", "exec"}, "exec not granted": {"read"}} {
		t.Run(name, func(t *testing.T) {
			db, cleanup := openTestDB(t)
			defer cleanup()
			store := journal.NewStore(db)
			roster := &config.Roster{
				Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
				Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test", RefereeModel: "referee-model"}},
				DefaultPreset: "default",
				Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1", Tools: groups}},
				Pools:         map[string]config.Pool{},
			}
			createTestProbeRun(t, store, "ep1", "m1", 0)
			built, err := Build(Input{
				Store: store, Roster: roster, RosterPath: "/path/to/roster.toml", RosterFile: []byte("content"),
				EngineVersion: "1.0", StartedAt: time.Now(), AdapterVersion: func(config.Participant) string { return "1.0" },
			})
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal(built.JSON, &m); err != nil {
				t.Fatal(err)
			}
			if m["tool_definitions_hash"] != tools.DefinitionsHash() {
				t.Errorf("tool_definitions_hash = %v", m["tool_definitions_hash"])
			}
			before := bytes.ReplaceAll(built.JSON, []byte(tools.DefinitionsHash()), []byte(beforeV18DefinitionsHash))
			if sha256.Sum256(before) == sha256.Sum256(built.JSON) {
				t.Error("the manifest's hash does not depend on the definitions hash")
			}
			ep := m["roster"].(map[string]any)["endpoints"].([]any)[0].(map[string]any)
			if ep["referee_template_hash"] != beforeV18RefereeHash || ep["referee_command_template_hash"] != beforeV18RefereeCommandHash || ep["referee_mcp_template_hash"] != beforeV18RefereeMCPHash {
				t.Errorf("the manifest's referee template hashes changed: %v", ep)
			}
		})
	}
}
