package engine_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// Tests of the file-holding marks and what follows from them (v9 delta,
// section 8, "File-holding servers", "The mark" and "It follows that").

const mcpTaintSecret = "result-bytes-of-a-file-holding-server"

var mcpTaintDestination = config.MCPDestination(config.MCPServer{Transport: "stdio", Command: "docs-server", Args: []string{"--serve"}})

// mcpTaintRoster is the docs server as a local one, with the given settings
// and the presets of mcpCallRoster.
func mcpTaintRoster(settings string) string {
	return `
[mcp.docs]
transport = "stdio"
command = "docs-server"
args = ["--serve"]
` + settings + `
[mcp.docs.tools]
alpha = "read"
` + mcpCallRoster[strings.Index(mcpCallRoster, "[presets.mcpsolo]"):]
}

func mcpTaintReply(context.Context, engine.MCPCallRequest) mcp.CallReply {
	return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: mcpTaintSecret, RawText: [][]byte{[]byte(mcpTaintSecret)}}}
}

func markDestination(tx *journal.Tx) error { return tx.RecordMCPFileHolding(mcpTaintDestination) }

// A call to a server that lets file content into arguments has its marks in
// the journal when the call is sent: the destination's, and the directory's
// when the instance holds one. A server that does not mark nothing.
func TestMCPTaintMarksPrecedeTheFirstCall(t *testing.T) {
	var atSend journal.MCPMarks
	var h *enginetest.Harness
	c := mcpCallHarness{
		roster:   mcpTaintRoster("file_egress = true\nstate = \"persistent\""),
		stateKey: func(engine.MCPCallRequest) string { return "dir-key" },
	}
	c.reply = func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		_ = h.Store.Tx(func(tx *journal.Tx) error {
			var err error
			atSend, err = tx.MCPMarksInForce()
			return err
		})
		return mcpTaintReply(ctx, req)
	}
	c.opts = nil
	var seam *mcpSeam
	c.scripts = mcpAuthorCalls([]fake.Step{allowReply()}, `mcp_0_alpha|{"q":"one"}`)
	h, seam = c.start(t)
	_ = seam
	turn := mcpSubmit(t, h, "s1")
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
	if len(atSend.Destinations) != 1 || atSend.Destinations[0] != mcpTaintDestination {
		t.Fatalf("destination marks at send: %+v", atSend)
	}
	if len(atSend.Directories) != 1 || atSend.Directories[0] != (journal.MCPDirectoryMark{Server: "docs", Directory: "dir-key"}) {
		t.Fatalf("directory marks at send: %+v", atSend)
	}
}

func TestMCPTaintLookupServerMarksNothing(t *testing.T) {
	c := mcpCallHarness{roster: mcpTaintRoster(""), stateKey: func(engine.MCPCallRequest) string { return "dir-key" }}
	h, _, _, _ := mcpSolo(t, c, `mcp_0_alpha|{"q":"one"}`)
	var marks journal.MCPMarks
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		marks, err = tx.MCPMarksInForce()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(marks.Destinations)+len(marks.Directories) != 0 {
		t.Fatalf("a lookup marked %+v", marks)
	}
}

// A result of a file-holding server enters the canary: a later call to a
// server with the checks on, in the same step, is refused when it carries
// the result's bytes. Here the server is file-holding by the mark alone.
func TestMCPTaintResultEntersTheCanary(t *testing.T) {
	run := func(marks func(tx *journal.Tx) error) []string {
		c := mcpCallHarness{roster: mcpTaintRoster(""), marks: marks, reply: mcpTaintReply}
		_, _, _, calls := mcpSolo(t, c, `mcp_0_alpha|{"q":"one"}`, `mcp_0_alpha|{"q":"`+mcpTaintSecret+`"}`)
		return codes(calls)
	}
	if got := run(nil); strings.Join(got, ",") != "," {
		t.Fatalf("a lookup's result is not in the canary: codes %q", got)
	}
	if got := run(markDestination); strings.Join(got, ",") != ",mcp_refused" {
		t.Fatalf("a marked server's result is in the canary: codes %q", got)
	}
}

// A marked server is file-holding at engine start whatever its configuration,
// so a preset granting its tool is held to v5's egress rule before any turn.
func TestMCPTaintMarkIsReadBeforePresetsAreChecked(t *testing.T) {
	roster := egressRoster(t) + `
[mcp.docs]
transport = "stdio"
command = "docs-server"
args = ["--serve"]
[mcp.docs.tools]
alpha = "read"

[presets.mcpreview2]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
reviewer_tools = ["mcp:docs"]
`
	start := func(mark bool) error {
		h := enginetest.New(t, roster, nil, enginetest.NoStart())
		if mark {
			if err := h.Store.Tx(markDestination); err != nil {
				t.Fatal(err)
			}
		}
		return h.Engine.Start()
	}
	if err := start(false); err != nil {
		t.Fatalf("unmarked: %v", err)
	}
	err := start(true)
	var re *engine.RosterError
	if !errors.As(err, &re) || !strings.Contains(err.Error(), `participant "reviewer"`) || !strings.Contains(err.Error(), "requires file egress") {
		t.Fatalf("marked: %v", err)
	}
}
