//go:build !linux && !darwin

package main

import "errors"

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

// listingDescriptors is how many descriptors the listing of the open
// descriptors needs at once (openDescriptors): the most a supported
// platform needs.
const listingDescriptors = 2
