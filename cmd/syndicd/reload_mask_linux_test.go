package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// blockedSignals lists the signals a thread of the process blocks: the mask
// the process was started with, less what the runtime unblocks for itself.
// The runtime gives every thread that mask, except while it starts a thread,
// so the thread read is the caller's own, locked to it.
func blockedSignals() ([]int, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	status, err := os.ReadFile("/proc/thread-self/status")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(status), "\n") {
		if v, ok := strings.CutPrefix(line, "SigBlk:"); ok {
			mask, err := strconv.ParseUint(strings.TrimSpace(v), 16, 64)
			if err != nil {
				return nil, err
			}
			var out []int
			for sig := 1; sig <= 64; sig++ {
				if mask&(1<<(sig-1)) != 0 {
					out = append(out, sig)
				}
			}
			return out, nil
		}
	}
	return nil, nil
}

// blockSignals blocks sigs on the calling thread, which the caller has
// locked.
func blockSignals(sigs ...syscall.Signal) error {
	var set unix.Sigset_t
	for _, s := range sigs {
		set.Val[(int(s)-1)/64] |= 1 << ((uint(s) - 1) % 64)
	}
	return unix.PthreadSigmask(unix.SIG_BLOCK, &set, nil)
}

// signalOwnThread sends sig to the calling thread, which the caller has
// locked, and returns once the kernel has delivered it to this thread: the
// runtime's handler has run before the call returns.
func signalOwnThread(sig syscall.Signal) error {
	return unix.Tgkill(unix.Getpid(), unix.Gettid(), sig)
}

// waitUnreaped waits for the child pid to exit and leaves it to be reaped:
// until it is, its process identifier, and so its group's, is not reused.
func waitUnreaped(pid int) error {
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

// waitStoppedOrExited waits for the child pid to be stopped by a signal or
// to exit, and leaves it as it is.
func waitStoppedOrExited(pid int) error {
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WSTOPPED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

// processTable lists every process, from /proc: the third field of its stat
// file, after the command's name in parentheses, is its state, Z once it has
// exited and awaits its reaping, and the fourth and fifth are its parent and
// its group.
func processTable() []processEntry {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var table []processEntry
	for _, d := range entries {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", d.Name(), "stat"))
		if err != nil {
			continue
		}
		rest := string(stat)
		if i := strings.LastIndexByte(rest, ')'); i >= 0 {
			rest = rest[i+1:]
		}
		f := strings.Fields(rest) // state, ppid, pgrp, ...
		if len(f) < 3 {
			continue
		}
		ppid, err1 := strconv.Atoi(f[1])
		pgid, err2 := strconv.Atoi(f[2])
		if err1 != nil || err2 != nil {
			continue
		}
		table = append(table, processEntry{pid: pid, ppid: ppid, pgid: pgid, zombie: f[0] == "Z"})
	}
	return table
}
