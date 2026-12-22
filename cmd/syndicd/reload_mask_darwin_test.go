package main

import (
	"os/exec"
	"runtime"
	"strconv"
	"strings"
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

// wStopped is waitid's option WSTOPPED of <sys/wait.h> on macOS.
const wStopped = 0x8

// waitStoppedOrExited waits for the child pid to be stopped by a signal or
// to exit, and leaves it as it is.
func waitStoppedOrExited(pid int) error {
	var info [128]byte // a siginfo_t, unread
	for {
		_, _, errno := unix.Syscall6(unix.SYS_WAITID, idPID, uintptr(pid), uintptr(unsafe.Pointer(&info)), wExited|wStopped|unix.WNOWAIT, 0, 0)
		if errno != unix.EINTR {
			if errno != 0 {
				return errno
			}
			return nil
		}
	}
}

// processTable lists every process, as ps reports it: its identifier, its
// parent's, its group's and its state, whose first letter is Z once it has
// exited and awaits its reaping.
func processTable() []processEntry {
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,pgid=,stat=").Output()
	if err != nil {
		return nil
	}
	var table []processEntry
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 4 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		pgid, err3 := strconv.Atoi(f[2])
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		table = append(table, processEntry{pid: pid, ppid: ppid, pgid: pgid, zombie: strings.HasPrefix(f[3], "Z")})
	}
	return table
}
