package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// Recovery of what an earlier engine left (v7 delta, section 8, "Engine stop
// and recovery"). A supervisor holds its call's Spec.Lock from before it
// starts until it exits, and it exits only once nothing it contains remains:
// when the engine dies it runs the termination sequence itself and goes on
// signalling until then. A lock held is therefore a supervisor, and perhaps
// its containment, still running; a lock free, or a lock file never made,
// is neither. A supervisor killed outright releases its lock at once: on
// Linux the kernel then kills its PID namespace, while elsewhere what it
// contained may outlive it unseen.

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

// recoverCall implements Recoverer for a supervised backend.
func (s Supervisor) recoverCall(_ context.Context, spec Spec) (Terminable, error) {
	if spec.Lock == "" {
		return nil, errors.New("sandbox: no lock file to recover by")
	}
	free, err := supervisorLockFree(spec.Lock)
	if err != nil {
		return nil, fmt.Errorf("sandbox: lock file %s: %w", spec.Lock, err)
	}
	if free {
		return nil, nil
	}
	return supervisorRemnant{lock: spec.Lock}, nil
}

// supervisorRemnant is a supervisor an earlier engine left running. The
// engine has lost its control pipe, so it cannot signal the containment: the
// supervisor, which saw the engine go, runs the termination sequence on its
// own. Terminate does nothing, and ConfirmEmpty waits for the supervisor to
// release its lock.
type supervisorRemnant struct {
	lock string
}

// Terminate implements Terminable.
func (supervisorRemnant) Terminate(syscall.Signal) error { return nil }

// ConfirmEmpty implements Terminable.
func (r supervisorRemnant) ConfirmEmpty(ctx context.Context) error {
	interval := time.Millisecond
	for {
		free, err := supervisorLockFree(r.lock)
		if err != nil {
			return err
		}
		if free {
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

// Recover implements Recoverer.
func (b *MacOSSandboxExec) Recover(ctx context.Context, spec Spec) (Terminable, error) {
	return b.sup.recoverCall(ctx, spec)
}

// Recover implements Recoverer.
func (n *None) Recover(ctx context.Context, spec Spec) (Terminable, error) {
	return n.Supervisor.recoverCall(ctx, spec)
}
