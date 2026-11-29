package config

import "testing"

// filemarkRoster has an author on a remote endpoint and a reviewer on a local
// one, and three servers: a plain remote one, a workspace one and a local one
// with persistent state.
func filemarkRoster() *Roster {
	return &Roster{
		Participants: []Participant{
			{ID: "author", Route: "api", Endpoint: "remote"},
			{ID: "reviewer", Route: "api", Endpoint: "local"},
		},
		Endpoints: []EndpointProfile{
			{Name: "remote", DeclaredExecution: "remote"},
			{Name: "local", DeclaredExecution: "local"},
		},
		MCP: &MCPConfig{Servers: map[string]MCPServer{
			"docs":  {Transport: MCPTransportHTTP, URL: "https://mcp.example.com/mcp", Tools: map[string]string{"a": "read"}},
			"files": {Transport: MCPTransportStdio, Command: "srv", Workspace: MCPWorkspaceScratch, Tools: map[string]string{"a": "read"}},
			"mem":   {Transport: MCPTransportStdio, Command: "mem", Args: []string{"-x"}, State: MCPStatePersistent, Tools: map[string]string{"a": "read"}},
		}},
	}
}

func mcpPreset(grant string) Preset {
	return Preset{Mode: "review", Author: "author", RequiredReviewers: []string{"reviewer"}, Tools: []string{grant}}
}

func TestMCPFileHoldingByConfiguration(t *testing.T) {
	r := filemarkRoster()
	if r.MCPFileHolding("docs") || r.MCPFileHoldingReason("mem") != "" {
		t.Fatal("a plain server is not file-holding")
	}
	if got := r.MCPFileHoldingReason("files"); got != "config" {
		t.Fatalf("workspace server: %q", got)
	}
	s := r.MCP.Servers["docs"]
	s.FileEgress = true
	r.MCP.Servers["docs"] = s
	if got := r.MCPFileHoldingReason("docs"); got != "config" {
		t.Fatalf("file_egress server: %q", got)
	}
}

func TestMCPGrantOfFileHoldingServerIsRead(t *testing.T) {
	r := filemarkRoster()
	if r.GrantsFileTools(mcpPreset("mcp:docs")) || len(r.FileEgressViolations(mcpPreset("mcp:docs"), false)) != 0 {
		t.Fatal("a lookup server's grant is not read")
	}
	p := mcpPreset("mcp:files")
	if !r.GrantsFileTools(p) || p.GrantsFileTools() {
		t.Fatal("the grant counts as read in the roster's view only")
	}
	bad := r.FileEgressViolations(p, false)
	if len(bad) != 1 || bad[0].Participant != "author" || bad[0].Route != EgressRouteRead {
		t.Fatalf("violations %+v", bad)
	}
	// A reviewer grant reaches the author by the verdict route.
	rp := Preset{Mode: "review", Author: "author", RequiredReviewers: []string{"reviewer"}, ReviewerTools: []string{"mcp:files/a"}}
	if bad := r.FileEgressViolations(rp, false); len(bad) != 1 || bad[0].Participant != "author" || bad[0].Route != EgressRouteVerdict {
		t.Fatalf("violations %+v", bad)
	}
}

func TestMCPMarksSurviveConfigurationChange(t *testing.T) {
	r := filemarkRoster()
	files := r.MCP.Servers["files"]
	r.SetMCPMarks(NewMCPMarks([]string{MCPDestination(files)}, nil))
	// The workspace grant is taken away and the server renamed: the
	// destination is still marked.
	files.Workspace = MCPWorkspaceNone
	r.MCP.Servers = map[string]MCPServer{"renamed": files}
	if got := r.MCPFileHoldingReason("renamed"); got != "destination" {
		t.Fatalf("reason %q", got)
	}
	if len(r.FileEgressViolations(mcpPreset("mcp:renamed"), false)) != 1 {
		t.Fatal("a preset granting it still needs an eligible endpoint")
	}
	// Another command is another destination.
	files.Command = "other"
	r.MCP.Servers["renamed"] = files
	if r.MCPFileHolding("renamed") {
		t.Fatal("another command is not marked")
	}
}

func TestMCPDirectoryMarkFollowsThePersistentDirectory(t *testing.T) {
	r := filemarkRoster()
	r.SetMCPMarks(NewMCPMarks(nil, map[string][]string{"mem": {"k1"}}))
	if got := r.MCPFileHoldingReason("mem"); got != "directory" {
		t.Fatalf("reason %q", got)
	}
	// Another command and file_egress = false: the same directory is opened.
	mem := r.MCP.Servers["mem"]
	mem.Command, mem.FileEgress = "different", false
	r.MCP.Servers["mem"] = mem
	if !r.MCPFileHolding("mem") || len(r.FileEgressViolations(mcpPreset("mcp:mem"), false)) != 1 {
		t.Fatal("the directory's mark holds")
	}
	// With fresh state it opens no marked directory.
	mem.State = MCPStateFresh
	r.MCP.Servers["mem"] = mem
	if r.MCPFileHolding("mem") {
		t.Fatal("fresh state opens no marked directory")
	}
}

func TestMCPFileHoldingWebWithFile(t *testing.T) {
	r := filemarkRoster()
	off := false
	p := Preset{Mode: "solo", Author: "author", Tools: []string{"web", "mcp:files"}, AllowWebWithRead: &off}
	if got := r.WebWithFileViolation(p, false); len(got) != 1 {
		t.Fatalf("web with a file-holding tool: %v", got)
	}
}
