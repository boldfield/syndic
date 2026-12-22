package engine

import (
	"fmt"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/manifest"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/wire"
)

// mcpServerStatuses is the participants reply's list of MCP servers, sorted by
// name, with everything v9 delta section 8 ("Destinations") and section 10
// name. e.mu is held.
func (e *Engine) mcpServerStatuses() []wire.MCPServerStatus {
	names := mcpServerNames(e.roster)
	if len(names) == 0 {
		return nil
	}
	exposed := map[string][]string{}
	for _, p := range e.roster.Participants {
		for _, server := range e.mcpFileEgressFor(p.ID) {
			exposed[server] = append(exposed[server], p.ID)
		}
	}
	// A local server runs unconfined under a roster with sandbox = "none"
	// whether or not any preset grants exec (v9 delta, section 5; v26
	// delta, section 7, "Participants reply"): the local backend is chosen
	// by the roster's setting alone, so the line follows that setting and
	// not the exec group's state, which is unset when no preset grants exec.
	unconfined := e.roster.ExecSettings().Sandbox == config.ExecSandboxNone
	out := make([]wire.MCPServerStatus, 0, len(names))
	for _, name := range names {
		cfg := e.roster.MCP.Servers[name]
		why := e.roster.MCPFileHoldingReason(name)
		st := wire.MCPServerStatus{
			Name:           name,
			Transport:      cfg.Transport,
			Classes:        cfg.Tools,
			FileEgress:     cfg.FileEgress,
			FileHolding:    why != "",
			FileHoldingWhy: why,
			Exposed:        exposed[name],
		}
		if l, ok := e.mcpListings[name]; ok {
			st.ServerIdentity = l.identity
			st.Pins = l.pins
		}
		if cfg.Transport == config.MCPTransportHTTP {
			st.URL = cfg.URL
			st.AddressAllow = cfg.AddressAllow
			st.AuthOrigins = cfg.AuthOrigins
			out = append(out, st)
			continue
		}
		st.Command, st.Args = cfg.Command, cfg.Args
		st.Instance, st.State, st.Workspace, st.NetworkAllow = cfg.Instance, cfg.State, cfg.Workspace, cfg.NetworkAllow
		if cfg.Workspace == config.MCPWorkspaceScratch {
			st.WorkspaceLine = fmt.Sprintf("mcp server %q is given the workspace: it reads workspace content directly, whatever file_egress says", name)
			if len(cfg.NetworkAllow) > 0 {
				st.NetworkLine = fmt.Sprintf("mcp server %q can send workspace content to: %v", name, cfg.NetworkAllow)
			}
		}
		if cfg.Instance == config.MCPInstanceRun {
			st.SharedLine = fmt.Sprintf("mcp server %q is shared by every participant: one participant's calls can change what another's return", name)
			if cfg.State == config.MCPStatePersistent {
				st.SharedLine += "; its state directory is shared across workspaces"
			}
		}
		if unconfined {
			st.UnconfinedLine = mcp.UnconfinedLine(name, manifest.SandboxNoneNotice)
		}
		out = append(out, st)
	}
	return out
}
