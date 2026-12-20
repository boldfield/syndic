package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/boldfield/syndic/internal/lockfile"
)

// Unit tests of the pieces of the handoff; the process tests show them
// together.

// TestReloadTakeHandoffRemovesBothAdditions: whatever they say, both are gone from
// the environment, and a descriptor number that cannot be the lock is not
// offered for adoption, so standard input, output and error are never closed.
func TestReloadTakeHandoffRemovesBothAdditions(t *testing.T) {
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

// TestReloadAdoptionFallsBackToAnOrdinaryAcquisition: a descriptor that is not the
// lock file is closed and the lock acquired in the ordinary way; one that is
// the lock file but does not hold the lock, while another engine holds it,
// is refused as a second engine is; one that holds it is adopted. (The
// process tests show the first two in a new image.)
func TestReloadAdoptionFallsBackToAnOrdinaryAcquisition(t *testing.T) {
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
		defer func() { _ = old.Release() }()
		held, err := old.PrepareHandoff()
		if err != nil {
			t.Fatal(err)
		}
		// The new image's descriptor of the same open file. (The old image's
		// is its own, closed with old: two files of one process must not own
		// one descriptor.)
		fd, err := unix.Dup(held)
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

// TestReloadReplaceImageHandsTheLockOn runs the replacement with a stand-in for
// the system call: the executable is the one given, the lock's descriptor is
// inheritable only for the call, the environment has the two additions on
// top of the original one, the working directory is the original one, and a
// failure restores close-on-exec and says why.
func TestReloadReplaceImageHandsTheLockOn(t *testing.T) {
	path := tempLockPath(t)
	lock, err := lockfile.Acquire(path, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()
	start := t.TempDir()

	old := execImage
	defer func() { execImage = old }()
	var gotExe, gotDir string
	var gotArgv, gotEnv []string
	var inheritable bool
	var fdSeen int
	execImage = func(exe string, argv, env []string, _ <-chan os.Signal) error {
		gotExe, gotArgv, gotEnv = exe, argv, env
		gotDir, _ = os.Getwd()
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, reloadLockFDEnv+"="); ok {
				fdSeen, _ = strconv.Atoi(v)
			}
		}
		flags, err := unix.FcntlInt(uintptr(fdSeen), unix.F_GETFD, 0)
		inheritable = err == nil && flags&unix.FD_CLOEXEC == 0
		return syscall.ENOENT
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	next := replacement{argv: []string{"syndicd", "--roster", "r"}, env: []string{"A=1"}, dir: start}
	err = replaceImage(lock, "/nonexistent/syndicd", next, "id123", nil)
	if err == nil || !errors.Is(err, syscall.ENOENT) || !strings.Contains(err.Error(), "/nonexistent/syndicd") {
		t.Fatalf("err %v", err)
	}
	if gotExe != "/nonexistent/syndicd" || strings.Join(gotArgv, " ") != "syndicd --roster r" {
		t.Fatalf("exe %q argv %v", gotExe, gotArgv)
	}
	if same, _ := sameFile(gotDir, start); !same {
		t.Fatalf("working directory %q at the replacement, want %q", gotDir, start)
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
	if err := replaceImage(lock, "", next, "id", nil); err == nil {
		t.Fatal("no executable path accepted")
	}

	// The replacement takes the last look for a stop signal, with the lock's
	// descriptor inheritable; a signal found stops it, and stopSignalled is
	// returned with the count.
	gotExe = ""
	var lookInheritable bool
	execImage = func(exe string, argv, env []string, signals <-chan os.Signal) error {
		flags, err := unix.FcntlInt(uintptr(fdSeen), unix.F_GETFD, 0)
		lookInheritable = err == nil && flags&unix.FD_CLOEXEC == 0
		return replaceNow(exe, argv, env, signals)
	}
	signals := make(chan os.Signal, 2)
	signals <- syscall.SIGTERM
	err = replaceImage(lock, "/nonexistent/syndicd", next, "id", signals)
	var signalled stopSignalled
	if !errors.As(err, &signalled) || signalled != 1 || gotExe != "" {
		t.Fatalf("err %v, executed %q: want one stop signal and no replacement", err, gotExe)
	}
	if !lookInheritable {
		t.Fatal("the last look came before the lock's descriptor was made inheritable")
	}
	if flags, _ := unix.FcntlInt(uintptr(fdSeen), unix.F_GETFD, 0); flags&unix.FD_CLOEXEC == 0 {
		t.Fatal("the descriptor stays inheritable when the last look finds a signal")
	}
}

// lastLookResult is what lastLookProcess saw: the stop signals the last
// look found after SIGINT, then SIGTERM, was caught on its thread, and after
// none was sent.
type lastLookResult struct {
	Interrupt int    `json:"interrupt"`
	Terminate int    `json:"terminate"`
	None      int    `json:"none"`
	Err       string `json:"err,omitempty"`
}

// lastLookProcess is the test binary run to take the last look where the
// daemon takes it: on the main goroutine, which init locked to the process's
// first thread. Each stop signal is sent to that thread by itself, with one
// processor, so the runtime's handler has caught it on the very thread that
// looks, and nothing else has run between the handler and the look. It
// prints a lastLookResult.
func lastLookProcess() int {
	runtime.GOMAXPROCS(1)
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(signals)
	var res lastLookResult
	for _, c := range []struct {
		sig syscall.Signal
		n   *int
	}{{syscall.SIGINT, &res.Interrupt}, {syscall.SIGTERM, &res.Terminate}} {
		if err := signalOwnThread(c.sig); err != nil {
			res.Err = fmt.Sprintf("%v: %v", c.sig, err)
			break
		}
		*c.n = lastLook(signals)
	}
	res.None = lastLook(signals)
	b, _ := json.Marshal(res)
	_, _ = os.Stdout.Write(b)
	return 0
}

// TestReloadLastLookSeesASignalCaughtOnItsOwnThread: a stop signal the
// runtime's handler has caught on the very thread that takes the last look,
// which has not yielded since, is seen by the look. The look is taken in a
// process of its own, on its first thread (lastLookProcess): on macOS a
// signal sent to the process is given to that thread, which a test's own
// goroutine does not run on.
func TestReloadLastLookSeesASignalCaughtOnItsOwnThread(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	code, out := runBounded(self, []string{lastLookArg}, os.Environ())
	var res lastLookResult
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil {
		t.Fatalf("exit %d: %s", code, out)
	}
	if res.Err != "" {
		t.Fatalf("signalling the looking thread: %s", res.Err)
	}
	if res.Interrupt != 1 || res.Terminate != 1 {
		t.Fatalf("the last look found %d stop signals after SIGINT and %d after SIGTERM, want 1 and 1", res.Interrupt, res.Terminate)
	}
	if res.None != 0 {
		t.Fatalf("the last look found %d stop signals with none sent", res.None)
	}
}

// sweepResult is what sweepProcess saw.
type sweepResult struct {
	Extra       int    `json:"extra"`
	Called      bool   `json:"called"`
	AtExec      []int  `json:"at_exec"`
	AfterReturn []int  `json:"after_return"`
	Err         string `json:"err"`
}

// inheritableAbove lists the descriptors from 3 to 1023 without
// close-on-exec, but skip.
func inheritableAbove(skip int) []int {
	var out []int
	for n := 3; n < 1024; n++ {
		if n == skip {
			continue
		}
		if flags, err := unix.FcntlInt(uintptr(n), unix.F_GETFD, 0); err == nil && flags&unix.FD_CLOEXEC == 0 {
			out = append(out, n)
		}
	}
	return out
}

// sweepProcess is the test binary run to replace its image, with the system
// call stood in for, while it holds a descriptor without close-on-exec that
// is not the lock. mode is the way the descriptors are swept: "range" as the
// system does it; "list" with no call for a range, so they are listed;
// "limit" with no call for a range, the extra descriptor above the soft limit
// on open descriptors, which is then lowered below it, and the process at
// that limit, so they can be listed only on the descriptors reserved at
// start for the listing, which the process holds as the daemon does;
// "refuse" as "limit" with nothing reserved, as when what the release freed
// was taken before the listing, so they cannot be listed at all. It prints
// a sweepResult.
func sweepProcess(mode string) int {
	dir, err := os.MkdirTemp("", "sweep")
	if err != nil {
		return 70
	}
	defer func() { _ = os.RemoveAll(dir) }()
	lock, err := lockfile.Acquire(filepath.Join(dir, "engine.lock"), time.Now())
	if err != nil {
		return 70
	}
	defer func() { _ = lock.Release() }()
	if mode == "limit" {
		// Once the lock is held, as the daemon reserves them.
		if err := reserveListingDescriptors(); err != nil {
			return 70
		}
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		return 70
	}
	res := sweepResult{}
	if mode == "limit" || mode == "refuse" {
		// Above the limit set below: trying every number under the limit
		// would not find it.
		res.Extra, err = unix.FcntlInt(null.Fd(), unix.F_DUPFD, 128)
	} else {
		res.Extra, err = unix.Dup(int(null.Fd()))
	}
	if err != nil {
		return 70
	}
	if mode != "range" {
		closeRange = func(int) error { return errors.ErrUnsupported }
	}
	if mode == "limit" || mode == "refuse" {
		var lim unix.Rlimit
		if unix.Getrlimit(unix.RLIMIT_NOFILE, &lim) != nil {
			return 70
		}
		lim.Cur = 64
		if unix.Setrlimit(unix.RLIMIT_NOFILE, &lim) != nil {
			return 70
		}
		for {
			if _, err := unix.Open(os.DevNull, unix.O_RDONLY|unix.O_CLOEXEC, 0); err != nil {
				if !errors.Is(err, unix.EMFILE) {
					return 70
				}
				break
			}
		}
	}
	execImage = func(exe string, argv, env []string, _ <-chan os.Signal) error {
		res.Called = true
		lockFD := -1
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, reloadLockFDEnv+"="); ok {
				lockFD, _ = strconv.Atoi(v)
			}
		}
		res.AtExec = inheritableAbove(lockFD)
		return syscall.ENOENT
	}
	if err := replaceImage(lock, "/nonexistent/syndicd", replacement{argv: []string{"syndicd"}}, "id", nil); err != nil {
		res.Err = err.Error()
	}
	res.AfterReturn = inheritableAbove(-1)
	b, _ := json.Marshal(res)
	_, _ = os.Stdout.Write(b)
	return 0
}

// TestReloadReplacementInheritsNoOtherDescriptor: a descriptor without
// close-on-exec that is not the lock does not reach the new image, whether
// the descriptors are swept by a range, by listing them, or, when they
// cannot be listed because the process is at its soft limit and the
// descriptor is above that limit, by listing them on the descriptors
// reserved at start for the listing (listingSpares). When none of these can
// be done the replacement is not made: it fails with
// the reason, the lock's descriptor is close-on-exec again, and the caller
// releases the lock and exits non-zero.
func TestReloadReplacementInheritsNoOtherDescriptor(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"range", "list", "limit", "refuse"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			code, out := runBounded(self, []string{sweepArg, mode}, os.Environ())
			var res sweepResult
			if code != 0 || json.Unmarshal([]byte(out), &res) != nil {
				t.Fatalf("exit %d: %s", code, out)
			}
			if mode == "refuse" {
				if res.Called || !strings.Contains(res.Err, "descriptors") {
					t.Fatalf("%+v: want no replacement, and the reason", res)
				}
				if !slices.Equal(res.AfterReturn, []int{res.Extra}) {
					t.Fatalf("inheritable after the refusal %v, want only the extra descriptor %d", res.AfterReturn, res.Extra)
				}
				return
			}
			if !res.Called || len(res.AtExec) != 0 {
				t.Fatalf("%+v: want the replacement made with only the lock inheritable", res)
			}
			if !strings.Contains(res.Err, "no such file") || len(res.AfterReturn) != 0 {
				t.Fatalf("%+v: want the failure, and nothing inheritable after it", res)
			}
		})
	}
}
