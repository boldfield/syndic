package main

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"regexp"
	"runtime"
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

// The daemon's main goroutine is kept on the process's first thread. A
// stop signal sent to the process is given by the kernel to that thread
// first when it may take it, so during a reload's handoff, which runs on
// the main goroutine, the runtime's handler runs on the thread that is
// about to replace the image and the last look below sees it (v12 delta,
// section 3, "Stop signals").
func init() {
	runtime.LockOSThread()
}

// execImage is the replacement itself: the last look for a stop signal and
// the call that replaces the image, which nothing separates (replaceNow).
// Tests that must not replace their process substitute it.
var execImage = replaceNow

// stopSignalled is the reason a replacement was not made: n stop signals
// arrived before it.
type stopSignalled int

func (n stopSignalled) Error() string {
	return fmt.Sprintf("%d stop signals before the replacement", int(n))
}

// replaceNow takes the last look for a stop signal and, finding none,
// replaces the process image with syscall.Exec; it does not return on
// success. The handlers os/signal installed stay in place to the end: a
// signal they catch before the system call is on signals and cancels the
// replacement, and the system call itself gives every caught signal its
// default action in the new image, including one the first image was
// started ignoring, since signal.Notify installs a handler over an
// inherited ignore. Until the new image installs handlers of its own, a
// stop signal ends it (v12 delta, section 3, "Stop signals").
//
// After the look only syscall.Exec runs, and a signal caught before its
// system call takes effect is lost: the new image starts as if none had
// been sent (OQ-25, in docs/design/open-questions.md, and its interim
// reading). The interval is what syscall.Exec does before the system call:
// it builds the arguments, takes the runtime's exec guard, and restores the
// soft limit on open descriptors the process started with. A raw execve in
// its place would shorten the interval and is not used, as OQ-25 records:
// on macOS it lets a preemption signal of the runtime cross the replacement
// and end the new image, and on every platform it leaves the new image, and
// each command and local MCP server it starts, with a soft limit on open
// descriptors other than the one the engine was started with.
func replaceNow(exe string, argv, env []string, signals <-chan os.Signal) error {
	if n := lastLook(signals); n > 0 {
		return stopSignalled(n)
	}
	return syscall.Exec(exe, argv, env)
}

// lastLook is the look for a stop signal immediately before syscall.Exec,
// and reports how many are waiting on signals. The runtime's handler does
// not put a caught signal on the channel itself: it notes the signal and
// wakes a goroutine of os/signal that passes it on. A look at the channel
// alone can therefore miss a signal caught an instant ago on another thread,
// or on this thread while it did not yield. signal.Stop waits for that
// passing-on to be complete before it returns, for every channel registered
// for the signal; a channel of the look's own is registered and stopped for
// that wait, which leaves the dispositions as they are because signals
// stays registered.
//
// What remains, and is OQ-25 in docs/design/open-questions.md: a signal the
// handler catches after the look has returned and before the system call
// has taken effect is not seen, and the new image starts without it. After
// the look only syscall.Exec runs (replaceNow), and nothing of this program
// that could look again. A signal caught there is lost, the new image
// starts, and a signal sent to it stops it as any signal stops a running
// engine: that is the interim reading of OQ-25.
func lastLook(signals <-chan os.Signal) int {
	flush := make(chan os.Signal, 1)
	signal.Notify(flush, syscall.SIGINT, syscall.SIGTERM)
	signal.Stop(flush)
	return pendingSignals(signals)
}

// replaceImage hands the held lock to a new image of exe and does not return
// on success. The lock's descriptor is close-on-exec at all times but this
// call: PrepareHandoff clears the flag immediately before the replacement.
// Every other descriptor of the process is made close-on-exec, so exactly
// standard input, output, error and the lock are inherited; when that cannot
// be established the replacement is not made. The replacement runs on a
// thread whose signal mask is empty and ends with the last look for a stop
// signal on signals: one that has arrived cancels it, and stopSignalled is
// returned with the count. When the replacement is not made, or fails, the
// flag is set again and the error returned; the caller releases the lock.
func replaceImage(lock *lockfile.Lock, exe string, r replacement, reloadID string, signals <-chan os.Signal) error {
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
	err = withSignalsUnblocked(func() error {
		if beforeExecHook != nil {
			beforeExecHook()
		}
		return execImage(exe, r.argv, env, signals)
	})
	unix.CloseOnExec(fd)
	var signalled stopSignalled
	if errors.As(err, &signalled) {
		return err
	}
	return fmt.Errorf("execute %s: %w", exe, err)
}

// pendingSignals counts the stop signals waiting on signals.
func pendingSignals(signals <-chan os.Signal) int {
	n := 0
	for {
		select {
		case <-signals:
			n++
		default:
			return n
		}
	}
}

// closeRange sets close-on-exec on every descriptor above standard error but
// keep without listing them, where the system can (closeRangeOnExec); tests
// substitute it to take the other ways.
var closeRange = closeRangeOnExec

// closeOnExecAllBut sets close-on-exec on every open descriptor above standard
// error except keep, so a descriptor that was opened without the flag cannot
// reach the new image. Where no system call does it for a range, the open
// descriptors are listed. The listing needs descriptors of its own, which a
// process at its soft limit on open descriptors has none of, so the spares
// reserved for it at start are closed first (listingSpares). Trying every
// number below a limit would not do, because a descriptor opened before the
// limit was lowered stays open above it. It reports an error when the
// descriptors can be neither swept by a range nor listed.
func closeOnExecAllBut(keep int) error {
	if closeRange(keep) == nil {
		return nil
	}
	releaseListingDescriptors()
	fds, err := openDescriptors()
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

// listingSpares are the descriptors held from the daemon's start, once it
// holds the lock, for the listing of its open descriptors at the handoff
// (closeOnExecAllBut): as many as the listing needs at once on this platform
// (listingDescriptors), on the null device, close-on-exec, so that no child
// has them. A process at its soft limit on open descriptors could open
// nothing for the listing otherwise, and raising the limit for it would not
// do: the runtime raises the soft limit to one below the hard one at its
// start, so a raise frees one descriptor at most, and on macOS the listing
// needs two.
var listingSpares []int

// reserveListingDescriptors opens the spares, while the table has room. It
// is called once the lock is held, never before: a spare opened before the
// lock could take the number of an offered descriptor that is absent, and
// that number, freed when the adoption fails, could then be the lock's, so
// that releasing the spares would release the lock. It reports the error
// when they cannot all be opened, keeping those opened; the listing then
// fails only if the process is at its limit when the handoff comes, and the
// replacement is refused with the reason.
func reserveListingDescriptors() error {
	for len(listingSpares) < listingDescriptors {
		fd, err := unix.Open(os.DevNull, unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		listingSpares = append(listingSpares, fd)
	}
	return nil
}

// releaseListingDescriptors closes the spares, so that the listing can open
// what it needs. The process is replaced or exits after the handoff, so
// they are not reserved again.
func releaseListingDescriptors() {
	for _, fd := range listingSpares {
		_ = unix.Close(fd)
	}
	listingSpares = nil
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
