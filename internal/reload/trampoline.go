//go:build unix

package reload

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"syscall"
)

// TrampolineArg is the hidden subcommand of syndicd that starts the check
// child. It is not in the command's help: only the engine starts it, with a
// status descriptor, and it refuses to run without one.
//
// The engine starts its own image with this argument instead of the check
// directly. The trampoline, a process of its own in which nothing else runs,
// marks every descriptor above 2 close-on-exec and then replaces itself with
// the check. So no descriptor of the engine reaches the check, whatever other
// goroutines of the engine open while it is started: marking the engine's
// descriptors in the engine could not exclude one opened after the marking.
// The process identifier and group do not change across the replacement.
//
// It has the form of a flag, so that an image which does not know it (an
// earlier build, or another binary, at the path the fallback launcher runs)
// refuses it while parsing its flags, before doing anything, and the check
// ends as check_error. A word instead would end that image's flag parsing,
// and it would start normally with neither -check nor the original flags.
const TrampolineArg = "-__check_exec"

// trampolineStatusFD is the trampoline's write end of the status pipe. It is
// close-on-exec, so the engine reads end of file when the check has replaced
// the trampoline, and a byte when the replacement failed.
const trampolineStatusFD = 3

// defaultLauncher is the command that runs the trampoline in the running
// image: on Linux the image in memory, which knows TrampolineArg even when
// the file at the path has since been replaced; elsewhere the file the
// running image was started from, which refuses TrampolineArg if it does not
// know it.
func defaultLauncher() ([]string, error) {
	_, err := os.Stat("/proc/self/exe")
	return launcherFor(runtime.GOOS, err == nil, os.Executable)
}

func launcherFor(goos string, procSelfExe bool, executable func() (string, error)) ([]string, error) {
	if goos == "linux" && procSelfExe {
		return []string{"/proc/self/exe", TrampolineArg}, nil
	}
	exe, err := executable()
	if err != nil {
		return nil, err
	}
	return []string{exe, TrampolineArg}, nil
}

// Trampoline is the hidden subcommand: args are the path of the executable
// and the check's argument vector, its first element included. It returns
// only on failure; the engine reports that as check_not_started.
func Trampoline(args []string, stderr io.Writer) int {
	var st syscall.Stat_t
	if err := syscall.Fstat(trampolineStatusFD, &st); err != nil || uint32(st.Mode)&syscall.S_IFMT != syscall.S_IFIFO { //nolint:unconvert // width differs by platform
		_, _ = fmt.Fprintf(stderr, "syndicd: %s is internal to the engine and is not run by hand\n", TrampolineArg)
		return 2
	}
	fail := func() int {
		_, _ = syscall.Write(trampolineStatusFD, []byte{1})
		return 126
	}
	if len(args) < 2 {
		return fail()
	}
	if err := closeOnExecAbove2(); err != nil {
		return fail()
	}
	_ = syscall.Exec(args[0], args[1:], os.Environ())
	return fail()
}

// closeOnExecAbove2 marks every descriptor above 2 close-on-exec. Only the
// trampoline runs it, where no other code opens a descriptor meanwhile.
func closeOnExecAbove2() error {
	// Names only: on macOS the reader's own descriptor is listed and cannot
	// be examined once the read ends. It is close-on-exec already.
	d, err := os.Open("/dev/fd")
	if err != nil {
		return err
	}
	names, err := d.Readdirnames(-1)
	_ = d.Close()
	if err != nil {
		return err
	}
	for _, name := range names {
		fd, err := strconv.Atoi(name)
		if err != nil || fd <= 2 {
			continue
		}
		syscall.CloseOnExec(fd)
	}
	return nil
}
