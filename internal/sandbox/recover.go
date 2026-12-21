package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"
)

// Recovery of what an earlier engine left (v7 delta, section 8, "Engine stop
// and recovery"). A supervisor holds its call's Spec.Lock from before it
// starts until it exits, and it exits only once nothing it contains remains:
// when the engine dies it runs the termination sequence itself and goes on
// signalling until then. A lock held is therefore a supervisor, and perhaps
// its containment, still running.
//
// A lock free does not show the containment empty on its own: a supervisor
// killed outright releases its lock at once, and on macOS and under the
// unsandboxed backend what it contained may outlive it. So the lock file also
// records the containment's identity. The engine writes the container's name
// and configuration before the supervisor starts; the supervisor appends the
// command's process ID once it has started it; and the supervisor empties the
// file once nothing it contains remains, or once it knows nothing started. A
// lock free over an empty file, or no file, is nothing running. A lock free
// over a record is a supervisor that ended without confirming its containment
// empty, and the backend looks for what survives it by the identity recorded.

// lockRecord is the identity of a call's containment, as its lock file
// records it.
type lockRecord struct {
	// Container and Config are the container's name and configuration as
	// the engine sent them to the supervisor.
	Container string          `json:"container"`
	Config    json.RawMessage `json:"config,omitempty"`
	// PID is the command's process ID, appended by the supervisor once the
	// command has started; zero when it was not recorded.
	PID int `json:"pid,omitempty"`
}

// writeLockRecord writes the first line of the record of the lock file f:
// the container the supervisor is to start, and its configuration.
func writeLockRecord(f *os.File, container string, config json.RawMessage) error {
	b, err := json.Marshal(lockRecord{Container: container, Config: config})
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("sandbox: lock file: %w", err)
	}
	return nil
}

// appendLockPID appends the command's process ID to the record of the lock
// file f.
func appendLockPID(f *os.File, pid int) error {
	b, err := json.Marshal(lockRecord{PID: pid})
	if err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return err
}

// readLockRecord reads the record of the lock file at path, nil when there is
// none. A first line not written whole was being written before the
// supervisor started, and is no record; a later line not written whole is
// ignored.
func readLockRecord(path string) (*lockRecord, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(nil, len(b)+1)
	var rec *lockRecord
	for sc.Scan() {
		var line lockRecord
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			continue
		}
		if rec == nil {
			if line.Container == "" {
				return nil, nil
			}
			rec = &line
			continue
		}
		if line.PID != 0 {
			rec.PID = line.PID
		}
	}
	return rec, nil
}

// LockRecordContainer returns the container named by the supervisor lock
// record at path, as the engine wrote it before the supervisor started, and
// "" when there is no record: no file, or one the supervisor emptied once
// nothing it contained remained or once it knew nothing started. The name
// says which backend started the containment, UnconfinedContainer for the
// unconfined one, so that recovery can hand each leftover to the backend
// whose Recover reads its record.
func LockRecordContainer(path string) (string, error) {
	rec, err := readLockRecord(path)
	if err != nil || rec == nil {
		return "", err
	}
	return rec.Container, nil
}

// errSupervisorEnded is the supervisor of a recovered call ending without
// having confirmed its containment empty.
var errSupervisorEnded = errors.New("sandbox: the supervisor ended without confirming its containment empty")

// survivors finds, by its record, what remains of a call's containment
// after its supervisor ended without confirming it empty: nil when nothing
// does, an error when the backend cannot tell.
type survivors func(ctx context.Context, rec lockRecord) (Terminable, error)

// takeLock creates the lock file at path and takes its lock, without
// waiting. The returned file is close-on-exec.
func takeLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("sandbox: lock file: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("sandbox: lock file %s: %w", path, err)
	}
	return f, nil
}

// supervisorLockFree reports whether nothing holds the lock at path. A path with no
// file is free.
func supervisorLockFree(path string) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	switch err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); {
	case err == nil:
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return true, nil
	case errors.Is(err, syscall.EWOULDBLOCK):
		return false, nil
	default:
		return false, err
	}
}

// recoverCall implements Recoverer for a supervised backend, which finds
// what survives a supervisor killed outright by surviving.
func (s Supervisor) recoverCall(ctx context.Context, spec Spec, surviving survivors) (Terminable, error) {
	if spec.Lock == "" {
		return nil, errors.New("sandbox: no lock file to recover by")
	}
	free, err := supervisorLockFree(spec.Lock)
	if err != nil {
		return nil, fmt.Errorf("sandbox: lock file %s: %w", spec.Lock, err)
	}
	if !free {
		return supervisorRemnant{lock: spec.Lock}, nil
	}
	rec, err := readLockRecord(spec.Lock)
	if err != nil {
		return nil, fmt.Errorf("sandbox: lock file %s: %w", spec.Lock, err)
	}
	if rec == nil {
		return nil, nil
	}
	return surviving(ctx, *rec)
}

// supervisorRemnant is a supervisor an earlier engine left running. The
// engine has lost its control pipe, so it cannot signal the containment: the
// supervisor, which saw the engine go, runs the termination sequence on its
// own. Terminate does nothing, and ConfirmEmpty waits for the supervisor to
// release its lock, and confirms only if the supervisor emptied its record
// first: one killed outright before then leaves what survives it to the next
// recovery.
type supervisorRemnant struct {
	lock string
}

// Terminate implements Terminable.
func (supervisorRemnant) Terminate(syscall.Signal) error { return nil }

// ConfirmEmpty implements Terminable.
func (r supervisorRemnant) ConfirmEmpty(ctx context.Context) error {
	return pollUntil(ctx, func() (bool, error) {
		free, err := supervisorLockFree(r.lock)
		if err != nil || !free {
			return false, err
		}
		rec, err := readLockRecord(r.lock)
		if err != nil {
			return false, err
		}
		if rec != nil {
			return false, errSupervisorEnded
		}
		return true, nil
	})
}

// Recover implements Recoverer. What survives a supervisor killed outright
// is found by the profile membership its record names.
func (b *MacOSSandboxExec) Recover(ctx context.Context, spec Spec) (Terminable, error) {
	return b.sup.recoverCall(ctx, spec, func(_ context.Context, rec lockRecord) (Terminable, error) {
		if rec.Container != containSandboxProfile {
			return nil, fmt.Errorf("sandbox: lock file records container %q, not %q", rec.Container, containSandboxProfile)
		}
		var files macContainer
		if err := json.Unmarshal(rec.Config, &files); err != nil {
			return nil, fmt.Errorf("sandbox: lock file: %w", err)
		}
		if files.AllowToken == "" || files.DenyToken == "" {
			return nil, errors.New("sandbox: lock file records no membership tokens")
		}
		return macSurvivors(files)
	})
}

// Recover implements Recoverer. A killed supervisor leaves the process group
// it contained, which is found by the process ID its record names. That ID
// may since lead an unrelated group, so a group still there is not signalled
// but waited for: the containment is confirmed empty only once no group of
// that ID exists.
func (n *None) Recover(ctx context.Context, spec Spec) (Terminable, error) {
	return n.Supervisor.recoverCall(ctx, spec, func(_ context.Context, rec lockRecord) (Terminable, error) {
		if rec.PID == 0 {
			return nil, errors.New("sandbox: the supervisor ended with no process group recorded")
		}
		g := groupRemnant{pgid: rec.PID}
		if !g.remains() {
			return nil, nil
		}
		return g, nil
	})
}

// groupRemnant is a process group a killed supervisor may have left.
type groupRemnant struct {
	pgid int
}

func (g groupRemnant) remains() bool {
	return !errors.Is(syscall.Kill(-g.pgid, 0), syscall.ESRCH)
}

// Terminate implements Terminable: it signals nothing.
func (groupRemnant) Terminate(syscall.Signal) error { return nil }

// ConfirmEmpty implements Terminable.
func (g groupRemnant) ConfirmEmpty(ctx context.Context) error {
	return pollUntil(ctx, func() (bool, error) { return !g.remains(), nil })
}

// pollUntil calls done, at growing intervals, until it reports true or an
// error, or ctx ends.
func pollUntil(ctx context.Context, done func() (bool, error)) error {
	interval := time.Millisecond
	for {
		ok, err := done()
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
		if interval < 50*time.Millisecond {
			interval *= 2
		}
	}
}
