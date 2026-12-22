package main

// Daemon-level tests of v26 delta, section 6, "Which process serves" and
// "Server identity", and of section 10, lines 13a, 18 and 19: the daemon's
// real newMCPOptions under the engine, the fake adapter, a confined and an
// unconfined fake sandbox backend, and fixture stdio servers. Every wait is
// on the journal's event stream; nothing sleeps.

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// multiBridge runs a fake backend and joins each server process's own ends
// to the fixture server its command names.
type multiBridge struct {
	*sandbox.Fake
	srvs map[string]*mcptest.Server
	t    *testing.T

	mu sync.Mutex
	n  int
}

func (b *multiBridge) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Process, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	call := b.n
	b.n++
	p, err := b.Fake.Start(ctx, spec)
	if err != nil {
		return nil, err
	}
	if spec.Lock != "" {
		if err := os.WriteFile(spec.Lock, nil, 0o600); err != nil {
			return nil, err
		}
	}
	srv := b.srvs[spec.Argv[0]]
	if srv == nil {
		b.t.Errorf("no fixture server for command %q", spec.Argv[0])
		return p, nil
	}
	conn := srv.Stdio(b.t)
	sp := b.Server(call)
	go func() { _, _ = io.Copy(conn.W, sp.ServerIn()) }()
	go func() { _, _ = io.Copy(sp.ServerOut(), conn.R) }()
	return p, nil
}

// turnStateRoster is the harness roster with the referee, a local server
// docs with a turn instance, a local server shared with a run instance, each
// with a read tool alpha and an effect tool omega, a review preset granting
// the author both servers, a solo preset granting the run server's read tool
// alone, and the roster's key for the conversation's opt-out.
func turnStateRoster() string {
	r := strings.Replace(enginetest.RosterTOML, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1)
	return r + `
[mcp]
max_effects = 8

[mcp.docs]
transport = "stdio"
command = "docs-srv"
timeout_s = 30
[mcp.docs.tools]
alpha = "read"
omega = "effect"

[mcp.shared]
transport = "stdio"
command = "shared-srv"
instance = "run"
timeout_s = 30
[mcp.shared.tools]
alpha = "read"
omega = "effect"

[presets.mcpreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["mcp:docs", "mcp:shared"]

[presets.mcprun]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:shared/alpha"]

[tools.exec]
conversation_opt_out = true
`
}

// turnStateServers is a fixture server for each local server of
// turnStateRoster, each listing alpha and omega and answering alpha.
func turnStateServers() map[string]*mcptest.Server {
	srv := func() *mcptest.Server {
		return mcptest.New(mcptest.Config{
			Tools: []json.RawMessage{mcptest.NewTool("alpha", "searches"), mcptest.NewTool("omega", "changes")},
			Calls: map[string][]mcptest.Reply{"alpha": {mcptest.TextResult("found it")}},
		})
	}
	return map[string]*mcptest.Server{"docs-srv": srv(), "shared-srv": srv()}
}

// turnStateHarness is a started engine over the daemon's MCP seam with the
// confined and the unconfined fake supplied, and both servers' tools pinned.
type turnStateHarness struct {
	h            *enginetest.Harness
	deps         *localDeps
	conf, unconf *sandbox.Fake
	srvs         map[string]*mcptest.Server
}

func startTurnState(t *testing.T, scripts map[string][]fake.Step) *turnStateHarness {
	t.Helper()
	return startTurnStateUnder(t, turnStateRoster(), scripts)
}

// startTurnStateUnder is startTurnState under roster, with the harness's
// options extended by opts (enginetest.OnJournalOf for a later run).
func startTurnStateUnder(t *testing.T, roster string, scripts map[string][]fake.Step, opts ...enginetest.Option) *turnStateHarness {
	t.Helper()
	hold := sandbox.FakeScript{Runtime: time.Hour}
	var holds []sandbox.FakeScript
	for range 16 {
		holds = append(holds, hold)
	}
	srvs := turnStateServers()
	conf := sandbox.NewFake(sandbox.Required(false), holds...)
	unconf := sandbox.NewFakeUnconfined(holds...)
	deps := &localDeps{
		Exec:         engine.ExecOptions{Backend: &multiBridge{Fake: conf, srvs: srvs, t: t}, Unconfined: &multiBridge{Fake: unconf, srvs: srvs, t: t}},
		StateDir:     t.TempDir(),
		SelfTest:     passingSelfTest,
		TurnSelfTest: passingSelfTest,
	}
	mcpOpts := newMCPOptions(noSecrets{}, nil, deps)
	h := enginetest.New(t, roster, scripts, append([]enginetest.Option{
		enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithToolCalls("reviewer", transport.TriYes),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
		enginetest.WithMCP(mcpOpts), enginetest.NoStart()}, opts...)...)
	deps.Store = h.Store
	deps.Gate = h.Engine.ExecGate()
	deps.BeforeStart = func(req mcp.InstanceRequest) error {
		return h.Engine.MarkMCPWorkspaceStart(req.Server, req.StateKey)
	}
	path := filepath.Join(filepath.Dir(h.RosterPath), mcp.PinFileName)
	snap, _, err := mcp.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, server := range []string{"docs", "shared"} {
		for _, tool := range []json.RawMessage{mcptest.NewTool("alpha", "searches"), mcptest.NewTool("omega", "changes")} {
			def, err := mcp.BuildDefinition(tool, 0)
			if err != nil {
				t.Fatal(err)
			}
			if snap, err = snap.Set(server, def); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := snap.Save(path); err != nil {
		t.Fatal(err)
	}
	if err := h.Engine.Start(); err != nil {
		t.Fatal(err)
	}
	return &turnStateHarness{h: h, deps: deps, conf: conf, unconf: unconf, srvs: srvs}
}

// awaitTerminal waits on the journal's event stream until the turn is
// terminal, checking the row before the first event and after each; it polls
// nothing and sleeps never.
func awaitTerminal(t *testing.T, h *enginetest.Harness, turn string) *journal.TurnRow {
	t.Helper()
	sub, _, err := h.Hub.Subscribe(0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	ctx, cancel := context.WithTimeout(context.Background(), enginetest.WaitTimeout)
	defer cancel()
	for {
		row, err := h.Store.GetTurn(turn)
		if err != nil {
			t.Fatal(err)
		}
		if row.TerminalState != "" {
			return row
		}
		if _, err := sub.Next(ctx); err != nil {
			t.Fatalf("waiting for turn %s to end: %v", turn, err)
		}
	}
}

// newWorkspace is a workspace with one file.
func newWorkspace(t *testing.T) string {
	t.Helper()
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return ws
}

// optedOutConversation creates a conversation on workspace ws and gives it
// the opt-out, so that its next turn is recorded none.
func optedOutConversation(t *testing.T, h *enginetest.Harness, creation, ws string) string {
	t.Helper()
	created, err := h.Engine.CreateConversation(engine.ConversationCreation{CreationID: creation, Workspace: &ws})
	if err != nil {
		t.Fatal(err)
	}
	optOut := true
	if _, err := h.Engine.ConversationSandbox(engine.ConversationSandboxChange{ID: created.ConversationID, OptOut: &optOut}); err != nil {
		t.Fatal(err)
	}
	return created.ConversationID
}

// submitIn submits a turn of preset on workspace ws in the conversation conv
// (none for a new one) and returns the reply.
func submitIn(t *testing.T, h *enginetest.Harness, submission, preset, ws string, conv *string) wire.SubmitReply {
	t.Helper()
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: submission, Input: "question", Preset: &preset, Workspace: ws, ConversationID: conv})
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

// reviewCallingBoth is one review turn in which the author calls docs' and
// shared's read tool and stages each one's effect tool, and the reviewer
// approves. The referee answers the two read calls on the author's adapter.
// Once the turn has ended each participant is sent its final record and
// answers it with a word.
func reviewCallingBoth(args string) (author, reviewer []fake.Step) {
	author = []fake.Step{
		callStep(
			toolCall("a", "mcp_0_alpha", args), toolCall("o", "mcp_1_omega", args),
			toolCall("s", "mcp_2_alpha", args), toolCall("w", "mcp_3_omega", args),
		),
		allowStep(), allowStep(), enginetest.Reply(callAuthorText), enginetest.Reply("noted"),
	}
	reviewer = []fake.Step{approveVerdict(), enginetest.Reply("noted")}
	return author, reviewer
}

// identitiesOf reads the server_identity journaled on the turn's calls and
// on its staged effects, by server.
func identitiesOf(t *testing.T, h *enginetest.Harness, turn string) (calls, effects map[string]string) {
	t.Helper()
	calls, effects = map[string]string{}, map[string]string{}
	for _, c := range journaledMCPCalls(t, h, turn) {
		if c.State != journal.MCPStateResult {
			t.Fatalf("call %s of turn %s is %q", c.ID, turn, c.State)
		}
		calls[c.Server] = c.ServerIdentity
	}
	var set journal.EffectSet
	if err := h.Store.Tx(func(tx *journal.Tx) (err error) {
		set, err = tx.EffectSet(turn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, e := range set.Effects {
		effects[e.Server] = e.ServerIdentity
	}
	if len(calls) != 2 || len(effects) != 2 {
		t.Fatalf("turn %s journaled calls %v and effects %v, want one of each server", turn, calls, effects)
	}
	return calls, effects
}

// expectedIdentity is the identity the daemon gives server cfg of
// turnStateRoster for a turn whose recorded state is given by none.
func expectedIdentity(t *testing.T, ts *turnStateHarness, server string, none bool) string {
	t.Helper()
	roster, err := config.Load(ts.h.RosterPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := roster.MCP.Servers[server]
	loc := &localLister{secrets: noSecrets{}, deps: &localDeps{Exec: ts.deps.Exec, Store: ts.h.Store, StateDir: t.TempDir(), SelfTest: passingSelfTest}, scrub: mcp.NewScrubList()}
	lister, err := loc.build(t.Context(), roster)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := lister.PolicyHashFor(cfg, none)
	if err != nil {
		t.Fatal(err)
	}
	ids := &identities{secrets: noSecrets{}, scrub: mcp.NewScrubList()}
	id, err := ids.local(cfg, hash)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// startsOf are the starts of both fakes whose command is cmd, in order.
func startsOf(ts *turnStateHarness, cmd string) []sandbox.FakeStart {
	var out []sandbox.FakeStart
	for _, s := range sandbox.StartsConfined(ts.conf, ts.unconf) {
		if len(s.Spec.Argv) > 0 && s.Spec.Argv[0] == cmd {
			out = append(out, s)
		}
	}
	return out
}

// Line 19 and deliverable 5, journaled: across a turn recorded none, a
// sandboxed turn and a second turn recorded none, the server_identity on
// every call and on every staged effect is that of the process that served
// it. For the instance = "turn" server it differs between the two states and
// is the same across the two turns recorded none; for the instance = "run"
// server it is the same for all three. Line 18: the turn server's instances
// for the turns recorded none were started unconfined and the sandboxed
// turn's confined, and the run server is one confined process for all three
// turns and the engine's start listing.
func TestDaemonServerIdentityFollowsTheTurnsRecordedState(t *testing.T) {
	a1, r1 := reviewCallingBoth(`{"q":"a"}`)
	a2, r2 := reviewCallingBoth(`{"q":"b"}`)
	a3, r3 := reviewCallingBoth(`{"q":"c"}`)
	ts := startTurnState(t, map[string][]fake.Step{
		"author":   append(append(a1, a2...), a3...),
		"reviewer": append(append(r1, r2...), r3...),
	})
	h := ts.h
	ws := newWorkspace(t)
	conv := optedOutConversation(t, h, "c1", ws)

	run := func(submission string, conv *string, wantSandbox string) string {
		t.Helper()
		turnWS := ws
		if conv == nil {
			turnWS = newWorkspace(t)
		}
		reply := submitIn(t, h, submission, "mcpreview", turnWS, conv)
		if reply.Sandbox != wantSandbox {
			t.Fatalf("submit %s: sandbox %q, want %q", submission, reply.Sandbox, wantSandbox)
		}
		if row := awaitTerminal(t, h, reply.TurnID); row.TerminalState != engine.StateApproved {
			t.Fatalf("turn %s ended %q %q", reply.TurnID, row.TerminalState, row.TerminalReason)
		}
		return reply.TurnID
	}
	noneA := run("s1", &conv, "none")
	sandboxed := run("s2", nil, "")
	noneC := run("s3", &conv, "none")

	callsA, effectsA := identitiesOf(t, h, noneA)
	callsB, effectsB := identitiesOf(t, h, sandboxed)
	callsC, effectsC := identitiesOf(t, h, noneC)
	for _, turn := range []struct {
		name           string
		calls, effects map[string]string
	}{{"none A", callsA, effectsA}, {"sandboxed", callsB, effectsB}, {"none C", callsC, effectsC}} {
		for _, server := range []string{"docs", "shared"} {
			if turn.calls[server] == "" || turn.calls[server] != turn.effects[server] {
				t.Fatalf("%s: %s identity on calls %q and on effects %q", turn.name, server, turn.calls[server], turn.effects[server])
			}
		}
	}
	// The turn server: one identity in each state, differing between them.
	docsNone, docsRequired := expectedIdentity(t, ts, "docs", true), expectedIdentity(t, ts, "docs", false)
	if callsA["docs"] != docsNone || callsC["docs"] != docsNone {
		t.Fatalf("docs in the turns recorded none: %q and %q, want the unconfined identity %q", callsA["docs"], callsC["docs"], docsNone)
	}
	if callsB["docs"] != docsRequired || docsRequired == docsNone {
		t.Fatalf("docs in the sandboxed turn: %q, want the confined identity %q, not %q", callsB["docs"], docsRequired, docsNone)
	}
	// The run server: one identity for the run, the confined policy's.
	shared := expectedIdentity(t, ts, "shared", false)
	if callsA["shared"] != shared || callsB["shared"] != shared || callsC["shared"] != shared || expectedIdentity(t, ts, "shared", true) != shared {
		t.Fatalf("shared: %q, %q, %q, want %q for every turn", callsA["shared"], callsB["shared"], callsC["shared"], shared)
	}

	// The processes: docs is listed at start confined, then for each turn a
	// listing instance and a turn instance in the turn's state; shared is
	// one confined process for everything.
	var docs []bool
	for _, s := range startsOf(ts, "docs-srv") {
		docs = append(docs, s.Confined)
	}
	if want := []bool{true, false, false, true, true, false, false}; !slices.Equal(docs, want) {
		t.Fatalf("docs starts confined = %v, want %v", docs, want)
	}
	if shared := startsOf(ts, "shared-srv"); len(shared) != 1 || !shared[0].Confined {
		t.Fatalf("shared starts = %+v, want one confined run instance", shared)
	}
	if n := ts.srvs["shared-srv"].Count("tools/call"); n != 3 {
		t.Fatalf("the run instance received %d tools/call, want 3", n)
	}
	if n := ts.srvs["docs-srv"].Count("tools/call"); n != 3 {
		t.Fatalf("docs received %d tools/call, want 3", n)
	}
}

// Line 13a, the admitted case: under sandbox = "required" with the key
// true, a solo preset that grants only a local server whose instance is
// "run" is accepted for a turn recorded none, the call reaches the run
// instance, and that instance was started confined.
func TestDaemonSoloRunServerForATurnRecordedNoneIsConfined(t *testing.T) {
	ts := startTurnState(t, map[string][]fake.Step{
		"author": {callStep(toolCall("a", "mcp_0_alpha", `{"q":"a"}`)), allowStep(), enginetest.Reply(callAuthorText)},
	})
	h := ts.h
	ws := newWorkspace(t)
	conv := optedOutConversation(t, h, "c1", ws)
	reply := submitIn(t, h, "s1", "mcprun", ws, &conv)
	if reply.Sandbox != "none" {
		t.Fatalf("submit admitted the turn as %q, want none", reply.Sandbox)
	}
	if row := awaitTerminal(t, h, reply.TurnID); row.TerminalState != engine.StateSoloComplete {
		t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
	}
	if n := ts.srvs["shared-srv"].Count("tools/call"); n != 1 {
		t.Fatalf("the run instance received %d tools/call, want 1", n)
	}
	calls := journaledMCPCalls(t, h, reply.TurnID)
	if len(calls) != 1 || calls[0].State != journal.MCPStateResult || calls[0].ServerIdentity != expectedIdentity(t, ts, "shared", false) {
		t.Fatalf("journaled calls %+v, want one result with the confined identity", calls)
	}
	if shared := startsOf(ts, "shared-srv"); len(shared) != 1 || !shared[0].Confined {
		t.Fatalf("shared starts = %+v, want one confined run instance", shared)
	}
	for _, s := range startsOf(ts, "docs-srv") {
		if !s.Confined {
			t.Fatalf("docs, which the turn did not grant, started unconfined: %+v", s)
		}
	}
}

// The seam itself: ListFor lists a local server for a turn in the turn's
// recorded state and gives the identity of the process that serves it.
func TestNewMCPOptionsListsForTheTurnsRecordedState(t *testing.T) {
	for _, tc := range []struct {
		instance string
		// same says the identities for the two states are the same, and
		// the processes started for both are confined.
		same bool
	}{{config.MCPInstanceTurn, false}, {config.MCPInstanceRun, true}} {
		t.Run(tc.instance, func(t *testing.T) {
			srv := mcptest.New(mcptest.Config{Tools: []json.RawMessage{mcptest.NewTool("echo", "d")}})
			deps, b, roster := localDepsFor(t, srv, sandbox.Required(false), passingSelfTest)
			deps.TurnSelfTest = passingSelfTest
			unconf := sandbox.NewFakeUnconfined(sandbox.FakeScript{Runtime: time.Hour}, sandbox.FakeScript{Runtime: time.Hour})
			deps.Exec.Unconfined = &bridgeBackend{Fake: unconf, srv: srv, t: t}
			cfg := roster.MCP.Servers["l"]
			cfg.Instance = tc.instance
			roster.MCP.Servers["l"] = cfg
			roster.Tools = &config.ToolsConfig{Exec: &config.ExecConfig{Sandbox: config.ExecSandboxRequired, ConversationOptOut: true}}
			opts := newMCPOptions(noSecrets{}, nil, deps)
			list := func(turn, state string) engine.MCPListed {
				t.Helper()
				got, err := opts.ListFor(t.Context(), engine.MCPListRequest{Server: "l", Config: cfg, TurnID: turn, SandboxState: state})
				if err != nil || len(got.Listing.Tools) != 1 || got.Identity == "" {
					t.Fatalf("listing for %s (%s): %+v, %v", turn, state, got, err)
				}
				return got
			}
			none := list("t1", journal.TurnSandboxNone)
			required := list("t2", journal.TurnSandboxRequired)
			noneAgain := list("t3", journal.TurnSandboxNone)
			if noneAgain.Identity != none.Identity {
				t.Fatalf("two turns recorded none: identities %q and %q", none.Identity, noneAgain.Identity)
			}
			if (none.Identity == required.Identity) != tc.same {
				t.Fatalf("identities none %q, required %q; want same = %v", none.Identity, required.Identity, tc.same)
			}
			starts := sandbox.StartsConfined(b.Fake, unconf)
			if tc.same {
				if len(starts) != 1 || !starts[0].Confined {
					t.Fatalf("starts = %+v, want one confined run instance", starts)
				}
				return
			}
			if len(starts) != 3 || starts[0].Confined || !starts[1].Confined || starts[2].Confined {
				t.Fatalf("starts = %+v, want unconfined, confined, unconfined listing instances", starts)
			}
		})
	}
}
