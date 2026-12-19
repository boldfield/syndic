package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/boldfield/syndic/internal/lockfile"
)

// The two environment additions of a reload (v12 delta, section 4, step 5):
// the identifier of the reload and the number of the lock's descriptor. The
// new image removes both before it starts any child.
const (
	reloadIDEnv     = "SYNDIC_RELOAD_ID"
	reloadLockFDEnv = "SYNDIC_RELOAD_LOCK_FD"
)

var reloadIDForm = regexp.MustCompile(`^[0-9a-f]{32}$`)

// handoffIn is what the previous image handed this one, read from the
// environment and removed from it.
type handoffIn struct {
	reloadID string // empty when absent or malformed
	lockFD   int    // -1 when absent or not a descriptor a lock can be
}

// takeHandoff reads and removes both additions. It runs before anything is
// started, so that no command, supervisor, MCP server or check child can
// inherit either, whichever way the lock is then taken.
func takeHandoff() handoffIn {
	in := handoffIn{lockFD: -1}
	if v, ok := os.LookupEnv(reloadIDEnv); ok && reloadIDForm.MatchString(v) {
		in.reloadID = v
	}
	if v, ok := os.LookupEnv(reloadLockFDEnv); ok {
		// Standard input, output and error are never the lock: a number
		// below 3 is not adopted, and not closed.
		if n, err := strconv.Atoi(v); err == nil && n >= 3 {
			in.lockFD = n
		}
	}
	_ = os.Unsetenv(reloadIDEnv)
	_ = os.Unsetenv(reloadLockFDEnv)
	return in
}

// acquireOrAdopt takes the lock: by adopting the descriptor the previous
// image passed on when it is the lock file and holds the lock, otherwise in
// the ordinary way (Adopt closes a descriptor it cannot adopt). The second
// result says why an offered descriptor was not adopted.
func acquireOrAdopt(path string, in handoffIn, now time.Time) (*lockfile.Lock, string, error) {
	var notAdopted string
	if in.lockFD >= 0 {
		lock, err := lockfile.Adopt(path, in.lockFD, now)
		if err == nil {
			return lock, "", nil
		}
		notAdopted = err.Error()
	}
	lock, err := lockfile.Acquire(path, now)
	return lock, notAdopted, err
}

// replacement is the process image that replaces this one: the arguments,
// environment and working directory of the original start. The executable is
// the one the reload's check ran (v12 delta, section 3, step 3), which the
// engine reports with its stop.
type replacement struct {
	argv []string // argv[0] and the arguments of the original start
	env  []string // the environment of the original start, without the additions
	dir  string   // the working directory of the original start
}

// execImage is syscall.Exec; tests that must not replace their process
// substitute it.
var execImage = syscall.Exec

// replaceImage hands the held lock to a new image of exe and does not return
// on success. The lock's descriptor is close-on-exec at all times but this
// call: PrepareHandoff clears the flag immediately before the replacement.
// Every other descriptor of the process is made close-on-exec, so exactly
// standard input, output, error and the lock are inherited. When the
// replacement fails the flag is set again and the error returned; the caller
// releases the lock.
func replaceImage(lock *lockfile.Lock, exe string, r replacement, reloadID string) error {
	if exe == "" {
		return errors.New("the executable's path is not known")
	}
	if r.dir != "" {
		if err := os.Chdir(r.dir); err != nil {
			return fmt.Errorf("working directory: %w", err)
		}
	}
	fd, err := lock.PrepareHandoff()
	if err != nil {
		return err
	}
	closeOnExecAllBut(fd)
	env := append(slices.Clip(r.env),
		reloadIDEnv+"="+reloadID,
		reloadLockFDEnv+"="+strconv.Itoa(fd))
	err = withSignalsUnblocked(func() error {
		return execImage(exe, r.argv, env)
	})
	unix.CloseOnExec(fd)
	return fmt.Errorf("execute %s: %w", exe, err)
}

// closeOnExecAllBut sets close-on-exec on every open descriptor above standard
// error except keep, so a descriptor that was opened without the flag cannot
// reach the new image.
func closeOnExecAllBut(keep int) {
	// Names only: on macOS the reader's own descriptor is listed and cannot
	// be examined once the read ends. It is close-on-exec already.
	d, err := os.Open("/dev/fd")
	if err != nil {
		return
	}
	names, _ := d.Readdirnames(-1)
	_ = d.Close()
	for _, name := range names {
		n, err := strconv.Atoi(name)
		if err != nil || n <= 2 || n == keep {
			continue
		}
		unix.CloseOnExec(n)
	}
}
