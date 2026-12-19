package engine

import (
	"slices"
	"strings"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// unsandboxedSoloRefusal is the pair of tests of state a submit makes last,
// immediately before its turn is created (v26 delta, section 4, "Where the two
// refusals stand among a submit's tests"): a solo preset that holds exec, and
// a solo preset that grants a local server with a turn instance, are refused
// when the turn would be recorded none. state is the state the turn is
// recorded with, so neither is made for a turn recorded required, the table's
// last row included. A preset's reviewer_tools are not read: a solo preset has
// no reviewer. e.mu is held.
func (e *Engine) unsandboxedSoloRefusal(eff config.Effective, state string) *wire.Error {
	if state != journal.TurnSandboxNone || eff.Preset.Mode != "solo" {
		return nil
	}
	if slices.Contains(eff.Preset.Tools, "exec") {
		refused := refusal(wire.ErrorCodeSoloExecUnsandboxed)
		refused.Preset = strPtr(eff.PresetName)
		return refused
	}
	if e.execSettings().Sandbox != config.ExecSandboxRequired {
		return nil
	}
	if server := e.firstTurnInstanceServer(eff.Preset.Tools); server != "" {
		refused := refusal(wire.ErrorCodeSoloLocalServerUnsandboxed)
		refused.Preset = strPtr(eff.PresetName)
		refused.Server = strPtr(server)
		return refused
	}
	return nil
}

// firstTurnInstanceServer is the first, in the bytewise order of server
// names, of the local servers with a turn instance that tools grant by
// mcp:<server> or mcp:<server>/<tool>; empty when there is none. It reads the
// grants as configured, not what is offered or pinned.
func (e *Engine) firstTurnInstanceServer(tools []string) string {
	if e.roster == nil || e.roster.MCP == nil {
		return ""
	}
	first := ""
	for _, entry := range tools {
		if !config.IsMCPGrant(entry) {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimPrefix(entry, config.MCPGrantPrefix), "/")
		srv, ok := e.roster.MCP.Servers[name]
		if !ok || srv.Transport != config.MCPTransportStdio {
			continue
		}
		if srv.Instance != "" && srv.Instance != config.MCPInstanceTurn {
			continue
		}
		if first == "" || name < first {
			first = name
		}
	}
	return first
}
