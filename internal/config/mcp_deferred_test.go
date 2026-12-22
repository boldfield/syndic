package config

import (
	"strings"
	"testing"
)

func intPtr(n int) *int { return &n }

func deferredRoster(deferred ...string) *Roster {
	r := mcpPresetRoster("review", []string{"mcp:docs", "mcp:net/get"}, []string{"mcp:docs/search"})
	p := r.Presets["review"]
	p.MCPDeferred = deferred
	r.Presets["review"] = p
	return r
}

func TestMCPDeferredLoadRules(t *testing.T) {
	cases := []struct {
		name     string
		deferred []string
		want     string
	}{
		{"valid", []string{"docs"}, ""},
		{"two servers", []string{"docs", "net"}, ""},
		{"unknown server", []string{"nope"}, `mcp_deferred names server "nope", which is not in the roster`},
		{"server no set holds", []string{"remote"}, `mcp_deferred names server "remote", but no tool set`},
		{"twice", []string{"docs", "docs"}, `mcp_deferred names server "docs" twice`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { wantErr(t, deferredRoster(c.deferred...), c.want) })
	}
}

func TestMCPDeferredHeldByReviewerToolsOnly(t *testing.T) {
	r := mcpPresetRoster("review", nil, []string{"mcp:docs/search"})
	p := r.Presets["review"]
	p.MCPDeferred = []string{"docs"}
	r.Presets["review"] = p
	wantErr(t, r, "")
}

func TestMCPToolsSplit(t *testing.T) {
	r := deferredRoster("net")
	p := r.Presets["review"]
	set := []string{"mcp:net/get", "mcp:docs", "mcp:docs/search"}
	deferred, direct := r.MCPToolsSplit(p, set)
	if len(deferred) != 1 || deferred[0] != (MCPToolRef{"net", "get", "read"}) {
		t.Fatalf("deferred = %v", deferred)
	}
	want := []MCPToolRef{{"docs", "post", "effect"}, {"docs", "search", "read"}}
	if len(direct) != 2 || direct[0] != want[0] || direct[1] != want[1] {
		t.Fatalf("direct = %v, want %v", direct, want)
	}
	// Server order comes before tool order.
	r = deferredRoster("docs", "net")
	deferred, direct = r.MCPToolsSplit(r.Presets["review"], []string{"mcp:net", "mcp:docs", "mcp:remote"})
	if len(direct) != 1 || direct[0].Server != "remote" {
		t.Fatalf("direct = %v", direct)
	}
	var got []string
	for _, d := range deferred {
		got = append(got, d.Server+"/"+d.Tool)
	}
	if strings.Join(got, ",") != "docs/post,docs/search,net/get" {
		t.Fatalf("deferred = %v", got)
	}
}

func boundRoster(bound int, tools, reviewerTools []string, deferred ...string) *Roster {
	r := mcpPresetRoster("review", tools, reviewerTools)
	r.Endpoints[0].MaxToolDefinitions = intPtr(bound)
	p := r.Presets["review"]
	p.MCPDeferred = deferred
	r.Presets["review"] = p
	return r
}

func TestMaxToolDefinitionsMustBePositive(t *testing.T) {
	r := boundRoster(0, []string{"read"}, nil)
	wantErr(t, r, "max_tool_definitions must be a positive integer")
}

func TestToolDefinitionBound(t *testing.T) {
	tools := []string{"read", "mcp:docs"} // 3 + search, post, + unstage_effect = 6
	t.Run("over the bound names everything", func(t *testing.T) {
		err := boundRoster(5, tools, nil).Validate()
		if err == nil {
			t.Fatal("want refusal")
		}
		for _, s := range []string{`preset "review"`, "tools", `participant "author"`, "6", "max_tool_definitions = 5"} {
			if !strings.Contains(err.Error(), s) {
				t.Fatalf("error %v lacks %q", err, s)
			}
		}
	})
	t.Run("at the bound loads", func(t *testing.T) { wantErr(t, boundRoster(6, tools, nil), "") })
	t.Run("deferring brings it under", func(t *testing.T) {
		wantErr(t, boundRoster(5, tools, nil), "max_tool_definitions = 5")
		wantErr(t, boundRoster(6, tools, nil, "docs"), "")
		many := []string{"mcp:docs", "mcp:net", "mcp:remote"} // 4 direct tools + unstage_effect
		wantErr(t, boundRoster(4, many, nil), "5 tool definitions")
		wantErr(t, boundRoster(4, many, nil, "docs", "net", "remote"), "")
	})
	t.Run("no key, no check", func(t *testing.T) {
		r := boundRoster(1, tools, nil)
		r.Endpoints[0].MaxToolDefinitions = nil
		wantErr(t, r, "")
	})
	t.Run("unstage_effect for an author with only effect tools", func(t *testing.T) {
		wantErr(t, boundRoster(1, []string{"mcp:docs/post"}, nil), "2 tool definitions")
		wantErr(t, boundRoster(2, []string{"mcp:docs/post"}, nil), "")
	})
	t.Run("a tool granted twice counts once", func(t *testing.T) {
		wantErr(t, boundRoster(2, []string{"mcp:net/get", "mcp:net", "mcp:net/get"}, nil), "")
	})
	t.Run("web_search only with a provider", func(t *testing.T) {
		wantErr(t, boundRoster(1, []string{"web"}, nil), "")
		r := boundRoster(1, []string{"web"}, nil)
		r.Tools = &ToolsConfig{Web: &WebConfig{Search: &SearchConfig{Provider: "p", Host: "h.example"}}}
		if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "2 tool definitions") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("reviewer set is counted for the reviewer", func(t *testing.T) {
		err := boundRoster(1, nil, []string{"read"}).Validate()
		if err == nil || !strings.Contains(err.Error(), `participant "reviewer"`) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("participant with no endpoint counts against none", func(t *testing.T) {
		r := boundRoster(1, []string{"read"}, nil)
		for i := range r.Participants {
			if r.Participants[i].ID == "author" {
				r.Participants[i].Endpoint = ""
				r.Participants[i].Route = "cli"
				r.Participants[i].Binary = "x"
			}
		}
		for _, e := range r.Validate().(interface{ Unwrap() []error }).Unwrap() {
			if strings.Contains(e.Error(), "tool definitions") {
				t.Fatalf("counted: %v", e)
			}
		}
	})
}

func TestToolDefinitionBoundDeliberatePerPhase(t *testing.T) {
	r := makeBaseRoster()
	r.Endpoints[0].RefereeModel = "ref"
	r.MCP = &MCPConfig{Servers: map[string]MCPServer{
		"docs": {Transport: MCPTransportStdio, Command: "x", Tools: map[string]string{"search": "read", "post": "effect"}},
	}}
	r.Endpoints[0].MaxToolDefinitions = intPtr(4)
	// The integrator's tools set is 3 + 2 + unstage_effect = 6; its
	// reviewer_tools set is one tool.
	r.Presets["d"] = Preset{Mode: ModeDeliberate, Author: "author", Proposers: []string{"author", "reviewer"}, Integrator: "author",
		Tools: []string{"read", "mcp:docs"}, ReviewerTools: []string{"mcp:docs/search"}}
	err := r.Validate()
	if err == nil || !strings.Contains(err.Error(), "tools (integration) for participant \"author\" would carry 6") {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), "reviewer_tools (proposal") {
		t.Fatalf("reviewer set refused: %v", err)
	}
}
