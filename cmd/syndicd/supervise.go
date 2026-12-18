package main

import (
	"io"

	"github.com/boldfield/syndic/internal/reload"
	"github.com/boldfield/syndic/internal/sandbox"
)

// isSupervise reports whether args, the arguments after the program name,
// invoke the hidden supervisor subcommand. The subcommand is not in the
// command's help: only the engine starts it, with a control descriptor, and
// it refuses to run without one.
func isSupervise(args []string) bool {
	return len(args) > 0 && args[0] == sandbox.SupervisorArg
}

// supervise runs the supervisor of one command (v7 delta, section 3, P).
func supervise(stderr io.Writer) int {
	return sandbox.Supervise(stderr)
}

// isSelfTestHelper reports whether args invoke the hidden self-test helper
// subcommand, which the sandbox self-test runs from a copy of this binary.
func isSelfTestHelper(args []string) bool {
	return len(args) > 0 && args[0] == sandbox.SelfTestHelperArg
}

// isCheckTrampoline reports whether args invoke the hidden subcommand that
// starts the check child of a reload (v12 delta, section 3, step 4).
func isCheckTrampoline(args []string) bool {
	return len(args) > 0 && args[0] == reload.TrampolineArg
}

// checkTrampoline starts the check child in place of this process.
func checkTrampoline(args []string, stderr io.Writer) int {
	return reload.Trampoline(args, stderr)
}
