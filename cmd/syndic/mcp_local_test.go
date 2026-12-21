package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/sandbox"
)

// bridgeBackend runs the fake backend and joins each server process's own
// ends to a fixture server on an in-memory pipe pair.
type bridgeBackend struct {
	*sandbox.Fake
	srv *mcptest.Server
	t   *testing.T
	n   int
}

func (b *bridgeBackend) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Process, error) {
	call := b.n
	b.n++
	p, err := b.Fake.Start(ctx, spec)
	if err != nil {
		return nil, err
	}
	conn := b.srv.Stdio(b.t)
	sp := b.Server(call)
	go func() { _, _ = io.Copy(conn.W, sp.ServerIn()) }()
	go func() { _, _ = io.Copy(sp.ServerOut(), conn.R) }()
	return p, nil
}

func localTarget(t *testing.T, srv *mcptest.Server) (*mcpTarget, *bridgeBackend) {
	t.Helper()
	timeout := 30
	cfg := config.MCPServer{
		Transport: "stdio", Command: "srv", Protocol: mcp.LegacyRevision, TimeoutS: &timeout,
		Tools: map[string]string{"search": "read"},
	}
	b := &bridgeBackend{Fake: sandbox.NewFake(sandbox.Required(false), sandbox.FakeScript{Runtime: time.Hour}), srv: srv, t: t}
	adjustListing = func(o *local.RunOptions) {
		o.Backend = b
		o.RunSelfTest = func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
			return sandbox.SelfTestResult{}
		}
	}
	t.Cleanup(func() { adjustListing = nil })
	dir := t.TempDir()
	return &mcpTarget{
		name:    "stub",
		srv:     cfg,
		roster:  &config.Roster{MCP: &config.MCPConfig{Servers: map[string]config.MCPServer{"stub": cfg}}},
		pinPath: filepath.Join(dir, mcp.PinFileName),
		secrets: config.NewEnvFileResolver(dir),
	}, b
}

func TestLocalServerInspectAndPinThroughListingInstance(t *testing.T) {
	srv := mcptest.New(mcptest.Config{Revisions: []string{mcptest.Legacy}, Tools: []json.RawMessage{mcptest.NewTool("search", "find")}})
	tg, b := localTarget(t, srv)

	ls, err := listServer(context.Background(), tg)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	writeInspect(&out, tg, ls)
	for _, want := range []string{"stub: 1 tools", "search [read]", `"description":"find"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %s", want, out.String())
		}
	}
	if code, o := pinRun(t, tg, ls, ""); code != 0 {
		t.Fatalf("code=%d out=%s", code, o)
	}
	snap, _, err := mcp.Load(tg.pinPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := snap.Lookup("stub", "search"); !ok {
		t.Fatal("search not pinned")
	}
	if srv.Called("tools/call") {
		t.Fatal("the listing instance received a tool call")
	}
	if len(b.Starts()) != 1 || !b.Starts()[0].ServerPipes {
		t.Fatalf("starts = %+v", b.Starts())
	}
}

func TestNetworkListedLocalServerGetsSelfTestNetworkFixture(t *testing.T) {
	srv := mcptest.New(mcptest.Config{Revisions: []string{mcptest.Legacy}, Tools: []json.RawMessage{mcptest.NewTool("search", "find")}})
	tg, b := localTarget(t, srv)
	b.Fake = sandbox.NewFake(sandbox.Required(true), sandbox.FakeScript{Runtime: time.Hour})
	tg.srv.NetworkAllow = []string{"example.com"}
	tg.roster.MCP.Servers["stub"] = tg.srv
	var got sandbox.ServerSelfTestConfig
	inner := adjustListing
	adjustListing = func(o *local.RunOptions) {
		inner(o)
		o.RunSelfTest = func(_ context.Context, _ sandbox.Backend, c sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
			got = c
			return sandbox.SelfTestResult{}
		}
	}
	if _, err := listServer(context.Background(), tg); err != nil {
		t.Fatal(err)
	}
	if got.Network == nil {
		t.Fatal("self-test config has no network fixture")
	}
}

func TestLocalServerWithoutBackendIsNotOffered(t *testing.T) {
	srv := mcptest.New(mcptest.Config{Revisions: []string{mcptest.Legacy}})
	tg, _ := localTarget(t, srv)
	adjustListing = func(o *local.RunOptions) { o.Backend, o.NewBackend = nil, nil }
	_, err := listServer(context.Background(), tg)
	if !errors.Is(err, mcp.ErrNotOffered) {
		t.Fatalf("err = %v", err)
	}
}

func TestListServerRefusesAnUnknownTransport(t *testing.T) {
	tg := pinTarget(t)
	tg.srv.Transport = "carrier-pigeon"
	if _, err := listServer(context.Background(), tg); err == nil {
		t.Fatal("expected an error")
	}
}

func notOfferedListing(t *testing.T) *mcp.Listing {
	t.Helper()
	big := strings.Repeat("x", 200)
	tool := map[string]any{"name": "search", "description": big, "inputSchema": map[string]any{"type": "object"}}
	page, _ := json.Marshal(map[string]any{"tools": []any{tool}})
	ls, err := mcp.ListTools(func(string) (json.RawMessage, error) { return page, nil }, mcp.ListOptions{MaxDefinitionBytes: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(ls.Tools) != 1 || ls.Tools[0].NotOffered == nil {
		t.Fatalf("fixture tool is offered: %+v", ls.Tools)
	}
	return ls
}

func TestInspectAndPinReportNotOfferedTools(t *testing.T) {
	tg := pinTarget(t)
	ls := notOfferedListing(t)
	var out bytes.Buffer
	writeInspect(&out, tg, ls)
	if !strings.Contains(out.String(), "not offered:") || strings.Contains(out.String(), "definition:") {
		t.Fatalf("inspect = %s", out.String())
	}
	code, o := pinRun(t, tg, ls, "")
	if code != 1 || !strings.Contains(o, "not pinned") {
		t.Fatalf("code=%d out=%s", code, o)
	}
	if _, err := os.Stat(tg.pinPath); err == nil {
		t.Fatal("pin file written for a tool that is not offered")
	}
}

func TestMCPDispatchesToInspectAndPin(t *testing.T) {
	dir := t.TempDir()
	roster := filepath.Join(dir, "syndic.toml")
	if err := os.WriteFile(roster, []byte("not a roster"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A roster that does not load shows each verb reached its own command:
	// both stop at the roster, with the usage status of that command.
	for _, verb := range []string{"inspect", "pin"} {
		if code := cmdMCP([]string{verb, "--roster", roster, "x"}); code != 2 {
			t.Errorf("%s: code = %d, want 2", verb, code)
		}
		if code := cmdMCP([]string{verb}); code != 2 {
			t.Errorf("%s without a server: code = %d, want 2", verb, code)
		}
	}
	if code := cmdMCP(nil); code != 2 {
		t.Errorf("no verb: code = %d", code)
	}
}

// v26 delta, section 6: `syndic mcp inspect` and `pin` belong to no turn and
// list under the roster's sandbox, as before the delta, for a server whose
// instance is "run" as for any: the listing goes through a listing instance,
// started confined under sandbox = "required", that ends with the listing;
// no run instance is left running.
func TestInspectOfARunServerListsUnderTheRostersSandboxAndEndsTheInstance(t *testing.T) {
	srv := mcptest.New(mcptest.Config{Revisions: []string{mcptest.Legacy}, Tools: []json.RawMessage{mcptest.NewTool("search", "find")}})
	tg, b := localTarget(t, srv)
	tg.srv.Instance = config.MCPInstanceRun
	tg.roster.MCP.Servers["stub"] = tg.srv
	tg.roster.Tools = &config.ToolsConfig{Exec: &config.ExecConfig{Sandbox: config.ExecSandboxRequired}}

	ls, err := listServer(context.Background(), tg)
	if err != nil {
		t.Fatal(err)
	}
	if len(ls.Tools) != 1 || ls.Tools[0].Name != "search" {
		t.Fatalf("listing = %+v", ls)
	}
	starts := sandbox.StartsConfined(b.Fake)
	if len(starts) != 1 || !starts[0].Confined || !starts[0].Spec.ServerPipes {
		t.Fatalf("starts = %+v, want one confined listing instance", starts)
	}
	ended := map[int]bool{}
	for _, tm := range b.Terminations() {
		ended[tm.Call] = true
	}
	if !ended[0] {
		t.Fatal("the listing instance of a run server was left running after the listing")
	}
	if srv.Called("tools/call") {
		t.Fatal("the listing instance received a tool call")
	}
}
