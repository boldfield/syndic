package main

import (
	"context"
	"encoding/json"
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
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Daemon-level tests of a call to a remote server: the daemon's real
// newMCPOptions under the engine, the fake adapter and an httptest MCP server.

const callAuthorText = "the answer is 42"

func callStep(calls ...transport.ToolCall) fake.Step {
	return fake.Step{
		Kind: fake.StepKindReply, Text: "calling a tool", Status: transport.StatusToolCalls,
		TransportStatus: transport.TransportStatusOK, ToolCalls: calls,
	}
}

func toolCall(id, name, args string) transport.ToolCall {
	return transport.ToolCall{ID: id, Type: "function", Function: transport.ToolCallFunction{Name: name, Arguments: args}}
}

func allowStep() fake.Step { return enginetest.Reply("allow the server may be asked") }

func approveVerdict() fake.Step {
	return enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
	})
}

// callRoster is the harness roster with the endpoint naming refmodel as its
// referee and the docs server at url, whose tool alpha is a read tool.
func callRoster(url, extra string) string {
	r := strings.Replace(enginetest.RosterTOML, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1)
	return r + `
[mcp.docs]
transport = "http"
url = "` + url + `"
timeout_s = 5
` + extra + `
[mcp.docs.tools]
alpha = "read"

[presets.mcpsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:docs"]

[presets.mcpreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["mcp:docs"]
reviewer_tools = ["mcp:docs"]
`
}

// patientRoster is roster with the docs server's timeout raised from five
// seconds to sixty, for a test whose calls must reach the server and that does
// not test the timeout: the timeout also bounds the journal write before the
// send, which a loaded machine can stall for longer than five seconds.
func patientRoster(roster string) string {
	return strings.Replace(roster, "timeout_s = 5\n", "timeout_s = 60\n", 1)
}

func startCall(t *testing.T, srv *mcptest.Server, roster string, opts engine.MCPOptions, scripts map[string][]fake.Step) *enginetest.Harness {
	t.Helper()
	h := enginetest.New(t, roster, scripts, enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithToolCalls("reviewer", transport.TriYes),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
		enginetest.WithMCP(opts), enginetest.NoStart())
	path := filepath.Join(filepath.Dir(h.RosterPath), mcp.PinFileName)
	snap, _, err := mcp.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	def, err := mcp.BuildDefinition(mcptest.NewTool("alpha", "searches"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if snap, err = snap.Set("docs", def); err != nil {
		t.Fatal(err)
	}
	if err := snap.Save(path); err != nil {
		t.Fatal(err)
	}
	if err := h.Engine.Start(); err != nil {
		t.Fatal(err)
	}
	return h
}

func submitPreset(t *testing.T, h *enginetest.Harness, preset string) string {
	t.Helper()
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "question", Preset: &preset, Workspace: ws})
	if err != nil {
		t.Fatal(err)
	}
	return reply.TurnID
}

func waitTerminal(t *testing.T, h *enginetest.Harness, turn string) *journal.TurnRow {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		row, err := h.Store.GetTurn(turn)
		if err != nil {
			t.Fatal(err)
		}
		if row.TerminalState != "" {
			return row
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("turn %s never ended", turn)
	return nil
}

func journaledMCPCalls(t *testing.T, h *enginetest.Harness, turn string) []journal.MCPCall {
	t.Helper()
	var out []journal.MCPCall
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		out, err = tx.MCPCallsByTurn(turn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func resultOf(t *testing.T, h *enginetest.Harness, c journal.MCPCall) string {
	t.Helper()
	b, err := h.Store.Content(c.ResultSHA256)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func authorCalls(t *testing.T, h *enginetest.Harness, turn string) []journal.ToolCall {
	t.Helper()
	calls, err := h.Store.ToolCallsByTurn(turn, "author")
	if err != nil {
		t.Fatal(err)
	}
	return calls
}

// protocolLine names rev in the roster, as the design has an operator do for a
// server whose era cannot be detected.
func protocolLine(rev string) string { return "protocol = \"" + rev + "\"" }

func countMethod(srv *mcptest.Server, method string) int { return srv.Count(method) }

func deletes(srv *mcptest.Server) int {
	n := 0
	for _, r := range srv.Requests() {
		if r.HTTPMethod == "DELETE" {
			n++
		}
	}
	return n
}

// The author calls a read tool on a remote server under each revision: the
// server receives one tools/call, the result reaches the author, and the
// journal's call row carries the server's identity.
func TestDaemonRemoteCallSendsOnce(t *testing.T) {
	for _, rev := range []string{mcptest.Current, mcptest.Legacy} {
		t.Run(rev, func(t *testing.T) {
			srv := mcptest.New(mcptest.Config{
				Revisions: []string{rev}, SessionID: "sess",
				Tools: []json.RawMessage{mcptest.NewTool("alpha", "searches")},
				Calls: map[string][]mcptest.Reply{"alpha": {{Result: map[string]any{"content": []map[string]any{{"type": "text", "text": "found it"}}}}}},
			})
			hs := srv.HTTP(t)
			opts := newMCPOptions(noSecrets{}, nil, nil)
			h := startCall(t, srv, patientRoster(callRoster(hs.URL, protocolLine(rev))), opts, map[string][]fake.Step{
				"author": {callStep(toolCall("c1", "mcp_0_alpha", `{"q":"a"}`)), allowStep(), enginetest.Reply(callAuthorText)},
			})
			turn := submitPreset(t, h, "mcpsolo")
			if row := waitTerminal(t, h, turn); row.TerminalState != engine.StateSoloComplete {
				t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
			}
			if n := countMethod(srv, "tools/call"); n != 1 {
				t.Fatalf("server received %d tools/call, want 1; journaled %+v", n, journaledMCPCalls(t, h, turn))
			}
			rows := journaledMCPCalls(t, h, turn)
			if len(rows) != 1 || rows[0].ServerIdentity == "" || rows[0].Revision != rev || rows[0].State != journal.MCPStateResult {
				t.Fatalf("journaled %+v", rows)
			}
			if got := resultOf(t, h, rows[0]); !strings.Contains(got, "found it") {
				t.Fatalf("result %q", got)
			}
			calls := authorCalls(t, h, turn)
			if len(calls) != 1 || calls[0].Result == nil || calls[0].Result.ErrorCode != "" {
				t.Fatalf("author's calls %+v", calls)
			}
		})
	}
}

// Under the legacy revision two participants calling one server use two
// sessions, and each is closed when the turn ends.
func TestDaemonLegacySessionsAreOwnedAndClosed(t *testing.T) {
	srv := mcptest.New(mcptest.Config{
		Revisions: []string{mcptest.Legacy}, SessionID: "sess",
		Tools: []json.RawMessage{mcptest.NewTool("alpha", "searches")},
	})
	hs := srv.HTTP(t)
	opts := newMCPOptions(noSecrets{}, nil, nil)
	h := startCall(t, srv, patientRoster(callRoster(hs.URL, protocolLine(mcptest.Legacy))), opts, map[string][]fake.Step{
		"author":   {callStep(toolCall("a1", "mcp_0_alpha", `{"q":"a"}`)), allowStep(), enginetest.Reply(callAuthorText), allowStep()},
		"reviewer": {callStep(toolCall("r1", "mcp_0_alpha", `{"q":"c"}`)), approveVerdict()},
	})
	turn := submitPreset(t, h, "mcpreview")
	if row := waitTerminal(t, h, turn); row.TerminalState != engine.StateApproved {
		t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
	}
	if n := countMethod(srv, "tools/call"); n != 2 {
		t.Fatalf("server received %d tools/call, want 2; journaled %+v", n, journaledMCPCalls(t, h, turn))
	}
	// Each listing is a session of its own, one page long, and each owner
	// has one more.
	handshakes := countMethod(srv, "initialize")
	if want := countMethod(srv, "tools/list") + 2; handshakes != want {
		t.Fatalf("server saw %d handshakes, want %d: one per listing and one per participant", handshakes, want)
	}
	deadline := time.Now().Add(5 * time.Second)
	for deletes(srv) < handshakes && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := deletes(srv); n != handshakes {
		t.Fatalf("server saw %d session deletes, want %d: every session closed", n, handshakes)
	}
}

// A credential value a server returns is scrubbed before it is journaled or
// given to the model.
func TestDaemonRemoteCallScrubsCredentials(t *testing.T) {
	const secret = "s3cr3t-token-value"
	srv := mcptest.New(mcptest.Config{
		Tools: []json.RawMessage{mcptest.NewTool("alpha", "searches")},
		Calls: map[string][]mcptest.Reply{"alpha": {mcptest.TextResult("the token is " + secret)}},
	})
	hs := srv.HTTP(t)
	opts := newMCPOptions(fixedSecrets{secret}, client.NewLoginStore(t.TempDir()), nil)
	roster := callRoster(hs.URL, "auth = { source = \"env\", name = \"TOK\" }")
	h := startCall(t, srv, roster, opts, map[string][]fake.Step{
		"author": {callStep(toolCall("c1", "mcp_0_alpha", `{"q":"a"}`)), allowStep(), enginetest.Reply(callAuthorText)},
	})
	turn := submitPreset(t, h, "mcpsolo")
	waitTerminal(t, h, turn)
	rows := journaledMCPCalls(t, h, turn)
	if len(rows) != 1 || rows[0].State != journal.MCPStateResult {
		t.Fatalf("journaled %+v", rows)
	}
	if got := resultOf(t, h, rows[0]); strings.Contains(got, secret) || !strings.Contains(got, "the token is") {
		t.Fatalf("result %q", got)
	}
	calls := authorCalls(t, h, turn)
	b, err := h.Store.Content(calls[0].Result.ResultSHA256)
	if err != nil || strings.Contains(string(b), secret) {
		t.Fatalf("the model was given %q, %v", b, err)
	}
}

// A call whose stream drops after the request is not sent again.
func TestDaemonRemoteCallDroppedStreamIsNotRetried(t *testing.T) {
	for _, rev := range []string{mcptest.Current, mcptest.Legacy} {
		t.Run(rev, func(t *testing.T) {
			srv := mcptest.New(mcptest.Config{
				Revisions: []string{rev}, SessionID: "sess",
				Tools: []json.RawMessage{mcptest.NewTool("alpha", "searches")},
				Calls: map[string][]mcptest.Reply{"alpha": {{Drop: true}}},
			})
			hs := srv.HTTP(t)
			opts := newMCPOptions(noSecrets{}, nil, nil)
			cfg := config.MCPServer{Transport: "http", URL: hs.URL, Protocol: rev}
			got, err := opts.List(context.Background(), "docs", cfg, mcp.ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			reply := opts.Call(context.Background(), engine.MCPCallRequest{
				Server: "docs", Config: cfg, Tool: "alpha", Args: json.RawMessage(`{"q":"a"}`),
				Revision: got.Revision, Identity: got.Identity, Owner: "turn:t1/author",
			})
			if reply.Kind != mcp.CallTransport && reply.Kind != mcp.CallMalformed {
				t.Fatalf("reply %+v", reply)
			}
			if n := countMethod(srv, "tools/call"); n != 1 {
				t.Fatalf("server received %d tools/call, want 1", n)
			}
			opts.EndTurn("t1")
		})
	}
}

// A call needing a token refresh refreshes before the send, never after, and
// the server receives one tools/call.
func TestDaemonRemoteCallRefreshesOnceAndSendsOnce(t *testing.T) {
	l := newLoginServer(t)
	dir := t.TempDir()
	store := l.login(t, dir)
	opts := newMCPOptions(noSecrets{}, client.NewLoginStore(dir), nil)
	cfg := l.cfg()
	got, err := opts.List(context.Background(), "docs", cfg, mcp.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Identity == "" {
		t.Fatal("no identity")
	}
	l.expire(t, store)
	before := l.stored(t, store)
	reply := opts.Call(context.Background(), engine.MCPCallRequest{
		Server: "docs", Config: cfg, Tool: "echo", Args: json.RawMessage(`{}`),
		Revision: got.Revision, Identity: got.Identity, Owner: "turn:t1/author",
	})
	if reply.Kind != mcp.CallResult {
		t.Fatalf("reply %+v", reply)
	}
	if n := l.mcp.Count("tools/call"); n != 1 {
		t.Fatalf("server received %d tools/call, want 1", n)
	}
	if l.refreshes() != 1 {
		t.Fatalf("refreshes = %d, want 1", l.refreshes())
	}
	if after := l.stored(t, store); after.AccessToken == before.AccessToken {
		t.Fatal("the token was not refreshed")
	}
	// The identity did not change with the refresh.
	again, err := opts.List(context.Background(), "docs", cfg, mcp.ListOptions{})
	if err != nil || again.Identity != got.Identity {
		t.Fatalf("identity %q then %q, %v", got.Identity, again.Identity, err)
	}
}

// A server whose identity cannot be computed is not offered, with the reason,
// and a call to it sends nothing.
func TestDaemonServerWithoutIdentityIsUnofferedAndGetsNoCall(t *testing.T) {
	srv := mcptest.New(mcptest.Config{Tools: []json.RawMessage{mcptest.NewTool("alpha", "searches")}})
	hs := srv.HTTP(t)
	// A static credential with no secret store to keep its generation.
	opts := newMCPOptions(oneSecret("tok"), nil, nil)
	cfg := config.MCPServer{Transport: "http", URL: hs.URL, Auth: &config.SecretRef{Source: "env", Name: "TOK"}}
	_, err := opts.List(context.Background(), "docs", cfg, mcp.ListOptions{})
	if !errors.Is(err, mcp.ErrNotOffered) || !strings.Contains(err.Error(), "server identity") {
		t.Fatalf("err = %v, want not offered for its identity", err)
	}

	roster := callRoster(hs.URL, "auth = { source = \"env\", name = \"TOK\" }")
	h := startCall(t, srv, roster, opts, map[string][]fake.Step{
		"author": {enginetest.Reply(callAuthorText)},
	})
	turn := submitPreset(t, h, "mcpsolo")
	waitTerminal(t, h, turn)
	if n := countMethod(srv, "tools/call"); n != 0 {
		t.Fatalf("server received %d tools/call", n)
	}
	if rows := journaledMCPCalls(t, h, turn); len(rows) != 0 {
		t.Fatalf("journaled %+v", rows)
	}
}

// A local server's call is the classified no-transport error, and sends
// nothing.
func TestDaemonLocalCallIsNoTransport(t *testing.T) {
	opts := newMCPOptions(noSecrets{}, nil, nil)
	reply := opts.Call(context.Background(), engine.MCPCallRequest{
		Server: "loc", Config: config.MCPServer{Transport: "stdio", Command: "x"}, Tool: "t", Owner: "run",
	})
	if reply.Kind != mcp.CallNotSent || !errors.Is(reply.Err, engine.ErrMCPNoTransport) {
		t.Fatalf("reply %+v", reply)
	}
}
