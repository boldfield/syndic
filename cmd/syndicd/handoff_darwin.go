package main

import (
	"errors"
	"runtime"
	"syscall"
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

// defaultStopSignals gives SIGINT and SIGTERM their default action. A caught
// signal takes it across the replacement, but an ignored one stays ignored,
// and signal.Reset restores the disposition the process started with, which
// may be ignored. Until the new image installs its handlers a stop signal must
// end the process (v12 delta, section 3, "Stop signals").
//
// The kernel's sigaction is set directly: a struct __sigaction with every
// member zero is SIG_DFL, no flags and an empty mask.
func defaultStopSignals() error {
	var dfl [32]byte
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		if _, _, errno := unix.RawSyscall(unix.SYS_SIGACTION, uintptr(sig), uintptr(unsafe.Pointer(&dfl)), 0); errno != 0 {
			return errno
		}
	}
	return nil
}

// closeRangeOnExec reports that macOS has no call that sets close-on-exec
// on a range of descriptors; the caller lists them instead.
func closeRangeOnExec(int) error {
	return errors.ErrUnsupported
}
