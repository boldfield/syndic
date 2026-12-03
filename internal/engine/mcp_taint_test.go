package engine_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	return mcpTaintRosterAs("docs", "docs-server", settings)
}

// mcpTaintRosterAs is mcpTaintRoster with the server named name and run by
// command, and the presets granting its tool.
func mcpTaintRosterAs(name, command, settings string) string {
	presets := mcpCallRoster[strings.Index(mcpCallRoster, "[presets.mcpsolo]"):]
	// The engine's own error texts are over a limit of 100 and would be replaced.
	presets = strings.Replace(presets, "max_result_bytes = 100\n", "max_result_bytes = 1000\n", 1)
	return `
[mcp.` + name + `]
transport = "stdio"
command = "` + command + `"
args = ["--serve"]
` + settings + `
[mcp.` + name + `.tools]
alpha = "read"
` + strings.ReplaceAll(presets, "mcp:docs", "mcp:"+name)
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

// mcpCanaryTurn runs, on c's engine, a solo turn in a workspace of its own
// whose author calls alpha and then alpha again with the first result's
// bytes, and returns the second call's code and whether the turn is tainted.
func mcpCanaryTurn(t *testing.T, c mcpCallHarness, id string) (string, bool) {
	t.Helper()
	c.reply = mcpTaintReply
	c.scripts = mcpAuthorCalls([]fake.Step{allowReply(), allowReply()}, `mcp_0_alpha|{"q":"one"}`, `mcp_0_alpha|{"q":"`+mcpTaintSecret+`"}`)
	h, _ := c.start(t)
	reply, err := h.Engine.Submit(toolReq(id, "mcpsolo", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	got := codes(toolCalls(t, h, reply.TurnID))
	if len(got) != 2 || got[0] != "" {
		t.Fatalf("codes %q", got)
	}
	return got[1], tainted(t, h, reply.TurnID)
}

// A result of a server with file_egress = true enters the canary: a later
// call in the same step to a server with the checks on is refused when it
// carries the result's bytes. A preset granting the tool is treated as
// granting read, so the turn is tainted.
func TestMCPTaintFileEgressResultEntersTheCanary(t *testing.T) {
	roster := `
[mcp.docs]
transport = "stdio"
command = "docs-server"
file_egress = true
[mcp.docs.tools]
alpha = "read"

[mcp.look]
transport = "stdio"
command = "look-server"
[mcp.look.tools]
alpha = "read"

[presets.mcpsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:docs", "mcp:look"]
`
	c := mcpCallHarness{roster: roster, pin: []string{"docs", "look"}, reply: mcpTaintReply}
	h, seam, turn, calls := mcpSolo(t, c, `mcp_0_alpha|{"q":"one"}`, `mcp_1_alpha|{"q":"`+mcpTaintSecret+`"}`)
	wantCodes(t, calls, "", "mcp_refused")
	if seam.sent() != 1 || seam.calls[0].Server != "docs" {
		t.Fatalf("sent %+v", seam.calls)
	}
	if !tainted(t, h, turn) {
		t.Fatal("a turn under a preset granting a file_egress server's tool is not tainted")
	}
}

// mcpWorkspaceStart opens a turn instance of the docs server for the author
// across the daemon's seam: local.New, with BeforeStart bound to the engine
// as cmd/syndicd binds it, and the persistent directory acquired for the
// instance. With copyDir the instance has a workspace copy. stop, when set,
// runs after the marks and before the start is journaled, as an engine
// stopping there; its error starts nothing. It returns the marks in force when
// the backend launched the process (nil when it launched none), the
// directory's key and Open's error.
func mcpWorkspaceStart(t *testing.T, h *enginetest.Harness, copyDir bool, stop func() error) (*journal.MCPMarks, string, error) {
	t.Helper()
	sum := sha256.Sum256([]byte(t.TempDir()))
	dirs := &mcp.StateDirs{Root: t.TempDir()}
	state, err := dirs.Acquire(mcp.StateRequest{Server: "docs", Kind: mcp.TurnInstance, State: mcp.StatePersistent,
		Participant: "author", WorkspaceHash: hex.EncodeToString(sum[:])})
	if err != nil {
		t.Fatal(err)
	}
	var launched *journal.MCPMarks
	m := local.New(local.Config{
		Backend:  sandbox.NewFake(sandbox.Required(false), sandbox.FakeScript{Runtime: time.Hour}),
		Sequence: sandbox.Sequence{KillGrace: 20 * time.Millisecond, CleanupDeadline: 100 * time.Millisecond},
		Journal:  h.Store,
		Launch: func(mcp.InstanceRequest) (local.Launch, error) {
			marks := marksOf(t, h.Store)
			launched = &marks
			return local.Launch{Spec: sandbox.Spec{Argv: []string{"srv"}}}, nil
		},
		BeforeStart: func(req mcp.InstanceRequest) error {
			if err := h.Engine.MarkMCPWorkspaceStart(req.Server, req.StateKey); err != nil {
				return err
			}
			if stop != nil {
				return stop()
			}
			return nil
		},
	})
	t.Cleanup(func() {
		_ = m.EndRun()
		_ = state.Release()
	})
	rec := state.For(mcp.InstanceRecord{Server: "docs", Kind: mcp.TurnInstance, Owner: "author"})
	if copyDir {
		rec.WorkspaceDir = t.TempDir()
	}
	_, err = m.Open(context.Background(), mcp.InstanceRequest{InstanceRecord: rec})
	return launched, state.Key, err
}

// After a call under file_egress = true, or a start under workspace =
// "scratch", the mark outlives the setting: an engine restarted on the same
// journal, with the setting removed and the server under another roster name,
// in a conversation with another workspace, holds the destination's mark. The
// renamed server's result enters the canary, the turn is tainted, and a
// preset granting its tool still needs eligible endpoints.
func TestMCPTaintMarkSurvivesRemovalAndRestart(t *testing.T) {
	for _, tc := range []struct {
		name   string
		expose func(t *testing.T) *enginetest.Harness
	}{
		{"file_egress", func(t *testing.T) *enginetest.Harness {
			h, _, _, _ := mcpSolo(t, mcpCallHarness{roster: mcpTaintRoster("file_egress = true"), reply: mcpTaintReply}, `mcp_0_alpha|{"q":"one"}`)
			return h
		}},
		{"workspace", func(t *testing.T) *enginetest.Harness {
			h, _ := mcpCallHarness{roster: mcpTaintRoster(`workspace = "scratch"`)}.start(t)
			if _, _, err := mcpWorkspaceStart(t, h, true, nil); err != nil {
				t.Fatal(err)
			}
			return h
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := tc.expose(t)
			if m := marksOf(t, first.Store); len(m.Destinations) != 1 || m.Destinations[0] != mcpTaintDestination {
				t.Fatalf("marks after the exposure: %+v", m)
			}
			restarted := mcpCallHarness{roster: mcpTaintRosterAs("renamed", "docs-server", ""), pin: []string{"renamed"}, prev: first}
			code, taint := mcpCanaryTurn(t, restarted, "s2")
			if code != "mcp_refused" {
				t.Fatalf("the renamed server's result is not in the canary: code %q", code)
			}
			if !taint {
				t.Fatal("a turn under a preset granting the renamed server's tool is not tainted")
			}
			const server = "transport = \"stdio\"\ncommand = \"docs-server\"\nargs = [\"--serve\"]\n"
			wantEgressRefusal(t, restartRefused(t, first, mcpEditedRoster(t, "renamed", server)))
		})
	}
	// Without a mark, the same results are lookups and the same preset loads.
	code, taint := mcpCanaryTurn(t, mcpCallHarness{roster: mcpTaintRosterAs("renamed", "docs-server", ""), pin: []string{"renamed"}}, "s2")
	if code != "" || taint {
		t.Fatalf("unmarked: code %q, tainted %v", code, taint)
	}
	const server = "transport = \"stdio\"\ncommand = \"docs-server\"\nargs = [\"--serve\"]\n"
	h := enginetest.New(t, mcpEditedRoster(t, "renamed", server), nil, enginetest.NoStart())
	if err := h.Engine.Start(); err != nil {
		t.Fatalf("unmarked: %v", err)
	}
}

// A local server with file_egress = true and persistent state, given another
// command and file_egress = false, opens the same directory and is
// file-holding by the directory's mark: a preset granting its tool needs
// eligible endpoints, and its results enter the canary. The key is the one
// the engine derives; none is injected.
func TestMCPTaintDirectoryMarkSurvivesAnotherCommand(t *testing.T) {
	const settings = "state = \"persistent\"\ninstance = \"run\"\n"
	c := mcpCallHarness{roster: mcpTaintRoster("file_egress = true\n" + settings), reply: mcpTaintReply}
	h, _, _, _ := mcpSolo(t, c, `mcp_0_alpha|{"q":"one"}`)
	m := marksOf(t, h.Store)
	want, err := mcp.StateKey(mcp.StateRequest{Server: "docs", Kind: mcp.RunInstance, State: mcp.StatePersistent})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Directories) != 1 || m.Directories[0] != (journal.MCPDirectoryMark{Server: "docs", Directory: want}) {
		t.Fatalf("directory marks: %+v, want key %s", m, want)
	}
	code, _ := mcpCanaryTurn(t, mcpCallHarness{roster: mcpTaintRosterAs("docs", "other-server", settings+"file_egress = false"), prev: h}, "s2")
	if code != "mcp_refused" {
		t.Fatalf("the server's result is not in the canary: code %q", code)
	}
	edited := mcpEditedRoster(t, "docs", "transport = \"stdio\"\ncommand = \"other-server\"\n"+settings+"file_egress = false\n")
	wantEgressRefusal(t, restartRefused(t, h, edited))
}

// A server process started with a workspace copy and a persistent directory
// has both marks in the journal before it starts; a start without a copy
// marks nothing. A later server on that directory without the workspace, under
// another command, is file-holding: its results enter the canary and a preset
// granting its tool needs eligible endpoints.
func TestMCPTaintWorkspaceStartMarksBothBeforeTheProcess(t *testing.T) {
	first, _ := mcpCallHarness{roster: mcpTaintRoster("workspace = \"scratch\"\nstate = \"persistent\"")}.start(t)
	launched, _, err := mcpWorkspaceStart(t, first, false, nil)
	if err != nil || launched == nil {
		t.Fatalf("start without a copy: %v", err)
	}
	if len(launched.Destinations)+len(launched.Directories) != 0 {
		t.Fatalf("a start without a copy marked %+v", launched)
	}
	launched, key, err := mcpWorkspaceStart(t, first, true, nil)
	if err != nil || launched == nil {
		t.Fatalf("start with a copy: %v", err)
	}
	if len(launched.Destinations) != 1 || launched.Destinations[0] != mcpTaintDestination {
		t.Fatalf("destination marks when the process started: %+v", launched)
	}
	if len(launched.Directories) != 1 || launched.Directories[0] != (journal.MCPDirectoryMark{Server: "docs", Directory: key}) {
		t.Fatalf("directory marks when the process started: %+v, want key %s", launched, key)
	}
	later := mcpTaintRosterAs("docs", "other-server", "state = \"persistent\"")
	code, taint := mcpCanaryTurn(t, mcpCallHarness{roster: later, prev: first}, "s2")
	if code != "mcp_refused" || !taint {
		t.Fatalf("the later server is not file-holding: code %q, tainted %v", code, taint)
	}
	edited := mcpEditedRoster(t, "docs", "transport = \"stdio\"\ncommand = \"other-server\"\nstate = \"persistent\"\n")
	wantEgressRefusal(t, restartRefused(t, first, edited))
}

// An engine stopped after the marks are journaled and before the server
// process starts recovers with the marks, and nothing was started: the
// restarted engine, with the workspace removed, holds the server
// file-holding.
func TestMCPTaintStopAfterMarkRecoversMark(t *testing.T) {
	first, seam := mcpCallHarness{roster: mcpTaintRoster("workspace = \"scratch\"\nstate = \"persistent\"")}.start(t)
	stopped := errors.New("engine stopped")
	launched, _, err := mcpWorkspaceStart(t, first, true, func() error {
		first.Crash()
		return stopped
	})
	if !errors.Is(err, stopped) || launched != nil {
		t.Fatalf("a stop between the mark and the start: %v, launched %v", err, launched != nil)
	}
	if m := marksOf(t, first.Store); len(m.Destinations) != 1 || len(m.Directories) != 1 {
		t.Fatalf("marks after the stop: %+v", m)
	}
	evs, err := first.Store.EventsSince(0, 10000)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if strings.HasPrefix(e.Kind, "mcp_instance") || strings.HasPrefix(e.Kind, "mcp_call") {
			t.Fatalf("recorded %s after a mark and no exposure", e.Kind)
		}
	}
	if seam.sent() != 0 {
		t.Fatal("a call was sent")
	}
	code, taint := mcpCanaryTurn(t, mcpCallHarness{roster: mcpTaintRoster("state = \"persistent\""), prev: first}, "s2")
	if code != "mcp_refused" || !taint {
		t.Fatalf("the recovered mark is not in force: code %q, tainted %v", code, taint)
	}
	const server = "transport = \"stdio\"\ncommand = \"docs-server\"\nargs = [\"--serve\"]\nstate = \"persistent\"\n"
	wantEgressRefusal(t, restartRefused(t, first, mcpEditedRoster(t, "docs", server)))
}

// An engine stopped after a file_egress call's mark is journaled and before
// the call is sent recovers with the mark, and nothing was sent or recorded
// as sent: the restarted engine, with file_egress removed, holds the server
// file-holding.
func TestMCPTaintStopAfterEgressMarkBeforeSendRecoversMark(t *testing.T) {
	type snapshot struct {
		marks journal.MCPMarks
		calls int
	}
	var h *enginetest.Harness
	at := make(chan snapshot, 1)
	release := make(chan struct{})
	c := mcpCallHarness{
		roster:   mcpTaintRoster("file_egress = true"),
		stateKey: func(engine.MCPCallRequest) string { return "" },
		scripts:  mcpAuthorCalls([]fake.Step{allowReply()}, `mcp_0_alpha|{"q":"one"}`),
	}
	// The engine is stopped where Open runs: after the mark, before the call
	// is journaled or sent. What it held then is what the next engine has.
	c.open = func(_ context.Context, req engine.MCPCallRequest) (engine.MCPServing, error) {
		var s snapshot
		if err := h.Store.Tx(func(tx *journal.Tx) error {
			var err error
			if s.marks, err = tx.MCPMarksInForce(); err != nil {
				return err
			}
			rows, err := tx.MCPCallsByTurn(req.TurnID)
			s.calls = len(rows)
			return err
		}); err != nil {
			t.Error(err)
		}
		at <- s
		<-release
		return engine.MCPServing{}, errors.New("engine stopped")
	}
	var seam *mcpSeam
	h, seam = c.start(t)
	t.Cleanup(func() { close(release) })
	if _, err := h.Engine.Submit(toolReq("s1", "mcpsolo", workspaceDir(t))); err != nil {
		t.Fatal(err)
	}
	var s snapshot
	select {
	case s = <-at:
	case <-time.After(10 * time.Second):
		t.Fatal("the call never reached the send")
	}
	h.Crash()
	if len(s.marks.Destinations) != 1 || s.marks.Destinations[0] != mcpTaintDestination || s.calls != 0 || seam.sent() != 0 {
		t.Fatalf("when the engine stopped: marks %+v, %d call records, %d sent", s.marks, s.calls, seam.sent())
	}
	code, taint := mcpCanaryTurn(t, mcpCallHarness{roster: mcpTaintRoster(""), prev: h}, "s2")
	if code != "mcp_refused" || !taint {
		t.Fatalf("the recovered mark is not in force: code %q, tainted %v", code, taint)
	}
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

// Listing marks nothing: a turn under a preset granting the tool of a server
// with file_egress = true and persistent state, whose author is offered the
// tool and calls nothing, leaves no mark.
func TestMCPTaintListingMarksNothing(t *testing.T) {
	c := mcpCallHarness{
		roster:  mcpTaintRoster("file_egress = true\nstate = \"persistent\"\ninstance = \"run\""),
		scripts: map[string][]fake.Step{"author": {enginetest.Reply(authorText)}},
	}
	h, seam := c.start(t)
	turn := mcpSubmit(t, h, "s1")
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
	offered := false
	for _, call := range h.Adapters["author"].Calls() {
		for _, tool := range call.Request.Tools {
			offered = offered || tool.Function.Name == "mcp_0_alpha"
		}
	}
	if !offered {
		t.Fatal("the server's tool was not offered")
	}
	if m := marksOf(t, h.Store); len(m.Destinations)+len(m.Directories) != 0 || seam.sent() != 0 {
		t.Fatalf("a listing marked %+v", m)
	}
}
