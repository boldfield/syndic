package main

import (
	"math"
	"runtime"
	"syscall"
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

// defaultStopSignals gives SIGINT and SIGTERM their default action. A caught
// signal takes it across the replacement, but an ignored one stays ignored,
// and signal.Reset restores the disposition the process started with, which
// may be ignored. Until the new image installs its handlers a stop signal must
// end the process (v12 delta, section 3, "Stop signals").
//
// The kernel's sigaction is set directly: with every member zero it is
// SIG_DFL, no flags and an empty mask, whatever the architecture's layout.
func defaultStopSignals() error {
	var dfl [64]byte
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		const sigsetSize = 8
		if _, _, errno := unix.RawSyscall6(unix.SYS_RT_SIGACTION, uintptr(sig), uintptr(unsafe.Pointer(&dfl)), 0, sigsetSize, 0, 0); errno != 0 {
			return errno
		}
	}
	return nil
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
