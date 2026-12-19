package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	execImage = func(exe string, argv, env []string) error {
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
	err = replaceImage(lock, "/nonexistent/syndicd", next, "id123")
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
	if err := replaceImage(lock, "", next, "id"); err == nil {
		t.Fatal("no executable path accepted")
	}
}
