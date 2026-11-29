package engine

import (
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/tools"
)

// The integrator's proposal and critique requests are reviewer-set requests:
// they never offer unstage_effect even when the preset's tools hold an effect
// tool, while the author set (integration and revisions) does.
func TestIntegratorReviewerSetOffersNoEffectTool(t *testing.T) {
	grant := config.MCPGrantPrefix + "docs/acts"
	roster := &config.Roster{MCP: &config.MCPConfig{Servers: map[string]config.MCPServer{
		"docs": {Transport: config.MCPTransportHTTP, Tools: map[string]string{"acts": config.MCPClassEffect}},
	}}}
	e := &Engine{roster: roster}
	ot := &openTurn{author: "integrator"}
	ot.eff.Preset = config.Preset{Tools: []string{grant}, ReviewerTools: []string{"read"}}
	ot.mcp = &mcpTurn{
		offered: map[mcp.Tool]mcpOffered{{Server: "docs", Tool: "acts"}: {class: config.MCPClassEffect}},
		names:   map[string]*mcp.Mapping{"integrator": {Entries: []mcp.Entry{{Name: "mcp_1", Server: "docs", Tool: "acts"}}}},
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	reviewerSet, _, err := e.roleToolDefs(ot, ot.eff.Preset.ReviewerTools, "integrator", 5, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range reviewerSet {
		if d.Function.Name == tools.NameUnstageEffect {
			t.Fatal("a reviewer-set request offered unstage_effect")
		}
	}
	if len(e.mcpEffectDefs(ot, "integrator")) != 1 {
		t.Fatal("the author set did not offer unstage_effect")
	}
}
