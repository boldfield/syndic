//go:build !linux

package main

// withSignalsUnblocked runs f, which replaces the process image. Go leaves
// the signal mask of the threads it starts as the process had it at start,
// which on these platforms is how a new image must receive it.
func withSignalsUnblocked(f func() error) error {
	return f()
}
