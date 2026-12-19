//go:build !linux && !darwin

package main

import (
	"errors"

	"golang.org/x/sys/unix"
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

// setOpenFileLimit sets the process's limits on open descriptors to lim.
// On the supported platforms the change is made by a system call made
// directly, so that the runtime keeps the limit the process was started
// with for the new image; here it is made through the runtime, which then
// forgets that limit (openDescriptorsRaisingTheLimit).
func setOpenFileLimit(lim *unix.Rlimit) error {
	return unix.Setrlimit(unix.RLIMIT_NOFILE, lim)
}
