package config

import (
	"fmt"
	"slices"
	"strings"
)

// Built-in tool definitions each group of a tool set offers, for the count of
// the v13 delta's section 7. internal/tools holds the definitions and imports
// this package, so the counts are repeated here and a test in the external
// test package checks them against it.
const (
	builtinReadTools  = 3 // read_file, list_dir, search_files
	builtinWebTools   = 1 // web_fetch; web_search is added with a search provider
	builtinWriteTools = 3 // write_file, edit_file, unstage
	builtinExecTools  = 1 // bash
	// indexTools is mcp_describe and mcp_call, carried with the index of a
	// set that holds a tool of a deferred server.
	indexTools = 2
)

// MCPDeferredServer reports whether the preset defers the server.
func (p Preset) MCPDeferredServer(server string) bool {
	return slices.Contains(p.MCPDeferred, server)
}

// MCPToolsSplit returns the distinct MCP tools the tool set is granted, after
// grants are expanded against the roster's table of allowed tools, split into
// those of a server the preset defers and those that are not, each in the
// bytewise order of server then tool. A grant that does not resolve
// contributes nothing.
func (r *Roster) MCPToolsSplit(p Preset, set []string) (deferred, direct []MCPToolRef) {
	tools := r.mcpToolsOf(set)
	slices.SortFunc(tools, func(a, b MCPToolRef) int {
		if c := strings.Compare(a.Server, b.Server); c != 0 {
			return c
		}
		return strings.Compare(a.Tool, b.Tool)
	})
	tools = slices.Compact(tools)
	for _, t := range tools {
		if p.MCPDeferredServer(t.Server) {
			deferred = append(deferred, t)
		} else {
			direct = append(direct, t)
		}
	}
	return deferred, direct
}

// validatePresetMCPDeferred applies the load rules for mcp_deferred (v13
// delta, section 2): every name is a configured server, at least one tool set
// of the preset is granted a tool of it, and no name appears twice.
func (r *Roster) validatePresetMCPDeferred(name string, p Preset) []error {
	var errs []error
	seen := map[string]bool{}
	for _, server := range p.MCPDeferred {
		if seen[server] {
			errs = append(errs, fmt.Errorf("preset %q: mcp_deferred names server %q twice", name, server))
			continue
		}
		seen[server] = true
		if _, ok := r.MCP.serverOf(server); !ok {
			errs = append(errs, fmt.Errorf("preset %q: mcp_deferred names server %q, which is not in the roster", name, server))
			continue
		}
		held := false
		for _, set := range [][]string{p.Tools, p.ReviewerTools} {
			for _, t := range r.mcpToolsOf(set) {
				if t.Server == server {
					held = true
				}
			}
		}
		if !held {
			errs = append(errs, fmt.Errorf("preset %q: mcp_deferred names server %q, but no tool set of the preset is granted a tool of it", name, server))
		}
	}
	return errs
}

func (c *MCPConfig) serverOf(name string) (MCPServer, bool) {
	if c == nil {
		return MCPServer{}, false
	}
	s, ok := c.Servers[name]
	return s, ok
}

// toolSetUse is one tool set of a preset and the participants it is given to.
type toolSetUse struct {
	label        string
	set          []string
	participants []string
	// holder is true when the set is an author's or an integrator's, which
	// is offered unstage_effect with an effect tool.
	holder bool
}

// toolSetUses lists the tool sets of a preset: tools for the author, or the
// integrator while integrating in a deliberate preset, and reviewer_tools for
// the reviewers, and for the proposers and the integrator while proposing and
// critiquing in a deliberate preset.
func (p Preset) toolSetUses() []toolSetUse {
	if p.Mode == ModeDeliberate {
		ids := p.deliberateEgressView().RequiredReviewers
		if !slices.Contains(ids, p.Integrator) {
			ids = append(slices.Clone(ids), p.Integrator)
		}
		return []toolSetUse{
			{"tools (integration)", p.Tools, []string{p.Integrator}, true},
			{"reviewer_tools (proposal and critique)", p.ReviewerTools, ids, false},
		}
	}
	return []toolSetUse{
		{"tools", p.Tools, []string{p.Author}, true},
		{"reviewer_tools", p.ReviewerTools, p.RequiredReviewers, false},
	}
}

// ToolDefinitionCount is the most tool definitions one request carrying the
// set can hold (v13 delta, section 7): the built-in tools of its groups, as
// offered, web_search only with a search provider, unstage_effect for an
// author's or integrator's set holding an effect tool, each distinct MCP
// tool not of a deferred server, and mcp_describe and mcp_call when the set
// holds a tool of a deferred server.
func (r *Roster) ToolDefinitionCount(p Preset, set []string, holder bool) int {
	n := 0
	if slices.Contains(set, "read") {
		n += builtinReadTools
	}
	if slices.Contains(set, "web") {
		n += builtinWebTools
		if r.Tools != nil && r.Tools.Web != nil && r.Tools.Web.Search != nil {
			n++
		}
	}
	if slices.Contains(set, "write") {
		n += builtinWriteTools
	}
	if slices.Contains(set, "exec") {
		n += builtinExecTools
	}
	deferred, direct := r.MCPToolsSplit(p, set)
	n += len(direct)
	if len(deferred) > 0 {
		n += indexTools
	}
	if holder && slices.ContainsFunc(r.mcpToolsOf(set), func(t MCPToolRef) bool { return t.Class == MCPClassEffect }) {
		n++
	}
	return n
}

// validatePresetToolDefinitions refuses a preset whose tool set would send a
// participant's endpoint more definitions than the endpoint's
// max_tool_definitions (v13 delta, section 7).
func (r *Roster) validatePresetToolDefinitions(name string, p Preset) []error {
	var errs []error
	for _, use := range p.toolSetUses() {
		if len(use.set) == 0 {
			continue
		}
		count := r.ToolDefinitionCount(p, use.set, use.holder)
		for _, id := range use.participants {
			i := slices.IndexFunc(r.Participants, func(q Participant) bool { return q.ID == id })
			if i < 0 || r.Participants[i].Endpoint == "" {
				continue
			}
			j := slices.IndexFunc(r.Endpoints, func(e EndpointProfile) bool { return e.Name == r.Participants[i].Endpoint })
			if j < 0 || r.Endpoints[j].MaxToolDefinitions == nil {
				continue
			}
			if bound := *r.Endpoints[j].MaxToolDefinitions; count > bound {
				errs = append(errs, fmt.Errorf("preset %q: %s for participant %q would carry %d tool definitions, over max_tool_definitions = %d of endpoint %q",
					name, use.label, id, count, bound, r.Endpoints[j].Name))
			}
		}
	}
	return errs
}
