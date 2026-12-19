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

// execImage is the replacement itself: the arguments of the system call
// prepared, the last look for a stop signal, and the system call that
// replaces the image, which nothing separates from the look (replaceNow).
// Tests that must not replace their process substitute it.
var execImage = replaceNow

// stopSignalled is the reason a replacement was not made: n stop signals
// arrived before it.
type stopSignalled int

func (n stopSignalled) Error() string {
	return fmt.Sprintf("%d stop signals before the replacement", int(n))
}

// image is a process image as the execve system call takes it: the path of
// the executable, the arguments and the environment as NUL-terminated byte
// strings, each list ending in a nil pointer. It is built in full before
// the last look for a stop signal, so that the system call is the only
// thing after the look.
type image struct {
	exe  string  // the path, for the error when the system call fails
	path *byte   // exe, NUL-terminated
	argv []*byte // the arguments, then nil
	envp []*byte // the environment, then nil
	// The arguments and environment as given, for a platform where the
	// system call is not made directly (handoff_other.go).
	args, env []string
}

// prepareImage builds the image, which fails only when a string holds a
// NUL byte. It allocates, which is why it comes before the last look.
func prepareImage(exe string, argv, env []string) (*image, error) {
	path, err := syscall.BytePtrFromString(exe)
	if err != nil {
		return nil, fmt.Errorf("executable path: %w", err)
	}
	argvp, err := syscall.SlicePtrFromStrings(argv)
	if err != nil {
		return nil, fmt.Errorf("arguments: %w", err)
	}
	envp, err := syscall.SlicePtrFromStrings(env)
	if err != nil {
		return nil, fmt.Errorf("environment: %w", err)
	}
	return &image{exe: exe, path: path, argv: argvp, envp: envp, args: argv, env: env}, nil
}

// replaceNow prepares the image, takes the last look for a stop signal and,
// finding none, replaces the process image with the raw execve system call;
// it does not return on success. The handlers os/signal installed stay in
// place to the end: a signal they catch before the system call is on
// signals and cancels the replacement, and the system call itself gives
// every caught signal its default action in the new image, including one
// the first image was started ignoring, since signal.Notify installs a
// handler over an inherited ignore. Until the new image installs handlers
// of its own, a stop signal ends it (v12 delta, section 3, "Stop signals").
//
// Between the look and the system call nothing of this program runs but the
// call's own instruction sequence: the arguments were built before the
// look, and the call is the system call itself, not syscall.Exec, which
// would first allocate the arguments, take the runtime's exec lock and
// restore the soft limit on open descriptors (OQ-25, in
// docs/design/open-questions.md). What syscall.Exec does there, and is not
// done here: the exec lock keeps the runtime from creating a thread during
// the call, and on macOS waits for a preemption signal of this image still
// on its way, which in the new image meets the default action for it, to be
// ignored; neither can be taken or done from outside the runtime, and
// neither bears on what the new image inherits. The soft limit on open
// descriptors is left as the runtime raised it at this image's start: the
// original value is the runtime's alone, so the new image starts with the
// raised one, which its runtime leaves as it is.
func replaceNow(exe string, argv, env []string, signals <-chan os.Signal) error {
	img, err := prepareImage(exe, argv, env)
	if err != nil {
		return err
	}
	if n := lastLook(signals); n > 0 {
		return stopSignalled(n)
	}
	return execve(img)
}

// lastLook is the look for a stop signal immediately before the system call,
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
// handler catches after the look has returned and before the execve system
// call has taken effect is not seen, and the new image starts without it.
// That interval is the return from this function and the entry into the
// system call (execve, with the arguments already built), in which nothing
// of this program runs that could look again. A signal caught there is
// lost, and the new image starts: that is the interim reading of OQ-25.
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
