package config_test

import (
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/tools"
)

// The bound counts built-in tools from constants in internal/config; they
// must agree with the definitions.
func TestToolDefinitionCountMatchesDefinitions(t *testing.T) {
	r := &config.Roster{Tools: &config.ToolsConfig{Web: &config.WebConfig{Search: &config.SearchConfig{Provider: "p", Host: "h.example"}}}}
	for _, groups := range [][]string{{"read"}, {"web"}, {"write"}, {"exec"}, {"read", "web", "write", "exec"}} {
		defs, err := tools.ForGroups(groups, true)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.ToolDefinitionCount(config.Preset{}, groups, false); got != len(defs) {
			t.Errorf("%v: count %d, definitions %d", groups, got, len(defs))
		}
	}
	r.Tools = nil
	defs, _ := tools.ForGroups([]string{"web"}, false)
	if got := r.ToolDefinitionCount(config.Preset{}, []string{"web"}, false); got != len(defs) {
		t.Errorf("web without search: count %d, definitions %d", got, len(defs))
	}
}

func TestDeferredExampleRosterLoads(t *testing.T) {
	r, err := config.Load("testdata/deferred-tools.toml")
	if err != nil {
		t.Fatal(err)
	}
	r.ApplyDefaults()
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	p := r.Presets["review-deferred"]
	if len(p.MCPDeferred) != 1 || p.MCPDeferred[0] != "docs" {
		t.Fatalf("mcp_deferred = %v", p.MCPDeferred)
	}
	if *r.Endpoints[0].MaxToolDefinitions != 12 {
		t.Fatalf("max_tool_definitions = %d", *r.Endpoints[0].MaxToolDefinitions)
	}
}
