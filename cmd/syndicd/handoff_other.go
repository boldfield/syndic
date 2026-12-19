//go:build !linux && !darwin

package main

import (
	"errors"
	"syscall"
)

// withSignalsUnblocked runs f, which replaces the process image. Linux and
// macOS are the supported platforms; elsewhere the mask is left as the
// process has it.
func withSignalsUnblocked(f func() error) error {
	return f()
}

// closeRangeOnExec reports that no call sets close-on-exec on a range of
// descriptors here; the caller lists them instead.
func closeRangeOnExec(int) error {
	return errors.ErrUnsupported
}

// execve replaces the process image with img. Linux and macOS make the
// system call directly (handoff_execve.go); elsewhere syscall.Exec makes
// it, with its own preparation between the caller's last look for a stop
// signal and the call.
func execve(img *image) error {
	return syscall.Exec(img.exe, img.args, img.env)
}
