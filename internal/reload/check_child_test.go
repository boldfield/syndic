//go:build unix

package reload

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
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
)

const (
	modeEnv   = "RELOAD_TEST_CHILD_MODE"
	reportEnv = "RELOAD_TEST_REPORT"
	hash64    = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// TestMain makes the test binary the check child when the mode is set: the
// binary the unit runs is itself.
func TestMain(m *testing.M) {
	// An image that predates the trampoline does not know its argument.
	if os.Getenv(modeEnv) == "legacy" {
		os.Exit(legacyMain(os.Args[1:]))
	}
	if len(os.Args) > 1 && os.Args[1] == TrampolineArg {
		os.Exit(Trampoline(os.Args[2:], os.Stderr))
	}
	if mode := os.Getenv(modeEnv); mode != "" {
		childMain(mode)
		return
	}
	os.Exit(m.Run())
}

func childArg(prefix string) string {
	for _, a := range os.Args[1:] {
		if v, ok := strings.CutPrefix(a, prefix); ok {
			return v
		}
	}
	return ""
}

func report(s string) {
	_ = os.WriteFile(os.Getenv(reportEnv), []byte(s), 0o600)
}

func childMain(mode string) {
	switch mode {
	case "ok":
		_, _ = os.Stdout.WriteString("syndic-check/1\nok " + hash64 + "\n")
	case "ok-noflag":
		os.Exit(2)
	case "ok-badhash":
		_, _ = os.Stdout.WriteString("syndic-check/1\nok ABC\n")
	case "ok-extra-line":
		_, _ = os.Stdout.WriteString("syndic-check/1\nok " + hash64 + "\nmore\n")
	case "ok-other-header":
		_, _ = os.Stdout.WriteString("syndic-check/2\nok " + hash64 + "\n")
	case "refused":
		_, _ = os.Stdout.WriteString("syndic-check/1\nrefused 2\nfirst\nsecond\n")
		os.Exit(1)
	case "refused-count-mismatch":
		_, _ = os.Stdout.WriteString("syndic-check/1\nrefused 3\nfirst\nsecond\n")
		os.Exit(1)
	case "refused-other-header":
		_, _ = os.Stdout.WriteString("other\nrefused 1\nfirst\n")
		os.Exit(1)
	case "ok-with-exit-1":
		_, _ = os.Stdout.WriteString("syndic-check/1\nok " + hash64 + "\n")
		os.Exit(1)
	case "refused-with-exit-0":
		_, _ = os.Stdout.WriteString("syndic-check/1\nrefused 1\nfirst\n")
	case "exit-3":
		os.Exit(3)
	case "big-stdout":
		_, _ = os.Stdout.Write([]byte("syndic-check/1\nok " + hash64 + "\n"))
		_, _ = os.Stdout.Write(make([]byte, MaxStdout))
		time.Sleep(time.Hour)
	case "big-stderr":
		_, _ = os.Stderr.Write(make([]byte, MaxStderr+1))
		time.Sleep(time.Hour)
	case "stderr-capped-ok":
		_, _ = os.Stderr.Write(make([]byte, MaxStderr))
		_, _ = os.Stdout.WriteString("syndic-check/1\nok " + hash64 + "\n")
	case "sleep":
		report(strconv.Itoa(os.Getpid()))
		time.Sleep(time.Hour)
	case "grandchild":
		gc := exec.Command(os.Args[0])
		gc.Env = append(os.Environ(), modeEnv+"=sleep", reportEnv+"="+os.Getenv(reportEnv)+".gc")
		gc.Stdout, gc.Stderr = os.Stdout, os.Stderr
		if err := gc.Start(); err != nil {
			os.Exit(9)
		}
		report(strconv.Itoa(os.Getpid()))
		time.Sleep(time.Hour)
	case "tmpfile":
		dir := childArg("-check-tmpdir=")
		_ = os.WriteFile(filepath.Join(dir, "probe-file"), []byte("x"), 0o600)
		report(dir)
		time.Sleep(time.Hour)
	case "describe":
		wd, _ := os.Getwd()
		in, _ := os.Stdin.Stat()
		null, _ := os.Stat(os.DevNull)
		out, _ := os.Stdout.Stat()
		errf, _ := os.Stderr.Stat()
		// Each target is read while the listing is open; the listing's own
		// descriptor is left out.
		var fds []string
		if dir, err := os.Open("/dev/fd"); err == nil {
			names, _ := dir.Readdirnames(-1)
			for _, name := range names {
				if name == strconv.Itoa(int(dir.Fd())) {
					continue
				}
				target, _ := os.Readlink("/dev/fd/" + name)
				fds = append(fds, name+"->"+target)
			}
			_ = dir.Close()
		}
		lines := []string{
			"args=" + strings.Join(os.Args[1:], "\x1f"),
			"wd=" + wd,
			"env=" + os.Getenv("RELOAD_TEST_MARKER"),
			"stdin_null=" + strconv.FormatBool(os.SameFile(in, null)),
			"stdout_pipe=" + strconv.FormatBool(out.Mode()&os.ModeNamedPipe != 0),
			"stderr_pipe=" + strconv.FormatBool(errf.Mode()&os.ModeNamedPipe != 0),
			"fds=" + strings.Join(fds, ","),
		}
		report(strings.Join(lines, "\n"))
		_, _ = os.Stdout.WriteString("syndic-check/1\nok " + hash64 + "\n")
	default:
		os.Exit(7)
	}
}

// legacyMain stands for a syndicd built before the trampoline: it parses the
// daemon's flags as syndicd does and, without -check, starts normally, which
// it reports in place of taking the lock and opening the journal.
func legacyMain(args []string) int {
	fs := flag.NewFlagSet("syndicd", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	for _, name := range []string{"roster", "journal", "secrets-dir", "probe-raw-dir", "probe-export-dir", "check-tmpdir"} {
		fs.String(name, "", "")
	}
	fs.Duration("check-deadline", 0, "")
	check := fs.Bool("check", false, "")
	fs.Bool("probe-missing", false, "")
	fs.Bool("version", false, "")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *check {
		_, _ = os.Stdout.WriteString("syndic-check/1\nok " + hash64 + "\n")
		return 0
	}
	report("started")
	return 0
}

// fixture sets the child's mode and a report file and returns the report path.
func fixture(t *testing.T, mode string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "report")
	t.Setenv(modeEnv, mode)
	t.Setenv(reportEnv, path)
	// Run kills and reaps what it starts, so a passing test leaves nothing to
	// signal. When a test fails, a process may remain; it is signalled only
	// if its environment still carries this test's unique report path, which
	// shows it is one this test started and not a pid that was reused.
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		for _, p := range []string{path, path + ".gc"} {
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			pid, err := strconv.Atoi(string(b))
			if err != nil || pid <= 1 || pid == os.Getpid() {
				continue
			}
			env, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
			if err != nil || !strings.Contains(string(env), reportEnv+"="+p+"\x00") {
				continue
			}
			// The child leads its own process group; take the group.
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	return path
}

// startRun runs the check in the background under a real outer deadline. When
// the test ends, by failure or not, it cancels the run (which kills and reaps
// the child's group) and joins it, so no setup failure leaves a child behind.
func startRun(t *testing.T, ctx context.Context, cfg Config) (<-chan Outcome, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	done := make(chan Outcome, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		done <- Run(ctx, cfg)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(60 * time.Second):
			t.Error("check did not return after cancel")
		}
	})
	return done, cancel
}

func runBounded(t *testing.T, cfg Config) Outcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out := Run(ctx, cfg)
	if ctx.Err() != nil {
		t.Fatal("check did not return in time")
	}
	return out
}

// fakeClock is a deadline the test fires.
type fakeClock struct {
	c     chan time.Time
	mu    sync.Mutex
	asked time.Duration
}

func newFakeClock() *fakeClock { return &fakeClock{c: make(chan time.Time, 1)} }

func (f *fakeClock) after(d time.Duration) (<-chan time.Time, func()) {
	f.mu.Lock()
	f.asked = d
	f.mu.Unlock()
	return f.c, func() {}
}

func (f *fakeClock) askedFor() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked
}

func (f *fakeClock) fire() { f.c <- time.Now() }

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	end := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func readReport(path string) (string, bool) {
	b, err := os.ReadFile(path)
	return string(b), err == nil && len(b) > 0
}

func gone(pid int) bool {
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return true
	}
	// A killed process whose parent is gone may wait to be reaped.
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	s := string(b)
	return strings.HasPrefix(s[strings.LastIndex(s, ")")+2:], "Z")
}

func TestOKRequiresExitZeroAndTwoWellFormedLines(t *testing.T) {
	fixture(t, "ok")
	out := runBounded(t, Config{})
	if !out.OK || out.Hash != hash64 || out.Detail != "" || out.Refusals != nil {
		t.Fatalf("outcome = %+v", out)
	}
}

func TestRefusalRequiresExitOneAndMatchingCount(t *testing.T) {
	fixture(t, "refused")
	out := runBounded(t, Config{})
	if out.OK || out.Detail != "" || len(out.Refusals) != 2 || out.Refusals[0] != "first" || out.Refusals[1] != "second" {
		t.Fatalf("outcome = %+v", out)
	}
}

func TestOtherwiseADetailWord(t *testing.T) {
	for _, tc := range []struct{ mode, detail string }{
		{"ok-noflag", DetailCheckError}, // a binary that does not know the flag
		{"exit-3", DetailCheckError},
		{"unknown-mode-exits-7", DetailCheckError},
		{"ok-badhash", DetailCheckOutput},
		{"ok-extra-line", DetailCheckOutput},
		{"ok-other-header", DetailCheckOutput},
		{"refused-count-mismatch", DetailCheckOutput},
		{"refused-other-header", DetailCheckOutput},
		{"ok-with-exit-1", DetailCheckOutput},
		{"refused-with-exit-0", DetailCheckOutput},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			fixture(t, tc.mode)
			out := runBounded(t, Config{})
			if out.OK || out.Refusals != nil || out.Canceled || out.Detail != tc.detail {
				t.Fatalf("outcome = %+v, want detail %s", out, tc.detail)
			}
		})
	}
}

func TestOversizedOutputKillsTheGroup(t *testing.T) {
	for _, mode := range []string{"big-stdout", "big-stderr"} {
		t.Run(mode, func(t *testing.T) {
			fixture(t, mode)
			clock := newFakeClock() // never fired: the excess alone ends it
			out := runBounded(t, Config{After: clock.after})
			if out.Detail != DetailCheckOutput || out.OK || out.Refusals != nil {
				t.Fatalf("outcome = %+v", out)
			}
		})
	}
}

func TestStderrAtItsCapIsNotExcessAndIsNeverReturned(t *testing.T) {
	fixture(t, "stderr-capped-ok")
	out := runBounded(t, Config{})
	if !out.OK {
		t.Fatalf("outcome = %+v", out)
	}
}

func TestDeadlineKillsTheWholeGroupWithAGrandchildHoldingThePipes(t *testing.T) {
	path := fixture(t, "grandchild")
	clock := newFakeClock()
	done, _ := startRun(t, context.Background(), Config{After: clock.after})
	var childPID, grandPID int
	waitFor(t, "child and grandchild", func() bool {
		a, ok1 := readReport(path)
		b, ok2 := readReport(path + ".gc")
		if !ok1 || !ok2 {
			return false
		}
		childPID, _ = strconv.Atoi(a)
		grandPID, _ = strconv.Atoi(b)
		return true
	})
	if clock.askedFor() != DefaultTimeout {
		t.Fatalf("deadline asked = %v, want %v", clock.askedFor(), DefaultTimeout)
	}
	clock.fire()
	select {
	case out := <-done:
		if out.Detail != DetailCheckTimeout || out.OK || out.Refusals != nil {
			t.Fatalf("outcome = %+v", out)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("check did not return")
	}
	waitFor(t, "the whole group gone", func() bool { return gone(childPID) && gone(grandPID) })
}

func TestCancelKillsTheGroupAndReaps(t *testing.T) {
	path := fixture(t, "sleep")
	done, cancel := startRun(t, context.Background(), Config{After: newFakeClock().after})
	var pid int
	waitFor(t, "child", func() bool {
		s, ok := readReport(path)
		if ok {
			pid, _ = strconv.Atoi(s)
		}
		return ok
	})
	cancel()
	select {
	case out := <-done:
		if !out.Canceled || out.OK || out.Detail != "" {
			t.Fatalf("outcome = %+v", out)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("check did not return")
	}
	waitFor(t, "child gone", func() bool { return gone(pid) })
}

func TestKilledCheckLeavesNoTemporaryFile(t *testing.T) {
	path := fixture(t, "tmpfile")
	parent := t.TempDir()
	clock := newFakeClock()
	done, _ := startRun(t, context.Background(), Config{After: clock.after, TempParent: parent})
	var dir string
	waitFor(t, "the probe's file", func() bool {
		d, ok := readReport(path)
		if !ok {
			return false
		}
		dir = d
		_, err := os.Stat(filepath.Join(dir, "probe-file"))
		return err == nil
	})
	if filepath.Dir(dir) != parent {
		t.Fatalf("temporary directory %s is not under %s", dir, parent)
	}
	clock.fire()
	var out Outcome
	select {
	case out = <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("check did not return after its deadline fired")
	}
	if out.Detail != DetailCheckTimeout {
		t.Fatalf("outcome = %+v", out)
	}
	if entries, _ := os.ReadDir(parent); len(entries) != 0 {
		t.Fatalf("left behind: %v", entries)
	}
}

func TestChildGetsArgumentsDirectoryEnvironmentAndOnlyItsThreeDescriptors(t *testing.T) {
	path := fixture(t, "describe")
	wd := t.TempDir()
	// A descriptor this process holds without close-on-exec must not reach it.
	inheritable(t)
	out := runBounded(t, Config{
		Args: []string{"-roster", "r.toml", "--probe-missing"},
		Dir:  wd,
		Env:  append(os.Environ(), "RELOAD_TEST_MARKER=marked"),
	})
	if !out.OK {
		t.Fatalf("outcome = %+v", out)
	}
	text, _ := readReport(path)
	got := map[string]string{}
	for _, l := range strings.Split(text, "\n") {
		k, v, _ := strings.Cut(l, "=")
		got[k] = v
	}
	args := strings.Split(got["args"], "\x1f")
	if len(args) != 6 || args[0] != "-check" || !strings.HasPrefix(args[1], "-check-deadline=10s") ||
		!strings.HasPrefix(args[2], "-check-tmpdir=") || strings.Join(args[3:], " ") != "-roster r.toml --probe-missing" {
		t.Fatalf("args = %q", args)
	}
	if real, _ := filepath.EvalSymlinks(wd); got["wd"] != wd && got["wd"] != real {
		t.Fatalf("wd = %q, want %q", got["wd"], wd)
	}
	if got["env"] != "marked" {
		t.Fatalf("environment not passed: %q", got["env"])
	}
	if got["stdin_null"] != "true" || got["stdout_pipe"] != "true" || got["stderr_pipe"] != "true" {
		t.Fatalf("standard descriptors: %v", got)
	}
	assertOnlyThreeDescriptors(t, got["fds"])
}

// assertOnlyThreeDescriptors checks the child's descriptors as it reported
// them: 0, 1 and 2, and beyond them only what its own runtime opened, which
// on Linux is anonymous inodes (the poller) and the cgroup files it reads its
// processor limit from. Elsewhere no descriptor beyond the three may be one
// of the kinds the engine held.
func assertOnlyThreeDescriptors(t *testing.T, fds string) {
	t.Helper()
	seen := map[string]bool{}
	for _, fd := range strings.Split(fds, ",") {
		n, target, _ := strings.Cut(fd, "->")
		seen[n] = true
		if n == "0" || n == "1" || n == "2" {
			continue
		}
		if runtime.GOOS == "linux" && (strings.HasPrefix(target, "anon_inode:") || strings.HasPrefix(target, "/sys/fs/cgroup/")) {
			continue
		}
		if runtime.GOOS != "linux" && !strings.Contains(target, "held-by-the-test") && target != os.DevNull && !strings.HasPrefix(target, "pipe:") {
			continue
		}
		t.Fatalf("inherited descriptor %s -> %s (all: %q)", n, target, fds)
	}
	if !seen["0"] || !seen["1"] || !seen["2"] {
		t.Fatalf("descriptors = %q", fds)
	}
}

// inheritable opens a file and returns a duplicate of its descriptor that is
// not close-on-exec, as a careless part of the engine might hold.
func inheritable(t *testing.T) int {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "held-by-the-test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Close(fd) })
	if flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != nil || flags&unix.FD_CLOEXEC != 0 {
		t.Fatalf("descriptor %d is close-on-exec (%v)", fd, err)
	}
	return fd
}

// A descriptor that another goroutine of the engine makes inheritable at the
// last moment before the child is started still does not reach it: nothing
// in the engine enumerates descriptors, so nothing can miss one.
func TestDescriptorOpenedJustBeforeTheStartDoesNotReachTheChild(t *testing.T) {
	path := fixture(t, "describe")
	var fd int
	beforeStartHook = func() { fd = inheritable(t) }
	t.Cleanup(func() { beforeStartHook = nil })
	out := runBounded(t, Config{})
	if !out.OK {
		t.Fatalf("outcome = %+v", out)
	}
	if fd <= 2 {
		t.Fatalf("hook did not run: fd %d", fd)
	}
	text, _ := readReport(path)
	for _, l := range strings.Split(text, "\n") {
		if v, ok := strings.CutPrefix(l, "fds="); ok {
			assertOnlyThreeDescriptors(t, v)
			return
		}
	}
	t.Fatalf("no descriptor report: %q", text)
}

func TestTrampolineRefusesToRunByHand(t *testing.T) {
	var stderr strings.Builder
	if code := Trampoline([]string{"/bin/true", "true"}, &stderr); code != 2 || !strings.Contains(stderr.String(), "not run by hand") {
		t.Fatalf("code %d, stderr %q", code, stderr.String())
	}
}

func TestLauncherThatCannotStart(t *testing.T) {
	fixture(t, "ok")
	out := runBounded(t, Config{Launcher: []string{filepath.Join(t.TempDir(), "absent"), TrampolineArg}})
	if out.Detail != DetailCheckNotStarted {
		t.Fatalf("outcome = %+v", out)
	}
}

func TestFallbackLauncherRunsThePathWithTheTrampolineFlag(t *testing.T) {
	exe := func() (string, error) { return "/path/syndicd", nil }
	for _, c := range []struct {
		goos string
		proc bool
		want []string
	}{
		{"linux", true, []string{"/proc/self/exe", TrampolineArg}},
		{"linux", false, []string{"/path/syndicd", TrampolineArg}},
		{"darwin", false, []string{"/path/syndicd", TrampolineArg}},
	} {
		got, err := launcherFor(c.goos, c.proc, exe)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("launcherFor(%s, %v) = %q, %v; want %q", c.goos, c.proc, got, err, c.want)
		}
	}
	if _, err := launcherFor("darwin", false, func() (string, error) { return "", errors.New("no") }); err == nil {
		t.Error("unresolvable executable accepted")
	}
}

// On the fallback path the trampoline is run through the file at the path.
// A file there that does not know the trampoline must not start normally.
func TestImageWithoutTheTrampolineDoesNotStartNormally(t *testing.T) {
	path := fixture(t, "legacy")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	launcher, err := launcherFor("darwin", false, func() (string, error) { return self, nil })
	if err != nil {
		t.Fatal(err)
	}
	out := runBounded(t, Config{Launcher: launcher, Args: []string{"-roster", "r.toml"}})
	if out.Detail != DetailCheckError || out.OK {
		t.Fatalf("outcome = %+v", out)
	}
	if text, err := os.ReadFile(path); err == nil {
		t.Fatalf("the image started normally: %q", text)
	}

	// The legacy image is faithful: given the trampoline as a word, as before,
	// its flag parsing would stop there and it would start normally.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "__check_exec", self, self, "-check", "-roster", "r.toml")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if text, _ := os.ReadFile(path); string(text) != "started" {
		t.Fatalf("legacy image did not start normally on a word: %q", text)
	}
}

func TestNoExecutable(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, exe := range map[string]func() (string, error){
		"removed":        func() (string, error) { return filepath.Join(dir, "gone"), nil },
		"not executable": func() (string, error) { return plain, nil },
		"directory":      func() (string, error) { return dir, nil },
		"unresolvable":   func() (string, error) { return "", errors.New("no") },
	} {
		t.Run(name, func(t *testing.T) {
			out := runBounded(t, Config{Executable: exe})
			if out.Detail != DetailNoExecutable || out.OK {
				t.Fatalf("outcome = %+v", out)
			}
		})
	}
}

func TestCheckNotStarted(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad")
	if err := os.WriteFile(bad, []byte("not a program"), 0o700); err != nil {
		t.Fatal(err)
	}
	out := runBounded(t, Config{Executable: func() (string, error) { return bad, nil }})
	if out.Detail != DetailCheckNotStarted {
		t.Fatalf("outcome = %+v", out)
	}
}

func TestIdentityDetectsReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exe")
	write := func(content string) {
		if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write("one")
	id, err := Identify(func() (string, error) { return path, nil })
	if err != nil {
		t.Fatal(err)
	}
	if id.Size != 3 || id.Ino == 0 || !id.Unchanged() {
		t.Fatalf("identity %+v", id)
	}
	old := id.ModTime
	// Same content and inode, modified time changed.
	if err := os.Chtimes(path, old.Add(time.Hour), old.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if id.Unchanged() {
		t.Fatal("modification time change not detected")
	}
	_ = os.Chtimes(path, old, old)
	if !id.Unchanged() {
		t.Fatal("restored file reported changed")
	}
	// Size.
	write("longer")
	if id.Unchanged() {
		t.Fatal("size change not detected")
	}
	// Replaced by another file of the same size (new inode).
	write("one")
	_ = os.Chtimes(path, old, old)
	other := path + ".new"
	if err := os.WriteFile(other, []byte("two"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(other, old, old)
	if err := os.Rename(other, path); err != nil {
		t.Fatal(err)
	}
	if id.Unchanged() {
		t.Fatal("replacement not detected")
	}
	// Removed.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if id.Unchanged() {
		t.Fatal("removal not detected")
	}
}

func TestRunRecordsTheIdentityBeforeTheChildRuns(t *testing.T) {
	fixture(t, "ok")
	out := runBounded(t, Config{})
	self, _ := os.Executable()
	if out.Identity.Path != self || !out.Identity.Unchanged() {
		t.Fatalf("identity = %+v", out.Identity)
	}
}

func TestWithoutCheckFlagsMakesTheCheckSettingsAuthoritative(t *testing.T) {
	cases := []struct{ in, want []string }{
		{[]string{"-check=false", "-roster", "r.toml"}, []string{"-roster", "r.toml"}},
		{[]string{"--check-tmpdir", "/x", "-probe-missing"}, []string{"-probe-missing"}},
		{[]string{"-check-deadline=1ns", "-journal", "-check=false"}, []string{"-journal", "-check=false"}},
		{[]string{"-roster", "r", "--", "-check=false"}, []string{"-roster", "r", "--", "-check=false"}},
		{[]string{"pos", "-check=false"}, []string{"pos", "-check=false"}},
	}
	for _, c := range cases {
		if got := withoutCheckFlags(c.in); !slices.Equal(got, c.want) {
			t.Errorf("withoutCheckFlags(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
