package sandbox

import (
	"context"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// startLocked starts script under the unsandboxed backend with a lock file,
// and returns the command's process and the spec it was started with.
func startLocked(t *testing.T, seq Sequence, script string) (*running, Spec) {
	t.Helper()
	dir := t.TempDir()
	spec := shellSpec(dir, script)
	spec.Lock = filepath.Join(t.TempDir(), "supervisor.lock")
	proc, err := NewNone(testSupervisor(t, seq)).Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	r := &running{p: proc.(*supervisedProcess), eof: make(chan struct{}), waited: make(chan struct{})}
	go func() {
		defer close(r.eof)
		buf := make([]byte, 4096)
		for {
			n, err := r.p.Output().Read(buf)
			r.mu.Lock()
			r.out.Write(buf[:n])
			r.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = r.p.Terminate(syscall.SIGKILL)
		_ = r.p.Output().Close()
		select {
		case <-r.p.reaped:
		case <-time.After(30 * time.Second):
			t.Errorf("supervisor did not exit")
		}
	})
	return r, spec
}

// After the engine's death, a supervisor still running is found by its lock,
// and the sequence run on what is found confirms empty once the supervisor
// has terminated everything and exited; then nothing is found.
func TestSupervisorRecoverAfterEngineDeath(t *testing.T) {
	seq := Sequence{KillGrace: 100 * time.Millisecond, CleanupDeadline: 10 * time.Second}
	r, spec := startLocked(t, seq, `[ -e /dev/fd/5 ] && echo leaked; `+scriptIgnoresTerm)
	r.waitReady(t)
	if strings.Contains(r.output(), "leaked") {
		t.Fatal("the command inherited the lock's descriptor")
	}
	pgid := r.pgid()
	b := NewNone(testSupervisor(t, seq))
	found, err := b.Recover(context.Background(), spec)
	if err != nil || found == nil {
		t.Fatalf("Recover of a running supervisor: %v, %v; want what remains", found, err)
	}
	// The engine's end closes, as on the engine's death.
	_ = r.p.ctl.Close()
	if !seq.Run(found, false, nil) {
		t.Fatal("the recovered containment was not confirmed empty")
	}
	groupGone(t, pgid)
	if found, err := b.Recover(context.Background(), spec); err != nil || found != nil {
		t.Errorf("Recover once the supervisor has gone: %v, %v; want nothing", found, err)
	}
}

// A supervisor that does not end is not confirmed empty.
func TestSupervisorRecoverUnconfirmedWhileRunning(t *testing.T) {
	r, spec := startLocked(t, Sequence{}, scriptHonoursTerm)
	r.waitReady(t)
	found, err := NewNone(testSupervisor(t, Sequence{})).Recover(context.Background(), spec)
	if err != nil || found == nil {
		t.Fatalf("Recover: %v, %v", found, err)
	}
	seq := Sequence{KillGrace: 50 * time.Millisecond, CleanupDeadline: 200 * time.Millisecond}
	if seq.Run(found, false, nil) {
		t.Error("confirmed empty while the supervisor and its command run")
	}
}

// A lock file never made, as when the engine died before the supervisor
// started, holds nothing; a spec without a lock cannot be recovered by.
func TestSupervisorRecoverNothingStarted(t *testing.T) {
	b := NewNone(testSupervisor(t, Sequence{}))
	spec := Spec{Lock: filepath.Join(t.TempDir(), "supervisor.lock")}
	if found, err := b.Recover(context.Background(), spec); err != nil || found != nil {
		t.Errorf("Recover with no lock file: %v, %v; want nothing", found, err)
	}
	if _, err := b.Recover(context.Background(), Spec{}); err == nil {
		t.Error("Recover without a lock path: want an error")
	}
}
