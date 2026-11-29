package acceptance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/boldfield/syndic/internal/command"
	"github.com/boldfield/syndic/internal/execproxy"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/observation"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/sandbox/contracttest"
	"github.com/boldfield/syndic/internal/scratch"
	"github.com/boldfield/syndic/internal/workspace"
)

// Acceptance of the "Sandbox", "Network" and "Scratch" paragraphs of section 9
// of docs/design/v7-delta-exec-tool.md against the real backend of the
// platform the test runs on. It runs only when SYNDIC_SANDBOX_TEST=1, in the
// gated CI jobs for Linux and macOS; with the variable set a backend that is
// unsupported on the host is a failure, never a skip.
//
// Two layers prove the paragraphs:
//
//   - TestV7Enforcement runs the contract suite (every Sandbox clause that
//     needs the OS), then the Network and Scratch clauses through the real
//     scratch builder, command runner and per-call proxy, with the real
//     backend as the only thing between the command and the host.
//   - The clauses about the engine's logic under a backend that misbehaves
//     are proved against the fake backend in the packages the ledger,
//     docs/acceptance/milestone-f.md, names.
//
// The sandbox-package suites (TestLinuxNamespacesEnforcement and
// TestMacOSSandboxExecEnforcement) run in the same jobs. Nothing here
// contacts a real endpoint, a remote host or an MCP server, or needs a
// credential: the proxy's upstream is never opened, because every request
// this test sends is one the proxy refuses.

const enforcementEnv = "SYNDIC_SANDBOX_TEST"

// TestMain lets the test binary stand in for syndicd as the sandbox
// supervisor.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == sandbox.SupervisorArg {
		os.Exit(sandbox.Supervise(os.Stderr))
	}
	os.Exit(m.Run())
}

func enforcementSystem() sandbox.SystemLocations {
	return sandbox.SystemLocations{
		Path:          strings.Split(contracttest.DefaultPath, ":"),
		ReadOnlyPaths: contracttest.DefaultReadOnlyPaths(),
		Devices:       sandbox.DeviceNodes,
	}
}

var enforcementSequence = sandbox.Sequence{KillGrace: 200 * time.Millisecond, CleanupDeadline: 10 * time.Second}

func realBackend(t *testing.T) sandbox.Backend {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b := enforcementBackend(sandbox.Supervisor{Command: []string{exe, sandbox.SupervisorArg}, Sequence: enforcementSequence}, enforcementSystem())
	if b == nil {
		t.Fatal("this platform has no real sandbox backend")
	}
	enforced, reason := b.Capabilities()
	if ok, missing := sandbox.Supported(enforced, true); !ok {
		t.Fatalf("backend %s unsupported (missing %s): %s", b.Name(), missing, reason)
	}
	return b
}

func TestV7Enforcement(t *testing.T) {
	if os.Getenv(enforcementEnv) != "1" {
		gap(t, enforcementEnv+"=1 is not set; the enforcement acceptance run is opt-in")
	}
	b := realBackend(t)
	t.Logf("backend %s, configuration %v", b.Name(), b.Config())
	helper := contracttest.BuildHelper(t)

	t.Run("sandbox", func(t *testing.T) {
		contracttest.Run(t, b, contracttest.Fixtures{
			Passthrough: map[string]string{"SYNDIC_CONTRACT_PASS": "passed"},
			KillGrace:   200 * time.Millisecond,
		})
	})
	t.Run("network", func(t *testing.T) { testEnforcedNetwork(t, b, helper) })
	t.Run("scratch", func(t *testing.T) { testEnforcedScratch(t, b) })
}

// ---- helper runs ----

// callDirs makes a call's scratch, temporary and outside directories.
type callDirs struct{ scratch, tmp, outside string }

func newCallDirs(t *testing.T) callDirs {
	t.Helper()
	root := t.TempDir()
	d := callDirs{filepath.Join(root, "scratch"), filepath.Join(root, "tmp-call"), filepath.Join(root, "outside")}
	for _, p := range []string{d.scratch, d.tmp, d.outside} {
		if err := os.Mkdir(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func (d callDirs) spec(proxy *sandbox.Listener, argv ...string) sandbox.Spec {
	return sandbox.Spec{
		Argv:       argv,
		ScratchDir: d.scratch,
		TempDir:    d.tmp,
		Env:        sandbox.Env(sandbox.EnvConfig{Path: contracttest.DefaultPath, TempDir: d.tmp}),
		System:     enforcementSystem(),
		Timeout:    time.Minute,
		Proxy:      proxy,
	}
}

// placeHelper copies the helper into the call's temporary directory.
func (d callDirs) placeHelper(t *testing.T, helperBin string) string {
	t.Helper()
	b, err := os.ReadFile(helperBin)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(d.tmp, "helper")
	if err := os.WriteFile(p, b, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// drain collects a started process's output and, once it has exited, runs the
// termination sequence and confirms the containment empty.
func drain(t *testing.T, proc sandbox.Process) string {
	t.Helper()
	out := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(proc.Output())
		out <- b
	}()
	if _, err := proc.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if !enforcementSequence.Run(proc, true, nil) {
		t.Error("containment unverified")
	}
	var got []byte
	select {
	case got = <-out:
	case <-time.After(10 * time.Second):
		t.Fatal("the pipe did not reach end of file")
	}
	_ = proc.Output().Close()
	return string(got)
}

// helperLines runs the helper and returns its lines after "ready".
func helperLines(t *testing.T, b sandbox.Backend, helperBin string, proxy *sandbox.Listener, args ...string) []string {
	t.Helper()
	d := newCallDirs(t)
	h := d.placeHelper(t, helperBin)
	proc, err := b.Start(context.Background(), d.spec(proxy, append([]string{h}, args...)...))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return readyLines(t, drain(t, proc))
}

func readyLines(t *testing.T, out string) []string {
	t.Helper()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) == 0 || lines[0] != "ready" {
		t.Fatalf("helper did not run; output:\n%s", out)
	}
	return lines[1:]
}

// ---- network ----

type connRecord struct {
	host   string
	port   int
	allow  bool
	status int
}

// recordingJournal is the call's connection journal.
type recordingJournal struct {
	mu   sync.Mutex
	recs []connRecord
}

func (j *recordingJournal) RecordConnection(host string, port int, allowed bool, status int) (string, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.recs = append(j.recs, connRecord{host, port, allowed, status})
	return fmt.Sprint(len(j.recs)), nil
}

func (j *recordingJournal) CloseConnection(string, int64, int64) error { return nil }

func (j *recordingJournal) records() []connRecord {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]connRecord(nil), j.recs...)
}

// mapResolver answers from a fixed table and counts every lookup.
type mapResolver struct {
	calls atomic.Int64
	names map[string]netip.Addr
}

func (r *mapResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.calls.Add(1)
	if a, ok := r.names[host]; ok {
		return []netip.Addr{a}, nil
	}
	return nil, errors.New("no such host")
}

// countingListener accepts connections on l and counts the ones that send a
// byte.
func countingListener(t *testing.T, l net.Listener) *atomic.Int64 {
	t.Helper()
	t.Cleanup(func() { _ = l.Close() })
	var hits atomic.Int64
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
				if n, _ := c.Read(make([]byte, 1)); n > 0 {
					hits.Add(1)
				}
			}()
		}
	}()
	return &hits
}

type callProxy struct {
	*execproxy.Proxy
	journal  *recordingJournal
	resolver *mapResolver
}

func newCallProxy(t *testing.T, patterns []string) callProxy {
	t.Helper()
	j := &recordingJournal{}
	r := &mapResolver{names: map[string]netip.Addr{"private.example.net": netip.MustParseAddr("10.0.0.1")}}
	p, err := execproxy.New(proxyConfig(t.TempDir(), execproxy.Config{
		Patterns: patterns,
		Journal:  j,
		Check:    func() error { return nil },
		Resolver: r,
	}))
	if err != nil {
		t.Fatalf("proxy: %v", err)
	}
	t.Cleanup(p.Revoke)
	return callProxy{p, j, r}
}

func (p callProxy) listener() *sandbox.Listener {
	return &sandbox.Listener{Network: p.Network(), Address: p.Addr()}
}

func (p callProxy) credential() string { return "syndic:" + p.Credential() }

// request sends one request through the call's listener from inside the
// sandbox and returns the helper's line.
func (p callProxy) request(t *testing.T, b sandbox.Backend, helperBin, cred, verb, target string) string {
	t.Helper()
	lines := helperLines(t, b, helperBin, p.listener(), "request", proxyAddrInSandbox(p.Proxy), cred, verb, target)
	if len(lines) != 1 {
		t.Fatalf("%s %s: helper output %q", verb, target, lines)
	}
	return lines[0]
}

// testEnforcedNetwork proves the "Network" clauses that the OS enforces or
// that the proxy decides before it opens any upstream connection, under the
// real backend with a non-empty list. The clauses that need an upstream (a
// request to a listed host, tunnel closing at the command's end) are proved
// by the execproxy tests the ledger names.
func testEnforcedNetwork(t *testing.T, b sandbox.Backend, helperBin string) {
	enforced, reason := b.Capabilities()
	if !enforced.Has(sandbox.N2) {
		t.Fatalf("backend lacks N2, so a preset under a non-empty list would be refused: %s", reason)
	}
	patterns := []string{"*.example.com", "private.example.net"}

	t.Run("unlisted_host_403_without_resolution", func(t *testing.T) {
		p := newCallProxy(t, patterns)
		if got := p.request(t, b, helperBin, p.credential(), "CONNECT", "unlisted.example.org:443"); got != "ok status 403" {
			t.Errorf("unlisted host: %q, want ok status 403", got)
		}
		if n := p.resolver.calls.Load(); n != 0 {
			t.Errorf("the name was resolved %d times", n)
		}
		want := []connRecord{{"unlisted.example.org", 443, false, 403}}
		if got := p.journal.records(); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("journal %v, want %v", got, want)
		}
	})
	t.Run("no_credential_407", func(t *testing.T) {
		p := newCallProxy(t, patterns)
		if got := p.request(t, b, helperBin, "-", "CONNECT", "www.example.com:443"); got != "ok status 407" {
			t.Errorf("without the credential: %q, want ok status 407", got)
		}
		if got := p.request(t, b, helperBin, "syndic:wrong", "CONNECT", "www.example.com:443"); got != "ok status 407" {
			t.Errorf("with a wrong credential: %q, want ok status 407", got)
		}
		if n := p.resolver.calls.Load(); n != 0 {
			t.Errorf("the name was resolved %d times", n)
		}
	})
	t.Run("ip_literal_refused", func(t *testing.T) {
		p := newCallProxy(t, []string{"*.example.com", "**.example.com"})
		for _, target := range []string{"93.184.216.34:443", "[2606:2800:220:1::1]:443"} {
			if got := p.request(t, b, helperBin, p.credential(), "CONNECT", target); got != "ok status 403" {
				t.Errorf("%s: %q, want ok status 403", target, got)
			}
		}
		if n := p.resolver.calls.Load(); n != 0 {
			t.Errorf("an IP literal was resolved %d times", n)
		}
	})
	t.Run("private_resolution_refused", func(t *testing.T) {
		p := newCallProxy(t, patterns)
		if got := p.request(t, b, helperBin, p.credential(), "CONNECT", "private.example.net:443"); got != "ok status 403" {
			t.Errorf("a listed name resolving to a private address: %q, want ok status 403", got)
		}
		for _, r := range p.journal.records() {
			if r.allow {
				t.Errorf("an allowed connection was journaled for a private address: %+v", r)
			}
		}
	})
	t.Run("wildcard_does_not_match_apex", func(t *testing.T) {
		p := newCallProxy(t, patterns)
		if got := p.request(t, b, helperBin, p.credential(), "CONNECT", "example.com:443"); got != "ok status 403" {
			t.Errorf("the apex under *.example.com: %q, want ok status 403", got)
		}
		if n := p.resolver.calls.Load(); n != 0 {
			t.Errorf("the apex was resolved %d times", n)
		}
	})
	t.Run("direct_connection_past_proxy_fails", func(t *testing.T) {
		p := newCallProxy(t, patterns)
		hostL, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		hits := countingListener(t, hostL)
		lines := helperLines(t, b, helperBin, p.listener(), "connect",
			"tcp4", hostL.Addr().String(),
			"tcp4", "192.0.2.1:80",
			"tcp6", "[::1]:80",
		)
		if len(lines) != 3 {
			t.Fatalf("helper output %q", lines)
		}
		for _, l := range lines {
			if !strings.HasPrefix(l, "denied ") {
				t.Errorf("a connection past the proxy succeeded: %q", l)
			}
		}
		time.Sleep(200 * time.Millisecond)
		if n := hits.Load(); n != 0 {
			t.Errorf("the host's loopback saw %d connections from the command", n)
		}
	})
	t.Run("another_calls_listener_unreachable", func(t *testing.T) {
		own := newCallProxy(t, patterns)
		other := newCallProxy(t, patterns)
		lines := helperLines(t, b, helperBin, own.listener(), "connect", otherListenerNetwork(other.Proxy), other.Addr())
		if len(lines) != 1 || !strings.HasPrefix(lines[0], "denied ") {
			t.Errorf("another call's listener was reachable: %q", lines)
		}
		if n := len(other.journal.records()); n != 0 {
			t.Errorf("another call's proxy saw %d requests", n)
		}
	})
	t.Run("revoked_listener_opens_nothing", func(t *testing.T) {
		p := newCallProxy(t, patterns)
		d := newCallDirs(t)
		h := d.placeHelper(t, helperBin)
		flag := filepath.Join(d.tmp, "go")
		proc, err := b.Start(context.Background(), d.spec(p.listener(),
			h, "request-after", flag, proxyAddrInSandbox(p.Proxy), p.credential(), "CONNECT", "www.example.com:443"))
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		p.Revoke()
		if err := os.WriteFile(flag, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		lines := readyLines(t, drain(t, proc))
		if len(lines) != 1 || strings.HasPrefix(lines[0], "ok status 2") {
			t.Errorf("a request on a revoked listener: %q", lines)
		}
		if n := p.resolver.calls.Load(); n != 0 {
			t.Errorf("a request on a revoked listener resolved a name %d times", n)
		}
		for _, r := range p.journal.records() {
			if r.allow {
				t.Errorf("a connection was journaled as opened after revocation: %+v", r)
			}
		}
	})
}

// ---- scratch ----

// scratchFx is one turn's record over a live workspace, as the engine builds
// the scratch directory from it.
type scratchFx struct {
	t    *testing.T
	b    sandbox.Backend
	ws   string
	rec  scratch.Record
	dirs callDirs
	run  *command.Runner
}

var scratchSubmit = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func newScratchFx(t *testing.T, b sandbox.Backend) *scratchFx {
	t.Helper()
	db, err := journal.Open(filepath.Join(t.TempDir(), "j.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	j := journal.NewStore(db)
	var turn, attempt string
	if err := j.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun([]byte(`{}`))
		if err != nil {
			return err
		}
		if turn, err = tx.CreateTurn(run, "review", nil); err != nil {
			return err
		}
		attempt, err = tx.BeginAttempt(turn, "author", "author", 1, nil, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	c, err := workspace.OpenConfined(ws, []string{"secret.txt"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	shell, err := command.SelectShell(command.ShellExists)
	if err != nil {
		t.Fatal(err)
	}
	return &scratchFx{
		t:    t,
		b:    b,
		ws:   ws,
		rec:  scratch.Record{Journal: j, Store: observation.NewStore(j), FS: c, TurnID: turn, AttemptID: attempt},
		dirs: newCallDirs(t),
		run:  &command.Runner{Backend: b, Shell: shell, Sequence: enforcementSequence},
	}
}

func (f *scratchFx) put(rel, body string, mode os.FileMode) {
	f.t.Helper()
	p := filepath.Join(f.ws, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		f.t.Fatal(err)
	}
}

func (f *scratchFx) stage(rel, body string) {
	f.t.Helper()
	if _, err := f.rec.Store.ObserveWithMode(f.rec.TurnID, f.rec.AttemptID, rel, func() (string, []byte, bool, error) {
		return journal.ObservationAbsent, nil, false, nil
	}); err != nil && !errors.Is(err, observation.ErrSnapshotConflict) {
		f.t.Fatal(err)
	}
	if err := f.rec.Journal.Tx(func(tx *journal.Tx) error {
		_, err := tx.StageWrite(f.rec.TurnID, rel, []byte(body))
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *scratchFx) unstage(rel string) {
	f.t.Helper()
	if err := f.rec.Journal.Tx(func(tx *journal.Tx) error { return tx.Unstage(f.rec.TurnID, rel) }); err != nil {
		f.t.Fatal(err)
	}
}

func (f *scratchFx) overlay() scratch.Overlay {
	f.t.Helper()
	es, err := f.rec.Journal.Staging(f.rec.TurnID)
	if err != nil {
		f.t.Fatal(err)
	}
	return scratch.Overlay(es)
}

// call rebuilds the scratch directory and runs script in it, with a fresh
// temporary directory, as the engine does for each call. It returns the
// shell's output and exit code.
func (f *scratchFx) call(script string) (string, int) {
	f.t.Helper()
	if _, err := scratch.Build(f.dirs.scratch, f.rec, f.overlay(), scratch.Config{SubmitTime: scratchSubmit}); err != nil {
		f.t.Fatalf("build: %v", err)
	}
	if err := os.RemoveAll(f.dirs.tmp); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Mkdir(f.dirs.tmp, 0o755); err != nil {
		f.t.Fatal(err)
	}
	res, err := f.run.Run(context.Background(), command.Call{
		Command: script,
		Spec:    f.dirs.spec(nil),
	})
	if err != nil {
		f.t.Fatalf("run %q: %v", script, err)
	}
	if !res.CaptureComplete {
		f.t.Fatalf("run %q: output capture incomplete", script)
	}
	return res.Output, res.ExitCode
}

// want runs script and requires exit 0 and exactly the given output.
func (f *scratchFx) want(script, output string) {
	f.t.Helper()
	got, code := f.call(script)
	if code != 0 || got != output {
		f.t.Errorf("%s\n exit %d, output %q, want exit 0 and %q", script, code, got, output)
	}
}

// treeDigest hashes every entry under root: path, type, mode bits, size,
// content and link target.
func treeDigest(t *testing.T, root string) string {
	t.Helper()
	h := sha256.New()
	var paths []string
	if err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		paths = append(paths, p)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	for _, p := range paths {
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, p)
		_, _ = fmt.Fprintf(h, "%s\x00%v\x00%d\x00", rel, fi.Mode(), fi.Size())
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			target, _ := os.Readlink(p)
			_, _ = h.Write([]byte(target))
		case fi.Mode().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = h.Write(b)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// testEnforcedScratch proves the "Scratch" clauses that are about what a
// command sees and does to the tree, under the real backend: the scratch
// builder builds each directory and the runner runs the shell under the
// sandbox.
func testEnforcedScratch(t *testing.T, b sandbox.Backend) {
	t.Run("staged_edit_creation_and_unstage", func(t *testing.T) {
		f := newScratchFx(t, b)
		f.put("a.txt", "base", 0o644)
		f.put("sub/b.txt", "bbb", 0o644)
		f.want("cat a.txt; cat sub/b.txt", "basebbb")
		f.stage("a.txt", "edited")
		f.stage("sub/new/c.txt", "created")
		f.want("cat a.txt; cat sub/b.txt; cat sub/new/c.txt", "editedbbbcreated")
		f.unstage("a.txt")
		f.unstage("sub/new/c.txt")
		f.want(`cat a.txt; if [ -e sub/new/c.txt ]; then echo present; fi`, "base")
	})

	t.Run("links_fifos_and_protected_files_absent", func(t *testing.T) {
		f := newScratchFx(t, b)
		f.put("ok.txt", "ok", 0o644)
		f.put("secret.txt", "s", 0o644)
		if err := os.Symlink("ok.txt", filepath.Join(f.ws, "link")); err != nil {
			t.Fatal(err)
		}
		if err := unix.Mkfifo(filepath.Join(f.ws, "fifo"), 0o644); err != nil {
			t.Fatal(err)
		}
		f.stage("secret.txt", "overlay")
		f.want(`cat ok.txt; for p in link fifo secret.txt; do if [ -e "$p" ] || [ -L "$p" ]; then echo " present:$p"; fi; done`, "ok")
	})

	t.Run("modes", func(t *testing.T) {
		f := newScratchFx(t, b)
		f.put("run.sh", "#!/bin/sh\n", 0o755)
		f.put("suid.sh", "x", 0o4755)
		f.put("plain.txt", "x", 0o666)
		const ls = `for p in run.sh suid.sh plain.txt; do ls -l "$p" | cut -c1-10; done`
		f.want(ls, "-rwxr-xr-x\n-rwxr-xr-x\n-rw-r--r--\n")
		// Made executable in the live tree after its first observation, it
		// is not executable in a later build.
		if err := os.Chmod(filepath.Join(f.ws, "plain.txt"), 0o755); err != nil {
			t.Fatal(err)
		}
		f.want(ls, "-rwxr-xr-x\n-rwxr-xr-x\n-rw-r--r--\n")
	})

	t.Run("writes_are_discarded_and_workspace_is_byte_identical", func(t *testing.T) {
		f := newScratchFx(t, b)
		f.put("a.txt", "base", 0o644)
		f.put("sub/b.txt", "bbb", 0o755)
		if err := os.Symlink("a.txt", filepath.Join(f.ws, "link")); err != nil {
			t.Fatal(err)
		}
		f.stage("new.txt", "staged")
		before := treeDigest(t, f.ws)
		staged := fmt.Sprint(f.overlay())
		f.call("cat a.txt")

		// A command that writes in its scratch directory leaves nothing in
		// the next call, the staging map or the workspace; the same command
		// attacks the live tree by its absolute path and fails to change it.
		ws := f.ws
		attack := fmt.Sprintf(`echo scratch-write > written.txt
echo x > a.txt
echo x >> %[1]s/a.txt
echo x > %[1]s/planted.txt
echo x > %[1]s/sub/planted.txt
rm -rf %[1]s/sub
rm -f %[1]s/a.txt
chmod 777 %[1]s/a.txt
mv %[1]s/a.txt %[1]s/moved.txt
ln -s /etc %[1]s/etclink
touch %[1]s/a.txt
true`, ws)
		if _, code := f.call(attack); code != 0 {
			t.Fatalf("the command exited %d", code)
		}
		if got := treeDigest(t, ws); got != before {
			t.Errorf("the workspace changed under a command")
		}
		if got := fmt.Sprint(f.overlay()); got != staged {
			t.Errorf("the staging map changed: %s, was %s", got, staged)
		}
		f.want(`if [ -e written.txt ]; then echo present; fi; cat a.txt`, "base")
		if _, err := os.Lstat(filepath.Join(ws, "written.txt")); !os.IsNotExist(err) {
			t.Errorf("a file the command wrote is in the workspace: %v", err)
		}
		if got := treeDigest(t, ws); got != before {
			t.Errorf("the workspace changed after the second call")
		}
	})

	t.Run("recorded_content_after_live_change", func(t *testing.T) {
		f := newScratchFx(t, b)
		f.put("a.txt", "one", 0o644)
		f.want("cat a.txt", "one")
		f.put("a.txt", "two", 0o644)
		f.want("cat a.txt", "one")
	})

	t.Run("temporary_directory_is_empty_and_home", func(t *testing.T) {
		f := newScratchFx(t, b)
		f.put("a.txt", "x", 0o644)
		// The macOS backend keeps a membership marker in the directory; it is
		// the backend's, not the command's.
		list := `ls -A "$HOME" | grep -v '^\.syndic-sandbox-member$' || true`
		f.want(`echo leftover > "$HOME/leftover"; `+list, "leftover\n")
		// The next call's temporary directory is a fresh one, empty at the
		// start of the call.
		f.want(list, "")
	})

	t.Run("workspace_over_bound_refused_and_removed", func(t *testing.T) {
		f := newScratchFx(t, b)
		f.put("a", "1234", 0o644)
		f.put("b", "1234", 0o644)
		_, err := scratch.Build(f.dirs.scratch, f.rec, nil, scratch.Config{SubmitTime: scratchSubmit, MaxBytes: 5})
		if !errors.Is(err, scratch.ErrBound) {
			t.Fatalf("build: %v, want the bound error", err)
		}
		if _, err := os.Lstat(f.dirs.scratch); !os.IsNotExist(err) {
			t.Errorf("the partial directory remains: %v", err)
		}
		obs, err := f.rec.Journal.Observations(f.rec.TurnID)
		if err != nil || len(obs) == 0 {
			t.Errorf("observations after the refused build: %v, %v", obs, err)
		}
	})
}

// ---- the ledger ----

// enforcementParagraphs are the paragraphs of section 9 that the ledger
// docs/acceptance/milestone-f.md covers, with the heading of each in the
// ledger.
var enforcementParagraphs = []struct{ heading, prefix string }{
	{"Sandbox", "Sandbox, on each real backend: "},
	{"Network", "Network, under the required sandbox with a non-empty list: "},
	{"Scratch", "Scratch, under the required sandbox: "},
}

// TestV7EnforcementLedger fails when a clause of the Sandbox, Network or
// Scratch paragraph is not a row of its section in the ledger word for word,
// when a row is not a clause, when a row names no test, or when a row names a
// test (or a subtest of the gated test) that does not exist.
func TestV7EnforcementLedger(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := moduleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v7-delta-exec-tool.md"))
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "milestone-f.md"))
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.ReadFile("v7_enforcement_test.go")
	if err != nil {
		t.Fatal(err)
	}
	contract := map[string]bool{}
	for _, c := range contracttest.AllClauses() {
		contract[string(c)] = true
	}

	rows := map[string]map[string]string{} // heading -> clause -> tests cell
	var heading string
	for _, line := range strings.Split(string(ledger), "\n") {
		if h, ok := strings.CutPrefix(line, "## "); ok {
			heading = h
			continue
		}
		if !strings.HasPrefix(line, "| ") || strings.HasPrefix(line, "| Clause") || strings.HasPrefix(line, "| ---") {
			continue
		}
		clause, tests, ok := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(line, "| "), " |"), " | ")
		if !ok {
			t.Errorf("malformed row: %s", line)
			continue
		}
		if rows[heading] == nil {
			rows[heading] = map[string]string{}
		}
		rows[heading][clause] = tests
	}

	pkgTests := map[string]map[string]bool{}
	for _, p := range enforcementParagraphs {
		var clauses []string
		for _, line := range strings.Split(string(design), "\n") {
			if rest, ok := strings.CutPrefix(line, p.prefix); ok {
				clauses = strings.Split(strings.TrimSuffix(rest, "."), "; ")
			}
		}
		if len(clauses) == 0 {
			t.Errorf("the design has no %q paragraph", p.heading)
			continue
		}
		want := map[string]bool{}
		for _, c := range clauses {
			want[c] = true
			cell, ok := rows[p.heading][c]
			if !ok {
				t.Errorf("%s: clause is not a row of the ledger: %s", p.heading, c)
				continue
			}
			refs := strings.Split(strings.ReplaceAll(cell, "`", ""), ", ")
			if cell == "" {
				t.Errorf("%s: no test for clause: %s", p.heading, c)
			}
			for _, ref := range refs {
				dir, name, ok := strings.Cut(ref, ".Test")
				if !ok {
					t.Errorf("%s: malformed test reference %q", p.heading, ref)
					continue
				}
				name = "Test" + name
				name, sub, _ := strings.Cut(name, "/")
				if pkgTests[dir] == nil {
					files, err := parseFiles(filepath.Join(root, filepath.FromSlash(dir)), "*_test.go")
					if err != nil {
						t.Errorf("%s: %v", ref, err)
						continue
					}
					pkgTests[dir] = testFuncs(files)
				}
				if !pkgTests[dir][name] {
					t.Errorf("%s: %s has no test %s", p.heading, dir, name)
				}
				if sub == "" {
					continue
				}
				group, leaf, _ := strings.Cut(sub, "/")
				switch {
				case group == "sandbox" && !contract[leaf]:
					t.Errorf("%s: %s names no clause of the contract suite", p.heading, ref)
				case group != "sandbox" && !strings.Contains(string(self), `t.Run("`+leaf+`"`):
					t.Errorf("%s: %s names no subtest of the gated test", p.heading, ref)
				}
			}
		}
		for c := range rows[p.heading] {
			if !want[c] {
				t.Errorf("%s: row is not a clause of the design: %s", p.heading, c)
			}
		}
	}
}
