package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/wire"
)

// The handoff of a reload (v12 delta, sections 4 and 8) is shown with real
// processes: descriptors, the lock and signals cannot be shown with fakes.
// The test binary is the daemon: with daemonProcEnv set it runs the daemon
// as main does, and a reload replaces the image with the same binary and
// the same arguments. Every process is started in its own process group and
// only that group is ever signalled; every wait is bounded.

const (
	daemonProcEnv  = "SYNDICD_TEST_DAEMON"
	startLogEnv    = "SYNDICD_TEST_STARTLOG"
	socketEnv      = "SYNDICD_TEST_SOCKET"
	gateEnv        = "SYNDICD_TEST_GATE"
	holdCheckEnv   = "SYNDICD_TEST_HOLD_CHECK"
	procTestBudget = 90 * time.Second
)

// startRecord is what each image of the daemon logs before it runs.
type startRecord struct {
	PID           int               `json:"pid"`
	FDs           map[string]string `json:"fds"`
	SigBlk        string            `json:"sig_blk"`
	SocketPresent bool              `json:"socket_present"`
	HadReloadID   bool              `json:"had_reload_id"`
	HadLockFD     bool              `json:"had_lock_fd"`
	Args          []string          `json:"args"`
}

// daemonProcess is the body of a test binary run as the daemon.
func daemonProcess() int {
	for _, a := range os.Args[1:] {
		if a == "-check" || a == "--check" {
			return runAsCheck()
		}
	}
	rec := startRecord{PID: os.Getpid(), FDs: map[string]string{}, Args: os.Args}
	if entries, err := os.ReadDir("/proc/self/fd"); err == nil {
		for _, e := range entries {
			target, err := os.Readlink("/proc/self/fd/" + e.Name())
			// The Go runtime opens its own descriptor on the cgroup limits.
			if err != nil || strings.HasPrefix(target, "/proc/") || strings.HasPrefix(target, "/sys/fs/cgroup/") {
				continue
			}
			// A close-on-exec descriptor is the runtime's own (its poller,
			// opened lazily), not one inherited across the replacement.
			if n, err := strconv.Atoi(e.Name()); err == nil {
				if flags, err := unix.FcntlInt(uintptr(n), unix.F_GETFD, 0); err == nil && flags&unix.FD_CLOEXEC != 0 {
					continue
				}
			}
			rec.FDs[e.Name()] = target
		}
	}
	if status, err := os.ReadFile("/proc/self/status"); err == nil {
		for _, line := range strings.Split(string(status), "\n") {
			if v, ok := strings.CutPrefix(line, "SigBlk:"); ok {
				rec.SigBlk = strings.TrimSpace(v)
			}
		}
	}
	if sock := os.Getenv(socketEnv); sock != "" {
		_, err := os.Lstat(sock)
		rec.SocketPresent = err == nil
	}
	_, rec.HadReloadID = os.LookupEnv(reloadIDEnv)
	_, rec.HadLockFD = os.LookupEnv(reloadLockFDEnv)
	if path := os.Getenv(startLogEnv); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			line, _ := json.Marshal(rec)
			_, _ = f.Write(append(line, '\n'))
			_ = f.Close()
		}
	}
	if gate := os.Getenv(gateEnv); gate != "" {
		beforeReplaceHook = func() {
			for deadline := time.Now().Add(procTestBudget); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(gate); err == nil {
					return
				}
			}
		}
	}
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	return run(os.Args[1:], os.Stdout, os.Stderr, sig)
}

// runAsCheck is a test binary run as the check child of a reload: it logs
// nothing, and holds the backend's support probe when the test asks.
func runAsCheck() int {
	if os.Getenv(holdCheckEnv) != "" {
		backendConstructor = holdingBackend
	}
	return run(os.Args[1:], os.Stdout, os.Stderr, make(chan os.Signal))
}

// procDaemon is the daemon as a process.
type procDaemon struct {
	t       *testing.T
	d       *daemon
	exe     string
	cmd     *exec.Cmd
	exited  chan struct{}
	code    int
	stdout  string
	stderr  string
	startLg string
	gate    string
	tmp     string
}

type procOptions struct {
	gate      bool
	holdCheck bool
}

// startProcDaemon starts the daemon as a process on a copy of the test binary,
// so that a test can remove or replace the executable.
func startProcDaemon(t *testing.T, d *daemon, opts procOptions) *procDaemon {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("no process groups")
	}
	dir := t.TempDir()
	p := &procDaemon{t: t, d: d, exe: filepath.Join(dir, "syndicd-under-test"), exited: make(chan struct{})}
	src, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	dst, err := os.OpenFile(p.exe, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	_ = src.Close()
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	p.stdout = filepath.Join(dir, "stdout")
	p.stderr = filepath.Join(dir, "stderr")
	p.startLg = filepath.Join(dir, "starts.jsonl")
	p.gate = filepath.Join(dir, "gate")
	p.tmp = filepath.Join(dir, "tmp")
	if err := os.Mkdir(p.tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(p.stdout)
	if err != nil {
		t.Fatal(err)
	}
	errf, err := os.Create(p.stderr)
	if err != nil {
		t.Fatal(err)
	}
	paths := d.lockPaths()
	p.cmd = exec.Command(p.exe,
		"--roster", d.rosterPath, "--journal", d.journalPath, "--secrets-dir", d.secretsDir)
	p.cmd.Env = append(os.Environ(),
		daemonProcEnv+"=1", startLogEnv+"="+p.startLg, socketEnv+"="+paths.Socket, "TMPDIR="+p.tmp)
	if opts.gate {
		p.cmd.Env = append(p.cmd.Env, gateEnv+"="+p.gate)
	}
	if opts.holdCheck {
		p.cmd.Env = append(p.cmd.Env, holdCheckEnv+"=1")
	}
	p.cmd.Stdout, p.cmd.Stderr = out, errf
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = out.Close()
	_ = errf.Close()
	go func() {
		err := p.cmd.Wait()
		var ee *exec.ExitError
		switch {
		case err == nil:
		case errors.As(err, &ee):
			p.code = ee.ExitCode()
		default:
			p.code = -1
		}
		close(p.exited)
	}()
	t.Cleanup(func() {
		// Only the group this test started.
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		select {
		case <-p.exited:
		case <-time.After(10 * time.Second):
		}
	})
	return p
}

func (d *daemon) lockPaths() lockfile.Paths {
	paths, err := lockfile.Resolve(func(key string) string {
		if key == "XDG_RUNTIME_DIR" {
			return d.runtimeDir
		}
		return ""
	}, os.Getenv("HOME"))
	if err != nil {
		d.t.Fatal(err)
	}
	return paths
}

func (p *procDaemon) read(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

// hello dials the engine and returns its hello, or false when no engine
// answers.
func (p *procDaemon) hello() (wire.HelloReply, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := client.Dial(ctx, p.d.lockPaths().Socket, "test", "1.0")
	if err != nil {
		return wire.HelloReply{}, false
	}
	defer func() { _ = c.Close() }()
	return c.Hello(), true
}

// waitHello waits for an engine whose hello satisfies ok.
func (p *procDaemon) waitHello(ok func(wire.HelloReply) bool) wire.HelloReply {
	p.t.Helper()
	deadline := time.Now().Add(procTestBudget)
	for time.Now().Before(deadline) {
		select {
		case <-p.exited:
			p.t.Fatalf("daemon exited %d: stderr %q", p.code, p.read(p.stderr))
		default:
		}
		if h, up := p.hello(); up && ok(h) {
			return h
		}
		time.Sleep(20 * time.Millisecond)
	}
	p.t.Fatalf("no engine in time: stderr %q", p.read(p.stderr))
	return wire.HelloReply{}
}

// waitNoEngine waits until no engine answers: an admitted reload has closed
// the listener and removed the socket file. The journal is not read meanwhile,
// since the running engine writes it.
func (p *procDaemon) waitNoEngine() {
	p.t.Helper()
	waitFor(p.t, func() bool {
		_, up := p.hello()
		return !up
	})
}

func (p *procDaemon) waitStarted() wire.HelloReply {
	p.t.Helper()
	return p.waitHello(func(h wire.HelloReply) bool { return h.State == "started" && h.ReloadID == "" })
}

func (p *procDaemon) waitExit() int {
	p.t.Helper()
	select {
	case <-p.exited:
		return p.code
	case <-time.After(procTestBudget):
		p.t.Fatalf("daemon did not exit: stderr %q", p.read(p.stderr))
		return -1
	}
}

func (p *procDaemon) signal(sig syscall.Signal) {
	p.t.Helper()
	if err := syscall.Kill(p.cmd.Process.Pid, sig); err != nil {
		p.t.Fatal(err)
	}
}

func (p *procDaemon) starts() []startRecord {
	var recs []startRecord
	sc := bufio.NewScanner(strings.NewReader(p.read(p.startLg)))
	for sc.Scan() {
		var r startRecord
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			p.t.Fatal(err)
		}
		recs = append(recs, r)
	}
	return recs
}

func (p *procDaemon) reload(force bool) (wire.ReloadAcceptedReply, error) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), procTestBudget)
	defer cancel()
	c, err := client.Dial(ctx, p.d.lockPaths().Socket, "test", "1.0")
	if err != nil {
		p.t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	reply, err := c.Reload(ctx, force)
	var werr *wire.Error
	if errors.As(err, &werr) && werr.Detail != nil {
		err = fmt.Errorf("%w (detail %s)", err, *werr.Detail)
	}
	return reply, err
}

// kinds returns the kinds of the journal's events and the decoded events of
// kind.
func (p *procDaemon) eventsOf(kind string) []json.RawMessage {
	p.t.Helper()
	var out []json.RawMessage
	for _, ev := range p.d.events() {
		if ev.Kind == kind {
			out = append(out, ev.Data)
		}
	}
	return out
}

func reloadIDOf(t *testing.T, ev json.RawMessage) string {
	t.Helper()
	var body struct {
		ReloadID string `json:"reload_id"`
	}
	if err := json.Unmarshal(ev, &body); err != nil {
		t.Fatal(err)
	}
	return body.ReloadID
}

func newProcDaemonDirs(t *testing.T) *daemon {
	t.Helper()
	cs := newChatServer(t, nil)
	t.Cleanup(cs.Close)
	return newDaemonDirs(t, daemonRoster(cs.URL, "", false))
}

// newProcDaemonDirsWithExec is the same for a roster with an exec preset, whose
// check runs the backend's support probe.
func newProcDaemonDirsWithExec(t *testing.T) *daemon {
	t.Helper()
	cs := newChatServer(t, nil)
	t.Cleanup(cs.Close)
	return newDaemonDirs(t, execRosterOver(cs.URL, ""))
}

// TestReloadReplacesTheImageUnderTheLock covers the handoff of an edited
// roster and of an unchanged one, as a real process: the process identifier
// is the same, the lock is held at every instant, exactly the standard
// descriptors and the lock are inherited, the socket file is absent when the
// new image starts, the signals are unblocked, the holder record is
// rewritten, and engine_stopping and engine_started carry the reload_id.
func TestReloadReplacesTheImageUnderTheLock(t *testing.T) {
	d := newProcDaemonDirs(t)
	p := startProcDaemon(t, d, procOptions{})
	first := p.waitStarted()
	paths := d.lockPaths()
	holder1, err := lockfile.ReadHolder(paths.Lock)
	if err != nil || holder1.PID != p.cmd.Process.Pid {
		t.Fatalf("holder %+v, %v; want pid %d", holder1, err, p.cmd.Process.Pid)
	}

	// A second engine started in a loop throughout never acquires the lock.
	var acquired atomic.Int32
	stopProbe := make(chan struct{})
	var probe sync.WaitGroup
	probe.Add(1)
	go func() {
		defer probe.Done()
		for {
			select {
			case <-stopProbe:
				return
			default:
			}
			if l, err := lockfile.Acquire(paths.Lock, time.Now()); err == nil {
				acquired.Add(1)
				_ = l.Release()
			}
			time.Sleep(time.Millisecond)
		}
	}()

	// The roster is edited to another valid one before the first reload.
	if err := os.WriteFile(d.rosterPath, []byte(daemonRoster("http://localhost:11434/v1", "3s", false)), 0o600); err != nil {
		t.Fatal(err)
	}
	reply, err := p.reload(false)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reply.RunID != first.RunID || len(reply.ReloadID) != 32 {
		t.Fatalf("reply %+v, first run %s", reply, first.RunID)
	}
	second := p.waitHello(func(h wire.HelloReply) bool { return h.ReloadID == reply.ReloadID && h.State == "started" })
	if second.RunID == first.RunID {
		t.Fatal("the new run has the old run's identifier")
	}
	if second.RosterFileSHA256 != reply.RosterFileSHA256 || second.RosterFileSHA256 == first.RosterFileSHA256 {
		t.Fatalf("roster file hash %s, accepted %s, first %s", second.RosterFileSHA256, reply.RosterFileSHA256, first.RosterFileSHA256)
	}
	holder2, err := lockfile.ReadHolder(paths.Lock)
	if err != nil || holder2.PID != holder1.PID || !holder2.StartedAt.After(holder1.StartedAt) {
		t.Fatalf("holder after %+v, before %+v, %v", holder2, holder1, err)
	}

	// A second reload, of the unchanged file, works the same way.
	again, err := p.reload(false)
	if err != nil {
		t.Fatalf("second reload: %v", err)
	}
	third := p.waitHello(func(h wire.HelloReply) bool { return h.ReloadID == again.ReloadID && h.State == "started" })
	if third.RunID == second.RunID || third.RosterFileSHA256 != second.RosterFileSHA256 || again.ReloadID == reply.ReloadID {
		t.Fatalf("unchanged reload: %+v after %+v (reply %+v)", third, second, again)
	}

	close(stopProbe)
	probe.Wait()
	if n := acquired.Load(); n != 0 {
		t.Fatalf("the lock was acquired %d times across the reloads", n)
	}

	starts := p.starts()
	if len(starts) != 3 {
		t.Fatalf("%d images started, want 3: %+v", len(starts), starts)
	}
	for i, s := range starts {
		if s.PID != p.cmd.Process.Pid {
			t.Fatalf("image %d has pid %d, want %d", i, s.PID, p.cmd.Process.Pid)
		}
		if i == 0 {
			if s.HadReloadID || s.HadLockFD {
				t.Fatalf("the first image was handed %+v", s)
			}
			continue
		}
		if !s.HadReloadID || !s.HadLockFD {
			t.Fatalf("image %d was handed no additions: %+v", i, s)
		}
		if s.SocketPresent {
			t.Fatalf("image %d found the socket file", i)
		}
		if strings.Trim(s.SigBlk, "0") != "" {
			t.Fatalf("image %d has signals blocked: %s", i, s.SigBlk)
		}
		lockFDs := 0
		for fd, target := range s.FDs {
			switch {
			case fd == "0" || fd == "1" || fd == "2":
			case target == paths.Lock:
				lockFDs++
			default:
				t.Fatalf("image %d inherited descriptor %s -> %s", i, fd, target)
			}
		}
		if lockFDs != 1 {
			t.Fatalf("image %d inherited the lock %d times: %v", i, lockFDs, s.FDs)
		}
	}
	if lines := strings.Count(p.read(p.stdout), "\n"); lines != 3 {
		t.Fatalf("%d startup lines on the one standard output, want 3:\n%s", lines, p.read(p.stdout))
	}

	p.signal(syscall.SIGTERM)
	if code := p.waitExit(); code != 0 {
		t.Fatalf("exit %d: %s", code, p.read(p.stderr))
	}
	if !d.lockFree() {
		t.Fatal("the lock is held after the daemon exited")
	}
	stopping, started := p.eventsOf(wire.EventKindEngineStopping), p.eventsOf(wire.EventKindEngineStarted)
	if len(started) != 3 || len(stopping) != 3 {
		t.Fatalf("%d engine_started, %d engine_stopping; want 3 each", len(started), len(stopping))
	}
	if reloadIDOf(t, started[0]) != "" || reloadIDOf(t, stopping[0]) != reply.ReloadID ||
		reloadIDOf(t, started[1]) != reply.ReloadID || reloadIDOf(t, stopping[1]) != again.ReloadID ||
		reloadIDOf(t, started[2]) != again.ReloadID || reloadIDOf(t, stopping[2]) != "" {
		t.Fatalf("reload ids do not follow the reloads:\n%s\n%s", started, stopping)
	}
}

// TestReloadCompletesWhenTheRequestingClientDisconnects closes the connection
// once the reload is admitted, before the client has read the reply.
func TestReloadCompletesWhenTheRequestingClientDisconnects(t *testing.T) {
	d := newProcDaemonDirs(t)
	p := startProcDaemon(t, d, procOptions{})
	first := p.waitStarted()

	// The client asks and never reads: it goes away once the request has
	// been admitted, with its reply unread.
	conn, err := net.Dial("unix", d.lockPaths().Socket)
	if err != nil {
		t.Fatal(err)
	}
	w, r := wire.NewWriter(conn), wire.NewReader(conn)
	hello, _ := wire.NewRequest("", wire.RequestHello, wire.HelloRequest{Client: "test", ClientVersion: "1", Protocol: wire.ProtocolVersion})
	req, _ := wire.NewRequest("rl", wire.RequestReload, wire.ReloadRequest{})
	if err := w.Write(hello); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(); err != nil {
		t.Fatal(err)
	}
	if err := w.Write(req); err != nil {
		t.Fatal(err)
	}
	p.waitNoEngine()
	_ = conn.Close()

	second := p.waitHello(func(h wire.HelloReply) bool { return h.ReloadID != "" && h.State == "started" })
	if second.RunID == first.RunID {
		t.Fatal("no new run")
	}
	p.signal(syscall.SIGTERM)
	if code := p.waitExit(); code != 0 {
		t.Fatalf("exit %d: %s", code, p.read(p.stderr))
	}
	stopping := p.eventsOf(wire.EventKindEngineStopping)
	if len(stopping) != 2 || reloadIDOf(t, stopping[0]) != second.ReloadID {
		t.Fatalf("engine_stopping events %s", stopping)
	}
}

// TestReloadWhoseReplacementFailsReleasesTheLock removes the executable after
// admission: the process releases the lock, exits non-zero with the reason,
// and a manual start succeeds.
func TestReloadWhoseReplacementFailsReleasesTheLock(t *testing.T) {
	d := newProcDaemonDirs(t)
	p := startProcDaemon(t, d, procOptions{gate: true})
	p.waitStarted()
	if _, err := p.reload(false); err != nil {
		t.Fatalf("reload: %v", err)
	}
	// The old image is held in the handoff, past admission and the stop.
	p.waitNoEngine()
	if err := os.Remove(p.exe); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := p.waitExit(); code == 0 {
		t.Fatal("exit 0 after a failed replacement")
	}
	if msg := p.read(p.stderr); !strings.Contains(msg, "reload: execute "+p.exe) {
		t.Fatalf("stderr %q does not give the reason", msg)
	}
	if !d.lockFree() {
		t.Fatal("the lock is held after the failed replacement")
	}
	if _, err := os.Lstat(d.lockPaths().Socket); err == nil {
		t.Fatal("the socket file remains")
	}
	// A manual start succeeds.
	d.start()
	d.sig <- syscall.SIGTERM
	if code := d.wait(30 * time.Second); code != 0 {
		t.Fatalf("manual start exit %d: %s", code, d.stderr.String())
	}
}

// waitFor polls cond within the test budget.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(procTestBudget); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal("condition not met in time")
}

// TestSignalAfterAdmissionCancelsTheReplacement: one signal between
// admission and the replacement ends the process after the stop with no new
// run; a second exits at once.
func TestSignalAfterAdmissionCancelsTheReplacement(t *testing.T) {
	for _, tc := range []struct {
		name    string
		signals int
		code    int
	}{{"one", 1, 0}, {"two", 2, 130}} {
		t.Run(tc.name, func(t *testing.T) {
			d := newProcDaemonDirs(t)
			p := startProcDaemon(t, d, procOptions{gate: true})
			p.waitStarted()
			if _, err := p.reload(false); err != nil {
				t.Fatalf("reload: %v", err)
			}
			p.waitNoEngine()
			// Two different signals, since pending signals of one kind
			// coalesce.
			for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT}[:tc.signals] {
				p.signal(sig)
			}
			// Both signals are queued before the handoff goes on.
			time.Sleep(200 * time.Millisecond)
			if err := os.WriteFile(p.gate, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if code := p.waitExit(); code != tc.code {
				t.Fatalf("exit %d, want %d: %s", code, tc.code, p.read(p.stderr))
			}
			if n := len(p.starts()); n != 1 {
				t.Fatalf("%d images started, want 1", n)
			}
			if n := len(p.eventsOf(wire.EventKindEngineStarted)); n != 1 {
				t.Fatalf("%d runs started, want 1", n)
			}
			if !d.lockFree() {
				t.Fatal("the lock is held")
			}
		})
	}
}

// TestSignalDuringTheCheckAnswersStopping holds the check child and sends
// SIGTERM: the request is answered stopping, the engine exits and no new run
// starts.
func TestSignalDuringTheCheckAnswersStopping(t *testing.T) {
	d := newProcDaemonDirsWithExec(t)
	p := startProcDaemon(t, d, procOptions{holdCheck: true})
	p.waitStarted()
	type result struct {
		reply wire.ReloadAcceptedReply
		err   error
	}
	got := make(chan result, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), procTestBudget)
		defer cancel()
		c, err := client.Dial(ctx, d.lockPaths().Socket, "test", "1.0")
		if err != nil {
			got <- result{err: err}
			return
		}
		defer func() { _ = c.Close() }()
		reply, err := c.Reload(ctx, false)
		got <- result{reply, err}
	}()
	// The check is running when its probe has made its temporary files.
	waitFor(t, func() bool {
		entries, _ := os.ReadDir(p.tmp)
		return len(entries) > 0
	})
	p.signal(syscall.SIGTERM)
	res := <-got
	var werr *wire.Error
	if !errors.As(res.err, &werr) || werr.Code != wire.ErrorCodeStopping {
		t.Fatalf("reload answered %+v, %v; want stopping", res.reply, res.err)
	}
	if code := p.waitExit(); code != 0 {
		t.Fatalf("exit %d: %s", code, p.read(p.stderr))
	}
	if n := len(p.starts()); n != 1 {
		t.Fatalf("%d images started, want 1", n)
	}
}

// TestTakeHandoffRemovesBothAdditions: whatever they say, both are gone from
// the environment, and a descriptor number that cannot be the lock is not
// offered for adoption, so standard input, output and error are never closed.
func TestTakeHandoffRemovesBothAdditions(t *testing.T) {
	id := strings.Repeat("ab", 16)
	for _, tc := range []struct {
		name, id, fd string
		wantID       string
		wantFD       int
	}{
		{"both", id, "7", id, 7},
		{"standard descriptor", id, "2", id, -1},
		{"malformed", "xyz", "seven", "", -1},
		{"absent", "", "", "", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(reloadIDEnv, "")
			t.Setenv(reloadLockFDEnv, "")
			_ = os.Unsetenv(reloadIDEnv)
			_ = os.Unsetenv(reloadLockFDEnv)
			if tc.id != "" {
				_ = os.Setenv(reloadIDEnv, tc.id)
			}
			if tc.fd != "" {
				_ = os.Setenv(reloadLockFDEnv, tc.fd)
			}
			in := takeHandoff()
			if in.reloadID != tc.wantID || in.lockFD != tc.wantFD {
				t.Fatalf("took %+v", in)
			}
			for _, kv := range os.Environ() {
				if strings.HasPrefix(kv, reloadIDEnv+"=") || strings.HasPrefix(kv, reloadLockFDEnv+"=") {
					t.Fatalf("%s remains in the environment", kv)
				}
			}
		})
	}
}

func tempLockPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "engine.lock")
}

// TestAdoptionFallsBackToAnOrdinaryAcquisition: a descriptor that is not the
// lock file is closed and the lock acquired in the ordinary way; one that is
// the lock file but does not hold the lock, while another engine holds it,
// exits as a second engine does.
func TestAdoptionFallsBackToAnOrdinaryAcquisition(t *testing.T) {
	t.Run("not the lock file", func(t *testing.T) {
		path := tempLockPath(t)
		other, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		fd, err := unix.Dup(int(other.Fd()))
		if err != nil {
			t.Fatal(err)
		}
		_ = other.Close()
		lock, why, err := acquireOrAdopt(path, handoffIn{lockFD: fd}, time.Now())
		if err != nil || why == "" {
			t.Fatalf("lock %v, why %q, err %v", lock, why, err)
		}
		defer func() { _ = lock.Release() }()
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil {
			t.Fatal("the descriptor was not closed")
		}
	})
	t.Run("the lock file without the lock, held by another", func(t *testing.T) {
		path := tempLockPath(t)
		holder, err := lockfile.Acquire(path, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = holder.Release() }()
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		fd, err := unix.Dup(int(f.Fd()))
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		_, why, err := acquireOrAdopt(path, handoffIn{lockFD: fd}, time.Now())
		var held *lockfile.HeldError
		if !errors.As(err, &held) || why == "" {
			t.Fatalf("err %v, why %q; want a held error", err, why)
		}
	})
	t.Run("the lock file held through the descriptor", func(t *testing.T) {
		path := tempLockPath(t)
		old, err := lockfile.Acquire(path, time.Now().Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		fd, err := old.PrepareHandoff()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		lock, why, err := acquireOrAdopt(path, handoffIn{lockFD: fd}, now)
		if err != nil || why != "" {
			t.Fatalf("lock %v, why %q, err %v", lock, why, err)
		}
		defer func() { _ = lock.Release() }()
		h, err := lockfile.ReadHolder(path)
		if err != nil || !h.StartedAt.Equal(now) {
			t.Fatalf("holder %+v, %v", h, err)
		}
		if flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != nil || flags&unix.FD_CLOEXEC == 0 {
			t.Fatalf("close-on-exec not set after adoption: %d %v", flags, err)
		}
	})
}

// TestReplaceImageHandsTheLockOn runs the replacement with a stand-in for
// the system call: the lock's descriptor is inheritable only for the call,
// the environment has the two additions on top of the original one, and a
// failure restores close-on-exec and says why.
func TestReplaceImageHandsTheLockOn(t *testing.T) {
	path := tempLockPath(t)
	lock, err := lockfile.Acquire(path, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()

	old := execImage
	defer func() { execImage = old }()
	var gotExe string
	var gotArgv, gotEnv []string
	var inheritable bool
	var fdSeen int
	execImage = func(exe string, argv, env []string) error {
		gotExe, gotArgv, gotEnv = exe, argv, env
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, reloadLockFDEnv+"="); ok {
				fdSeen, _ = strconv.Atoi(v)
			}
		}
		flags, err := unix.FcntlInt(uintptr(fdSeen), unix.F_GETFD, 0)
		inheritable = err == nil && flags&unix.FD_CLOEXEC == 0
		return syscall.ENOENT
	}
	err = replaceImage(lock, replacement{exe: "/nonexistent/syndicd", argv: []string{"syndicd", "--roster", "r"}, env: []string{"A=1"}}, "id123")
	if err == nil || !errors.Is(err, syscall.ENOENT) || !strings.Contains(err.Error(), "/nonexistent/syndicd") {
		t.Fatalf("err %v", err)
	}
	if gotExe != "/nonexistent/syndicd" || strings.Join(gotArgv, " ") != "syndicd --roster r" {
		t.Fatalf("exe %q argv %v", gotExe, gotArgv)
	}
	if want := fmt.Sprint([]string{"A=1", reloadIDEnv + "=id123", reloadLockFDEnv + "=" + strconv.Itoa(fdSeen)}); fmt.Sprint(gotEnv) != want {
		t.Fatalf("env %v, want %s", gotEnv, want)
	}
	if !inheritable {
		t.Fatal("the lock's descriptor was close-on-exec at the replacement")
	}
	if flags, _ := unix.FcntlInt(uintptr(fdSeen), unix.F_GETFD, 0); flags&unix.FD_CLOEXEC == 0 {
		t.Fatal("the descriptor stays inheritable after a failed replacement")
	}
	if err := replaceImage(lock, replacement{}, "id"); err == nil {
		t.Fatal("no executable path accepted")
	}
}

// TestRosterEditedDuringTheStop: the new start reads the file as it is when it
// runs. Edited to another valid roster, it governs the new run, whose
// roster_file_sha256 differs from the one in reload_accepted; edited to an
// invalid one, the process exits non-zero with the refusal, nothing answers,
// the lock is free, and a start after the file is fixed succeeds.
func TestRosterEditedDuringTheStop(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		d := newProcDaemonDirs(t)
		p := startProcDaemon(t, d, procOptions{gate: true})
		first := p.waitStarted()
		reply, err := p.reload(false)
		if err != nil {
			t.Fatalf("reload: %v", err)
		}
		p.waitNoEngine()
		edited := daemonRoster("http://localhost:11434/v1", "4s", false)
		if err := os.WriteFile(d.rosterPath, []byte(edited), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p.gate, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		second := p.waitHello(func(h wire.HelloReply) bool { return h.ReloadID == reply.ReloadID && h.State == "started" })
		if second.RosterFileSHA256 == reply.RosterFileSHA256 || second.RosterFileSHA256 == first.RosterFileSHA256 || second.RunID == first.RunID {
			t.Fatalf("new run %+v, accepted %+v, first %+v", second, reply, first)
		}
		p.signal(syscall.SIGTERM)
		if code := p.waitExit(); code != 0 {
			t.Fatalf("exit %d: %s", code, p.read(p.stderr))
		}
	})
	t.Run("invalid", func(t *testing.T) {
		d := newProcDaemonDirs(t)
		good, err := os.ReadFile(d.rosterPath)
		if err != nil {
			t.Fatal(err)
		}
		p := startProcDaemon(t, d, procOptions{gate: true})
		p.waitStarted()
		if _, err := p.reload(false); err != nil {
			t.Fatalf("reload: %v", err)
		}
		p.waitNoEngine()
		if err := os.WriteFile(d.rosterPath, []byte("this is not [valid toml"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p.gate, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if code := p.waitExit(); code == 0 {
			t.Fatalf("exit 0 with an invalid roster: %s", p.read(p.stderr))
		}
		if _, up := p.hello(); up {
			t.Fatal("an engine answers after the failed start")
		}
		if !d.lockFree() {
			t.Fatal("the lock is held after the failed start")
		}
		if err := os.WriteFile(d.rosterPath, good, 0o600); err != nil {
			t.Fatal(err)
		}
		d.start()
		d.sig <- syscall.SIGTERM
		if code := d.wait(30 * time.Second); code != 0 {
			t.Fatalf("start after the fix exit %d: %s", code, d.stderr.String())
		}
	})
}
