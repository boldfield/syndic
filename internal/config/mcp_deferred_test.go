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
	t.Run("unstage_effect for an author whose only effect tool is deferred", func(t *testing.T) {
		// The effect tool is offered by index: the two built-in tools and
		// unstage_effect, which the deferred effect still calls for.
		wantErr(t, boundRoster(2, []string{"mcp:docs/post"}, nil, "docs"), "3 tool definitions")
		wantErr(t, boundRoster(3, []string{"mcp:docs/post"}, nil, "docs"), "")
		// A deferred read tool alone calls for no unstage_effect.
		wantErr(t, boundRoster(2, []string{"mcp:docs/search"}, nil, "docs"), "")
		wantErr(t, boundRoster(1, []string{"mcp:docs/search"}, nil, "docs"), "2 tool definitions")
	})
	t.Run("a tool granted twice counts once", func(t *testing.T) {
		wantErr(t, boundRoster(1, []string{"mcp:net/get", "mcp:net", "mcp:net/get"}, nil), "")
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
	// Three participants on three endpoints: the integrator, a proposer
	// that is not a required reviewer, and a required reviewer.
	build := func(integratorBound, proposerBound, reviewerBound int) *Roster {
		r := makeBaseRoster()
		r.Participants = []Participant{
			{ID: "integrator", Model: "m", Route: "api", Endpoint: "ep-int", EligibleRoles: []Role{RoleAuthor, RoleReviewer}, Pool: "default"},
			{ID: "proposer", Model: "m", Route: "api", Endpoint: "ep-prop", EligibleRoles: []Role{RoleAuthor, RoleReviewer}, Pool: "default"},
			{ID: "checker", Model: "m", Route: "api", Endpoint: "ep-rev", EligibleRoles: []Role{RoleReviewer}, Pool: "default"},
		}
		mk := func(name string, bound int) EndpointProfile {
			e := r.Endpoints[0]
			e.Name = name
			e.RefereeModel = "ref"
			e.MaxToolDefinitions = intPtr(bound)
			return e
		}
		r.Endpoints = []EndpointProfile{mk("ep-int", integratorBound), mk("ep-prop", proposerBound), mk("ep-rev", reviewerBound)}
		r.MCP = &MCPConfig{Servers: map[string]MCPServer{
			"docs": {Transport: MCPTransportStdio, Command: "x", Tools: map[string]string{"search": "read", "post": "effect"}},
		}}
		// tools (integration): 3 + 2 + unstage_effect = 6; reviewer_tools: 3 + search = 4.
		r.Presets = map[string]Preset{"d": {
			Mode: ModeDeliberate, Proposers: []string{"integrator", "proposer"}, Integrator: "integrator",
			RequiredReviewers: []string{"checker"},
			Tools:             []string{"read", "mcp:docs"}, ReviewerTools: []string{"read", "mcp:docs/search"},
		}}
		r.Presets["review"] = Preset{Mode: "review", Author: "proposer", RequiredReviewers: []string{"checker"}}
		return r
	}
	t.Run("at the bound loads", func(t *testing.T) { wantErr(t, build(6, 4, 4), "") })
	t.Run("integration set over the bound", func(t *testing.T) {
		err := build(5, 4, 4).Validate()
		if err == nil {
			t.Fatal("want refusal")
		}
		for _, s := range []string{`preset "d"`, "tools (integration)", `participant "integrator"`, "6 tool definitions", "max_tool_definitions = 5"} {
			if !strings.Contains(err.Error(), s) {
				t.Fatalf("error %v lacks %q", err, s)
			}
		}
		if strings.Contains(err.Error(), "reviewer_tools") {
			t.Fatalf("reviewer set refused: %v", err)
		}
	})
	for _, c := range []struct {
		name, id, bound string
		r               *Roster
	}{
		{"integrator while proposing and critiquing", "integrator", "3", build(3, 4, 4)},
		{"proposer that is not a required reviewer", "proposer", "3", build(6, 3, 4)},
		{"required reviewer", "checker", "3", build(6, 4, 3)},
	} {
		t.Run("reviewer_tools over the bound: "+c.name, func(t *testing.T) {
			if c.id == "integrator" { // keep its tools set within its bound
				p := c.r.Presets["d"]
				p.Tools = []string{"read"}
				c.r.Presets["d"] = p
			}
			err := c.r.Validate()
			if err == nil {
				t.Fatal("want refusal")
			}
			var found bool
			for _, e := range err.(interface{ Unwrap() []error }).Unwrap() {
				m := e.Error()
				if strings.Contains(m, "reviewer_tools (proposal and critique)") && strings.Contains(m, `participant "`+c.id+`"`) &&
					strings.Contains(m, "would carry 4 tool definitions") && strings.Contains(m, "max_tool_definitions = "+c.bound) {
					found = true
				}
			}
			if !found {
				t.Fatalf("no refusal of %s: %v", c.id, err)
			}
		})
	}
}
