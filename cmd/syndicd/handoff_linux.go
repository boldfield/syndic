package main

import (
	"math"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// withSignalsUnblocked runs f, which replaces the process image, on a thread
// whose signal mask is empty: the mask is inherited across the replacement,
// and the new image must receive SIGTERM and SIGINT (v12 delta, section 4,
// step 5).
func withSignalsUnblocked(f func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var none unix.Sigset_t
	if err := unix.PthreadSigmask(unix.SIG_SETMASK, &none, nil); err != nil {
		return err
	}
	return f()
}

// closeRangeOnExec sets close-on-exec on every descriptor above standard
// error but keep, with close_range, which needs no descriptor of its own and
// lists nothing. A kernel without it returns an error, and the caller lists
// the descriptors instead.
func closeRangeOnExec(keep int) error {
	if keep > 3 {
		if err := unix.CloseRange(3, uint(keep-1), unix.CLOSE_RANGE_CLOEXEC); err != nil { //nolint:gosec // keep > 3
			return err
		}
	}
	return unix.CloseRange(uint(keep+1), math.MaxUint32, unix.CLOSE_RANGE_CLOEXEC) //nolint:gosec // a descriptor is not negative
}

// setOpenFileLimit sets the process's limits on open descriptors to lim by
// the prlimit64 system call made directly, so that the runtime's record of
// the limit the process was started with, which syscall.Exec restores to
// the new image, is kept: syscall.Setrlimit, unix.Setrlimit and unix.Prlimit
// all clear it (openDescriptorsRaisingTheLimit).
func setOpenFileLimit(lim *unix.Rlimit) error {
	_, _, errno := unix.RawSyscall6(unix.SYS_PRLIMIT64, 0, uintptr(unix.RLIMIT_NOFILE), uintptr(unsafe.Pointer(lim)), 0, 0, 0)
	runtime.KeepAlive(lim)
	if errno != 0 {
		return errno
	}
	return nil
}
