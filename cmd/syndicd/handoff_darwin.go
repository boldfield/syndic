package main

import (
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// sigSetmask is SIG_SETMASK of <signal.h> on macOS.
const sigSetmask = 3

// withSignalsUnblocked runs f, which replaces the process image, on a thread
// whose signal mask is empty: the mask is inherited across the replacement,
// and the new image must receive SIGTERM and SIGINT (v12 delta, section 4,
// step 5). __pthread_sigmask sets the mask of the calling thread only.
func withSignalsUnblocked(f func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var none uint32
	if _, _, errno := unix.RawSyscall(unix.SYS___PTHREAD_SIGMASK, sigSetmask, uintptr(unsafe.Pointer(&none)), 0); errno != 0 {
		return errno
	}
	return f()
}

// closeRangeOnExec reports that macOS has no call that sets close-on-exec
// on a range of descriptors; the caller lists them instead.
func closeRangeOnExec(int) error {
	return errors.ErrUnsupported
}

// setOpenFileLimit sets the process's limits on open descriptors to lim by
// the setrlimit system call made directly, not through libc, so that the
// runtime's record of the limit the process was started with, which
// syscall.Exec restores to the new image, is kept: syscall.Setrlimit, and
// unix.Setrlimit over it, clear it (openDescriptorsRaisingTheLimit). Made
// directly, without the flag libc adds for POSIX behaviour, a soft limit
// above the most a process may open is clamped to it rather than refused.
func setOpenFileLimit(lim *unix.Rlimit) error {
	_, _, errno := unix.RawSyscall(unix.SYS_SETRLIMIT, uintptr(unix.RLIMIT_NOFILE), uintptr(unsafe.Pointer(lim)), 0)
	runtime.KeepAlive(lim)
	if errno != 0 {
		return errno
	}
	return nil
}
