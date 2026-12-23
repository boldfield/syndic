package engine_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// mcpUnchangedRoster is a preset with MCP tools whose roster names no
// mcp_deferred.
const mcpUnchangedRoster = `
[mcp]
max_argument_bytes = 64
max_calls = 4

[mcp.docs]
transport = "http"
url = "https://mcp.example.com/mcp"
timeout_s = 1
[mcp.docs.tools]
alpha = "read"
fanout = "read"
loose = "read"

[presets.mcpkeep]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:docs"]

[tools]
max_result_bytes = 1000
`

var randomDelimiter = regexp.MustCompile(`[0-9a-f]{32}`)

// A roster with no mcp_deferred builds the bytes of the requests of a preset
// with MCP tools that it built before deferral existed: the first request and
// the continuation after a tool step, messages and definitions, are compared
// with a golden recorded from the builder as it was.
func TestMCPUnchangedRequestBytes(t *testing.T) {
	c := mcpCallHarness{
		roster:  mcpUnchangedRoster,
		referee: []fake.Step{allowReply()},
	}
	c.scripts = mcpAuthorCalls(c.referee, "mcp_0_alpha|{\"q\":\"x\"}")
	h, _ := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpkeep", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn := reply.TurnID
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
	reqs := requestsOf(h, "author")
	if len(reqs) != 3 {
		t.Fatalf("%d author requests, want the step, the referee and the continuation", len(reqs))
	}
	var out strings.Builder
	for _, i := range []int{0, 2} {
		body, err := json.MarshalIndent(map[string]any{"messages": reqs[i].Messages, "tools": reqs[i].Tools}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		out.WriteString(randomDelimiter.ReplaceAllString(string(body), "<delimiter>"))
		out.WriteString("\n")
	}
	path := filepath.Join("testdata", "mcp_unchanged_requests.golden")
	if os.Getenv("SYNDIC_UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, []byte(out.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != out.String() {
		t.Fatalf("requests differ from the golden:\n%s", out.String())
	}
}
