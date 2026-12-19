//go:build !linux && !darwin

package main

import (
	"errors"
	"os/signal"
	"syscall"
)

// withSignalsUnblocked runs f, which replaces the process image. Linux and
// macOS are the supported platforms; elsewhere the mask is left as the
// process has it.
func withSignalsUnblocked(f func() error) error {
	return f()
}

// defaultStopSignals restores the disposition of SIGINT and SIGTERM the
// process started with. Linux and macOS are the supported platforms, where
// the default action is set whatever that was.
func defaultStopSignals() error {
	signal.Reset(syscall.SIGINT, syscall.SIGTERM)
	return nil
}

// closeRangeOnExec reports that no call sets close-on-exec on a range of
// descriptors here; the caller lists them instead.
func closeRangeOnExec(int) error {
	return errors.ErrUnsupported
}
