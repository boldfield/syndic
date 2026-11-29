package sandbox

import (
	"context"
	"errors"
	"os"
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

// killSupervisor kills r's supervisor outright and waits until it is reaped.
func killSupervisor(t *testing.T, r *running) {
	t.Helper()
	if err := r.p.cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("kill the supervisor: %v", err)
	}
	select {
	case <-r.p.reaped:
	case <-time.After(30 * time.Second):
		t.Fatal("the supervisor was not reaped")
	}
}

// While a command runs, its lock file records the container and the
// command's process ID; once nothing remains the record is empty.
func TestSupervisorLockRecord(t *testing.T) {
	r, spec := startLocked(t, Sequence{KillGrace: 100 * time.Millisecond, CleanupDeadline: 10 * time.Second}, scriptHonoursTerm)
	r.waitReady(t)
	rec, err := readLockRecord(spec.Lock)
	if err != nil || rec == nil {
		t.Fatalf("record while running: %v, %v", rec, err)
	}
	if rec.Container != containProcessGroup || rec.PID != r.pgid() {
		t.Errorf("record %+v, want container %q and process %d", rec, containProcessGroup, r.pgid())
	}
	if !(Sequence{KillGrace: 100 * time.Millisecond, CleanupDeadline: 10 * time.Second}).Run(r.p, false, nil) {
		t.Fatal("not confirmed empty")
	}
	if b, err := os.ReadFile(spec.Lock); err != nil || len(b) != 0 {
		t.Errorf("lock file once empty: %q, %v; want it empty", b, err)
	}
}

// A first line not written whole is no record; a later one is ignored.
func TestReadLockRecordPartial(t *testing.T) {
	path := filepath.Join(t.TempDir(), "supervisor.lock")
	for _, c := range []struct {
		content string
		want    *lockRecord
	}{
		{"", nil},
		{`{"contai`, nil},
		{"{\"container\":\"process_group\"}\n{\"pi", &lockRecord{Container: containProcessGroup}},
		{"{\"container\":\"process_group\"}\n{\"pid\":42}\n", &lockRecord{Container: containProcessGroup, PID: 42}},
	} {
		if err := os.WriteFile(path, []byte(c.content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := readLockRecord(path)
		if err != nil {
			t.Fatalf("%q: %v", c.content, err)
		}
		if (got == nil) != (c.want == nil) || (got != nil && (got.Container != c.want.Container || got.PID != c.want.PID)) {
			t.Errorf("%q: record %+v, want %+v", c.content, got, c.want)
		}
	}
}

// A supervisor killed outright frees its lock while its process group
// survives. Recovery does not take the free lock as the containment empty:
// it is not confirmed while the group remains, and is once it has gone.
func TestSupervisorRecoverKilledSupervisorGroupSurvives(t *testing.T) {
	r, spec := startLocked(t, Sequence{}, scriptHonoursTerm)
	r.waitReady(t)
	pgid := r.pgid()
	t.Cleanup(func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
	killSupervisor(t, r)
	if errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
		t.Fatal("the process group did not survive its supervisor")
	}
	b := NewNone(testSupervisor(t, Sequence{}))
	found, err := b.Recover(context.Background(), spec)
	if err != nil || found == nil {
		t.Fatalf("Recover after the supervisor was killed: %v, %v; want what survives", found, err)
	}
	seq := Sequence{KillGrace: 50 * time.Millisecond, CleanupDeadline: 200 * time.Millisecond}
	if seq.Run(found, false, nil) {
		t.Fatal("confirmed empty while the process group survives")
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
	groupGone(t, pgid)
	if !seq.Run(found, false, nil) {
		t.Error("not confirmed empty once the process group has gone")
	}
	if found, err := b.Recover(context.Background(), spec); err != nil || found != nil {
		t.Errorf("Recover once the group has gone: %v, %v; want nothing", found, err)
	}
}

// A supervisor recovered while it runs, and then killed outright before it
// confirms its containment empty, does not confirm the containment empty.
func TestSupervisorRemnantKilledUnconfirmed(t *testing.T) {
	r, spec := startLocked(t, Sequence{}, scriptHonoursTerm)
	r.waitReady(t)
	pgid := r.pgid()
	t.Cleanup(func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
	found, err := NewNone(testSupervisor(t, Sequence{})).Recover(context.Background(), spec)
	if err != nil || found == nil {
		t.Fatalf("Recover: %v, %v", found, err)
	}
	killSupervisor(t, r)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := found.ConfirmEmpty(ctx); !errors.Is(err, errSupervisorEnded) {
		t.Errorf("ConfirmEmpty after the supervisor was killed: %v, want %v", err, errSupervisorEnded)
	}
}
