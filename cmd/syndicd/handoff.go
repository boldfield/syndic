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

// stopSignalled is the reason a replacement was not made: n stop signals
// arrived before it.
type stopSignalled int

func (n stopSignalled) Error() string {
	return fmt.Sprintf("%d stop signals before the replacement", int(n))
}

// replaceImage hands the held lock to a new image of exe and does not return
// on success. The lock's descriptor is close-on-exec at all times but this
// call: PrepareHandoff clears the flag immediately before the replacement.
// Every other descriptor of the process is made close-on-exec, so exactly
// standard input, output, error and the lock are inherited; when that cannot
// be established the replacement is not made. ready runs last, immediately
// before the system call, on the thread that makes it; when it returns an
// error the replacement is not made and that error is returned as it is.
// When the replacement is not made, or fails, the flag is set again and the
// error returned; the caller releases the lock.
func replaceImage(lock *lockfile.Lock, exe string, r replacement, reloadID string, ready func() error) error {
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
	if err := closeOnExecAllBut(fd); err != nil {
		unix.CloseOnExec(fd)
		return err
	}
	env := append(slices.Clip(r.env),
		reloadIDEnv+"="+reloadID,
		reloadLockFDEnv+"="+strconv.Itoa(fd))
	executed := false
	err = withSignalsUnblocked(func() error {
		if ready != nil {
			if err := ready(); err != nil {
				return err
			}
		}
		executed = true
		return execImage(exe, r.argv, env)
	})
	unix.CloseOnExec(fd)
	if !executed {
		return err
	}
	return fmt.Errorf("execute %s: %w", exe, err)
}

// closeRange sets close-on-exec on every descriptor above standard error but
// keep without listing them, where the system can (closeRangeOnExec); tests
// substitute it to take the other ways.
var closeRange = closeRangeOnExec

// closeOnExecAllBut sets close-on-exec on every open descriptor above standard
// error except keep, so a descriptor that was opened without the flag cannot
// reach the new image. Where no system call does it for a range, the open
// descriptors are listed. Listing needs a descriptor of its own: when the
// process has as many open as its soft limit allows, the limit is raised to
// the hard one for the listing and then restored. Trying every number below
// a limit would not do, because a descriptor opened before the limit was
// lowered stays open above it. It reports an error when the descriptors can
// be neither swept by a range nor listed.
func closeOnExecAllBut(keep int) error {
	if closeRange(keep) == nil {
		return nil
	}
	fds, err := openDescriptors()
	if err != nil {
		fds, err = openDescriptorsRaisingTheLimit(err)
	}
	if err != nil {
		return fmt.Errorf("descriptors: they cannot be listed: %w", err)
	}
	for _, n := range fds {
		if err := setCloseOnExec(n, keep); err != nil {
			return err
		}
	}
	return nil
}

// openDescriptorsRaisingTheLimit lists the open descriptors with the soft
// limit on open descriptors raised to the hard one, which it restores
// afterwards. first is why the listing failed without it, reported when the
// limit cannot be raised.
func openDescriptorsRaisingTheLimit(first error) ([]int, error) {
	var lim unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &lim); err != nil {
		return nil, first
	}
	if lim.Cur >= lim.Max {
		return nil, first
	}
	// macOS refuses a soft limit above the most a process may open, which an
	// unlimited hard limit is; a few more than the soft limit then do.
	raised := lim
	raised.Cur = lim.Max
	if err := unix.Setrlimit(unix.RLIMIT_NOFILE, &raised); err != nil {
		raised.Cur = min(lim.Cur+64, lim.Max)
		if err := unix.Setrlimit(unix.RLIMIT_NOFILE, &raised); err != nil {
			return nil, first
		}
	}
	fds, err := openDescriptors()
	if rerr := unix.Setrlimit(unix.RLIMIT_NOFILE, &lim); rerr != nil && err == nil {
		err = fmt.Errorf("restore the limit on open descriptors: %w", rerr)
	}
	return fds, err
}

// openDescriptors lists the process's open descriptors. On macOS the
// reader's own descriptor is listed and is closed once the read ends.
func openDescriptors() ([]int, error) {
	d, err := os.Open("/dev/fd")
	if err != nil {
		return nil, err
	}
	names, err := d.Readdirnames(-1)
	_ = d.Close()
	if err != nil {
		return nil, err
	}
	fds := make([]int, 0, len(names))
	for _, name := range names {
		if n, err := strconv.Atoi(name); err == nil {
			fds = append(fds, n)
		}
	}
	return fds, nil
}

// setCloseOnExec sets close-on-exec on descriptor n, unless it is standard
// input, output or error or keep. A number that is not an open descriptor is
// passed over.
func setCloseOnExec(n, keep int) error {
	if n <= 2 || n == keep {
		return nil
	}
	if _, err := unix.FcntlInt(uintptr(n), unix.F_SETFD, unix.FD_CLOEXEC); err != nil && !errors.Is(err, unix.EBADF) {
		return fmt.Errorf("descriptors: close-on-exec on %d: %w", n, err)
	}
	return nil
}
