//go:build !linux && !darwin

package main

// withSignalsUnblocked runs f, which replaces the process image. Linux and
// macOS are the supported platforms; elsewhere the mask is left as the
// process has it.
func withSignalsUnblocked(f func() error) error {
	return f()
}
