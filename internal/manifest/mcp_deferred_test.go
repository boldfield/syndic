package manifest

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
)

func deferredTestRoster(deferred []string, bound *int) *config.Roster {
	return &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test", MaxToolDefinitions: bound}},
		DefaultPreset: "default",
		Presets: map[string]config.Preset{"default": {
			Mode: "solo", Author: "p1", Tools: []string{"read", "mcp:docs"}, MCPDeferred: deferred,
		}},
		Pools: map[string]config.Pool{},
	}
}

func buildDeferredManifest(t *testing.T, roster *config.Roster) map[string]json.RawMessage {
	t.Helper()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	createTestProbeRun(t, store, "ep1", "m1", 0)
	built, err := Build(Input{
		Store: store, Roster: roster, RosterPath: "/path/to/roster.toml", RosterFile: []byte("content"),
		EngineVersion: "1.0", StartedAt: time.Unix(0, 0), AdapterVersion: func(config.Participant) string { return "1.0" },
	})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(built.JSON, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// A roster with MCP tools that defers nothing renders the roster and records
// the definitions hash as it did before the v13 delta.
func TestRosterWithMCPToolsAndNoDeferralIsUnchanged(t *testing.T) {
	roster := deferredTestRoster(nil, nil)
	rm, err := rosterToMap(roster)
	if err != nil {
		t.Fatal(err)
	}
	got, err := canonicalJSON(rm)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"budgets":{},"deadlines":{},"default_preset":"default","endpoints":[{"base_url":"http://test","declared_billing":"","declared_execution":"","declared_location":"","dialect":"","max_tokens_field":"","name":"ep1","network_dependency":""}],"engine":{},"participants":[{"eligible_roles":null,"endpoint":"ep1","id":"p1","model":"m1","pool":"","route":""}],"policy":{"local_only":false},"pools":{},"presets":{"default":{"author":"p1","mode":"solo","tools":["read","mcp:docs"]}},"quick":{}}`
	if string(got) != want {
		t.Errorf("roster rendering moved:\n got %s\nwant %s", got, want)
	}
	m := buildDeferredManifest(t, roster)
	if _, ok := m["mcp_deferred_tool_definitions_hash"]; ok {
		t.Error("the deferred definitions hash is recorded with nothing deferred")
	}
	var h string
	if err := json.Unmarshal(m["tool_definitions_hash"], &h); err != nil || h != tools.DefinitionsHash() || h != "67e485e657e36b6b3c249d573f8d7919bea9b440e759e86b35f69dc0374625a1" {
		t.Errorf("tool_definitions_hash = %s", m["tool_definitions_hash"])
	}
}

func TestManifestRecordsDeferralAndBound(t *testing.T) {
	bound := 12
	roster := deferredTestRoster([]string{"docs"}, &bound)
	m := buildDeferredManifest(t, roster)
	var h string
	if err := json.Unmarshal(m["mcp_deferred_tool_definitions_hash"], &h); err != nil || h != tools.DeferredDefinitionsHash() {
		t.Errorf("mcp_deferred_tool_definitions_hash = %s", m["mcp_deferred_tool_definitions_hash"])
	}
	if err := json.Unmarshal(m["tool_definitions_hash"], &h); err != nil || h != tools.DefinitionsHash() {
		t.Errorf("tool_definitions_hash = %s", m["tool_definitions_hash"])
	}
	var ro struct {
		Endpoints []map[string]json.RawMessage `json:"endpoints"`
		Presets   map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal(m["roster"], &ro); err != nil {
		t.Fatal(err)
	}
	if string(ro.Endpoints[0]["max_tool_definitions"]) != "12" {
		t.Errorf("max_tool_definitions = %s", ro.Endpoints[0]["max_tool_definitions"])
	}
	if string(ro.Presets["default"]["mcp_deferred"]) != `["docs"]` {
		t.Errorf("mcp_deferred = %s", ro.Presets["default"]["mcp_deferred"])
	}
}
