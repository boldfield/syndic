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
	c.scripts = mcpAuthorCalls([]fake.Step{allowReply()}, `mcp_0_alpha|{"q":"one"}`)
	h, _ = c.start(t)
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
// the result's bytes. The server is file-holding by the mark alone, or not
// at all.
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

// A turn under a preset granting the tool of a server with file_egress = true
// is file-tainted.
func TestMCPTaintFileEgressGrantTaintsTheTurn(t *testing.T) {
	c := mcpCallHarness{roster: mcpTaintRoster("file_egress = true"), reply: mcpTaintReply}
	h, _, turn, _ := mcpSolo(t, c, `mcp_0_alpha|{"q":"one"}`)
	if !tainted(t, h, turn) {
		t.Fatal("a turn under a preset granting a file-holding server's tool is not tainted")
	}
}

// A lookup server's turn is not tainted by the grant.
func TestMCPTaintLookupGrantDoesNotTaint(t *testing.T) {
	h, _, turn, _ := mcpSolo(t, mcpCallHarness{roster: mcpTaintRoster("")}, `mcp_0_alpha|{"q":"one"}`)
	if tainted(t, h, turn) {
		t.Fatal("a lookup server's grant tainted the turn")
	}
}

// After a call under file_egress = true the mark outlives the setting: a
// later engine, with the setting removed, holds the destination's mark and its
// results enter the canary. (Renaming is covered by the destination's key, in
// package config.)
func TestMCPTaintMarkSurvivesRemovalAndRestart(t *testing.T) {
	c := mcpCallHarness{roster: mcpTaintRoster("file_egress = true"), reply: mcpTaintReply}
	h, _, _, _ := mcpSolo(t, c, `mcp_0_alpha|{"q":"one"}`)
	var marks journal.MCPMarks
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		marks, err = tx.MCPMarksInForce()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(marks.Destinations) != 1 || marks.Destinations[0] != mcpTaintDestination {
		t.Fatalf("marks after the call: %+v", marks)
	}
	replay := func(tx *journal.Tx) error {
		for _, d := range marks.Destinations {
			if err := tx.RecordMCPFileHolding(d); err != nil {
				return err
			}
		}
		return nil
	}
	c2 := mcpCallHarness{roster: mcpTaintRoster(""), marks: replay, reply: mcpTaintReply}
	_, _, _, calls := mcpSolo(t, c2, `mcp_0_alpha|{"q":"one"}`, `mcp_0_alpha|{"q":"`+mcpTaintSecret+`"}`)
	if got := strings.Join(codes(calls), ","); got != ",mcp_refused" {
		t.Fatalf("the renamed server's result is in the canary: codes %q", got)
	}
}

// The workspace start journals both marks before the process starts, and
// without a workspace copy only the directory's; a later server on that
// directory without the workspace is file-holding by the directory's mark.
func TestMCPTaintWorkspaceStartMarks(t *testing.T) {
	roster := mcpTaintRoster("workspace = \"scratch\"\nstate = \"persistent\"")
	h, _ := mcpCallHarness{roster: roster}.start(t)
	read := func() journal.MCPMarks {
		var m journal.MCPMarks
		if err := h.Store.Tx(func(tx *journal.Tx) error {
			var err error
			m, err = tx.MCPMarksInForce()
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return m
	}
	if err := h.Engine.MarkMCPWorkspaceStart("nosuch", "k", true); err == nil {
		t.Fatal("a server outside the roster was marked")
	}
	if m := read(); len(m.Destinations)+len(m.Directories) != 0 {
		t.Fatalf("marked before any start: %+v", m)
	}
	if err := h.Engine.MarkMCPWorkspaceStart("docs", "dir-key", false); err != nil {
		t.Fatal(err)
	}
	if m := read(); len(m.Destinations) != 0 || len(m.Directories) != 1 {
		t.Fatalf("a directory-only start: %+v", m)
	}
	if err := h.Engine.MarkMCPWorkspaceStart("docs", "dir-key", true); err != nil {
		t.Fatal(err)
	}
	m := read()
	if len(m.Destinations) != 1 {
		t.Fatalf("destination mark: %+v", m)
	}
	if len(m.Directories) != 1 || m.Directories[0] != (journal.MCPDirectoryMark{Server: "docs", Directory: "dir-key"}) {
		t.Fatalf("directory marks: %+v", m)
	}
}

// An engine stopped after the marks are journaled and before anything is
// sent recovers with the marks and nothing sent.
func TestMCPTaintStopAfterMarkRecoversMark(t *testing.T) {
	roster := mcpTaintRoster("state = \"persistent\"")
	h, _ := mcpCallHarness{roster: roster}.start(t)
	if err := h.Engine.MarkMCPWorkspaceStart("docs", "dir-key", true); err != nil {
		t.Fatal(err)
	}
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	var m journal.MCPMarks
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		m, err = tx.MCPMarksInForce()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(m.Destinations) != 1 || len(m.Directories) != 1 {
		t.Fatalf("marks after the stop: %+v", m)
	}
}
