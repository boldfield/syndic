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
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/evidence"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// The handoff of a reload (v12 delta, sections 4 and 8) is shown with real
// processes, because descriptors, the lock and signals cannot be shown with
// fakes. The test binary is the daemon: with procDaemonEnv set it runs as
// main does, and a reload replaces its image with the file at its path and
// its original arguments, so the replacement is the test binary again. The
// endpoints are the fake adapter: the daemon process builds its adapters
// from fake scripts and contacts no endpoint.
//
// Each image, check child, command and MCP server records what it sees in
// the test's record directory. Every process a test starts is in its own
// process group; only that group is signalled, every wait has a deadline, and
// the group is killed when the test ends. Every child a daemon starts for a
// test, its check, a command, a server and any child of theirs, is owned by
// the test from its first act, through the registry in the record directory
// (childRegistry, registerChild), and the test's cleanup ends it whether or
// not the daemon is still alive.

// The environment of a daemon process. It is the environment of the original
// start, so every image of the process has it.
const (
	procDaemonEnv   = "SYNDICD_TEST_DAEMON"    // the test binary runs as the daemon or as its check
	procDirEnv      = "SYNDICD_TEST_DIR"       // the record directory
	procSocketEnv   = "SYNDICD_TEST_SOCKET"    // the control socket's path
	procLockEnv     = "SYNDICD_TEST_LOCK"      // the lock file's path
	procGateEnv     = "SYNDICD_TEST_GATE"      // the handoff waits for this file before closing the journal
	procScenarioEnv = "SYNDICD_TEST_SCENARIO"  // what the fake adapters do
	procFailEnv     = "SYNDICD_TEST_FAIL"      // the step at which a start by a reload fails
	procFailGateEnv = "SYNDICD_TEST_FAIL_GATE" // the failing step waits for fail-gate, and the failed start for exit-gate
	procHoldEnv     = "SYNDICD_TEST_HOLD"      // an image started by a reload waits for this file before installing its handlers
	procExecGateEnv = "SYNDICD_TEST_EXEC_GATE" // the handoff waits, immediately before the replacement, for this file or a stop signal
	procExecSelfEnv = "SYNDICD_TEST_EXEC_SELF" // "INT" or "TERM": immediately before the replacement, the handoff's thread sends itself the signal and goes straight on
	procExecHoldEnv = "SYNDICD_TEST_EXEC_HOLD" // the replacement itself (execImage) waits for this file first
	procCheckEnv    = "SYNDICD_TEST_CHECK"     // how the check child behaves
	procApplyEnv    = "SYNDICD_TEST_APPLY"     // "gate": an apply waits for apply-gate before writing its first file
	procReplyEnv    = "SYNDICD_TEST_REPLY"     // "after_gone": a reload's reply is held until its client has gone
	procCommandEnv  = "SYNDICD_TEST_COMMAND"   // the command of the exec scenario
	procContainEnv  = "SYNDICD_TEST_CONTAIN"   // "unverifiable": the first image cannot confirm containment
	procSweepEnv    = "SYNDICD_TEST_SWEEP"     // "list_full": the handoff has no call for a range of descriptors, and the process is at its soft limit when it lists them
)

// The hidden first arguments of the test binary's other roles.
const (
	maskedExecArg = "-syndicd-test-masked-exec" // block signals, then become the daemon
	ignoredArg    = "-syndicd-test-ignored"     // ignore SIGINT and SIGTERM, then become the daemon
	limitedArg    = "-syndicd-test-limited"     // lower the soft limit on open descriptors to what follows, and the hard one to the next (0 leaves it), then become the daemon
	sweepArg      = "-syndicd-test-sweep"       // replace the image, the system call stood in for, in a way of sweeping descriptors
	lastLookArg   = "-syndicd-test-last-look"   // take the last look for a stop signal on the first thread, after catching one there
	recordArg     = "-syndicd-test-record"      // a command: record, then run what follows
	mcpStubArg    = "-syndicd-test-mcp"         // a local MCP server
	lingerArg     = "-syndicd-test-linger"      // a child that outlives the engine
	holdArg       = "-syndicd-test-hold"        // a command's holder: a child in the command's group that ends the group when the test's hold on the command ends
)

// procBudget bounds every wait of a process test.
const procBudget = 60 * time.Second

// fdRecord is one descriptor a process holds that a new image of it would
// inherit: one without close-on-exec.
type fdRecord struct {
	FD  int    `json:"fd"`
	Dev uint64 `json:"dev"`
	Ino uint64 `json:"ino"`
}

// procRecord is what a process of the test saw of itself.
type procRecord struct {
	Role          string     `json:"role"`
	PID           int        `json:"pid"`
	PGID          int        `json:"pgid"`
	Build         string     `json:"build"`
	Args          []string   `json:"args"`
	Env           []string   `json:"env"`
	FDs           []fdRecord `json:"fds"`
	Blocked       []int      `json:"blocked"`
	SocketPresent bool       `json:"socket_present"`
	Dir           string     `json:"dir"`
	Count         int        `json:"count,omitempty"`
	Free          int        `json:"free,omitempty"` // the lowest descriptor number not open, before the record opened anything
}

// has reports whether the environment had name.
func (r procRecord) has(name string) bool {
	return slices.ContainsFunc(r.Env, func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
}

// holdsFile reports whether one of the descriptors is the file at path.
func (r procRecord) holdsFile(t *testing.T, path string) bool {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		t.Fatal(err)
	}
	for _, fd := range r.FDs {
		if fd.Dev == uint64(st.Dev) && fd.Ino == uint64(st.Ino) { //nolint:unconvert,gosec // width differs by platform
			return true
		}
	}
	return false
}

// inheritable lists the process's descriptors without close-on-exec. The
// runtime opens its own with the flag, so these are the ones the process
// was given.
func inheritable() []fdRecord {
	d, err := os.Open("/dev/fd")
	if err != nil {
		return nil
	}
	names, _ := d.Readdirnames(-1)
	_ = d.Close()
	var out []fdRecord
	for _, name := range names {
		n, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		flags, err := unix.FcntlInt(uintptr(n), unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC != 0 {
			continue
		}
		var st unix.Stat_t
		if unix.Fstat(n, &st) != nil {
			continue
		}
		out = append(out, fdRecord{FD: n, Dev: uint64(st.Dev), Ino: uint64(st.Ino)}) //nolint:unconvert,gosec // width differs by platform
	}
	return out
}

// recordSelf appends what the process sees to the record directory dir.
func recordSelf(dir, role string) {
	if dir == "" {
		return
	}
	free := lowestFreeDescriptor()
	rec := procRecord{
		Role:  role,
		PID:   os.Getpid(),
		Build: version,
		Args:  os.Args,
		FDs:   inheritable(),
		Free:  free,
	}
	rec.PGID, _ = syscall.Getpgid(0)
	rec.Dir, _ = os.Getwd()
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "SYNDIC") {
			rec.Env = append(rec.Env, kv)
		}
	}
	rec.Blocked, _ = blockedSignals()
	if sock := os.Getenv(procSocketEnv); sock != "" {
		_, err := os.Lstat(sock)
		rec.SocketPresent = err == nil
	}
	appendRecord(dir, rec)
}

// lowestFreeDescriptor is the lowest descriptor number above standard error
// that is not open: the number the next descriptor opened would get. It
// opens nothing to find it.
func lowestFreeDescriptor() int {
	for n := 3; n < 1<<20; n++ {
		if _, err := unix.FcntlInt(uintptr(n), unix.F_GETFD, 0); errors.Is(err, unix.EBADF) {
			return n
		}
	}
	return -1
}

// recordMu serializes the records of one process.
var recordMu sync.Mutex

func appendRecord(dir string, rec procRecord) {
	recordMu.Lock()
	defer recordMu.Unlock()
	line, _ := json.Marshal(rec)
	f, err := os.OpenFile(filepath.Join(dir, "records.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
}

// testRole runs the test binary's roles other than the tests. It reports
// false when the binary is to run the tests.
func testRole() (int, bool) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case maskedExecArg:
			return maskedExec(os.Args[2:]), true
		case ignoredArg:
			return ignoredExec(os.Args[2:]), true
		case limitedArg:
			return limitedExec(os.Args[2:]), true
		case sweepArg:
			return sweepProcess(os.Args[2]), true
		case lastLookArg:
			return lastLookProcess(), true
		case recordArg:
			return recordAndRun(os.Args[2:]), true
		case mcpStubArg:
			return mcpStub(os.Args[2:]), true
		case lingerArg:
			return linger(os.Args[2:]), true
		case holdArg:
			return holdCommand(), true
		}
	}
	if os.Getenv(procDaemonEnv) == "" {
		return 0, false
	}
	if slices.Contains(os.Args[1:], "-check") || slices.Contains(os.Args[1:], "--check") {
		return checkProcess(), true
	}
	return daemonProcess(), true
}

// maskedExec blocks SIGUSR1 and SIGTERM on its thread and replaces itself
// with args, so the daemon starts with them blocked, as a process can be
// started by a parent that blocks them. The runtime unblocks SIGTERM for
// itself; SIGUSR1 stays blocked, and only the handoff's unblocking clears it
// for the next image.
func maskedExec(args []string) int {
	runtime.LockOSThread()
	if err := blockSignals(syscall.SIGUSR1, syscall.SIGTERM); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 70
	}
	err := syscall.Exec(args[0], args, os.Environ())
	_, _ = fmt.Fprintln(os.Stderr, err)
	return 70
}

// ignoredExec ignores SIGINT and SIGTERM and replaces itself with args, so
// the daemon starts with both ignored, as a process started in the
// background by a shell is with SIGINT. An ignored disposition, unlike a
// caught one, survives a replacement of the image.
func ignoredExec(args []string) int {
	signal.Ignore(syscall.SIGINT, syscall.SIGTERM)
	err := syscall.Exec(args[0], args, os.Environ())
	_, _ = fmt.Fprintln(os.Stderr, err)
	return 70
}

// limitedExec lowers the soft limit on open descriptors to args[0], and the
// hard one to args[1] unless that is 0, and replaces itself with args[2:],
// so the daemon starts under those limits, as one started under a shell's
// ulimit does. The runtime raises the soft limit for itself at start and
// restores the original before syscall.Exec; setting it through
// syscall.Setrlimit tells the runtime the limit is no longer its own to
// restore, so the daemon is started with the lowered one.
func limitedExec(args []string) int {
	if len(args) < 3 {
		return 2
	}
	soft, err1 := strconv.ParseUint(args[0], 10, 64)
	hard, err2 := strconv.ParseUint(args[1], 10, 64)
	if err := errors.Join(err1, err2); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 2
	}
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 70
	}
	lim.Cur = soft
	if hard > 0 {
		lim.Max = hard
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 70
	}
	err := syscall.Exec(args[2], args[2:], os.Environ())
	_, _ = fmt.Fprintln(os.Stderr, err)
	return 70
}

// fillDescriptors opens the null device, close-on-exec, until the process is
// at its soft limit on open descriptors, and reports how many it opened. The
// descriptors stay open: the image is about to be replaced.
func fillDescriptors() (int, error) {
	n := 0
	for {
		if _, err := unix.Open(os.DevNull, unix.O_RDONLY|unix.O_CLOEXEC, 0); err != nil {
			if errors.Is(err, unix.EMFILE) {
				return n, nil
			}
			return n, err
		}
		n++
	}
}

// recordAndRun is a command: it registers with the test's registry in
// args[0] (registerChild), starts its holder, records itself under args[0],
// then runs args[1:], if any, in its place. The holder (holdCommand) is a
// child in the command's group that is given the registration's connection
// and the read end of a pipe whose write end the command keeps across the
// replacement of its image: it kills the group when the test ends the
// connection, and exits when the pipe reports the command gone. So the test
// holds the command from before it records anything, through whatever
// program it becomes, until it exits.
func recordAndRun(args []string) int {
	if len(args) == 0 {
		return 2
	}
	conn := registerChild("command", args[0])
	life, err := startHolder(conn)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 70
	}
	recordSelf(args[0], "command")
	if len(args) == 1 {
		return 0
	}
	// The pipe's write end goes to the new image, which closes it by
	// exiting; every other descriptor of the command's own closes here.
	if _, err := unix.FcntlInt(life.Fd(), unix.F_SETFD, 0); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 70
	}
	err = syscall.Exec(args[1], args[1:], os.Environ())
	_, _ = fmt.Fprintln(os.Stderr, err)
	return 70
}

// startHolder starts a command's holder (holdCommand) in the command's
// group, with the registration's connection conn on its descriptor 3 and the
// read end of the life pipe on its descriptor 4, standard input, output and
// error on the null device, and returns the pipe's write end. The holder is
// released, not waited for: the command becomes another program, and the
// holder outlives it by the instant the pipe takes to report it gone.
func startHolder(conn *net.UnixConn) (*os.File, error) {
	if conn == nil {
		return nil, errors.New("a command's holder needs the test's registry")
	}
	cf, err := conn.File()
	if err != nil {
		return nil, err
	}
	defer func() { _ = cf.Close() }()
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	exe, err := os.Executable()
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	holder := exec.Command(exe, holdArg)
	holder.ExtraFiles = []*os.File{cf, r}
	if err := holder.Start(); err != nil {
		_ = w.Close()
		return nil, err
	}
	_ = holder.Process.Release()
	return w, nil
}

// holdCommand is a command's holder, a child in the command's group: it
// waits on the test's connection, its descriptor 3, and on the life pipe,
// its descriptor 4. When the test ends the connection it is ending the
// command: the holder kills the group its parent leads, itself included.
// When the pipe reports the command gone, every holder of the write end
// having exited, it exits. A holder whose parent does not lead its group,
// which no command of a supervisor's is, ends only itself when the
// connection ends, as a child in a check's group does.
func holdCommand() int {
	hold, err := net.FileConn(os.NewFile(3, "hold"))
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 2
	}
	life := os.NewFile(4, "life")
	if life == nil {
		return 2
	}
	pgid, _ := syscall.Getpgid(0)
	leads := pgid == os.Getppid()
	gone := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, life)
		close(gone)
	}()
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, hold)
		close(ended)
	}()
	select {
	case <-gone:
		return 0
	case <-ended:
		if leads {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
		return childUnheldExit
	}
}

// linger is a child that outlives the engine: it registers with the test's
// registry in args[0] (registerChild), records itself under args[0], and
// exits once args[0]/release exists, or after procBudget. It stands for a
// running command, as the program a command becomes, and for a child of a
// server or of a check.
func linger(args []string) int {
	if len(args) == 0 {
		return 2
	}
	holdOwnGroup(registerChild("linger", args[0]))
	recordSelf(args[0], "linger")
	for deadline := time.Now().Add(procBudget); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(args[0], "release")); err == nil {
			return 0
		}
	}
	return 0
}

// stubTool is the one tool of the stub server.
var stubTool = mcptest.NewTool("alpha", "stub tool alpha")

// mcpStub is a local MCP server with one tool, alpha. It registers with the
// test's registry in args[0] (registerChild), records itself under args[0],
// and when args[0]/detach exists it starts a lingering child in a session of
// its own, which outlives the engine. It serves its standard input until it
// ends, and ends by itself after procBudget.
func mcpStub(args []string) int {
	if len(args) == 0 {
		return 2
	}
	dir := args[0]
	holdOwnGroup(registerChild("mcp", dir))
	time.AfterFunc(procBudget, func() { os.Exit(3) })
	recordSelf(dir, "mcp")
	if _, err := os.Stat(filepath.Join(dir, "detach")); err == nil {
		exe, _ := os.Executable()
		child := exec.Command(exe, lingerArg, dir)
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := child.Start(); err == nil {
			_ = child.Process.Release()
		}
	}
	br := bufio.NewReader(os.Stdin)
	for {
		line, err := br.ReadBytes('\n')
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(line, &req) == nil && req.ID != nil {
			msg := map[string]any{"jsonrpc": "2.0", "id": req.ID}
			switch req.Method {
			case "initialize":
				msg["result"] = map[string]any{
					"protocolVersion": "2025-11-25",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "reload-stub", "version": "1"},
				}
			case "tools/list":
				msg["result"] = map[string]any{"tools": []json.RawMessage{stubTool}}
			case "tools/call":
				msg["result"] = map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}}
			default:
				msg["error"] = map[string]any{"code": -32601, "message": "method not found"}
			}
			b, _ := json.Marshal(msg)
			_, _ = os.Stdout.Write(append(b, '\n'))
		}
		if err != nil {
			return 0
		}
	}
}

// checkOutputMarker is what a check that fails writes, which no reply may
// carry.
const checkOutputMarker = "check-output-marker"

// checkProcess is the test binary run as the check child of a reload. It
// connects to the test's registry (registerChild), records itself, and per
// procCheckEnv: "hold" holds its backend's support
// probe forever, as the probe of a check the engine must kill; "gate", once
// the marks have been read, records so and waits until the file check-gate
// exists in the record directory; "output" exits 0 with output that is not
// a check's; "error" writes to standard error and exits 2; "hang" starts a
// grandchild in its group that holds its standard output and error open,
// records both as check-waiting, and never returns; "silent" is "hang" with
// no record of the check: the grandchild records itself, the check nothing.
func checkProcess() int {
	dir := os.Getenv(procDirEnv)
	holdOwnGroup(registerChild("check", dir))
	mode := os.Getenv(procCheckEnv)
	if mode != "silent" {
		recordSelf(dir, "check")
	}
	switch mode {
	case "output":
		_, _ = fmt.Fprintf(os.Stdout, "%s\nsha256 is not here\n", checkOutputMarker)
		return 0
	case "error":
		_, _ = fmt.Fprintf(os.Stdout, "ok %s\n", checkOutputMarker)
		_, _ = fmt.Fprintln(os.Stderr, checkOutputMarker)
		return 2
	case "hang", "silent":
		exe, _ := os.Executable()
		child := exec.Command(exe, lingerArg, dir)
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		rec := procRecord{Role: "check-waiting", PID: os.Getpid()}
		if err := child.Start(); err == nil {
			rec.Args = []string{strconv.Itoa(child.Process.Pid)}
		}
		if mode == "hang" {
			appendRecord(dir, rec)
		}
		time.Sleep(procBudget)
		return 0
	case "hold":
		backendConstructor = holdingBackend
	case "gate":
		// The adapters are built in the acceptance phase's last step, after
		// the marks are read.
		backendConstructor = testBackend
		var once sync.Once
		adapterFailure = func(config.Participant) error {
			once.Do(func() {
				appendRecord(dir, procRecord{Role: "check-waiting", PID: os.Getpid()})
				waitFile(filepath.Join(dir, "check-gate"))
			})
			return nil
		}
	default:
		backendConstructor = testBackend
	}
	return run(os.Args[1:], os.Stdout, os.Stderr, make(chan os.Signal))
}

// testBackend is the backend of a daemon process and its check: one that
// enforces nothing, so that exec under sandbox = "required" is unoffered on
// every host alike, and a roster under sandbox = "none" runs its commands and
// servers unconfined.
func testBackend(context.Context, sandbox.Supervisor, sandbox.SystemLocations) sandbox.Backend {
	return sandbox.NewFake(0)
}

// daemonProcess is the test binary run as the daemon.
func daemonProcess() int {
	dir := os.Getenv(procDirEnv)
	byReload := os.Getenv(reloadIDEnv) != ""
	if hold := os.Getenv(procHoldEnv); hold != "" && byReload {
		// Before any handler is installed: a signal now has its default
		// action.
		recordSelf(dir, "holding")
		waitFile(hold)
	}
	recordSelf(dir, "start")
	backendConstructor = testBackend
	handoffTakenHook = func() { recordSelf(dir, "taken") }
	if gate := os.Getenv(procGateEnv); gate != "" {
		beforeReplaceHook = func() {
			appendRecord(dir, procRecord{Role: "gated", PID: os.Getpid()})
			waitFile(gate)
		}
	}
	if gate := os.Getenv(procExecGateEnv); gate != "" {
		beforeExecHook = func() {
			// A signal is waited for on a channel of the hook's own. Stop
			// waits for the signal's delivery to every channel to end, so the
			// handoff's channel has it once the hook returns.
			got := make(chan os.Signal, 1)
			signal.Notify(got, syscall.SIGINT, syscall.SIGTERM)
			defer signal.Stop(got)
			appendRecord(dir, procRecord{Role: "at-exec", PID: os.Getpid()})
			for deadline := time.Now().Add(procBudget); time.Now().Before(deadline); {
				select {
				case <-got:
					return
				case <-time.After(10 * time.Millisecond):
				}
				if _, err := os.Stat(gate); err == nil {
					return
				}
			}
		}
	}
	if name := os.Getenv(procExecSelfEnv); name != "" {
		// The signal is caught by the runtime's handler on this thread
		// before the hook returns, and nothing here waits for it to be
		// passed on: the handoff's own last look must see it.
		sig := syscall.SIGTERM
		if name == "INT" {
			sig = syscall.SIGINT
		}
		beforeExecHook = func() {
			appendRecord(dir, procRecord{Role: "at-exec", PID: os.Getpid()})
			if err := signalOwnThread(sig); err != nil {
				appendRecord(dir, procRecord{Role: "self-signal-failed", PID: os.Getpid(), Build: err.Error()})
			}
		}
	}
	if hold := os.Getenv(procExecHoldEnv); hold != "" {
		// The replacement is held at the seam that stands for it, as a test
		// holds it to look at the process: the last look is part of what is
		// held, and comes after the hold.
		replace := execImage
		execImage = func(exe string, argv, env []string, signals <-chan os.Signal) error {
			appendRecord(dir, procRecord{Role: "in-exec", PID: os.Getpid()})
			waitFile(hold)
			return replace(exe, argv, env, signals)
		}
	}
	if os.Getenv(procSweepEnv) == "list_full" {
		// The handoff's descriptors are swept by listing them, as on a
		// system without a call for a range, and the process is at its soft
		// limit when the listing begins, so that the listing can open
		// nothing until the spares reserved at start are released
		// (listingSpares).
		closeRange = func(int) error {
			// The record's file is opened before the table is filled, since
			// nothing can be opened after, and stays open, so that the
			// process is still at its limit when the listing begins.
			f, ferr := os.OpenFile(filepath.Join(dir, "records.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			n, err := fillDescriptors()
			rec := procRecord{Role: "at-limit", PID: os.Getpid(), Count: n}
			if err = errors.Join(ferr, err); err != nil {
				rec.Build = err.Error()
			}
			if f != nil {
				recordMu.Lock()
				line, _ := json.Marshal(rec)
				_, _ = f.Write(append(line, '\n'))
				recordMu.Unlock()
			}
			return errors.ErrUnsupported
		}
	}
	if os.Getenv(procContainEnv) == "unverifiable" && !byReload {
		execOptionsHook = func(o *engine.ExecOptions) {
			o.Unconfined = unverifiable{None: sandbox.NewNone(o.Supervisor), from: filepath.Join(dir, "unverifiable")}
		}
	}
	scenario := os.Getenv(procScenarioEnv)
	fail := ""
	if byReload {
		fail = os.Getenv(procFailEnv)
	}
	engineOptionsHook = func(o *engine.Options) {
		build := o.NewAdapter
		adapters := newScenario(scenario, dir)
		o.NewAdapter = func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error) {
			_, version, err := build(p, ep)
			if err != nil {
				return nil, "", err
			}
			return adapters.adapter(p.ID), version, nil
		}
		failing := func(err error) func() error {
			return func() error {
				if os.Getenv(procFailGateEnv) != "" {
					appendRecord(dir, procRecord{Role: "at-failure", PID: os.Getpid()})
					waitFile(filepath.Join(dir, "fail-gate"))
				}
				return err
			}
		}
		if mode := os.Getenv(procCheckEnv); mode == "hang" || mode == "silent" {
			// The check's deadline is reached when the file check-deadline
			// exists, not when the clock says so.
			o.ReloadCheckAfter = func(d time.Duration) (<-chan time.Time, func()) {
				appendRecord(dir, procRecord{Role: "check-deadline-armed", PID: os.Getpid(), Args: []string{d.String()}})
				fired, stop := make(chan time.Time, 1), make(chan struct{})
				go func() {
					for {
						if _, err := os.Stat(filepath.Join(dir, "check-deadline")); err == nil {
							fired <- time.Now()
							return
						}
						select {
						case <-stop:
							return
						case <-time.After(10 * time.Millisecond):
						}
					}
				}()
				var once sync.Once
				return fired, func() { once.Do(func() { close(stop) }) }
			}
		}
		switch fail {
		case "run_opened":
			opened := o.OnRunOpened
			o.OnRunOpened = func() error {
				if err := opened(); err != nil {
					return err
				}
				return errors.New("test: the start fails after run_opened")
			}
		case "load_holds":
			o.FailLoadHolds = failing(errors.New("test: hold loading fails"))
		case "recover_applies":
			o.FailRecoverApplies = failing(errors.New("test: apply recovery fails"))
		}
	}
	if fail != "" && os.Getenv(procFailGateEnv) != "" {
		// Each hello the engine is asked for, and its answer, is recorded,
		// and the failed start keeps its server until exit-gate exists.
		serverEngineHook = func(e server.Engine) server.Engine { return helloRecorder{e, dir} }
		startFailedHook = func() {
			appendRecord(dir, procRecord{Role: "start-failed", PID: os.Getpid()})
			waitFile(filepath.Join(dir, "exit-gate"))
		}
	}
	if os.Getenv(procApplyEnv) == "gate" {
		// The first file of an apply is held, apply_started durable, until
		// the file apply-gate exists.
		var once sync.Once
		journal.SetApplyHook(func(stage, _ string) error {
			if stage == "write" {
				once.Do(func() {
					appendRecord(dir, procRecord{Role: "applying", PID: os.Getpid()})
					waitFile(filepath.Join(dir, "apply-gate"))
				})
			}
			return nil
		})
	}
	if os.Getenv(procReplyEnv) == "after_gone" {
		serverEngineHook = func(e server.Engine) server.Engine { return replyAfterGone{e} }
	}
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	return run(os.Args[1:], os.Stdout, os.Stderr, sig)
}

// unverifiable is the unconfined backend, whose processes are real and are
// terminated for real, except that once the file from exists it never
// confirms that nothing of one remains: containment cannot be verified by
// the cleanup deadline.
type unverifiable struct {
	*sandbox.None
	from string
}

func (b unverifiable) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Process, error) {
	p, err := b.None.Start(ctx, spec)
	if err != nil {
		return p, err
	}
	if sp, ok := p.(local.Process); ok {
		return unconfirmedServer{sp, b.from}, nil
	}
	return unconfirmed{p, b.from}, nil
}

type unconfirmed struct {
	sandbox.Process
	from string
}

func (p unconfirmed) ConfirmEmpty(ctx context.Context) error {
	return confirmUnless(ctx, p.from, p.Process.ConfirmEmpty)
}

type unconfirmedServer struct {
	local.Process
	from string
}

func (p unconfirmedServer) ConfirmEmpty(ctx context.Context) error {
	return confirmUnless(ctx, p.from, p.Process.ConfirmEmpty)
}

// confirmUnless confirms as confirm does, unless the file from exists.
func confirmUnless(ctx context.Context, from string, confirm func(context.Context) error) error {
	if _, err := os.Stat(from); err != nil {
		return confirm(ctx)
	}
	<-ctx.Done()
	return ctx.Err()
}

// helloRecorder records each hello the server asks the engine for, before
// asking and with the answer's reload_id and state, as role hello-asked and
// "hello <reload_id> <state>".
type helloRecorder struct {
	server.Engine
	dir string
}

func (e helloRecorder) Hello() wire.HelloReply {
	appendRecord(e.dir, procRecord{Role: "hello-asked", PID: os.Getpid()})
	h := e.Engine.Hello()
	appendRecord(e.dir, procRecord{Role: "hello-answered", PID: os.Getpid(), Args: []string{h.ReloadID, h.State}})
	return h
}

// replyAfterGone holds an admitted reload's reply until its client has gone,
// so the reply is written to a connection that is closed.
type replyAfterGone struct{ server.Engine }

func (e replyAfterGone) Reload(ctx context.Context, force bool) (wire.ReloadAcceptedReply, error) {
	reply, err := e.Engine.Reload(ctx, force)
	if err == nil {
		select {
		case <-ctx.Done():
			appendRecord(os.Getenv(procDirEnv), procRecord{Role: "client-gone", PID: os.Getpid()})
		case <-time.After(procBudget):
		}
	}
	return reply, err
}

// waitFile waits for path to exist, for at most procBudget.
func waitFile(path string) {
	for deadline := time.Now().Add(procBudget); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
	}
}

// scenario builds the daemon process's fake adapters, one per participant.
type scenario struct {
	name string
	dir  string
}

func newScenario(name, dir string) scenario { return scenario{name: name, dir: dir} }

func (s scenario) adapter(participant string) transport.Adapter {
	opts := fake.Options{DefaultReportedModel: enginetest.DefaultReportedModel}
	var steps []fake.Step
	switch participant {
	case "author":
		switch s.name {
		case "hang":
			// The author's attempt is outstanding until it is cancelled, and
			// the cancellation is not confirmed: a stop holds its capacity.
			steps = []fake.Step{{Kind: fake.StepKindHang}}
			opts.CancelUnconfirmed = true
		case "exec", "mcp", "mcp-exec":
			// For each turn, in order: a call of the server's tool alpha or
			// one command, the referee's allow (it runs on the caller's
			// adapter), then the answer.
			for _, part := range strings.Split(s.name, "-") {
				var call transport.ToolCall
				if part == "mcp" {
					call = toolCall("m1", "mcp_0_alpha", "{}")
				} else {
					args, _ := json.Marshal(map[string]string{"command": os.Getenv(procCommandEnv)})
					call = toolCall("c1", tools.NameBash, string(args))
				}
				steps = append(steps, callStep(call), enginetest.Reply("allow the call reads files"), enginetest.Reply("done"))
			}
		case "deliver":
			// The turn's answer, then its terminal delivery, which is
			// outstanding until it is cancelled.
			steps = []fake.Step{enginetest.Reply("hello"), {Kind: fake.StepKindHang}}
		case "apply":
			// A file written, which the turn stages, the answer, then the
			// terminal deliveries.
			args, _ := json.Marshal(map[string]string{"path": "n1.txt", "content": "one\n"})
			steps = []fake.Step{callStep(toolCall("w1", tools.NameWriteFile, string(args))), enginetest.Reply("done"), enginetest.Reply("ack"), enginetest.Reply("ack")}
		case "health":
			steps = []fake.Step{{Kind: fake.StepKindHang}}
		case "stuck":
			// The author's attempt is outstanding, and its cancellation is
			// not confirmed while the file release is absent: the stop waits
			// for it for stop_grace.
			steps = []fake.Step{{Kind: fake.StepKindHang}}
			opts.BlockingCancel = true
		default:
			steps = []fake.Step{enginetest.Reply("hello"), enginetest.Reply("hello"), enginetest.Reply("hello")}
		}
	default:
		if strings.HasPrefix(participant, "referee") {
			steps = []fake.Step{enginetest.Reply("allow the command reads files")}
			break
		}
		approve := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
			return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
		})
		steps = []fake.Step{approve, approve, approve}
	}
	if s.name == "health" {
		// A health check is sent and never answered: it is in flight until
		// the engine stops.
		opts.ModelsChecks = []fake.ModelsCheckStep{{Gate: make(chan struct{})}}
		return checkRecorder{Adapter: fake.New(steps, opts), dir: s.dir}
	}
	a := fake.New(steps, opts)
	switch {
	case s.name == "deliver" && participant == "author":
		return completeRecorder{Adapter: a, dir: s.dir}
	case s.name == "probe":
		return heldProbe{Adapter: a, dir: s.dir}
	}
	if opts.BlockingCancel {
		go func() {
			waitFile(filepath.Join(s.dir, "release"))
			a.ReleaseBlockingCancel()
		}()
		return heldCancel{Adapter: a, dir: s.dir}
	}
	return a
}

// checkRecorder records each health check it is asked to send, and, as
// health-check-ended with the error, each that ends unanswered.
type checkRecorder struct {
	*fake.Adapter
	dir string
}

func (a checkRecorder) CheckModels(ctx context.Context) (transport.ModelsCheck, error) {
	appendRecord(a.dir, procRecord{Role: "health-check", PID: os.Getpid()})
	res, err := a.Adapter.CheckModels(ctx)
	if err != nil {
		appendRecord(a.dir, procRecord{Role: "health-check-ended", PID: os.Getpid(), Args: []string{err.Error()}})
	}
	return res, err
}

// completeRecorder records each request it is sent, as complete, before
// sending it.
type completeRecorder struct {
	*fake.Adapter
	dir string
}

func (a completeRecorder) Complete(ctx context.Context, req transport.CompleteRequest) (transport.CompleteResult, error) {
	appendRecord(a.dir, procRecord{Role: "complete", PID: os.Getpid()})
	return a.Adapter.Complete(ctx, req)
}

// heldProbe records each start-time probe, as probing, and holds it until
// the file probe-gate exists.
type heldProbe struct {
	*fake.Adapter
	dir string
}

func (a heldProbe) Probe(ctx context.Context, endpoint, model string, opts transport.ProbeOptions) (transport.CapabilityRecord, error) {
	appendRecord(a.dir, procRecord{Role: "probing", PID: os.Getpid()})
	waitFile(filepath.Join(a.dir, "probe-gate"))
	return a.Adapter.Probe(ctx, endpoint, model, opts)
}

// heldCancel records each cancellation it is asked for before holding it.
type heldCancel struct {
	*fake.Adapter
	dir string
}

func (a heldCancel) Cancel(ctx context.Context, attemptID string) (transport.CancelStatus, error) {
	appendRecord(a.dir, procRecord{Role: "cancel-held", PID: os.Getpid()})
	return a.Adapter.Cancel(ctx, attemptID)
}

// procEnv is the directories of a daemon process test: the roster, the
// journal, the secrets, the runtime directory with the lock and the socket,
// and the record directory. Nothing is set in the test's own environment, so
// the tests run in parallel.
type procEnv struct {
	t           *testing.T
	dir         string
	runtimeDir  string
	rosterPath  string
	journalPath string
	secretsDir  string
	records     string
	exe         string
	children    *childRegistry

	// daemons are the daemon processes the test started, in order.
	daemonsMu sync.Mutex
	daemons   []*procDaemon
}

// unreachableURL is the base URL of the rosters of the process tests. The
// daemon's adapters are fakes, so it is never contacted.
const unreachableURL = "http://127.0.0.1:9/v1"

// newProcEnv prepares the directories, the roster and a journal seeded with
// a usable probe record for every participant, and links the test binary at
// a path of the test's own, so a test can remove or replace the executable.
func newProcEnv(t *testing.T, rosterTOML string) *procEnv {
	t.Helper()
	return newProcEnvFor(t, func(*procEnv) string { return rosterTOML })
}

// newProcEnvFor is newProcEnv with a roster that names the test's paths.
func newProcEnvFor(t *testing.T, roster func(*procEnv) string) *procEnv {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("the handoff runs on Linux and macOS")
	}
	// A short directory: the socket's path is bounded.
	dir, err := os.MkdirTemp("", "syr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	e := &procEnv{
		t:           t,
		dir:         dir,
		runtimeDir:  filepath.Join(dir, "rt"),
		rosterPath:  filepath.Join(dir, "roster.toml"),
		journalPath: filepath.Join(dir, "journal.db"),
		secretsDir:  filepath.Join(dir, "secrets"),
		records:     filepath.Join(dir, "rec"),
		exe:         filepath.Join(dir, "bin", "syndicd"),
	}
	for _, p := range []string{e.runtimeDir, e.secretsDir, e.records, filepath.Dir(e.exe)} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// The registry outlives every daemon of the test: its cleanup, registered
	// before any daemon's, runs after them all.
	e.children = newChildRegistry(t, registryPath(e.records), e.startedDaemon)
	t.Cleanup(e.children.close)
	if err := os.WriteFile(filepath.Join(e.secretsDir, "openai.key"), []byte(sentinelSecret), 0o600); err != nil {
		t.Fatal(err)
	}
	e.writeRoster(roster(e))
	loaded, err := config.Load(e.rosterPath)
	if err != nil {
		t.Fatal(err)
	}
	db, err := journal.Open(e.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	// Every model answers tool calls, so that a roster's tools are offered.
	seedProbeRecords(t, journal.NewStore(db), loaded, func(x *evidence.Export) { x.ToolCalls = transport.TriYes })
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Link(self, e.exe); err != nil {
		copyFile(t, self, e.exe)
	}
	return e
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	src, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
}

func (e *procEnv) writeRoster(toml string) {
	e.t.Helper()
	if err := os.WriteFile(e.rosterPath, []byte(toml), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

func (e *procEnv) paths() lockfile.Paths {
	e.t.Helper()
	paths, err := lockfile.Resolve(func(key string) string {
		if key == "XDG_RUNTIME_DIR" {
			return e.runtimeDir
		}
		return ""
	}, e.dir)
	if err != nil {
		e.t.Fatal(err)
	}
	return paths
}

// args are the arguments of a start.
func (e *procEnv) args() []string {
	return []string{"--roster", e.rosterPath, "--journal", e.journalPath, "--secrets-dir", e.secretsDir}
}

// env is the environment of a daemon process.
func (e *procEnv) env(extra ...string) []string {
	paths := e.paths()
	return append(os.Environ(),
		append([]string{
			procDaemonEnv + "=1",
			procDirEnv + "=" + e.records,
			procSocketEnv + "=" + paths.Socket,
			procLockEnv + "=" + paths.Lock,
			"XDG_RUNTIME_DIR=" + e.runtimeDir,
			"XDG_DATA_HOME=" + e.dir,
			"XDG_CONFIG_HOME=" + e.dir,
			"HOME=" + e.dir,
		}, extra...)...)
}

// lockFree reports whether the lock can be acquired, and releases it if so.
func (e *procEnv) lockFree() bool {
	l, err := lockfile.Acquire(e.paths().Lock, time.Now())
	if err != nil {
		return false
	}
	_ = l.Release()
	return true
}

// records returns what the processes of the test recorded, of the given
// roles, in the order recorded.
func (e *procEnv) recorded(roles ...string) []procRecord {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.records, "records.jsonl"))
	if err != nil && !os.IsNotExist(err) {
		e.t.Fatal(err)
	}
	var out []procRecord
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var r procRecord
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			e.t.Fatalf("record %q: %v", sc.Text(), err)
		}
		if len(roles) == 0 || slices.Contains(roles, r.Role) {
			out = append(out, r)
		}
	}
	return out
}

// touch creates the file name in the record directory.
func (e *procEnv) touch(name string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.records, name), nil, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// events returns the journal's events. The journal may be read while an
// engine runs: SQLite gives the reader a committed snapshot.
func (e *procEnv) events() []journal.Event {
	e.t.Helper()
	var evs []journal.Event
	err := retryBusy(func() error {
		db, err := journal.Open(e.journalPath)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		evs, err = journal.NewStore(db).EventsSince(0, 1000000)
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return evs
}

// eventsOf returns the bodies of the journal's events of kind.
func (e *procEnv) eventsOf(kind string) []json.RawMessage {
	e.t.Helper()
	var out []json.RawMessage
	for _, ev := range e.events() {
		if ev.Kind == kind {
			out = append(out, ev.Data)
		}
	}
	return out
}

// retryBusy runs f until it does not fail with the database locked by the
// engine, within procBudget.
func retryBusy(f func() error) error {
	deadline := time.Now().Add(procBudget)
	for {
		err := f()
		if err == nil || !strings.Contains(err.Error(), "SQLITE_BUSY") && !strings.Contains(err.Error(), "database is locked") || time.Now().After(deadline) {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// procDaemon is the daemon as a process.
type procDaemon struct {
	t      *testing.T
	e      *procEnv
	cmd    *exec.Cmd
	exited chan struct{}
	state  *os.ProcessState
	stdout string
	stderr string

	// reap is held while the process is reaped, and while it or its group
	// is signalled, so that only a process not yet reaped is signalled: its
	// identifier, and its group's, cannot have been reused.
	reap   sync.Mutex
	reaped bool
}

// procOpts are the ways a test starts the daemon process.
type procOpts struct {
	env       []string   // additions to the environment
	files     []*os.File // descriptors 3 and up of the process
	masked    bool       // started with SIGUSR1 and SIGTERM blocked
	ignore    bool       // started with SIGINT and SIGTERM ignored
	nofile    uint64     // when set, started with this soft limit on open descriptors
	nofileMax uint64     // with nofile, the hard limit on open descriptors; 0 leaves it
	args      []string   // in place of the start's arguments
}

// start starts the daemon process. It does not wait for the engine.
func (e *procEnv) start(o procOpts) *procDaemon {
	e.t.Helper()
	n := len(e.recorded("start")) + len(e.t.Name())
	p := &procDaemon{
		t:      e.t,
		e:      e,
		exited: make(chan struct{}),
		stdout: filepath.Join(e.dir, fmt.Sprintf("stdout-%d", n)),
		stderr: filepath.Join(e.dir, fmt.Sprintf("stderr-%d", n)),
	}
	out, err := os.Create(p.stdout)
	if err != nil {
		e.t.Fatal(err)
	}
	errf, err := os.Create(p.stderr)
	if err != nil {
		e.t.Fatal(err)
	}
	args := o.args
	if args == nil {
		args = e.args()
	}
	argv := append([]string{e.exe}, args...)
	if o.masked {
		argv = append([]string{e.exe, maskedExecArg}, argv...)
	}
	if o.ignore {
		argv = append([]string{e.exe, ignoredArg}, argv...)
	}
	if o.nofile > 0 {
		argv = append([]string{e.exe, limitedArg, strconv.FormatUint(o.nofile, 10), strconv.FormatUint(o.nofileMax, 10)}, argv...)
	}
	p.cmd = exec.Command(argv[0], argv[1:]...)
	p.cmd.Env = e.env(o.env...)
	p.cmd.Stdout, p.cmd.Stderr = out, errf
	p.cmd.ExtraFiles = o.files
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := p.cmd.Start(); err != nil {
		e.t.Fatal(err)
	}
	_ = out.Close()
	_ = errf.Close()
	e.daemonsMu.Lock()
	e.daemons = append(e.daemons, p)
	e.daemonsMu.Unlock()
	go func() {
		// The exit is waited for without reaping, so the signals below
		// cannot reach a process that took the identifier over.
		_ = waitUnreaped(p.cmd.Process.Pid)
		p.reap.Lock()
		_ = p.cmd.Wait()
		p.reaped = true
		p.reap.Unlock()
		p.state = p.cmd.ProcessState
		close(p.exited)
	}()
	e.t.Cleanup(func() {
		// What this test started, and nothing else: the daemon's group, the
		// groups its members' children lead at this instant, and the
		// children it left behind.
		p.end()
		select {
		case <-p.exited:
		case <-time.After(10 * time.Second):
		}
	})
	return p
}

// endStopLimit bounds how long end waits for the kernel to report the
// daemon stopped before it kills what it can see, and how long it waits for
// a group it has ended to be gone before it reports it.
const endStopLimit = 10 * time.Second

// end ends the daemon and every child of it still running, when a test ends
// with the daemon alive, as when it fails, and the children it left behind
// if it exited unexpectedly. A check child, a command and a server each run
// in a group of their own, which a kill of the daemon's group does not reach;
// a command and a server are not even the daemon's children but its
// supervisor's, a member of the daemon's group; and until a child records
// itself no record knows it, while a group's identifier once recorded may
// since have been given to another process. So no record is consulted. The
// daemon's group is stopped, and once the kernel reports the daemon stopped
// no member of the group can start or reap a child, and the children the
// process table lists as a member's are those it started, no recycled
// identifier. Each such child that leads a group of its own has that group
// killed, grandchildren included; then the daemon's group is killed; and
// each killed group is waited for, within endStopLimit, and reported if
// still live. A daemon that exited by itself, reaped or not, is past that: a
// child it left behind was reparented when its parent exited, and the table
// lists it as nobody's. Such a child is ended through the test's hold on it,
// the connection it keeps to the test's registry from its first act and
// kills its own group on losing (registerChild): the children the registry
// holds that belong to this daemon, or to no daemon of the test it could
// name. Nothing else is signalled, and no identifier the test did not see
// alive is.
func (p *procDaemon) end() {
	p.endProcess()
	pid := p.cmd.Process.Pid
	p.e.children.end(func(c *childEntry) bool { return c.daemon == pid || c.daemon == 0 })
}

// endProcess ends the daemon process and its descendants, as end describes,
// unless it has been reaped.
func (p *procDaemon) endProcess() {
	p.reap.Lock()
	defer p.reap.Unlock()
	if p.reaped {
		return
	}
	pid := p.cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGSTOP)
	stopped := make(chan struct{})
	go func() {
		_ = waitStoppedOrExited(pid) // a failure to wait is a kill of what can be seen
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(endStopLimit):
	}
	groups := groupChildLeaders(pid)
	for _, g := range groups {
		_ = syscall.Kill(-g, syscall.SIGKILL)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	if live := groupsLive(groups, endStopLimit); len(live) != 0 {
		p.t.Errorf("the groups %v led by children of the daemon %d's group are still live %v after their end", live, pid, endStopLimit)
	}
}

// groupsLive waits, within limit, for each of the groups to be gone, and
// returns those still live at the limit.
func groupsLive(groups []int, limit time.Duration) []int {
	var live []int
	deadline := time.Now().Add(limit)
	for _, g := range groups {
		for !groupGone(g) {
			if !time.Now().Before(deadline) {
				live = append(live, g)
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	return live
}

// childGroupLeaders lists the children of pid that lead a process group of
// their own, from the process table: a check child.
func childGroupLeaders(pid int) []int {
	var groups []int
	for _, e := range processTable() {
		if e.ppid == pid && e.pgid == e.pid {
			groups = append(groups, e.pgid)
		}
	}
	return groups
}

// groupChildLeaders lists the processes whose parent is a member of the
// group pgid and that lead a group of their own, from the process table: the
// daemon's check child, and the commands and servers started by its
// supervisors, members of the daemon's group. It is read with the group
// stopped, when no member can start a child or reap one.
func groupChildLeaders(pgid int) []int {
	table := processTable()
	members := map[int]bool{}
	for _, e := range table {
		if e.pgid == pgid {
			members[e.pid] = true
		}
	}
	var groups []int
	for _, e := range table {
		if members[e.ppid] && !members[e.pid] && e.pgid == e.pid {
			groups = append(groups, e.pgid)
		}
	}
	return groups
}

// processEntry is one process of the table: its identifier, its parent's and
// its group's, and whether it has exited and awaits its reaping.
type processEntry struct {
	pid, ppid, pgid int
	zombie          bool
}

// tableEntry is the process table's entry for pid, if it has one.
func tableEntry(pid int) (processEntry, bool) {
	for _, e := range processTable() {
		if e.pid == pid {
			return e, true
		}
	}
	return processEntry{}, false
}

// groupGone reports whether the process table lists no live process in the
// group pgid: it ended, whether or not its exited members have been reaped.
func groupGone(pgid int) bool {
	for _, e := range processTable() {
		if e.pgid == pgid && !e.zombie {
			return false
		}
	}
	return true
}

// startedDaemon reports whether pid is a daemon process the test started.
func (e *procEnv) startedDaemon(pid int) bool {
	e.daemonsMu.Lock()
	defer e.daemonsMu.Unlock()
	for _, p := range e.daemons {
		if p.cmd.Process.Pid == pid {
			return true
		}
	}
	return false
}

// Every child a daemon of the test starts for it runs in a group of its own,
// or in the group of such a child, which the daemon's exit does not end, and
// when the daemon exits unexpectedly the child is reparented, out of the
// process table's view of the daemon's descendants. So the test holds every
// such child by a connection of the child's own. As its first act, before
// any record, a check child, a command, a server and the linger fixture
// connect to the test's registry socket in the record directory, name their
// role and identifiers and keep the connection open; when the connection
// ends, a child that leads its group kills the group, grandchildren
// included, and one that does not ends only itself; when it cannot connect,
// the test is over and nothing holds it, and it exits at once. A command
// becomes another program, which cannot hold the connection, so it starts a
// holder in its group that holds it for it (startHolder, holdCommand). The
// test ends a child by closing the connection: it signals no identifier,
// which might since have been reused, for the child signals its own group.

// childUnheldExit is the status a child exits with when the test's hold on it
// is gone, or never was.
const childUnheldExit = 75

// holdSocket is the registry socket's name in a test's record directory,
// which every child of the test is told.
const holdSocket = "hold.sock"

// registryPath is the registry socket's path for the record directory dir.
func registryPath(dir string) string { return filepath.Join(dir, holdSocket) }

// childHello is what a child tells the registry on connecting.
type childHello struct {
	Role string `json:"role"`
	PID  int    `json:"pid"`
	PGID int    `json:"pgid"`
	PPID int    `json:"ppid"`
}

// childRegistry is the test's hold on the children of its daemons. Every
// connection it accepts is owned from the moment Accept returns: it is listed
// before its hello is read, so a child still registering is covered by end
// and close. After close no connection is listed: one accepted as the
// listener closed is closed instead. end delists an entry itself, under the
// mutex, as it closes the connection, so it never returns with the entry
// listed; close waits, within procBudget, for the accept loop and every hold
// to finish and for every identified group to be gone.
type childRegistry struct {
	t      *testing.T
	path   string
	ln     net.Listener
	mu     sync.Mutex
	closed bool
	live   map[*childEntry]struct{}
	// started reports whether a process identifier is a daemon the test
	// started: the daemon a child belongs to is found by it.
	started func(pid int) bool
	// holds counts the accept loop and the hold of every accepted connection.
	holds sync.WaitGroup
	// registering, when set, is called by hold before it reads the hello, a
	// seam for the tests of the registry itself: it may hold the
	// registration, and must return once the entry is ended.
	registering func(*childEntry)
}

// childEntry is one accepted connection: identified once its hello is read,
// until then with an empty role and zero identifiers.
type childEntry struct {
	role            string
	pid, pgid, ppid int
	// daemon is the daemon of the test the child belongs to, 0 when the
	// registry could not find one: such a child is ended by the end of any
	// daemon of the test.
	daemon int
	conn   net.Conn
	// ended is closed by end when it ends the entry.
	ended chan struct{}
}

func newChildRegistry(t *testing.T, path string, started func(pid int) bool) *childRegistry {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	r := &childRegistry{t: t, path: path, ln: ln, live: map[*childEntry]struct{}{}, started: started}
	r.holds.Add(1)
	go func() {
		defer r.holds.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			entry := &childEntry{conn: conn, ended: make(chan struct{})}
			r.mu.Lock()
			if r.closed {
				r.mu.Unlock()
				_ = conn.Close()
				continue
			}
			r.live[entry] = struct{}{}
			r.holds.Add(1)
			r.mu.Unlock()
			go r.hold(entry)
		}
	}()
	return r
}

// setRegistering installs the seam hold calls before reading a hello.
func (r *childRegistry) setRegistering(f func(*childEntry)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.registering = f
}

// hold keeps one accepted connection: it reads the child's role and
// identifiers into the entry, already listed, with the daemon the child
// belongs to, and when the connection ends delists it, if end has not.
func (r *childRegistry) hold(c *childEntry) {
	defer r.holds.Done()
	defer r.release(c)
	r.mu.Lock()
	seam := r.registering
	r.mu.Unlock()
	if seam != nil {
		seam(c)
	}
	br := bufio.NewReader(c.conn)
	line, err := br.ReadBytes('\n')
	var h childHello
	if err != nil || json.Unmarshal(line, &h) != nil {
		return
	}
	daemon := r.daemonOf(h.PPID)
	r.mu.Lock()
	if _, listed := r.live[c]; listed {
		c.role, c.pid, c.pgid, c.ppid, c.daemon = h.Role, h.PID, h.PGID, h.PPID, daemon
	}
	r.mu.Unlock()
	_, _ = io.Copy(io.Discard, br)
}

// daemonOf is the daemon of the test that a child whose parent is ppid
// belongs to: the parent itself, as a check's is, or the nearest ancestor
// that is a daemon the test started, found through the process table while
// the chain stands (a command's or a server's parent is a supervisor in the
// daemon's group; a server's child's is the server). It is 0 when no daemon
// is found within four generations, as when the chain was broken by an exit
// before the hello was read.
func (r *childRegistry) daemonOf(ppid int) int {
	pid := ppid
	for depth := 0; depth < 4 && pid > 1; depth++ {
		if r.started(pid) {
			return pid
		}
		entry, ok := tableEntry(pid)
		if !ok {
			break
		}
		pid = entry.ppid
	}
	return 0
}

// release delists c, if it is listed, and closes its connection.
func (r *childRegistry) release(c *childEntry) {
	r.mu.Lock()
	delete(r.live, c)
	r.mu.Unlock()
	_ = c.conn.Close()
}

// held lists the connections the registry holds now, an entry whose hello
// is not yet read with an empty role and zero identifiers.
func (r *childRegistry) held() []childEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []childEntry
	for c := range r.live {
		out = append(out, childEntry{role: c.role, pid: c.pid, pgid: c.pgid, ppid: c.ppid, daemon: c.daemon})
	}
	return out
}

// end ends the entries the registry holds that pass owned, a connection not
// yet identified among them: each is delisted and has its connection closed,
// on which the child kills its own group, and each identified group is then
// waited for, within endStopLimit, and reported as a failure of the test if
// still live. When end returns no ended entry is listed.
func (r *childRegistry) end(owned func(*childEntry) bool) {
	var ended []*childEntry
	r.mu.Lock()
	for c := range r.live {
		if owned(c) {
			delete(r.live, c)
			close(c.ended)
			_ = c.conn.Close()
			ended = append(ended, c)
		}
	}
	r.mu.Unlock()
	for _, c := range ended {
		if c.pgid == 0 {
			continue // not identified: the child ends itself on the close; which group, it never said
		}
		if live := groupsLive([]int{c.pgid}, endStopLimit); len(live) != 0 {
			r.t.Errorf("the group %d of the %s %d (of daemon %d) is still live %v after its end", c.pgid, c.role, c.pid, c.daemon, endStopLimit)
		}
	}
}

// close ends the registry, when the test ends: a child connecting from now
// on finds no test and exits, no connection is listed from now on, every
// connection held is ended, and the accept loop and every hold are waited
// for, within procBudget. It may be called more than once.
func (r *childRegistry) close() {
	_ = r.ln.Close()
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.end(func(*childEntry) bool { return true })
	done := make(chan struct{})
	go func() {
		r.holds.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(procBudget):
	}
}

// registerChild is the first act of every child a daemon starts for a test:
// it connects to the test's registry in the record directory dir, names its
// role and identifiers, and returns the connection, which the child holds
// for its lifetime (holdOwnGroup), or hands to its holder (startHolder).
// When it cannot connect, the test is over and nothing holds the child: it
// exits at once with childUnheldExit, before it does anything. With no
// record directory the process is not a test's child, and nothing is done.
func registerChild(role, dir string) *net.UnixConn {
	if dir == "" {
		return nil
	}
	c, err := net.DialTimeout("unix", registryPath(dir), 5*time.Second)
	if err != nil {
		os.Exit(childUnheldExit)
	}
	conn := c.(*net.UnixConn)
	pgid, _ := syscall.Getpgid(0)
	b, _ := json.Marshal(childHello{Role: role, PID: os.Getpid(), PGID: pgid, PPID: os.Getppid()})
	if _, err := conn.Write(append(b, '\n')); err != nil {
		os.Exit(childUnheldExit)
	}
	return conn
}

// holdOwnGroup holds the registration conn for the process's lifetime. When
// the connection ends, the test is ending the child: one that leads its
// group kills the group, itself included; one that does not, as a child in
// a check's group, ends only itself.
func holdOwnGroup(conn *net.UnixConn) {
	if conn == nil {
		return
	}
	pid := os.Getpid()
	pgid, _ := syscall.Getpgid(0)
	go func() {
		_, _ = io.Copy(io.Discard, conn)
		if pgid == pid {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
		os.Exit(childUnheldExit)
	}()
}

// kill sends sig to the process, or with group to its group, unless the
// process has been reaped. It reports whether it was sent.
func (p *procDaemon) kill(sig syscall.Signal, group bool) (bool, error) {
	p.reap.Lock()
	defer p.reap.Unlock()
	if p.reaped {
		return false, nil
	}
	pid := p.cmd.Process.Pid
	if group {
		pid = -pid
	}
	return true, syscall.Kill(pid, sig)
}

func (p *procDaemon) pid() int { return p.cmd.Process.Pid }

func (p *procDaemon) errors() string {
	b, _ := os.ReadFile(p.stderr)
	return string(b)
}

func (p *procDaemon) output() string {
	b, _ := os.ReadFile(p.stdout)
	return string(b)
}

// hello dials the engine and returns its hello, or false when no engine
// answers.
func (p *procDaemon) hello() (wire.HelloReply, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := client.Dial(ctx, p.e.paths().Socket, "test", "1.0")
	if err != nil {
		return wire.HelloReply{Features: []string{wire.FeatureTurns}}, false
	}
	defer func() { _ = c.Close() }()
	return c.Hello(), true
}

// waitHello waits for an engine whose hello satisfies ok.
func (p *procDaemon) waitHello(ok func(wire.HelloReply) bool) wire.HelloReply {
	p.t.Helper()
	for deadline := time.Now().Add(procBudget); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		select {
		case <-p.exited:
			p.t.Fatalf("daemon exited (%v): stderr %q", p.state, p.errors())
		default:
		}
		if h, up := p.hello(); up && ok(h) {
			return h
		}
	}
	p.t.Fatalf("no engine in time: stderr %q", p.errors())
	return wire.HelloReply{Features: []string{wire.FeatureTurns}}
}

// waitStarted waits for the engine of an ordinary start.
func (p *procDaemon) waitStarted() wire.HelloReply {
	p.t.Helper()
	return p.waitHello(func(h wire.HelloReply) bool { return h.State == "started" })
}

// waitReloaded waits for the engine of the reload reloadID to have started.
func (p *procDaemon) waitReloaded(reloadID string) wire.HelloReply {
	p.t.Helper()
	return p.waitHello(func(h wire.HelloReply) bool { return h.ReloadID == reloadID && h.State == "started" })
}

// waitRole waits for a record of role from the process.
func (p *procDaemon) waitRole(role string, n int) []procRecord {
	p.t.Helper()
	for deadline := time.Now().Add(procBudget); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if recs := p.e.recorded(role); len(recs) >= n {
			return recs
		}
		select {
		case <-p.exited:
			p.t.Fatalf("daemon exited (%v) before %d %s records: stderr %q", p.state, n, role, p.errors())
		default:
		}
	}
	p.t.Fatalf("no %s record in time: stderr %q", role, p.errors())
	return nil
}

// waitExit waits for the process to exit and returns its state.
func (p *procDaemon) waitExit() *os.ProcessState {
	p.t.Helper()
	select {
	case <-p.exited:
		return p.state
	case <-time.After(procBudget):
		p.t.Fatalf("daemon did not exit: stderr %q", p.errors())
		return nil
	}
}

// exitCode waits for the process to exit and returns its exit status, -1
// when a signal ended it.
func (p *procDaemon) exitCode() int {
	p.t.Helper()
	return p.waitExit().ExitCode()
}

// signal sends sig to the daemon process, which must not have exited.
func (p *procDaemon) signal(sig syscall.Signal) {
	p.t.Helper()
	sent, err := p.kill(sig, false)
	if err != nil {
		p.t.Fatal(err)
	}
	if !sent {
		p.t.Fatalf("the daemon exited (%v) before %v: %s", p.state, sig, p.errors())
	}
}

// stop sends SIGTERM and waits for a clean exit.
func (p *procDaemon) stop() {
	p.t.Helper()
	p.signal(syscall.SIGTERM)
	if code := p.exitCode(); code != 0 {
		p.t.Fatalf("exit %d after SIGTERM: %s", code, p.errors())
	}
}

// dial connects a client to the engine.
func (p *procDaemon) dial() *client.Client {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := client.Dial(ctx, p.e.paths().Socket, "test", "1.0")
	if err != nil {
		p.t.Fatalf("dial: %v", err)
	}
	return c
}

// reload sends a reload request and returns its answer.
func (p *procDaemon) reload(force bool) (wire.ReloadAcceptedReply, error) {
	p.t.Helper()
	c := p.dial()
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), procBudget)
	defer cancel()
	return c.Reload(ctx, force)
}

// reloadBefore is reload with dial and request both ended by deadline.
func (p *procDaemon) reloadBefore(deadline time.Time, force bool) (wire.ReloadAcceptedReply, error) {
	p.t.Helper()
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	c, err := client.Dial(ctx, p.e.paths().Socket, "test", "1.0")
	if err != nil {
		return wire.ReloadAcceptedReply{}, err
	}
	defer func() { _ = c.Close() }()
	return c.Reload(ctx, force)
}

// waitProcTurnState waits for a turn of a process test to reach one of the
// states, within procBudget.
func waitProcTurnState(t *testing.T, c *client.Client, turnID string, states ...string) wire.TurnReply {
	t.Helper()
	return waitTurnStateWithin(t, procBudget, c, turnID, states...)
}

// mustReload sends a reload request that must be accepted. A refusal of
// busy with detail delivery means the terminal delivery of an earlier turn is
// still in flight; the request is then sent again, as the client's line for it
// says, until it is accepted or procBudget ends. Any other refusal fails the
// test at once.
func (p *procDaemon) mustReload(force bool) wire.ReloadAcceptedReply {
	p.t.Helper()
	deadline := time.Now().Add(procBudget)
	reply, err := p.reloadBefore(deadline, force)
	for err != nil && isDeliveryBusy(err) {
		pause := min(100*time.Millisecond, time.Until(deadline))
		if pause <= 0 {
			break
		}
		time.Sleep(pause)
		if !time.Now().Before(deadline) {
			break
		}
		reply, err = p.reloadBefore(deadline, force)
	}
	if err != nil {
		var werr *wire.Error
		if errors.As(err, &werr) && werr.Detail != nil {
			p.t.Fatalf("reload: %v (detail %s)", err, *werr.Detail)
		}
		p.t.Fatalf("reload: %v", err)
	}
	if len(reply.ReloadID) != 32 {
		p.t.Fatalf("reload_accepted %+v", reply)
	}
	return reply
}

// reloadIDOf is the reload_id member of an event body.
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

// procRoster is the roster of the process tests.
func procRoster() string {
	return daemonRoster(unreachableURL, "", false)
}

// isDeliveryBusy reports whether err is the refusal busy with detail delivery.
func isDeliveryBusy(err error) bool {
	var werr *wire.Error
	return errors.As(err, &werr) && werr.Code == wire.ErrorCodeBusy &&
		werr.Detail != nil && *werr.Detail == wire.BusyDetailDelivery
}
