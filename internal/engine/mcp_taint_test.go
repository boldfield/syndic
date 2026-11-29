package engine_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport"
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

func marksOf(t *testing.T, store *journal.Store) journal.MCPMarks {
	t.Helper()
	var m journal.MCPMarks
	if err := store.Tx(func(tx *journal.Tx) error {
		var err error
		m, err = tx.MCPMarksInForce()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return m
}

// restartRefused starts a second engine on h's journal with roster, as a
// restart after the operator edited the configuration, and returns its start
// error. The edited roster is held to the marks the journal holds.
func restartRefused(t *testing.T, h *enginetest.Harness, roster string) error {
	t.Helper()
	path := filepath.Join(t.TempDir(), "roster.toml")
	if err := os.WriteFile(path, []byte(roster), 0o600); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(engine.Options{
		Store: h.Store, Hub: h.Hub, RosterPath: path, Clock: h.Clock,
		EngineVersion: enginetest.EngineVersion, NoStartupProbes: true,
		NewAdapter: func(config.Participant, config.EndpointProfile) (transport.Adapter, string, error) {
			return nil, "", errors.New("no adapter")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })
	return eng.Start()
}

// mcpEditedRoster is a roster of the edited configuration: a server named
// name with a preset granting its tool to a reviewer on an endpoint v5's
// egress rule rejects.
func mcpEditedRoster(t *testing.T, name, server string) string {
	return egressRoster(t) + "\n[mcp." + name + "]\n" + server + "\n[mcp." + name + `.tools]
alpha = "read"

[presets.mcpreview2]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
reviewer_tools = ["mcp:` + name + `"]
`
}

func wantEgressRefusal(t *testing.T, err error) {
	t.Helper()
	var re *engine.RosterError
	if !errors.As(err, &re) || !strings.Contains(err.Error(), "requires file egress") {
		t.Fatalf("start = %v, want the egress refusal", err)
	}
}

// After a call under file_egress = true the mark outlives the setting: an
// engine started later on the same journal, with the setting removed and the
// server under another roster name, holds the destination's mark, so its
// results enter the canary and a preset granting its tool still needs
// eligible endpoints. A conversation with another workspace has the same
// roster and so the same mark.
func TestMCPTaintMarkSurvivesRemovalAndRestart(t *testing.T) {
	c := mcpCallHarness{roster: mcpTaintRoster("file_egress = true"), reply: mcpTaintReply}
	h, _, _, _ := mcpSolo(t, c, `mcp_0_alpha|{"q":"one"}`)
	if m := marksOf(t, h.Store); len(m.Destinations) != 1 || m.Destinations[0] != mcpTaintDestination {
		t.Fatalf("marks after the call: %+v", m)
	}
	const server = "transport = \"stdio\"\ncommand = \"docs-server\"\nargs = [\"--serve\"]\n"
	wantEgressRefusal(t, restartRefused(t, h, mcpEditedRoster(t, "renamed", server)))
	// The same server without the mark would start.
	h2 := enginetest.New(t, mcpEditedRoster(t, "renamed", server), nil, enginetest.NoStart())
	if err := h2.Engine.Start(); err != nil {
		t.Fatalf("without a mark: %v", err)
	}
	// The result of the renamed server enters the canary.
	r := mcpCallHarness{roster: mcpTaintRoster(""), marks: markDestination, reply: mcpTaintReply}
	_, _, _, calls := mcpSolo(t, r, `mcp_0_alpha|{"q":"one"}`, `mcp_0_alpha|{"q":"`+mcpTaintSecret+`"}`)
	if got := strings.Join(codes(calls), ","); got != ",mcp_refused" {
		t.Fatalf("a marked server's result is in the canary: codes %q", got)
	}
}

// A local server with file_egress = true and persistent state, given another
// command and file_egress = false, opens the same directory and is
// file-holding by the directory's mark: a preset granting its tool needs
// eligible endpoints. The key is the one the engine derives; none is injected.
func TestMCPTaintDirectoryMarkSurvivesAnotherCommand(t *testing.T) {
	c := mcpCallHarness{roster: mcpTaintRoster("file_egress = true\nstate = \"persistent\"\ninstance = \"run\""), reply: mcpTaintReply}
	h, _, _, _ := mcpSolo(t, c, `mcp_0_alpha|{"q":"one"}`)
	m := marksOf(t, h.Store)
	if len(m.Directories) != 1 || m.Directories[0].Server != "docs" || m.Directories[0].Directory == "" {
		t.Fatalf("directory marks: %+v", m)
	}
	edited := mcpEditedRoster(t, "docs", "transport = \"stdio\"\ncommand = \"other-server\"\nstate = \"persistent\"\ninstance = \"run\"\nfile_egress = false\n")
	wantEgressRefusal(t, restartRefused(t, h, edited))
}

// An engine stopped after the marks are journaled and before the process
// starts or the call is sent recovers with the marks, and nothing was sent or
// started.
func TestMCPTaintStopAfterMarkRecoversMark(t *testing.T) {
	roster := mcpTaintRoster("state = \"persistent\"")
	h, seam := mcpCallHarness{roster: roster}.start(t)
	if err := h.Engine.MarkMCPWorkspaceStart("docs", "dir-key"); err != nil {
		t.Fatal(err)
	}
	h.Crash()
	m := marksOf(t, h.Store)
	if len(m.Destinations) != 1 || len(m.Directories) != 1 {
		t.Fatalf("marks after the stop: %+v", m)
	}
	if seam.sent() != 0 {
		t.Fatal("a call was sent")
	}
	evs, err := h.Store.EventsSince(0, 10000)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if strings.HasPrefix(e.Kind, "mcp_instance") || e.Kind == "mcp_call_started" {
			t.Fatalf("recorded %s after a mark and no exposure", e.Kind)
		}
	}
	const server = "transport = \"stdio\"\ncommand = \"docs-server\"\nargs = [\"--serve\"]\n"
	wantEgressRefusal(t, restartRefused(t, h, mcpEditedRoster(t, "docs", server)))
}

// The workspace start journals both marks, and only for a server the roster
// holds.
func TestMCPTaintWorkspaceStartMarks(t *testing.T) {
	h, _ := mcpCallHarness{roster: mcpTaintRoster("workspace = \"scratch\"\nstate = \"persistent\"")}.start(t)
	if err := h.Engine.MarkMCPWorkspaceStart("nosuch", "k"); err == nil {
		t.Fatal("a server outside the roster was marked")
	}
	if m := marksOf(t, h.Store); len(m.Destinations)+len(m.Directories) != 0 {
		t.Fatalf("marked before any start: %+v", m)
	}
	if err := h.Engine.MarkMCPWorkspaceStart("docs", "dir-key"); err != nil {
		t.Fatal(err)
	}
	m := marksOf(t, h.Store)
	if len(m.Destinations) != 1 {
		t.Fatalf("destination mark: %+v", m)
	}
	if len(m.Directories) != 1 || m.Directories[0] != (journal.MCPDirectoryMark{Server: "docs", Directory: "dir-key"}) {
		t.Fatalf("directory marks: %+v", m)
	}
}

// Across the daemon's seam (local.Config.BeforeStart through the instances to
// the engine), a process started with a workspace copy and a persistent
// directory has both marks in the journal before the backend starts it, and a
// start without a copy marks nothing.
func TestMCPTaintWorkspaceStartThroughTheLocalSeam(t *testing.T) {
	h, _ := mcpCallHarness{roster: mcpTaintRoster("workspace = \"scratch\"\nstate = \"persistent\"")}.start(t)
	var atStart journal.MCPMarks
	m := local.New(local.Config{
		Backend:  sandbox.NewFake(sandbox.Required(false), sandbox.FakeScript{Runtime: time.Hour}, sandbox.FakeScript{Runtime: time.Hour}),
		Sequence: sandbox.Sequence{KillGrace: 20 * time.Millisecond, CleanupDeadline: 100 * time.Millisecond},
		Journal:  h.Store,
		Launch: func(mcp.InstanceRequest) (local.Launch, error) {
			atStart = marksOf(t, h.Store)
			return local.Launch{Spec: sandbox.Spec{Argv: []string{"srv"}}}, nil
		},
		BeforeStart: func(req mcp.InstanceRequest) error {
			return h.Engine.MarkMCPWorkspaceStart(req.Server, req.StateKey)
		},
	})
	t.Cleanup(func() { _ = m.EndRun() })
	open := func(owner, copyDir string) {
		t.Helper()
		_, err := m.Open(context.Background(), mcp.InstanceRequest{InstanceRecord: mcp.InstanceRecord{
			Server: "docs", Kind: mcp.TurnInstance, Owner: owner, WorkspaceDir: copyDir, StateKey: "dir-key"}})
		if err != nil {
			t.Fatal(err)
		}
	}
	open("p1", "")
	if got := marksOf(t, h.Store); len(got.Destinations)+len(got.Directories) != 0 {
		t.Fatalf("a start without a copy marked %+v", got)
	}
	open("p2", "/copy")
	if len(atStart.Destinations) != 1 || len(atStart.Directories) != 1 {
		t.Fatalf("marks when the process started: %+v", atStart)
	}
}
