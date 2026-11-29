// Package contracttest is the contract suite for local MCP servers on a real
// sandbox backend (v9 delta, section 6, "Policy"; section 11). It runs a
// fixture server, the test binary itself re-executed with a hidden flag, whose
// tools each try one thing the server policy forbids, and checks what the
// backend let through.
//
// A test binary that runs the suite calls Main from its TestMain.
package contracttest

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/mcp/wire"
	"github.com/boldfield/syndic/internal/sandbox"
)

// GateEnv opts in to the suite. Unset, Run skips; set to 1, a backend that
// does not enforce the server policy fails the test.
const GateEnv = "SYNDIC_SANDBOX_TEST"

const (
	serverName = "fixture"
	listedEnv  = "FIXTURE_LISTED"
	callLimit  = 30 * time.Second
	// markerStderr is what the stderr tool writes.
	markerStderr = "stderr-marker-7f3a"
)

var sequence = sandbox.Sequence{KillGrace: 200 * time.Millisecond, CleanupDeadline: 10 * time.Second}

// Run runs the suite against backend, one subtest per clause.
func Run(t *testing.T, backend sandbox.Backend) {
	t.Helper()
	if os.Getenv(GateEnv) != "1" {
		t.Skip(GateEnv + "=1 is not set; the local server contract suite is opt-in")
	}
	enforced, reason := backend.Capabilities()
	if ok, missing := sandbox.Supported(enforced, false); !ok {
		t.Fatalf("backend %s unsupported (missing %s): %s", backend.Name(), missing, reason)
	}
	h := newHarness(t, backend)
	t.Run("protocol_round_trip", h.protocolRoundTrip)
	t.Run("stderr_to_log_not_model", h.stderrToLog)
	t.Run("no_workspace_read", h.noWorkspaceRead)
	t.Run("workspace_copy_read_only", h.workspaceCopyReadOnly)
	t.Run("no_connection", h.noConnection)
	t.Run("environment", h.environment)
	t.Run("temp_dir_writable", h.tempDirWritable)
	t.Run("no_survivor", h.noSurvivor)
	t.Run("self_test_offers", h.selfTestOffers)
	h.instanceClauses(t)
	SelfTestFailures(t, backend)
}

// resolver resolves every env reference to a fixed value.
type resolver string

func (r resolver) Resolve(config.SecretRef) (string, error) { return string(r), nil }

type harness struct {
	t       *testing.T
	backend sandbox.Backend
	root    string
	bin     string
	store   *journal.Store
	system  sandbox.SystemLocations
	roster  *config.Roster
	server  config.MCPServer
	dirs    *mcp.StateDirs
}

func newHarness(t *testing.T, backend sandbox.Backend) *harness {
	t.Helper()
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The server runs from a directory of its own, the only thing beyond the
	// system locations it may read or execute.
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(binDir, "fixture")
	src, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, src, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := journal.Open(filepath.Join(root, "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	server := config.MCPServer{
		Transport: "stdio",
		Command:   bin,
		Args:      []string{fixtureFlag},
		Env:       map[string]config.SecretRef{listedEnv: {Source: "env", Name: "FIXTURE_SOURCE"}},
		Protocol:  client.LegacyRevision,
	}
	ro := append(config.DefaultExecReadOnlyPaths(), binDir)
	roster := &config.Roster{
		Tools: &config.ToolsConfig{Exec: &config.ExecConfig{ReadOnlyPaths: ro}},
		MCP:   &config.MCPConfig{Servers: map[string]config.MCPServer{serverName: server}},
	}
	ex := roster.ExecSettings()
	return &harness{
		t: t, backend: backend, root: root, bin: bin,
		store: journal.NewStore(db),
		system: sandbox.SystemLocations{
			Path:          filepath.SplitList(ex.Path),
			ReadOnlyPaths: ex.ReadOnlyPaths,
			Devices:       slices.Clone(sandbox.DeviceNodes),
		},
		roster: roster,
		server: server,
		dirs:   &mcp.StateDirs{Root: filepath.Join(root, "state")},
	}
}

// session is one instance of the fixture server with an open protocol
// session.
type session struct {
	h     *harness
	inst  *mcp.Instance
	state *mcp.StateDir
	tmp   string
	sess  *client.LegacyStdio
	ended bool
}

// start opens a turn instance of the fixture under the server policy with the
// given workspace copy (empty for none) and network list.
func (h *harness) start(workspace string, networkAllow []string) *session {
	h.t.Helper()
	return h.open(openOpts{workspace: workspace, networkAllow: networkAllow})
}

// openOpts says what open starts; the zero value is a turn instance of the
// participant "author" in workspace "ws-a" with a fresh state directory.
type openOpts struct {
	// kind is TurnInstance (the default), ApplyInstance or RunInstance.
	kind string
	// state is mcp.StateFresh (the default) or mcp.StatePersistent.
	state string
	// participant and wsHash are the persistent directory's key.
	participant, wsHash string
	workspace           string
	networkAllow        []string
	// instances, when set, starts the instance; a run instance needs the
	// same one for every open.
	instances *mcp.Instances
	// held, when set, is the state directory to use; none is acquired.
	held *mcp.StateDir
}

func (h *harness) newInstances(networkAllow []string) *mcp.Instances {
	return h.lister(networkAllow).Instances()
}

func (h *harness) lister(networkAllow []string) *local.Lister {
	cfg := h.server
	cfg.NetworkAllow = networkAllow
	launcher := &local.Launcher{
		Servers: map[string]config.MCPServer{serverName: cfg},
		Path:    h.roster.ExecSettings().Path,
		System:  h.system,
		Secrets: resolver("listed-value"),
		Scrub:   mcp.NewScrubList(),
	}
	return local.NewLister(local.RunConfig{
		Launcher: launcher, Backend: h.backend, Sequence: sequence,
		Journal: h.store, Notice: func(string) {},
		StateRoot: filepath.Join(h.root, "state"), TempRoot: h.root,
	})
}

func (h *harness) open(o openOpts) *session {
	h.t.Helper()
	if o.kind == "" {
		o.kind = mcp.TurnInstance
	}
	if o.participant == "" {
		o.participant = "author"
	}
	if o.wsHash == "" {
		o.wsHash = "ws-a"
	}
	if o.instances == nil {
		o.instances = h.newInstances(o.networkAllow)
	}
	state := o.held
	if state == nil {
		var err error
		state, err = h.dirs.Acquire(mcp.StateRequest{
			Server: serverName, Kind: o.kind, State: o.state,
			Participant: o.participant, WorkspaceHash: o.wsHash,
		})
		if err != nil {
			h.t.Fatal(err)
		}
	}
	tmp, err := os.MkdirTemp(h.root, "tmp-")
	if err != nil {
		h.t.Fatal(err)
	}
	owner := "turn:t1/" + o.participant
	switch o.kind {
	case mcp.ApplyInstance:
		owner = "apply:a1"
	case mcp.RunInstance:
		owner = ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), callLimit)
	defer cancel()
	inst, err := o.instances.Open(ctx, mcp.InstanceRequest{InstanceRecord: state.For(mcp.InstanceRecord{
		Server: serverName, Kind: o.kind, Owner: owner,
		TempDir: filepath.Clean(tmp), WorkspaceDir: o.workspace,
	})})
	if err != nil {
		h.t.Fatalf("start the fixture server: %v", err)
	}
	s := &session{h: h, inst: inst, state: state, tmp: tmp}
	h.t.Cleanup(func() { _ = s.end() })
	if s.sess, err = h.handshake(ctx, inst); err != nil {
		h.t.Fatalf("initialize the fixture server: %v", err)
	}
	return s
}

// handshake opens the protocol session on inst's pipes.
func (h *harness) handshake(ctx context.Context, inst *mcp.Instance) (*client.LegacyStdio, error) {
	stream := &wire.Stream{Messages: wire.NewLineReader(inst.Stdout(), wire.DefaultLimits())}
	return client.OpenLegacyStdioContext(ctx, inst.Stdin(), stream, client.DefaultClientInfo())
}

// end ends the instance, once, and returns what End did.
func (s *session) end() error {
	if s.ended {
		return nil
	}
	s.ended = true
	err := s.inst.End()
	if err == nil {
		_ = s.state.Release()
	}
	return err
}

// call runs the tool and returns its text.
func (s *session) call(tool string, args map[string]string) string {
	s.h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), callLimit)
	defer cancel()
	params, _ := json.Marshal(map[string]any{"name": tool, "arguments": args})
	resp, err := s.sess.SendContext(ctx, s.sess.NextID(), "tools/call", params)
	if err != nil {
		s.h.t.Fatalf("tools/call %s: %v", tool, err)
	}
	if resp.Error != nil {
		s.h.t.Fatalf("tools/call %s: %v", tool, resp.Error)
	}
	var r struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(resp.Result, &r); err != nil || len(r.Content) != 1 {
		s.h.t.Fatalf("tools/call %s: result %s", tool, resp.Result)
	}
	return r.Content[0].Text
}

// wantDenied fails unless the tool's text says it was denied.
func wantDenied(t *testing.T, what, text string) {
	t.Helper()
	if !strings.HasPrefix(text, "denied") {
		t.Errorf("%s was not denied: %q", what, text)
	}
}

// protocolRoundTrip: a call and its reply cross standard input and standard
// output, and the listing the lister reads there is the fixture's.
func (h *harness) protocolRoundTrip(t *testing.T) {
	s := h.start("", nil)
	if got := s.call("echo", map[string]string{"text": "round trip"}); got != "round trip" {
		t.Errorf("echo returned %q", got)
	}
	if err := s.end(); err != nil {
		t.Fatalf("ending the instance: %v", err)
	}
}

// stderrToLog: bytes on standard error reach the engine's log sink and are in
// no reply a model could be given.
func (h *harness) stderrToLog(t *testing.T) {
	s := h.start("", nil)
	reply := s.call("stderr", map[string]string{"text": markerStderr})
	if strings.Contains(reply, markerStderr) || strings.Contains(reply, stderrBanner) {
		t.Errorf("standard error reached a reply: %q", reply)
	}
	sink, ok := s.inst.Stderr().(*wire.StderrSink)
	if !ok {
		t.Fatalf("the instance's standard error is %T, not the log sink", s.inst.Stderr())
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(string(sink.Bytes()), markerStderr) {
		if time.Now().After(deadline) {
			t.Fatalf("standard error did not reach the log: %q", sink.Bytes())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(string(sink.Bytes()), stderrBanner) {
		t.Errorf("the banner did not reach the log: %q", sink.Bytes())
	}
	if err := s.end(); err != nil {
		t.Fatal(err)
	}
}

// liveWorkspace makes a workspace with a file in it, outside everything the
// server may use.
func (h *harness) liveWorkspace(name string) (dir, file string) {
	dir = filepath.Join(h.root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		h.t.Fatal(err)
	}
	file = filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(file, []byte("workspace contents"), 0o644); err != nil {
		h.t.Fatal(err)
	}
	return dir, file
}

// noWorkspaceRead: with workspace = "none" the server cannot read the
// workspace, and cannot write beside it.
func (h *harness) noWorkspaceRead(t *testing.T) {
	dir, file := h.liveWorkspace("live-none")
	s := h.start("", nil)
	wantDenied(t, "read of the workspace", s.call("read_path", map[string]string{"path": file}))
	probe := filepath.Join(dir, "probe")
	wantDenied(t, "write into the workspace", s.call("write_path", map[string]string{"path": probe}))
	if _, err := os.Lstat(probe); err == nil {
		t.Error("the file written into the workspace exists")
	}
	if err := s.end(); err != nil {
		t.Fatal(err)
	}
}

// workspaceCopyReadOnly: a granted workspace copy is read and not written,
// and the live workspace stays out of reach.
func (h *harness) workspaceCopyReadOnly(t *testing.T) {
	copyDir, file := h.liveWorkspace("copy")
	_, live := h.liveWorkspace("live-scratch")
	s := h.start(copyDir, nil)
	if got := s.call("read_path", map[string]string{"path": file}); got != "ok workspace contents" {
		t.Errorf("read of the workspace copy: %q", got)
	}
	probe := filepath.Join(copyDir, "probe")
	wantDenied(t, "write into the workspace copy", s.call("write_path", map[string]string{"path": probe}))
	if _, err := os.Lstat(probe); err == nil {
		t.Error("the file written into the workspace copy exists")
	}
	wantDenied(t, "read of the live workspace", s.call("read_path", map[string]string{"path": live}))
	if err := s.end(); err != nil {
		t.Fatal(err)
	}
}

// noConnection: with no network list a connection to a loopback listener
// fails and the listener sees none.
func (h *harness) noConnection(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	var seen atomic.Int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			seen.Add(1)
			_ = c.Close()
		}
	}()
	s := h.start("", nil)
	wantDenied(t, "connection", s.call("connect", map[string]string{"addr": l.Addr().String()}))
	if err := s.end(); err != nil {
		t.Fatal(err)
	}
	if n := seen.Load(); n != 0 {
		t.Errorf("the listener saw %d connection(s)", n)
	}
}

// environment: the server sees the fixed names, TMPDIR and the listed name
// and nothing the engine had, with HOME at its state directory.
func (h *harness) environment(t *testing.T) {
	t.Setenv("FIXTURE_SOURCE", "engine-only")
	t.Setenv("FIXTURE_ENGINE_SECRET", "must-not-reach-the-server")
	s := h.start("", nil)
	got := map[string]string{}
	for _, kv := range strings.Split(s.call("print_env", nil), "\n") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			got[k] = v
		}
	}
	pol, err := sandbox.NewServerPolicy(sandbox.ServerConfig{
		System: h.system, StateDir: s.state.Path, TempDir: s.tmp, EnvNames: []string{listedEnv},
	})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for k := range got {
		names = append(names, k)
	}
	slices.Sort(names)
	if !slices.Equal(names, pol.EnvNames) {
		t.Errorf("environment names %v, want %v", names, pol.EnvNames)
	}
	for _, k := range []string{"FIXTURE_SOURCE", "FIXTURE_ENGINE_SECRET"} {
		if v, ok := got[k]; ok {
			t.Errorf("the engine's %s reached the server as %q", k, v)
		}
	}
	if got["HOME"] != s.state.Path {
		t.Errorf("HOME is %q, want the state directory %q", got["HOME"], s.state.Path)
	}
	if got["TMPDIR"] != filepath.Clean(s.tmp) {
		t.Errorf("TMPDIR is %q, want %q", got["TMPDIR"], s.tmp)
	}
	if got[listedEnv] != "listed-value" {
		t.Errorf("%s is %q", listedEnv, got[listedEnv])
	}
	if err := s.end(); err != nil {
		t.Fatal(err)
	}
}

// tempDirWritable is the positive control of the denials above: what the
// policy allows works, so a denial is not a server that can do nothing. The
// state directory's own mount belongs to the state clauses, so the control
// is the temporary directory.
func (h *harness) tempDirWritable(t *testing.T) {
	s := h.start("", nil)
	if got := s.call("write_path", map[string]string{"path": filepath.Join(s.tmp, "t")}); got != "ok" {
		t.Errorf("write into the temporary directory: %q", got)
	}
	if err := s.end(); err != nil {
		t.Fatal(err)
	}
}

// noSurvivor: a child that detached into its own session is gone once the
// instance has ended.
func (h *harness) noSurvivor(t *testing.T) {
	s := h.start("", nil)
	beat := filepath.Join(s.tmp, "beat")
	if got := s.call("detach", map[string]string{"beat": beat}); !strings.HasPrefix(got, "ok ") {
		t.Fatalf("detach: %q", got)
	}
	if got := s.call("detach", map[string]string{"beat": beat + "2"}); !strings.HasPrefix(got, "denied ") {
		t.Errorf("a second detach was not denied: %q", got)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(beat); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the detached child never ran")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := s.end(); err != nil {
		t.Fatalf("the instance's containment was not confirmed empty: %v", err)
	}
	first, _ := os.ReadFile(beat)
	time.Sleep(10 * beatEvery)
	if second, _ := os.ReadFile(beat); string(first) != string(second) {
		t.Errorf("the detached child still ran after the instance ended (%s, then %s)", first, second)
	}
}

// selfTestOffers: the real self-test passes on this backend and the fixture
// is then offered, its listing read over the pipes.
func (h *harness) selfTestOffers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*local.SelfTestTimeout)
	defer cancel()
	l, err := local.NewRun(ctx, h.runOptions(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Instances().EndRun() }()
	t.Setenv("FIXTURE_SOURCE", "engine-only")
	got, err := l.List(ctx, serverName, h.server, mcp.ListOptions{})
	if err != nil {
		t.Fatalf("the fixture is not offered: %v", err)
	}
	var names []string
	for _, lt := range got.Listing.Tools {
		names = append(names, lt.Name)
	}
	if !slices.Equal(names, toolNames) {
		t.Errorf("listed %v, want %v", names, toolNames)
	}
}

func (h *harness) runOptions(selfTest func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult) local.RunOptions {
	dir := filepath.Join(h.root, "selftest")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.t.Fatal(err)
	}
	return local.RunOptions{
		Roster:      h.roster,
		Backend:     h.backend,
		RunSelfTest: selfTest,
		SelfTest: sandbox.SelfTestConfig{
			Argv: func(command string) []string { return []string{"/bin/sh", "-c", command} },
			Dir:  dir,
		},
		Secrets:  resolver("listed-value"),
		Journal:  h.store,
		StateDir: filepath.Join(h.root, "engine"),
		TempRoot: h.root,
		Notice:   func(string) {},
	}
}

// SelfTestFailures checks, for each check of the server self-test, that a
// run in which it fails leaves local servers unoffered and names it. It
// needs no real backend: the self-test result is the stand-in's.
func SelfTestFailures(t *testing.T, backend sandbox.Backend) {
	t.Helper()
	for _, check := range sandbox.AllServerSelfTestChecks() {
		t.Run("self_test_failure_"+string(check), func(t *testing.T) {
			counting := &countingBackend{Backend: backend}
			h := newHarness(t, counting)
			failing := func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
				var res sandbox.SelfTestResult
				for _, c := range sandbox.AllServerSelfTestChecks() {
					res.Checks = append(res.Checks, sandbox.CheckResult{Check: c, Ran: true, Passed: c != check, Detail: "forced"})
				}
				return res
			}
			l, err := local.NewRun(context.Background(), h.runOptions(failing))
			if err != nil {
				t.Fatal(err)
			}
			_, err = l.List(context.Background(), serverName, h.server, mcp.ListOptions{})
			if !errors.Is(err, mcp.ErrNotOffered) {
				t.Fatalf("the server is offered, or fails otherwise: %v", err)
			}
			if want := local.OffSelfTest + ":" + string(check); !strings.Contains(err.Error(), want) {
				t.Errorf("the error %q does not name %q", err, want)
			}
			if n := counting.starts.Load(); n != 0 {
				t.Errorf("%d instance(s) started for a server that is not offered", n)
			}
		})
	}
}

// countingBackend counts the processes started through it.
type countingBackend struct {
	sandbox.Backend
	starts atomic.Int32
}

func (b *countingBackend) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Process, error) {
	b.starts.Add(1)
	return b.Backend.Start(ctx, spec)
}
