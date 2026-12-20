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

// listingDescriptors is how many descriptors the listing of the open
// descriptors needs at once (openDescriptors): the directory's own, and the
// duplicate of it that Go's directory reader hands to fdopendir, which
// takes a descriptor over.
const listingDescriptors = 2
