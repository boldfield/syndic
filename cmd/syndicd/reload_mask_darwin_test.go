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

// signalOwnThread sends sig to the process. The kernel gives a signal sent
// to a process to its first thread when that thread may take it, so the
// caller must be the first thread (the main goroutine, which init locks to
// it; a test's own goroutine is not on it): then the runtime's handler has
// run on this thread before the call returns.
func signalOwnThread(sig syscall.Signal) error {
	return unix.Kill(unix.Getpid(), sig)
}

// waitid's idtype P_PID and its option WEXITED, of <sys/wait.h> on macOS.
const (
	idPID   = 1
	wExited = 0x4
)

// waitUnreaped waits for the child pid to exit and leaves it to be reaped:
// until it is, its process identifier, and so its group's, is not reused.
func waitUnreaped(pid int) error {
	var info [128]byte // a siginfo_t, unread
	for {
		_, _, errno := unix.Syscall6(unix.SYS_WAITID, idPID, uintptr(pid), uintptr(unsafe.Pointer(&info)), wExited|unix.WNOWAIT, 0, 0)
		if errno != unix.EINTR {
			if errno != 0 {
				return errno
			}
			return nil
		}
	}
}
