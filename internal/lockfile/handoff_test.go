package lockfile

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const (
	helperModeEnv = "LOCKFILE_TEST_HELPER"
	helperPathEnv = "LOCKFILE_TEST_PATH"
	helperFDEnv   = "LOCKFILE_TEST_FD"
)

// TestHelperProcess is the re-executed test binary. It does nothing unless
// helperModeEnv is set.
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv(helperModeEnv)
	if mode == "" {
		t.Skip("helper process only")
	}
	switch mode {
	case "adopt":
		helperAdopt()
	case "probe-fd":
		helperProbeFD()
	}
	os.Exit(0)
}

func helperFD() int {
	fd, err := strconv.Atoi(os.Getenv(helperFDEnv))
	if err != nil {
		fmt.Println("bad fd")
		os.Exit(2)
	}
	return fd
}

// helperAdopt adopts the descriptor, reports, starts a grandchild that probes
// the descriptor, relays its report, and then holds the lock until stdin closes.
func helperAdopt() {
	fd := helperFD()
	l, err := Adopt(os.Getenv(helperPathEnv), fd, time.Unix(1700000000, 0).UTC())
	if err != nil {
		fmt.Println("adopt-error", err)
		os.Exit(3)
	}
	fmt.Println("adopted")

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), helperModeEnv+"=probe-fd")
	out, err := cmd.Output()
	if err != nil {
		fmt.Println("grandchild-error", err)
		os.Exit(4)
	}
	fmt.Print(string(out))

	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	_ = l.Release()
}

// helperProbeFD reports whether the descriptor named in the environment is open.
func helperProbeFD() {
	var st syscall.Stat_t
	if err := syscall.Fstat(helperFD(), &st); err != nil {
		fmt.Println("grandchild-fd closed")
		return
	}
	fmt.Println("grandchild-fd open")
}

type helperProc struct {
	cmd   *exec.Cmd
	stdin interface{ Close() error }
	lines *bufio.Scanner
}

// startHelper starts the test binary in the given mode in its own process
// group, with a deadline, and kills the group when the test ends.
func startHelper(t *testing.T, mode, path string, fd int) *helperProc {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(),
		helperModeEnv+"="+mode,
		helperPathEnv+"="+path,
		helperFDEnv+"="+strconv.Itoa(fd),
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})
	return &helperProc{cmd: cmd, stdin: stdin, lines: bufio.NewScanner(stdout)}
}

func (h *helperProc) line(t *testing.T) string {
	t.Helper()
	if !h.lines.Scan() {
		t.Fatalf("helper ended without output: %v", h.lines.Err())
	}
	return h.lines.Text()
}

func TestPrepareHandoffClearsCloseOnExec(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.lock")
	l, err := Acquire(path, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()

	flags := func(fd int) int {
		r, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
		if errno != 0 {
			t.Fatal(errno)
		}
		return int(r)
	}
	if flags(int(l.file.Fd()))&syscall.FD_CLOEXEC == 0 {
		t.Fatal("descriptor should be close-on-exec after Acquire")
	}
	fd, err := l.PrepareHandoff()
	if err != nil {
		t.Fatal(err)
	}
	if fd != int(l.file.Fd()) {
		t.Fatalf("returned fd %d, want %d", fd, l.file.Fd())
	}
	if flags(fd)&syscall.FD_CLOEXEC != 0 {
		t.Fatal("close-on-exec still set after PrepareHandoff")
	}
}

func TestAdoptKeepsLockHeldWithoutGap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.lock")
	l, err := Acquire(path, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	fd, err := l.PrepareHandoff()
	if err != nil {
		t.Fatal(err)
	}

	child := startHelper(t, "adopt", path, fd)

	// Hammer Acquire from before the child adopts until well after the old
	// holder's descriptor is closed; no attempt may ever succeed.
	var stop atomic.Bool
	var acquired atomic.Int64
	var attempts atomic.Int64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stop.Load() {
			if got, err := Acquire(path, time.Now()); err == nil {
				acquired.Add(1)
				_ = got.Release()
			}
			attempts.Add(1)
		}
	}()

	if got := child.line(t); got != "adopted" {
		stop.Store(true)
		wg.Wait()
		t.Fatalf("child reported %q", got)
	}
	// The old image goes away: close its descriptor without unlocking.
	if err := l.file.Close(); err != nil {
		t.Fatal(err)
	}
	// Let the hammer run a few more attempts with only the child holding it.
	before := attempts.Load()
	for attempts.Load() < before+50 {
		time.Sleep(time.Millisecond)
	}
	stop.Store(true)
	wg.Wait()

	if n := acquired.Load(); n != 0 {
		t.Fatalf("a second Acquire succeeded %d times during handoff", n)
	}

	_, err = Acquire(path, time.Now())
	var held *HeldError
	if !errors.As(err, &held) {
		t.Fatalf("Acquire after adoption = %v, want HeldError", err)
	}
	if held.Holder.PID != child.cmd.Process.Pid {
		t.Fatalf("holder PID %d, want child %d", held.Holder.PID, child.cmd.Process.Pid)
	}
	if want := time.Unix(1700000000, 0).UTC(); !held.Holder.StartedAt.Equal(want) {
		t.Fatalf("holder start %v, want %v", held.Holder.StartedAt, want)
	}

	// A child of the new image does not inherit the descriptor.
	if got := child.line(t); got != "grandchild-fd closed" {
		t.Fatalf("grandchild report %q, want descriptor closed", got)
	}
	_ = child.stdin.Close()
	if err := child.cmd.Wait(); err != nil && !strings.Contains(err.Error(), "signal") {
		t.Fatalf("child exit: %v", err)
	}
}

func TestAdoptRefusesDescriptorThatIsNotTheLockFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "engine.lock")
	other, err := os.OpenFile(filepath.Join(dir, "other"), os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	fd, err := syscall.Dup(int(other.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	_ = other.Close()

	holder, err := Acquire(path, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Release() }()

	if l, err := Adopt(path, fd, time.Now()); err == nil {
		_ = l.Release()
		t.Fatal("Adopt accepted a descriptor that is not the lock file")
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err == nil {
		_ = syscall.Close(fd)
		t.Fatal("refused descriptor was not closed")
	}
}

func TestAdoptRefusesLockFileHeldByAnotherHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.lock")
	holder, err := Acquire(path, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Release() }()
	before, err := ReadHolder(path)
	if err != nil {
		t.Fatal(err)
	}

	// A separate open of the same file: right file, no lock through it.
	f, err := os.OpenFile(path, os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	if l, err := Adopt(path, fd, time.Now().Add(time.Hour)); err == nil {
		_ = l.Release()
		t.Fatal("Adopt accepted a descriptor holding no lock")
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err == nil {
		_ = syscall.Close(fd)
		t.Fatal("refused descriptor was not closed")
	}
	after, err := ReadHolder(path)
	if err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("holder record changed by refused adoption: %v -> %v", before, after)
	}
	if _, err := Acquire(path, time.Now()); !errors.Is(err, ErrHeld) {
		t.Fatalf("original holder lost the lock: %v", err)
	}
}

func TestAdoptRefusesClosedDescriptor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.lock")
	if l, err := Acquire(path, time.Now()); err != nil {
		t.Fatal(err)
	} else {
		_ = l.Release()
	}
	if l, err := Adopt(path, 1<<20, time.Now()); err == nil {
		_ = l.Release()
		t.Fatal("Adopt accepted a descriptor that is not open")
	}
}
