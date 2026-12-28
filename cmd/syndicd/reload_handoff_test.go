package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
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

// lockWatch tries to take the engine's lock, throughout a stretch of a test,
// in three ways at once: lockfile.Acquire in the test's process, a second
// syndicd, and `syndic probe`. None may ever get it.
type lockWatch struct {
	t        *testing.T
	stop     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
	acquired atomic.Int32
	mu       sync.Mutex
	failures []string
	daemons  atomic.Int32
	probes   atomic.Int32
}

// watchLock starts the watch. syndic is the path of a build of the CLI.
func watchLock(t *testing.T, e *procEnv, syndic string) *lockWatch {
	t.Helper()
	w := &lockWatch{t: t, stop: make(chan struct{})}
	// The loops end with the test, however it ends; each attempt is bounded.
	t.Cleanup(w.halt)
	paths := e.paths()
	w.loop(func() {
		if l, err := lockfile.Acquire(paths.Lock, time.Now()); err == nil {
			w.acquired.Add(1)
			_ = l.Release()
		}
	})
	other := filepath.Join(e.dir, "rec-second")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	w.loop(func() {
		// A second engine exits 3, as it does while another holds the lock.
		code, out := runBounded(e.exe, e.args(), e.env(procDirEnv+"="+other))
		w.daemons.Add(1)
		if code != 3 || !strings.Contains(out, "is already running") {
			w.fail("second syndicd: exit %d: %s", code, out)
		}
	})
	probeRoster := probeStubRoster(t, t.TempDir())
	evidenceRoot := t.TempDir()
	w.loop(func() {
		// syndic probe exits 5 when it finds the lock held. Its records are
		// named by the second, so each run has a directory of its own.
		evidence, err := os.MkdirTemp(evidenceRoot, "p")
		if err != nil {
			w.fail("%v", err)
			return
		}
		code, out := runBounded(syndic, []string{"probe", "--roster", probeRoster, "--endpoint", "test-endpoint", "--model", "test-model",
			"--journal", e.journalPath, "--raw-dir", evidence, "--export-dir", evidence, "--skip-calibration", "--skip-overlength"},
			[]string{"XDG_RUNTIME_DIR=" + e.runtimeDir, "HOME=" + e.dir, "PATH=" + os.Getenv("PATH")})
		w.probes.Add(1)
		if code != 5 || !strings.Contains(out, "holds the journal") {
			w.fail("syndic probe: exit %d: %s", code, out)
		}
	})
	return w
}

func (w *lockWatch) loop(f func()) {
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		for {
			select {
			case <-w.stop:
				return
			default:
			}
			f()
		}
	}()
}

func (w *lockWatch) fail(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failures = append(w.failures, strings.TrimSpace(fmt.Sprintf(format, args...)))
}

// halt stops the loops and waits for the attempts they have running.
func (w *lockWatch) halt() {
	w.stopOnce.Do(func() { close(w.stop) })
	w.wg.Wait()
}

// end stops the watch and fails the test if anything took the lock, or if a
// kind of attempt never ran.
func (w *lockWatch) end() {
	w.t.Helper()
	w.halt()
	if n := w.acquired.Load(); n != 0 {
		w.t.Errorf("the lock was acquired %d times in the test's process", n)
	}
	if w.daemons.Load() == 0 || w.probes.Load() == 0 {
		w.t.Errorf("%d second engines and %d probes were started; want some of each", w.daemons.Load(), w.probes.Load())
	}
	for _, f := range w.failures {
		w.t.Error(f)
	}
}

// runBounded runs a process of its own group to its end, within procBudget,
// and returns its exit status and its combined output.
func runBounded(exe string, args, env []string) (int, string) {
	return runBoundedFor(procBudget, exe, args, env)
}

// runBoundedFor is runBounded within limit. The process's group is killed
// when the limit is reached.
func runBoundedFor(limit time.Duration, exe string, args, env []string) (int, string) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	return runUntil(ctx, exe, args, env)
}

// runUntil runs exe with args and env in a process group of its own until
// it exits or ctx ends, when the group is killed, and returns its exit
// status and combined output.
func runUntil(ctx context.Context, exe string, args, env []string) (int, string) {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0, string(out)
	case errors.As(err, &ee):
		return ee.ExitCode(), string(out)
	default:
		return -1, err.Error()
	}
}

// buildLimit bounds a build a test makes.
const buildLimit = 4 * time.Minute

// buildSyndic builds the CLI into a directory of the test.
func buildSyndic(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "syndic")
	if code, msg := runBoundedFor(buildLimit, "go", []string{"build", "-o", out, "github.com/boldfield/syndic/cmd/syndic"}, os.Environ()); code != 0 {
		t.Fatalf("build syndic: exit %d\n%s", code, msg)
	}
	return out
}

// otherBuild is another build of the daemon's test binary, at path, whose
// version is v: a different file, which says which build it is in hello.
func otherBuild(t *testing.T, path, v string) {
	t.Helper()
	ldflags := "-X main.version=" + v + " -X github.com/boldfield/syndic/cmd/syndicd.version=" + v
	if code, msg := runBoundedFor(buildLimit, "go", []string{"test", "-c", "-o", path, "-ldflags", ldflags, "github.com/boldfield/syndic/cmd/syndicd"}, os.Environ()); code != 0 {
		t.Fatalf("build the other daemon: exit %d\n%s", code, msg)
	}
}

func fileHash(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// statOf is the device and inode of the file at path.
func statOf(t *testing.T, path string) (uint64, uint64) {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		t.Fatal(err)
	}
	return uint64(st.Dev), uint64(st.Ino) //nolint:unconvert,gosec // width differs by platform
}

// wantHandedOn asserts what an image started by a reload was given: the
// two additions, exactly standard input, output and error and the lock, no
// socket file, and no blocked signal.
func wantHandedOn(t *testing.T, e *procEnv, p *procDaemon, rec procRecord) {
	t.Helper()
	if !rec.has(reloadIDEnv) || !rec.has(reloadLockFDEnv) {
		t.Errorf("image %d was not given the additions: %v", rec.PID, rec.Env)
	}
	if rec.SocketPresent {
		t.Errorf("image %d found the socket file", rec.PID)
	}
	if len(rec.Blocked) != 0 {
		t.Errorf("image %d started with signals %v blocked", rec.PID, rec.Blocked)
	}
	lockDev, lockIno := statOf(t, e.paths().Lock)
	outDev, outIno := statOf(t, p.stdout)
	errDev, errIno := statOf(t, p.stderr)
	var fds []int
	locks := 0
	for _, fd := range rec.FDs {
		fds = append(fds, fd.FD)
		switch {
		case fd.FD == 1 && (fd.Dev != outDev || fd.Ino != outIno):
			t.Errorf("image %d: standard output is not the first image's", rec.PID)
		case fd.FD == 2 && (fd.Dev != errDev || fd.Ino != errIno):
			t.Errorf("image %d: standard error is not the first image's", rec.PID)
		case fd.FD > 2 && fd.Dev == lockDev && fd.Ino == lockIno:
			locks++
		case fd.FD > 2:
			t.Errorf("image %d inherited descriptor %d, which is not the lock", rec.PID, fd.FD)
		}
	}
	if len(rec.FDs) != 4 || locks != 1 || !slices.Contains(fds, 0) || !slices.Contains(fds, 1) || !slices.Contains(fds, 2) {
		t.Errorf("image %d inherited descriptors %v, want 0, 1, 2 and the lock", rec.PID, rec.FDs)
	}
}

// TestReloadReplacesTheImageUnderTheLock: a reload of a valid edited roster,
// then of the unchanged file. Each is accepted, engine_stopping carries the
// reload_id, the next engine_started and hello carry it with a new run and a
// manifest of the roster on disk, and a subscriber reconnecting from its last
// seq sees both events in order. The process identifier is the same; the
// lock is held at every instant, so that a second syndicd and `syndic probe`
// started in a loop throughout never get it; each new image holds exactly the
// standard descriptors and the lock, found no socket file, and has no signal
// blocked, though the first was started with one blocked; the holder record
// names the same process with a later start time; and every image prints its
// startup line to the one standard output.
func TestReloadReplacesTheImageUnderTheLock(t *testing.T) {
	t.Parallel()
	syndic := buildSyndic(t)
	e := newProcEnv(t, procRoster())
	p := e.start(procOpts{masked: true})
	first := p.waitStarted()
	holder1, err := lockfile.ReadHolder(e.paths().Lock)
	if err != nil || holder1.PID != p.pid() {
		t.Fatalf("holder %+v, %v; want pid %d", holder1, err, p.pid())
	}
	if rec := e.recorded("start"); len(rec) != 1 || !slices.Contains(rec[0].Blocked, int(syscall.SIGUSR1)) {
		t.Fatalf("the first image was not started with SIGUSR1 blocked: %+v", rec)
	}
	watch := watchLock(t, e, syndic)

	// A subscriber is current before the reload.
	sub := p.dial()
	defer func() { _ = sub.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), procBudget)
	defer cancel()
	if _, err := sub.Subscribe(ctx, 0); err != nil {
		t.Fatal(err)
	}
	var lastSeq int64
	for _, ev := range e.events() {
		lastSeq = max(lastSeq, ev.Seq)
	}

	// The roster is edited to another valid one.
	e.writeRoster(daemonRoster(unreachableURL, "3s", false))
	edited := fileHash(t, e.rosterPath)
	reply := p.mustReload(false)
	if reply.RunID != first.RunID || reply.RosterFileSHA256 != edited {
		t.Fatalf("reload_accepted %+v; run %s, file %s", reply, first.RunID, edited)
	}
	// The live subscriber is told the engine is stopping, after the event.
	sawStopping := false
	for {
		f, err := sub.NextEvent(ctx)
		if err != nil {
			var werr *wire.Error
			if !errors.As(err, &werr) || werr.Code != wire.ErrorCodeStopping || !sawStopping {
				t.Fatalf("subscriber: %v after engine_stopping %v", err, sawStopping)
			}
			break
		}
		if f.Kind == wire.EventKindEngineStopping && reloadIDOf(t, f.Body) == reply.ReloadID {
			sawStopping = true
		}
	}
	second := p.waitReloaded(reply.ReloadID)
	if second.RunID == first.RunID || second.RosterFileSHA256 != edited || second.RosterHash == first.RosterHash {
		t.Fatalf("new run %+v after %+v: want a new run of the edited roster", second, first)
	}

	// A subscriber reconnecting from its last seq sees engine_stopping, then
	// engine_started, both with the reload_id.
	again := p.dial()
	if _, err := again.Subscribe(ctx, lastSeq); err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for !slices.Contains(kinds, wire.EventKindEngineStarted) {
		f, err := again.NextEvent(ctx)
		if err != nil {
			t.Fatalf("reconnected subscriber: %v after %v", err, kinds)
		}
		if f.Kind == wire.EventKindEngineStopping || f.Kind == wire.EventKindEngineStarted {
			if id := reloadIDOf(t, f.Body); id != reply.ReloadID {
				t.Fatalf("%s carries reload_id %q, want %q", f.Kind, id, reply.ReloadID)
			}
			kinds = append(kinds, f.Kind)
		}
	}
	_ = again.Close()
	if !slices.Equal(kinds, []string{wire.EventKindEngineStopping, wire.EventKindEngineStarted}) {
		t.Fatalf("reconnected subscriber saw %v", kinds)
	}
	holder2, err := lockfile.ReadHolder(e.paths().Lock)
	if err != nil || holder2.PID != holder1.PID || !holder2.StartedAt.After(holder1.StartedAt) {
		t.Fatalf("holder after %+v, before %+v, %v", holder2, holder1, err)
	}

	// A reload of the unchanged file: a new run, the same roster hash.
	reply2 := p.mustReload(false)
	third := p.waitReloaded(reply2.ReloadID)
	if third.RunID == second.RunID || third.RosterHash != second.RosterHash || third.RosterFileSHA256 != edited || reply2.ReloadID == reply.ReloadID {
		t.Fatalf("unchanged reload: %+v after %+v (reply %+v)", third, second, reply2)
	}
	watch.end()

	starts := e.recorded("start")
	if len(starts) != 3 {
		t.Fatalf("%d images started, want 3", len(starts))
	}
	for i, s := range starts {
		if s.PID != p.pid() {
			t.Fatalf("image %d has pid %d, want %d", i, s.PID, p.pid())
		}
		if i > 0 {
			wantHandedOn(t, e, p, s)
		}
	}
	for _, s := range e.recorded("taken") {
		if s.has(reloadIDEnv) || s.has(reloadLockFDEnv) {
			t.Fatalf("an image kept the additions in its environment: %v", s.Env)
		}
	}
	if lines := strings.Count(p.output(), "\n"); lines != 3 {
		t.Fatalf("%d startup lines on the one standard output, want 3:\n%s", lines, p.output())
	}

	p.stop()
	if !e.lockFree() {
		t.Fatal("the lock is held after the daemon exited")
	}
	stopping, started := e.eventsOf(wire.EventKindEngineStopping), e.eventsOf(wire.EventKindEngineStarted)
	if len(started) != 3 || len(stopping) != 3 {
		t.Fatalf("%d engine_started, %d engine_stopping; want 3 each", len(started), len(stopping))
	}
	if reloadIDOf(t, started[0]) != "" || reloadIDOf(t, stopping[0]) != reply.ReloadID ||
		reloadIDOf(t, started[1]) != reply.ReloadID || reloadIDOf(t, stopping[1]) != reply2.ReloadID ||
		reloadIDOf(t, started[2]) != reply2.ReloadID || reloadIDOf(t, stopping[2]) != "" {
		t.Fatalf("reload ids do not follow the reloads:\n%s\n%s", started, stopping)
	}
}

// TestReloadCompletesWhenTheRequestingClientDisconnects: the client goes away
// once the reload is admitted, before its reply is written (the daemon holds
// the reply until the client has gone). The reload completes.
func TestReloadCompletesWhenTheRequestingClientDisconnects(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	p := e.start(procOpts{env: []string{procReplyEnv + "=after_gone"}})
	first := p.waitStarted()

	conn, err := net.Dial("unix", e.paths().Socket)
	if err != nil {
		t.Fatal(err)
	}
	w, r := wire.NewWriter(conn), wire.NewReader(conn)
	hello, _ := wire.NewRequest("h", wire.RequestHello, wire.HelloRequest{Client: "test", ClientVersion: "1", Protocol: wire.ProtocolVersion, Features: []string{wire.FeatureTurns}})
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
	// Admitted: engine_stopping with a reload_id is journaled. The client
	// goes away before its reply is written.
	waitFor(t, func() bool {
		for _, ev := range e.eventsOf(wire.EventKindEngineStopping) {
			if reloadIDOf(t, ev) != "" {
				return true
			}
		}
		return false
	})
	_ = conn.Close()

	second := p.waitHello(func(h wire.HelloReply) bool { return h.ReloadID != "" && h.State == "started" })
	if second.RunID == first.RunID {
		t.Fatal("no new run")
	}
	if n := len(e.recorded("client-gone")); n != 1 {
		t.Fatalf("the reply was held for a client that left %d times, want once", n)
	}
	p.stop()
	stopping := e.eventsOf(wire.EventKindEngineStopping)
	if len(stopping) != 2 || reloadIDOf(t, stopping[0]) != second.ReloadID {
		t.Fatalf("engine_stopping events %s", stopping)
	}
}

// TestReloadWhoseReplacementFailsReleasesTheLock removes the executable after
// admission: the process releases the lock and exits non-zero with the
// reason, and a manual start succeeds.
func TestReloadWhoseReplacementFailsReleasesTheLock(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	gate := filepath.Join(e.records, "gate")
	p := e.start(procOpts{env: []string{procGateEnv + "=" + gate}})
	p.waitStarted()
	p.mustReload(false)
	// The old image is held in the handoff, its stop complete and its
	// clients closed.
	p.waitRole("gated", 1)
	if err := os.Remove(e.exe); err != nil {
		t.Fatal(err)
	}
	e.touch("gate")
	if code := p.exitCode(); code != 1 {
		t.Fatalf("exit %d after a failed replacement, want 1: %s", code, p.errors())
	}
	if msg := p.errors(); !strings.Contains(msg, "reload: execute ") || !strings.Contains(msg, filepath.Join("bin", "syndicd")) {
		t.Fatalf("stderr %q does not give the reason", msg)
	}
	if !e.lockFree() {
		t.Fatal("the lock is held after the failed replacement")
	}
	if _, err := os.Lstat(e.paths().Socket); err == nil {
		t.Fatal("the socket file remains")
	}
	if n := len(e.recorded("start")); n != 1 {
		t.Fatalf("%d images started, want 1", n)
	}
	// A manual start succeeds.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Link(self, e.exe); err != nil {
		copyFile(t, self, e.exe)
	}
	manual := e.start(procOpts{})
	manual.waitStarted()
	manual.stop()
}

// TestReloadStartsTheBuildThatReplacedTheExecutable: the executable is
// replaced after admission by another valid build, one linked with another
// version. That build starts in the same process and the reload is
// confirmed: hello carries the reload_id and the other build's version.
func TestReloadStartsTheBuildThatReplacedTheExecutable(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	const otherVersion = "k09-other-build"
	next := e.exe + ".new"
	otherBuild(t, next, otherVersion)
	if same, err := sameFile(next, e.exe); err != nil || same || fileHash(t, next) == fileHash(t, e.exe) {
		t.Fatalf("the other build is not another file: same %v, %v", same, err)
	}
	gate := filepath.Join(e.records, "gate")
	p := e.start(procOpts{env: []string{procGateEnv + "=" + gate}})
	first := p.waitStarted()
	if first.EngineVersion != version {
		t.Fatalf("the first image is version %q, want %q", first.EngineVersion, version)
	}
	reply := p.mustReload(false)
	p.waitRole("gated", 1)
	if err := os.Rename(next, e.exe); err != nil {
		t.Fatal(err)
	}
	e.touch("gate")

	second := p.waitReloaded(reply.ReloadID)
	if second.RunID == reply.RunID || second.EngineVersion != otherVersion {
		t.Fatalf("hello %+v: want a new run of version %q", second, otherVersion)
	}
	starts := e.recorded("start")
	if len(starts) != 2 || starts[0].Build != version || starts[1].Build != otherVersion || starts[1].PID != p.pid() {
		t.Fatalf("starts %+v: want the other build in the same process", starts)
	}
	p.stop()
}

// TestReloadExecutesTheExecutableTheCheckRan: the executable is moved to
// another path after the start and before the request. The check runs it
// there, and the replacement executes the file the check ran, not the path
// the process was started from. (Linux resolves the moved file; macOS keeps
// the start's path, which is the no_executable case.)
func TestReloadExecutesTheExecutableTheCheckRan(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the running executable's new path is resolved on Linux only")
	}
	t.Parallel()
	e := newProcEnv(t, procRoster())
	p := e.start(procOpts{})
	p.waitStarted()
	moved := e.exe + "-moved"
	if err := os.Rename(e.exe, moved); err != nil {
		t.Fatal(err)
	}
	reply := p.mustReload(false)
	p.waitReloaded(reply.ReloadID)
	if starts := e.recorded("start"); len(starts) != 2 || starts[1].Args[0] != e.exe {
		t.Fatalf("starts %+v: want a second image with the original argv[0]", starts)
	}
	p.stop()
}

// TestReloadSignalDuringTheCheckAnswersStopping holds the check child in its
// backend's support probe and sends SIGTERM: the request is answered
// stopping, the child's process group is gone, the engine stops and exits,
// and no new run starts.
func TestReloadSignalDuringTheCheckAnswersStopping(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, execRosterOver(unreachableURL, ""))
	tmp := filepath.Join(e.dir, "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	p := e.start(procOpts{env: []string{procCheckEnv + "=hold", "TMPDIR=" + tmp}})
	p.waitStarted()
	type result struct {
		reply wire.ReloadAcceptedReply
		err   error
	}
	got := make(chan result, 1)
	go func() {
		reply, err := p.reload(false)
		got <- result{reply, err}
	}()
	// The check is held once its probe has made its temporary files.
	checks := p.waitRole("check", 1)
	waitFor(t, func() bool {
		entries, _ := os.ReadDir(tmp)
		return len(entries) > 0
	})
	p.signal(syscall.SIGTERM)
	var res result
	select {
	case res = <-got:
	case <-time.After(procBudget):
		t.Fatal("no answer to the reload")
	}
	var werr *wire.Error
	if !errors.As(res.err, &werr) || werr.Code != wire.ErrorCodeStopping {
		t.Fatalf("reload answered %+v, %v; want stopping", res.reply, res.err)
	}
	// The group was killed and reaped before the answer: probing it with
	// signal 0 finds nothing.
	if err := syscall.Kill(-checks[0].PGID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("the check's process group %d remains: %v", checks[0].PGID, err)
	}
	if code := p.exitCode(); code != 0 {
		t.Fatalf("exit %d: %s", code, p.errors())
	}
	if entries, _ := os.ReadDir(tmp); len(entries) != 0 {
		t.Fatalf("the probe's temporary files remain: %v", entries)
	}
	if n := len(e.recorded("start")); n != 1 {
		t.Fatalf("%d images started, want 1", n)
	}
	if n := len(e.eventsOf(wire.EventKindEngineStarted)); n != 1 {
		t.Fatalf("%d runs started, want 1", n)
	}
}

// waitFor polls cond within procBudget.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(procBudget); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal("condition not met in time")
}

// stuckRoster has a stop_grace long enough that a stop waiting for it would
// outlast the test: a stop held by an unconfirmed cancellation ends only
// when the cancellation is confirmed, or when a second signal ends the
// process.
func stuckRoster() string {
	return daemonRoster(unreachableURL, "600s", false)
}

// startHeldStop starts a forced reload of a daemon whose open turn's
// cancellation is not confirmed until the file release exists: the reload is
// admitted, and its stop waits.
func startHeldStop(t *testing.T) (*procEnv, *procDaemon, wire.ReloadAcceptedReply) {
	t.Helper()
	e := newProcEnv(t, stuckRoster())
	p := e.start(procOpts{env: []string{procScenarioEnv + "=stuck"}})
	p.waitStarted()
	c := p.dial()
	defer func() { _ = c.Close() }()
	turn := submitSolo(t, c)
	waitProcTurnState(t, c, turn, "author_dispatched")
	reply := p.mustReload(true)
	p.waitRole("cancel-held", 1)
	return e, p, reply
}

// TestReloadClosesClientsAndListenerOnlyOnceEngineWorkHasEnded: the stop of an
// admitted reload is held by a cancellation that is not confirmed. Until it
// ends, the socket file is there, a client connected before the reload is
// not closed, and a new client is answered as the stopping state answers
// (v12 delta, section 3, step 7). Once the cancellation is confirmed and the
// stop has ended, the clients are told stopping and closed, the socket file
// is removed, and the new image starts (section 4, steps 1 and 2).
func TestReloadClosesClientsAndListenerOnlyOnceEngineWorkHasEnded(t *testing.T) {
	t.Parallel()
	e, p, reply := startHeldStop(t)
	before := p.dial()
	defer func() { _ = before.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), procBudget)
	defer cancel()

	if _, err := os.Lstat(e.paths().Socket); err != nil {
		t.Fatalf("the socket file is gone while the engine's work runs: %v", err)
	}
	during := p.dial()
	defer func() { _ = during.Close() }()
	if h := during.Hello(); h.RunID != reply.RunID {
		t.Fatalf("hello during the stop %+v, want the run that is ending", h)
	}
	preset := "solo"
	_, err := during.Submit(ctx, wire.SubmitRequest{SubmissionID: "sub-during", Input: "x", Preset: &preset})
	var werr *wire.Error
	if !errors.As(err, &werr) || werr.Code != wire.ErrorCodeStopping {
		t.Fatalf("submit during the stop: %v, want stopping", err)
	}
	// The connection from before the reload is still answered.
	if _, err := before.Status(ctx); err != nil {
		t.Fatalf("a client from before the reload was closed during the stop: %v", err)
	}
	if n := len(e.recorded("gated", "start")); n != 1 {
		t.Fatalf("%d start and handoff records during the stop, want the first start only", n)
	}

	e.touch("release")
	// Both connections are told stopping and closed.
	for _, c := range []*client.Client{before, during} {
		for {
			if _, err := c.Status(ctx); err != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if ctx.Err() != nil {
			t.Fatal("a client was not closed once the stop had ended")
		}
	}
	p.waitReloaded(reply.ReloadID)
	starts := e.recorded("start")
	if len(starts) != 2 || starts[1].SocketPresent {
		t.Fatalf("starts %+v: want a second image that found no socket file", starts)
	}
	p.stop()
}

// TestReloadSignalAfterAdmissionCancelsTheReplacement: SIGTERM after admission,
// during the stop: the stop completes, the process exits, and no new run
// starts.
func TestReloadSignalAfterAdmissionCancelsTheReplacement(t *testing.T) {
	t.Parallel()
	e, p, reply := startHeldStop(t)
	p.signal(syscall.SIGTERM)
	// The stop is held by the cancellation; the process waits for it.
	select {
	case <-p.exited:
		t.Fatalf("the process exited (%v) before its stop completed", p.state)
	case <-time.After(300 * time.Millisecond):
	}
	// The cancellation is confirmed; the stop completes.
	e.touch("release")
	if code := p.exitCode(); code != 0 {
		t.Fatalf("exit %d: %s", code, p.errors())
	}
	if n := len(e.recorded("start")); n != 1 {
		t.Fatalf("%d images started, want 1", n)
	}
	started, stopping := e.eventsOf(wire.EventKindEngineStarted), e.eventsOf(wire.EventKindEngineStopping)
	if len(started) != 1 || len(stopping) != 1 || reloadIDOf(t, stopping[0]) != reply.ReloadID {
		t.Fatalf("engine_started %s, engine_stopping %s", started, stopping)
	}
	if !e.lockFree() {
		t.Fatal("the lock is held")
	}
}

// TestReloadSignalAtTheReplacementCancelsIt: a stop signal that arrives once
// the descriptors are swept and the lock's descriptor is made inheritable,
// immediately before the system call that replaces the image, is still
// caught: the replacement is not made and the process exits as on that
// signal, its stop being complete. It is so though the process was started
// with the signal ignored.
func TestReloadSignalAtTheReplacementCancelsIt(t *testing.T) {
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			e := newProcEnv(t, procRoster())
			p := e.start(procOpts{ignore: true, env: []string{procExecGateEnv + "=" + filepath.Join(e.records, "never")}})
			p.waitStarted()
			reply := p.mustReload(false)
			p.waitRole("at-exec", 1)
			p.signal(sig)
			st := p.waitExit()
			if ws, ok := st.Sys().(syscall.WaitStatus); !ok || ws.Signaled() || ws.ExitStatus() != 0 {
				t.Fatalf("process state %v, want a graceful exit 0: %s", st, p.errors())
			}
			if n := len(e.recorded("start")); n != 1 {
				t.Fatalf("%d images started, want 1", n)
			}
			for _, ev := range e.eventsOf(wire.EventKindEngineStarted) {
				if reloadIDOf(t, ev) == reply.ReloadID {
					t.Fatal("a run started for the reload")
				}
			}
			if !e.lockFree() {
				t.Fatal("the lock is held")
			}
			if _, err := os.Lstat(e.paths().Socket); err == nil {
				t.Fatal("the socket file remains")
			}
		})
	}
}

// wantCancelledAtTheReplacement asserts that a stop signal at the replacement
// cancelled it: the process exited 0 by itself, one image only ran, no run
// started for the reload, the lock is free and the socket file is gone.
func wantCancelledAtTheReplacement(t *testing.T, e *procEnv, p *procDaemon, reply wire.ReloadAcceptedReply) {
	t.Helper()
	st := p.waitExit()
	if ws, ok := st.Sys().(syscall.WaitStatus); !ok || ws.Signaled() || ws.ExitStatus() != 0 {
		t.Fatalf("process state %v, want a graceful exit 0: %s", st, p.errors())
	}
	if recs := e.recorded("self-signal-failed"); len(recs) > 0 {
		t.Fatalf("the process could not signal itself: %s", recs[0].Build)
	}
	if n := len(e.recorded("start")); n != 1 {
		t.Fatalf("%d images started, want 1", n)
	}
	for _, ev := range e.eventsOf(wire.EventKindEngineStarted) {
		if reloadIDOf(t, ev) == reply.ReloadID {
			t.Fatal("a run started for the reload")
		}
	}
	if !e.lockFree() {
		t.Fatal("the lock is held")
	}
	if _, err := os.Lstat(e.paths().Socket); err == nil {
		t.Fatal("the socket file remains")
	}
}

// TestReloadSignalCaughtOnTheHandoffThreadAtTheLastInstantCancelsIt: the stop
// signal is caught by the runtime's handler on the very thread about to make
// the system call, in the last instruction before the handoff's own look for
// one, with one processor so that nothing else runs in between and nothing
// waits for the signal to be passed on. The look still sees it: the
// replacement is not made and the process exits 0. The process was started
// with the signal ignored.
func TestReloadSignalCaughtOnTheHandoffThreadAtTheLastInstantCancelsIt(t *testing.T) {
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			e := newProcEnv(t, procRoster())
			p := e.start(procOpts{ignore: true, env: []string{procExecSelfEnv + "=" + strings.TrimPrefix(sig.String(), "SIG"), "GOMAXPROCS=1"}})
			p.waitStarted()
			reply := p.mustReload(false)
			wantCancelledAtTheReplacement(t, e, p, reply)
			if n := len(e.recorded("at-exec")); n != 1 {
				t.Fatalf("%d at-exec records, want 1", n)
			}
		})
	}
}

// TestReloadSignalWhileTheReplacementIsHeldCancelsIt: the replacement itself,
// the last look and the system call, is held, as a test holds it to look at
// the process, and the stop signal arrives while it is held; the hold is
// then released. The handlers are still in place at that point, so the
// signal is caught, and the look that the hold precedes sees it: the
// replacement is not made and the process exits 0, not by the signal's
// default action. The process was started with the signal ignored.
func TestReloadSignalWhileTheReplacementIsHeldCancelsIt(t *testing.T) {
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			e := newProcEnv(t, procRoster())
			p := e.start(procOpts{ignore: true, env: []string{procExecHoldEnv + "=" + filepath.Join(e.records, "go")}})
			p.waitStarted()
			reply := p.mustReload(false)
			p.waitRole("in-exec", 1)
			p.signal(sig)
			// The signal has reached the process when kill returns; the
			// process is still held and still alive.
			select {
			case <-p.exited:
				t.Fatalf("the process ended (%v) while the replacement was held: %s", p.state, p.errors())
			case <-time.After(200 * time.Millisecond):
			}
			e.touch("go")
			wantCancelledAtTheReplacement(t, e, p, reply)
		})
	}
}

// TestReloadWhoseSocketFileCannotBeRemovedIsNotMade: the socket file must be
// absent between the two listeners (v12 delta, section 4, step 2). While the
// stop of an admitted reload is held, the socket's path is made a directory
// that is not empty, which cannot be removed. Once the stop ends, the process
// reports the reason, releases the lock and exits 1 without replacing its
// image.
func TestReloadWhoseSocketFileCannotBeRemovedIsNotMade(t *testing.T) {
	t.Parallel()
	e, p, _ := startHeldStop(t)
	socket := e.paths().Socket
	if err := os.Remove(socket); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(socket, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(socket, "keep"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.touch("release")
	if code := p.exitCode(); code != 1 {
		t.Fatalf("exit %d, want 1: %s", code, p.errors())
	}
	if msg := p.errors(); !strings.Contains(msg, "reload: remove socket: ") {
		t.Fatalf("stderr %q does not give the reason", msg)
	}
	if n := len(e.recorded("start")); n != 1 {
		t.Fatalf("%d images started, want 1", n)
	}
	if !e.lockFree() {
		t.Fatal("the lock is held after the handoff failed")
	}
}

// TestReloadSecondSignalAfterAdmissionExitsAtOnce: with the stop held, a first
// signal clears the replacement and a second exits at once, though the stop
// would wait far longer.
func TestReloadSecondSignalAfterAdmissionExitsAtOnce(t *testing.T) {
	t.Parallel()
	e, p, _ := startHeldStop(t)
	p.signal(syscall.SIGTERM)
	p.signal(syscall.SIGINT)
	select {
	case <-p.exited:
	case <-time.After(30 * time.Second):
		t.Fatalf("no exit on the second signal: %s", p.errors())
	}
	if code := p.state.ExitCode(); code != 130 {
		t.Fatalf("exit %d, want 130: %s", code, p.errors())
	}
	if n := len(e.recorded("start")); n != 1 {
		t.Fatalf("%d images started, want 1", n)
	}
	if !e.lockFree() {
		t.Fatal("the lock is held")
	}
}

// TestReloadSignalBeforeTheNewImageHasHandlersEndsTheProcess: a signal after the
// replacement and before the new image has installed its handlers ends the
// process by its default action. That is a crash; the next start recovers
// and succeeds.
func TestReloadSignalBeforeTheNewImageHasHandlersEndsTheProcess(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	p := e.start(procOpts{env: []string{procHoldEnv + "=" + filepath.Join(e.records, "never")}})
	p.waitStarted()
	reply := p.mustReload(false)
	p.waitRole("holding", 1)
	p.signal(syscall.SIGTERM)
	st := p.waitExit()
	ws, ok := st.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() || ws.Signal() != syscall.SIGTERM {
		t.Fatalf("process state %v: want ended by SIGTERM", st)
	}
	if !e.lockFree() {
		t.Fatal("the lock is held after the process ended")
	}
	for _, ev := range e.eventsOf(wire.EventKindEngineStarted) {
		if reloadIDOf(t, ev) == reply.ReloadID {
			t.Fatal("a run started for the reload")
		}
	}
	manual := e.start(procOpts{})
	h := manual.waitStarted()
	if h.ReloadID != "" {
		t.Fatalf("the manual start carries reload_id %q", h.ReloadID)
	}
	manual.stop()
}

// TestReloadSignalBeforeHandlersEndsTheProcessThoughIgnoredAtStart: the first
// image was started with SIGINT and SIGTERM ignored, a disposition that
// survives a replacement. Each stop signal sent after the replacement and
// before the new image has installed its handlers still ends the process by
// its default action.
func TestReloadSignalBeforeHandlersEndsTheProcessThoughIgnoredAtStart(t *testing.T) {
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			e := newProcEnv(t, procRoster())
			p := e.start(procOpts{ignore: true, env: []string{procHoldEnv + "=" + filepath.Join(e.records, "never")}})
			p.waitStarted()
			p.mustReload(false)
			p.waitRole("holding", 1)
			p.signal(sig)
			select {
			case <-p.exited:
			case <-time.After(30 * time.Second):
				t.Fatalf("the new image survived %v", sig)
			}
			ws, ok := p.state.Sys().(syscall.WaitStatus)
			if !ok || !ws.Signaled() || ws.Signal() != sig {
				t.Fatalf("process state %v: want ended by %v", p.state, sig)
			}
			if !e.lockFree() {
				t.Fatal("the lock is held after the process ended")
			}
		})
	}
}

// TestReloadNewImageThatCannotAdoptTheLockAcquiresItOrExits: a new image started
// with a descriptor number that is not the lock file acquires the lock in the
// ordinary way; one started with a descriptor that is the lock file but does
// not hold the lock, while another engine holds it, exits as a second engine
// does. In both the additions are gone from its environment before it starts
// anything.
func TestReloadNewImageThatCannotAdoptTheLockAcquiresItOrExits(t *testing.T) {
	t.Parallel()
	id := strings.Repeat("5a", 16)
	additions := []string{reloadIDEnv + "=" + id, reloadLockFDEnv + "=3"}
	wantTaken := func(t *testing.T, e *procEnv, pid int) {
		t.Helper()
		for _, r := range e.recorded("start") {
			if r.PID == pid && (!r.has(reloadIDEnv) || !r.has(reloadLockFDEnv)) {
				t.Fatalf("the image was not given the additions: %v", r.Env)
			}
		}
		n := 0
		for _, r := range e.recorded("taken") {
			if r.PID != pid {
				continue
			}
			n++
			if r.has(reloadIDEnv) || r.has(reloadLockFDEnv) {
				t.Fatalf("the additions remain: %v", r.Env)
			}
		}
		if n != 1 {
			t.Fatalf("%d records of the additions taken, want 1", n)
		}
	}

	t.Run("not the lock file", func(t *testing.T) {
		t.Parallel()
		e := newProcEnv(t, procRoster())
		devnull, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = devnull.Close() }()
		p := e.start(procOpts{env: additions, files: []*os.File{devnull}})
		p.waitStarted()
		if !strings.Contains(p.errors(), "lock descriptor not adopted") {
			t.Fatalf("stderr %q", p.errors())
		}
		holder, err := lockfile.ReadHolder(e.paths().Lock)
		if err != nil || holder.PID != p.pid() {
			t.Fatalf("holder %+v, %v", holder, err)
		}
		wantTaken(t, e, p.pid())
		p.stop()
	})

	t.Run("the lock file, without the lock, held by another engine", func(t *testing.T) {
		t.Parallel()
		e := newProcEnv(t, procRoster())
		other := e.start(procOpts{})
		other.waitStarted()
		f, err := os.OpenFile(e.paths().Lock, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		p := e.start(procOpts{env: additions, files: []*os.File{f}})
		if code := p.exitCode(); code != 3 {
			t.Fatalf("exit %d, want 3: %s", code, p.errors())
		}
		if !strings.Contains(p.errors(), "is already running") {
			t.Fatalf("stderr %q", p.errors())
		}
		wantTaken(t, e, p.pid())
		other.stop()
	})
}

// TestReloadAfterAnAbsentLockDescriptorKeepsTheLockThroughTheListing: a new
// image offered, as the lock's descriptor, a number that is not open, as
// when the descriptor is absent, acquires the lock in the ordinary way, and a
// reload of that image whose handoff lists the open descriptors, with the
// process at its soft limit, on the descriptors reserved for the listing
// keeps the lock at every instant (v12 delta, section 4). The number offered
// is the lowest one not open in the daemon once it has taken the handoff
// from its environment, which a first daemon of the test reports: the number
// a descriptor opened before the lock is taken would get. The reserved
// descriptors are opened once the lock is held, so the adoption finds the
// number absent, nothing having taken it. Opened before the lock, one would
// take that number, the failed adoption would close it, the ordinary
// acquisition would open the lock on the same number, and the release of the
// reserved descriptors before the listing would close the lock. The process
// is held immediately before the replacement, the listing done, and there
// neither the test's process nor a second syndicd can take the lock; the
// replacement is then made, and the new image holds exactly the standard
// descriptors and the lock.
func TestReloadAfterAnAbsentLockDescriptorKeepsTheLockThroughTheListing(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	// The lowest descriptor number not open in a daemon of this test once
	// it has taken the handoff, before it opens anything else: the
	// runtime's own descriptors decide it.
	probe := e.start(procOpts{})
	probe.waitStarted()
	taken := e.recorded("taken")
	if len(taken) != 1 || taken[0].Free < 3 {
		t.Fatalf("taken records %+v: want one with the lowest free descriptor", taken)
	}
	absent := taken[0].Free
	probe.stop()

	gate := filepath.Join(e.records, "go")
	p := e.start(procOpts{env: []string{
		reloadIDEnv + "=" + strings.Repeat("3c", 16),
		reloadLockFDEnv + "=" + strconv.Itoa(absent),
		procSweepEnv + "=list_full",
		procExecGateEnv + "=" + gate,
	}})
	p.waitStarted()
	// The number is absent at the adoption: nothing of the daemon's has
	// taken it.
	reason := fmt.Sprintf("lock descriptor not adopted, acquiring: stat descriptor %d: bad file descriptor", absent)
	if msg := p.errors(); !strings.Contains(msg, reason) {
		t.Fatalf("stderr %q: want the ordinary acquisition after descriptor %d was found absent", msg, absent)
	}
	holder, err := lockfile.ReadHolder(e.paths().Lock)
	if err != nil || holder.PID != p.pid() {
		t.Fatalf("holder %+v, %v; want pid %d", holder, err, p.pid())
	}

	reply := p.mustReload(false)
	// Held immediately before the replacement: the descriptors have been
	// listed, with the process at its limit, on the reserved descriptors.
	p.waitRole("at-exec", 1)
	if filled := e.recorded("at-limit"); len(filled) != 1 || filled[0].Build != "" || filled[0].Count == 0 {
		t.Fatalf("the image reaching its limit on open descriptors before the listing: %+v, want one record with descriptors opened and no error", filled)
	}
	if l, err := lockfile.Acquire(e.paths().Lock, time.Now()); err == nil {
		_ = l.Release()
		t.Fatal("the lock was acquired in the test's process before the replacement: the handoff released it")
	} else {
		var held *lockfile.HeldError
		if !errors.As(err, &held) || held.Holder.PID != p.pid() {
			t.Fatalf("acquiring the lock before the replacement: %v; want it held by pid %d", err, p.pid())
		}
	}
	other := filepath.Join(e.dir, "rec-second")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	// A second engine exits 3, as it does while another holds the lock.
	if code, out := runBounded(e.exe, e.args(), e.env(procDirEnv+"="+other)); code != 3 || !strings.Contains(out, "is already running") {
		t.Fatalf("a second syndicd before the replacement: exit %d: %s; want 3, the lock being held", code, out)
	}

	e.touch("go")
	p.waitReloaded(reply.ReloadID)
	starts := e.recorded("start")
	if len(starts) != 3 || starts[1].PID != p.pid() || starts[2].PID != p.pid() {
		t.Fatalf("starts %+v: want the first daemon's, then two images of the second in one process", starts)
	}
	wantHandedOn(t, e, p, starts[2])
	p.stop()
	if !e.lockFree() {
		t.Fatal("the lock is held after the daemon exited")
	}
}
