package acceptance

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Section 10 of docs/design/v26-delta-conversation-sandbox.md, end to end: a
// roster with sandbox = "required" and the key true, one conversation taken
// out of the sandbox by the request, and what each of its turns started. The
// engine runs behind the fake adapter, the confined and the unconfined fake
// sandbox backend (each recording whether a start was confined, for commands
// and for local server instances alike) and a fixture stdio server. Every wait
// is on the journal's event stream; nothing sleeps, and no process is started.

// splitBackend gives a command to the fake of commands and a local server's
// process to the fake of servers, joined to the fixture server its command
// names: the two kinds of start are scripted apart, so neither can consume
// the other's script. The embedded fake answers every other method, so the
// engine sees one backend.
type splitBackend struct {
	*sandbox.Fake
	servers *sandbox.Fake
	fixture map[string]*mcptest.Server
	t       *testing.T

	mu sync.Mutex
	n  int
}

func (b *splitBackend) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Process, error) {
	srv := b.fixture[spec.Argv[0]]
	if srv == nil {
		return b.Fake.Start(ctx, spec)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	call := b.n
	b.n++
	p, err := b.servers.Start(ctx, spec)
	if err != nil {
		return nil, err
	}
	if spec.Lock != "" {
		if err := os.WriteFile(spec.Lock, nil, 0o600); err != nil {
			return nil, err
		}
	}
	conn := srv.Stdio(b.t)
	sp := b.servers.Server(call)
	go func() { _, _ = io.Copy(conn.W, sp.ServerIn()) }()
	go func() { _, _ = io.Copy(sp.ServerOut(), conn.R) }()
	return p, nil
}

type noSecretsResolver struct{}

func (noSecretsResolver) Resolve(config.SecretRef) (string, error) { return "", nil }

// v26Roster is the harness roster with the referee, a local server docs whose
// instance is "turn", with a read tool alpha and an effect tool omega, and a
// review preset that grants the author exec and docs.
func v26Roster() string {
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

[presets.execdocs]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "exec", "mcp:docs"]

[tools.exec]
conversation_opt_out = true
kill_grace_s = 1
cleanup_deadline_s = 1
max_output_bytes = 4096
`
}

func v26FixtureNetwork() (sandbox.NetworkFixture, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return sandbox.NetworkFixture{}, err
	}
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = ln.Close()
		return sandbox.NetworkFixture{}, err
	}
	return sandbox.NetworkFixture{
		Listener:  sandbox.Listener{Network: "tcp", Address: ln.Addr().String()},
		ProxyURL:  "http://syndic:x@" + ln.Addr().String(),
		OtherAddr: other.Addr().String(),
		Close:     func() { _ = ln.Close(); _ = other.Close() },
	}, nil
}

func v26ToolCall(id, name, args string) transport.ToolCall {
	return transport.ToolCall{ID: id, Type: "function", Function: transport.ToolCallFunction{Name: name, Arguments: args}}
}

func v26CallStep(calls ...transport.ToolCall) fake.Step {
	return fake.Step{
		Kind: fake.StepKindReply, Text: "calling a tool", Status: transport.StatusToolCalls,
		TransportStatus: transport.TransportStatusOK, ToolCalls: calls,
	}
}

// v26TurnScripts is one review turn of execdocs: the author runs one command,
// reads docs' alpha and stages its omega, and the reviewer approves. The
// referee answers on the author's adapter, in the order the calls reach it.
func v26TurnScripts(marker string) (author, reviewer []fake.Step) {
	bash, _ := json.Marshal(map[string]string{"command": "echo " + marker})
	author = []fake.Step{
		v26CallStep(v26ToolCall(marker+"-b", tools.NameBash, string(bash))),
		enginetest.Reply("allow the command reads files"),
		v26CallStep(v26ToolCall(marker+"-a", "mcp_0_alpha", `{"q":"x"}`), v26ToolCall(marker+"-o", "mcp_1_omega", `{"q":"`+marker+`"}`)),
		enginetest.Reply("allow the server may be asked"),
		enginetest.Reply("the answer is 42"),
		enginetest.Reply("noted"),
	}
	reviewer = []fake.Step{
		enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
			return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
		}),
		enginetest.Reply("noted"),
	}
	return author, reviewer
}

// v26Await waits on the journal's event stream until the turn is terminal.
func v26Await(t *testing.T, h *enginetest.Harness, turn string) *journal.TurnRow {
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

// v26Starts are the starts of the given fakes whose first argument is cmd, in
// order, or, for an empty cmd, those that are commands of the shell.
func v26Starts(cmd string, fakes ...*sandbox.Fake) []sandbox.FakeStart {
	var out []sandbox.FakeStart
	for _, s := range sandbox.StartsConfined(fakes...) {
		if s.Spec.Argv[0] == cmd {
			out = append(out, s)
		}
	}
	return out
}

func v26Commands(marker string, fakes ...*sandbox.Fake) []sandbox.FakeStart {
	var out []sandbox.FakeStart
	for _, s := range sandbox.StartsConfined(fakes...) {
		if strings.Contains(strings.Join(s.Spec.Argv, " "), "echo "+marker) {
			out = append(out, s)
		}
	}
	return out
}

// TestV26ConversationOutOfTheSandboxEndToEnd is section 10, line 21 and the
// lines it rests on, whole: a conversation is taken out by the request and
// its turn's commands and its turn instances of a local server start
// unconfined, the server with the unconfined identity; the opt-out is
// removed and the next turn is confined, with the confined identity; the
// first turn's apply still starts its apply instance unconfined.
func TestV26ConversationOutOfTheSandboxEndToEnd(t *testing.T) {
	hold := sandbox.FakeScript{Runtime: time.Hour}
	var holds []sandbox.FakeScript
	for range 16 {
		holds = append(holds, hold)
	}
	fixtures := map[string]*mcptest.Server{"docs-srv": mcptest.New(mcptest.Config{
		Tools: []json.RawMessage{mcptest.NewTool("alpha", "searches"), mcptest.NewTool("omega", "changes")},
		Calls: map[string][]mcptest.Reply{"alpha": {mcptest.TextResult("found it"), mcptest.TextResult("found it")}},
	})}
	shell := filepath.Join(t.TempDir(), "bash")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	allCaps := sandbox.Caps(sandbox.F, sandbox.N1, sandbox.N2, sandbox.P, sandbox.D)
	selfTests := append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)
	cmdConfined := sandbox.NewFake(allCaps, append(selfTests, sandbox.FakeScript{}, sandbox.FakeScript{})...)
	cmdUnconfined := sandbox.NewFakeUnconfined(sandbox.FakeScript{}, sandbox.FakeScript{})
	srvConfined := sandbox.NewFake(sandbox.Required(false), holds...)
	srvUnconfined := sandbox.NewFakeUnconfined(holds...)
	exec := engine.ExecOptions{
		Shells:   []string{shell},
		SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir(), Network: v26FixtureNetwork},
		TempDir:  t.TempDir(),
	}
	confined := &splitBackend{Fake: cmdConfined, servers: srvConfined, fixture: fixtures, t: t}
	unconfined := &splitBackend{Fake: cmdUnconfined, servers: srvUnconfined, fixture: fixtures, t: t}
	exec.Backend, exec.Unconfined = confined, unconfined

	// The daemon's local-server wiring, as far as these turns use it.
	var (
		mu     sync.Mutex
		lister *local.Lister
		caller *local.Caller
	)
	var deps struct {
		store *journal.Store
		gate  *sandbox.Gate
		bind  func(mcp.InstanceRequest) error
	}
	scrub := mcp.NewScrubList()
	stateDir := t.TempDir()
	passing := func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		return sandbox.SelfTestResult{}
	}
	prepare := func(ctx context.Context, roster *config.Roster) {
		built, err := local.NewRun(ctx, local.RunOptions{
			Roster: roster, Backend: exec.Backend, Unconfined: exec.Unconfined, SelfTest: exec.SelfTest,
			RunSelfTest: passing, RunTurnSelfTest: passing, Gate: deps.gate, Journal: deps.store,
			Secrets: noSecretsResolver{}, Scrub: scrub, StateDir: stateDir, TempRoot: exec.TempDir,
			BeforeStart: deps.bind,
		})
		if err != nil {
			t.Errorf("building the local lister: %v", err)
			return
		}
		mu.Lock()
		lister, caller = built, local.NewCaller(built)
		mu.Unlock()
	}
	current := func() (*local.Lister, *local.Caller) {
		mu.Lock()
		defer mu.Unlock()
		return lister, caller
	}
	// identity is the policy hash of the process that serves: the unconfined
	// policy's for an unconfined instance and the confined one's otherwise.
	listFor := func(ctx context.Context, req engine.MCPListRequest) (engine.MCPListed, error) {
		l, _ := current()
		none := req.SandboxState == journal.TurnSandboxNone
		got, err := l.ListFor(ctx, req.Server, req.Config, req.Options, local.ListRequest{TurnID: req.TurnID, Unconfined: none})
		if err != nil {
			return engine.MCPListed{}, err
		}
		id, err := l.PolicyHashFor(req.Config, none)
		if err != nil {
			return engine.MCPListed{}, err
		}
		return engine.MCPListed{Listing: got.Listing, Revision: got.Revision, Identity: id}, nil
	}
	callRequest := func(req engine.MCPCallRequest) local.CallRequest {
		return local.CallRequest{
			Server: req.Server, Config: req.Config, Tool: req.Tool, Args: req.Args, Revision: req.Revision,
			TurnID: req.TurnID, Participant: req.Participant, Owner: req.Owner,
			Unconfined:    req.SandboxState == journal.TurnSandboxNone,
			WorkspaceRoot: req.WorkspaceRoot, Author: req.Author, Workspace: req.Workspace,
		}
	}
	mcpOpts := engine.MCPOptions{
		Prepare: prepare,
		Scrub:   scrub,
		Call: func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
			_, c := current()
			return c.Call(ctx, callRequest(req))
		},
		Open: func(ctx context.Context, req engine.MCPCallRequest) (engine.MCPServing, error) {
			_, c := current()
			o, err := c.Open(ctx, callRequest(req))
			if err != nil {
				return engine.MCPServing{}, err
			}
			return engine.MCPServing{View: o.View(), Send: o.Call, Release: o.Release}, nil
		},
		EndTurn: func(turn string) {
			if _, c := current(); c != nil {
				c.EndTurn(turn)
			}
		},
		EndApply: func(turn string) {
			if _, c := current(); c != nil {
				c.EndApply(turn)
			}
		},
		Stop: func(context.Context) {
			if _, c := current(); c != nil {
				_ = c.Stop()
			}
		},
		List: func(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions) (engine.MCPListed, error) {
			return listFor(ctx, engine.MCPListRequest{Server: name, Config: cfg, Options: opts})
		},
		ListFor: listFor,
	}

	authorSteps, reviewerSteps := v26TurnScripts("first")
	secondAuthor, secondReviewer := v26TurnScripts("second")
	h := enginetest.New(t, v26Roster(), map[string][]fake.Step{
		"author":   append(authorSteps, secondAuthor...),
		"reviewer": append(reviewerSteps, secondReviewer...),
	},
		enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithToolCalls("reviewer", transport.TriYes),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
		enginetest.WithExec(exec),
		enginetest.WithMCP(mcpOpts), enginetest.NoStart())
	deps.store, deps.gate = h.Store, h.Engine.ExecGate()
	deps.bind = func(req mcp.InstanceRequest) error { return h.Engine.MarkMCPWorkspaceStart(req.Server, req.StateKey) }

	// The server's tools are pinned, as the operator's pin leaves them.
	pins := filepath.Join(filepath.Dir(h.RosterPath), mcp.PinFileName)
	snap, _, err := mcp.Load(pins)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range []json.RawMessage{mcptest.NewTool("alpha", "searches"), mcptest.NewTool("omega", "changes")} {
		def, err := mcp.BuildDefinition(tool, 0)
		if err != nil {
			t.Fatal(err)
		}
		if snap, err = snap.Set("docs", def); err != nil {
			t.Fatal(err)
		}
	}
	if err := snap.Save(pins); err != nil {
		t.Fatal(err)
	}
	if err := h.Engine.Start(); err != nil {
		t.Fatal(err)
	}
	roster, err := config.Load(h.RosterPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := roster.MCP.Servers["docs"]
	lst, _ := current()
	confinedIdentity, err := lst.PolicyHashFor(cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	unconfinedIdentity, err := lst.PolicyHashFor(cfg, true)
	if err != nil {
		t.Fatal(err)
	}
	if confinedIdentity == unconfinedIdentity {
		t.Fatal("the confined and the unconfined policy of the server have one hash")
	}
	// What the engine's start started is no turn's.
	bootServers := len(v26Starts("docs-srv", srvConfined, srvUnconfined))
	if n := len(v26Starts("docs-srv", srvUnconfined)); n != 0 {
		t.Fatalf("%d server processes started unconfined before any turn", n)
	}

	// The conversation is taken out of the sandbox by the request.
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := h.Engine.CreateConversation(engine.ConversationCreation{CreationID: "c1", Workspace: &ws})
	if err != nil {
		t.Fatal(err)
	}
	conv := created.ConversationID
	optOut := true
	set, err := h.Engine.ConversationSandbox(engine.ConversationSandboxChange{ID: conv, OptOut: &optOut})
	if err != nil {
		t.Fatal(err)
	}
	if !set.OptOut || !set.Permitted {
		t.Fatalf("the request answered %+v", set)
	}
	preset := "execdocs"
	submit := func(id string) wire.SubmitReply {
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: id, Input: "question", Preset: &preset, Workspace: ws, ConversationID: &conv})
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}

	// The first turn: recorded none; its command and its server's processes
	// all start unconfined, the server with the unconfined identity.
	first := submit("s1")
	if first.Sandbox != journal.TurnSandboxNone {
		t.Fatalf("the first turn was admitted as %q, want none", first.Sandbox)
	}
	if row := v26Await(t, h, first.TurnID); row.TerminalState != engine.StateApproved {
		t.Fatalf("the first turn ended %q %q", row.TerminalState, row.TerminalReason)
	}
	if cmds := v26Commands("first", cmdConfined, cmdUnconfined); len(cmds) != 1 || cmds[0].Confined {
		t.Fatalf("the first turn's commands started %+v, want one, unconfined", cmds)
	}
	servers := v26Starts("docs-srv", srvConfined, srvUnconfined)
	if len(servers) <= bootServers {
		t.Fatalf("the first turn started no server process: %+v", servers)
	}
	for _, s := range servers[bootServers:] {
		if s.Confined {
			t.Fatalf("a server process of the first turn started confined: %+v", s)
		}
	}
	if len(v26Starts("docs-srv", srvConfined)) != bootServers {
		t.Fatal("a server process of the first turn started on the confined backend")
	}
	firstEffects := v26Effects(t, h, first.TurnID)
	if len(firstEffects) != 1 || firstEffects[0].ServerIdentity != unconfinedIdentity {
		t.Fatalf("the first turn's effects %+v, want one with the unconfined identity", firstEffects)
	}
	afterFirst := len(servers)

	// The opt-out is removed; the next turn is confined, with the confined
	// identity.
	optOut = false
	if set, err = h.Engine.ConversationSandbox(engine.ConversationSandboxChange{ID: conv, OptOut: &optOut}); err != nil || set.OptOut {
		t.Fatalf("removing the opt-out answered %+v, %v", set, err)
	}
	second := submit("s2")
	if second.Sandbox != "" || second.OptOutNotApplied {
		t.Fatalf("the second turn was admitted as %+v, want a sandboxed turn", second)
	}
	if row := v26Await(t, h, second.TurnID); row.TerminalState != engine.StateApproved {
		t.Fatalf("the second turn ended %q %q", row.TerminalState, row.TerminalReason)
	}
	if cmds := v26Commands("second", cmdConfined, cmdUnconfined); len(cmds) != 1 || !cmds[0].Confined {
		t.Fatalf("the second turn's commands started %+v, want one, confined", cmds)
	}
	servers = v26Starts("docs-srv", srvConfined, srvUnconfined)
	if len(servers) <= afterFirst {
		t.Fatalf("the second turn started no server process: %+v", servers)
	}
	for _, s := range servers[afterFirst:] {
		if !s.Confined {
			t.Fatalf("a server process of the second turn started unconfined: %+v", s)
		}
	}
	if len(v26Starts("docs-srv", srvUnconfined)) != afterFirst-bootServers {
		t.Fatal("the second turn started a server process on the unconfined backend")
	}
	secondEffects := v26Effects(t, h, second.TurnID)
	if len(secondEffects) != 1 || secondEffects[0].ServerIdentity != confinedIdentity {
		t.Fatalf("the second turn's effects %+v, want one with the confined identity", secondEffects)
	}

	// The first turn's apply, made after the opt-out was removed, starts its
	// listing and its apply instance unconfined.
	afterSecond := len(servers)
	if _, err := h.Engine.Apply(first.TurnID); err != nil {
		t.Fatal(err)
	}
	effects := v26Effects(t, h, first.TurnID)
	if len(effects) != 1 || effects[0].State != journal.EffectDone {
		t.Fatalf("the first turn's apply left %+v", effects)
	}
	servers = v26Starts("docs-srv", srvConfined, srvUnconfined)
	if len(servers) <= afterSecond {
		t.Fatal("the apply started no server process")
	}
	for _, s := range servers[afterSecond:] {
		if s.Confined {
			t.Fatalf("a server process of the first turn's apply started confined: %+v", s)
		}
	}
	if n := fixtures["docs-srv"].Count("tools/call"); n != 3 {
		t.Fatalf("the fixture server received %d tools/call, want the two reads and the one effect", n)
	}
}

func v26Effects(t *testing.T, h *enginetest.Harness, turn string) []journal.Effect {
	t.Helper()
	var set journal.EffectSet
	if err := h.Store.Tx(func(tx *journal.Tx) (err error) {
		set, err = tx.EffectSet(turn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return set.Effects
}
