package main

import (
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// sigBlock is SIG_BLOCK of <signal.h> on macOS.
const sigBlock = 1

// blockedSignals lists the signals a thread of the process blocks: the mask
// the process was started with, less what the runtime unblocks for itself.
func blockedSignals() ([]int, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var mask uint32
	if _, _, errno := unix.RawSyscall(unix.SYS___PTHREAD_SIGMASK, sigBlock, 0, uintptr(unsafe.Pointer(&mask))); errno != 0 {
		return nil, errno
	}
	var out []int
	for sig := 1; sig <= 32; sig++ {
		if mask&(1<<(sig-1)) != 0 {
			out = append(out, sig)
		}
	}
	return out, nil
}

// blockSignals blocks sigs on the calling thread, which the caller has
// locked.
func blockSignals(sigs ...syscall.Signal) error {
	var set uint32
	for _, s := range sigs {
		set |= 1 << (uint(s) - 1)
	}
	if _, _, errno := unix.RawSyscall(unix.SYS___PTHREAD_SIGMASK, sigBlock, uintptr(unsafe.Pointer(&set)), 0); errno != 0 {
		return errno
	}
	return nil
}
