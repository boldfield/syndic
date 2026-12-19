//go:build linux || darwin

package main

import (
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// execve replaces the process image with img by the execve system call
// alone, made directly (a trap into the kernel on both platforms, not a
// call into libc), with the arguments img already holds: nothing is
// allocated, no lock is taken and no limit is changed between the caller's
// last look for a stop signal and the call (OQ-25). It returns only when the
// call fails, with the error number. It has no stack-split prologue, so its
// entry is nothing but the call either.
//
//go:nosplit
func execve(img *image) error {
	_, _, errno := unix.RawSyscall(unix.SYS_EXECVE,
		uintptr(unsafe.Pointer(img.path)),
		uintptr(unsafe.Pointer(&img.argv[0])),
		uintptr(unsafe.Pointer(&img.envp[0])))
	runtime.KeepAlive(img)
	if errno == 0 {
		return errors.New("execve returned without replacing the image")
	}
	return errno
}
