package engine

import (
	"fmt"
	"slices"
	"strings"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/tools"
)

// Reason for a granted tool that is not offered, beyond those the offer rules
// already name (v5 addendum 1, section 2, "The reasons").
const (
	// toolOffNoWorkspace is the reason a file tool or bash is withheld from a
	// turn whose conversation has no workspace.
	toolOffNoWorkspace = "no_workspace"
	// toolOffNamesUnrecorded is the reason an MCP tool is withheld from a turn
	// whose provider names could not be recorded, so that it offers no MCP tool.
	toolOffNamesUnrecorded = "names_unrecorded"
)

// withheldTool is a granted tool the author is not offered, and why.
type withheldTool struct {
	Tool   string
	Reason string
}

// authorToolOffers is what a turn's author is granted and, of that, what is
// offered and what is withheld.
type authorToolOffers struct {
	// Granted is every tool granted to the author, each once: the built-in
	// tools in the definitions' order, then the MCP tools as <server>/<tool>.
	Granted []string
	// Offered is each granted tool that is offered, in Granted's order.
	Offered []string
	// Withheld is each granted tool that is not offered, in Granted's order,
	// with its reason: a code, with nothing from the first colon on.
	Withheld []withheldTool
}

// reasonCode is a reason as it is kept in an account: the code alone, cut at
// the first colon. The text after it stays with the reason where it is made,
// for the participants reply.
func reasonCode(reason string) string {
	code, _, _ := strings.Cut(reason, ":")
	return code
}

// authorToolOffers returns the tools the turn's author is granted and, for each
// that is not offered, its reason, as if calls remained: the tool limit and the
// integration repair of v8 change nothing here. A granted tool that is not
// offered and for which the engine holds no reason is an error naming it.
//
// The authority for a built-in tool is roleToolDefs, whose tests the reasons
// below follow in order; for an MCP tool it is mcpEntries, which the offer
// takes the names of the author's requests from. e.mu is held.
func (e *Engine) authorToolOffers(t *openTurn) (authorToolOffers, error) {
	var out authorToolOffers
	granted, err := e.authorGrantedTools(t)
	if err != nil {
		return out, err
	}
	out.Granted = granted
	groups := t.eff.Preset.Tools
	entries := e.mcpEntries(t, groups, t.author)
	for _, name := range granted {
		reason, err := e.authorToolReason(t, name, entries)
		if err != nil {
			return authorToolOffers{}, err
		}
		if reason == "" {
			out.Offered = append(out.Offered, name)
			continue
		}
		out.Withheld = append(out.Withheld, withheldTool{Tool: name, Reason: reasonCode(reason)})
	}
	return out, nil
}

// authorGrantedTools is the granted set of the turn's author: the tools of the
// built-in groups in the effective preset's tools and the MCP tools its
// entries resolve to. In a deliberate preset the author is the integrator and
// only tools counts. unstage_effect is never in it.
func (e *Engine) authorGrantedTools(t *openTurn) ([]string, error) {
	return e.grantedToolsOf(t.eff.Preset.Tools)
}

// grantedToolsOf is the granted set the preset's tools entries give.
func (e *Engine) grantedToolsOf(groups []string) ([]string, error) {
	var builtin []string
	for _, g := range groups {
		if config.IsMCPGrant(g) {
			continue
		}
		defs, err := tools.ForGroups([]string{g}, true)
		if err != nil {
			return nil, err
		}
		for _, d := range defs {
			if !slices.Contains(builtin, d.Function.Name) {
				builtin = append(builtin, d.Function.Name)
			}
		}
	}
	// Definitions' order, whatever the order of the groups.
	var out []string
	for _, d := range tools.All() {
		if slices.Contains(builtin, d.Function.Name) {
			out = append(out, d.Function.Name)
		}
	}
	if e.roster != nil {
		for _, r := range mcpGrantsOf(e.roster, [][]string{groups}) {
			out = append(out, r.Server+"/"+r.Tool)
		}
	}
	return out, nil
}

// authorToolReason is why the granted tool is not offered to the turn's
// author, or empty when it is, in the order of section 2 for its kind.
// entries are the author's offered MCP tools. It returns an error for an MCP
// tool that is not offered and has no reason.
func (e *Engine) authorToolReason(t *openTurn, name string, entries []mcp.Entry) (string, error) {
	caller := t.author
	if server, tool, ok := strings.Cut(name, "/"); ok {
		return e.mcpToolReason(t, server, tool, entries)
	}
	_, group, _ := tools.Lookup(name)
	switch group {
	case tools.GroupRead, tools.GroupWrite:
		if t.workspace == "" {
			return toolOffNoWorkspace, nil
		}
	case tools.GroupWeb:
		if r := e.webOffReason(e.participantConfig(caller).Endpoint); r != "" {
			return r, nil
		}
		if name == tools.NameWebSearch {
			return e.searchOffReason(), nil
		}
	case tools.GroupExec:
		if t.workspace == "" {
			return toolOffNoWorkspace, nil
		}
		return e.execOffReason(t, caller), nil
	}
	return "", nil
}

// mcpToolReason is why the MCP tool is not offered, or empty when the author's
// requests carry it: the reason the turn's listing recorded, which begins with
// the closed local gate, then names_unrecorded.
func (e *Engine) mcpToolReason(t *openTurn, server, tool string, entries []mcp.Entry) (string, error) {
	if slices.ContainsFunc(entries, func(en mcp.Entry) bool { return en.Server == server && en.Tool == tool }) {
		return "", nil
	}
	if t.mcp != nil {
		for _, o := range t.mcp.off {
			if o.Server == server && o.Tool == tool {
				return o.Reason, nil
			}
		}
		if _, ok := t.mcp.offered[mcp.Tool{Server: server, Tool: tool}]; ok && t.mcp.namesUnrecorded[t.author] {
			return toolOffNamesUnrecorded, nil
		}
	}
	return "", fmt.Errorf("granted tool %s/%s is not offered and has no reason", server, tool)
}
