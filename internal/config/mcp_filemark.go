package config

import (
	"encoding/json"
	"slices"
	"sync"
)

// MCPMarks is the file-holding marks in force (v9 delta, section 8, "The
// mark"): the destinations and the persistent state directories the journal
// records. The engine reads them at every start, before any preset is
// checked. Marks only ever grow here; clearing is another task's.
type MCPMarks struct {
	mu           sync.Mutex
	destinations map[string]bool
	directories  map[string]map[string]bool // server -> directory keys
}

// NewMCPMarks returns marks holding the destinations and the directories by
// server.
func NewMCPMarks(destinations []string, directories map[string][]string) *MCPMarks {
	m := &MCPMarks{}
	for _, d := range destinations {
		m.AddDestination(d)
	}
	for s, keys := range directories {
		for _, k := range keys {
			m.AddDirectory(s, k)
		}
	}
	return m
}

// AddDestination marks a destination.
func (m *MCPMarks) AddDestination(destination string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.destinations == nil {
		m.destinations = map[string]bool{}
	}
	m.destinations[destination] = true
}

// AddDirectory marks the persistent directory with this key of the server.
func (m *MCPMarks) AddDirectory(server, key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.directories == nil {
		m.directories = map[string]map[string]bool{}
	}
	if m.directories[server] == nil {
		m.directories[server] = map[string]bool{}
	}
	m.directories[server][key] = true
}

// Destination reports whether the destination is marked.
func (m *MCPMarks) Destination(destination string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.destinations[destination]
}

// Directory reports whether the server's directory with this key is marked.
func (m *MCPMarks) Directory(server, key string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.directories[server][key]
}

// anyDirectory reports whether any directory of the server is marked.
func (m *MCPMarks) anyDirectory(server string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.directories[server]) > 0
}

// MCPDestination is what a server is marked by, whatever name the roster
// gives it: a remote server's URL, or a local one's command and arguments.
func MCPDestination(s MCPServer) string {
	if s.Transport == MCPTransportHTTP {
		return s.URL
	}
	b, _ := json.Marshal(append([]string{s.Command}, s.Args...))
	return string(b)
}

// SetMCPMarks sets the marks the roster's file-holding rules read. A roster
// with none is file-holding by configuration alone.
func (r *Roster) SetMCPMarks(m *MCPMarks) { r.mcpMarks = m }

// MCPMarks returns the marks set on the roster, or nil.
func (r *Roster) MCPMarks() *MCPMarks { return r.mcpMarks }

// MCPFileHoldingReason says why a server is file-holding, or "" when it is
// not: "config" (workspace = "scratch" or file_egress = true), "destination"
// (its destination is marked) or "directory" (it holds persistent state and a
// directory of it is marked). A directory it can open may be any of the
// server's, since the key also depends on the workspace of a conversation.
func (r *Roster) MCPFileHoldingReason(server string) string {
	if r.MCP == nil {
		return ""
	}
	s, ok := r.MCP.Servers[server]
	if !ok {
		return ""
	}
	switch {
	case s.Workspace == MCPWorkspaceScratch || s.FileEgress:
		return "config"
	case r.mcpMarks.Destination(MCPDestination(s)):
		return "destination"
	case s.Transport == MCPTransportStdio && s.State == MCPStatePersistent && r.mcpMarks.anyDirectory(server):
		return "directory"
	}
	return ""
}

// MCPFileHolding reports whether the server is file-holding.
func (r *Roster) MCPFileHolding(server string) bool { return r.MCPFileHoldingReason(server) != "" }

func (r *Roster) grantsFileHolding(set []string) bool {
	return slices.ContainsFunc(r.mcpToolsOf(set), func(t MCPToolRef) bool { return r.MCPFileHolding(t.Server) })
}

// EffectivePreset returns the preset with read added to each tool set that
// grants a tool of a file-holding server: such a grant is treated as granting
// read for every rule that turns on it.
func (r *Roster) EffectivePreset(p Preset) Preset {
	if r.MCP == nil {
		return p
	}
	if r.grantsFileHolding(p.Tools) && !slices.Contains(p.Tools, "read") {
		p.Tools = append(slices.Clone(p.Tools), "read")
	}
	if r.grantsFileHolding(p.ReviewerTools) && !slices.Contains(p.ReviewerTools, "read") {
		p.ReviewerTools = append(slices.Clone(p.ReviewerTools), "read")
	}
	return p
}

// GrantsFileTools is Preset.GrantsFileTools with a grant of a file-holding
// server's tool counting as read. A turn under such a preset is file-tainted.
func (r *Roster) GrantsFileTools(p Preset) bool { return r.EffectivePreset(p).GrantsFileTools() }

// FileRoutes is FileRoutes for the effective preset.
func (r *Roster) FileRoutes(p Preset, tainted bool) []FileRoute {
	return FileRoutes(r.EffectivePreset(p), tainted)
}
