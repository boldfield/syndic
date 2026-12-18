//go:build unix

package reload

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// startWithoutInheritance runs start with every descriptor above 2 that the
// engine holds open for inheritance (the lock's, during a handoff, is
// deliberately one) marked close-on-exec, so the child gets standard input,
// output and error and nothing else. Each flag it set is cleared again
// afterwards. Go opens its own descriptors close-on-exec and execs close only
// those, so without this a descriptor made inheritable elsewhere would reach
// the child.
func startWithoutInheritance(start func() error) error {
	names, _ := os.ReadDir("/dev/fd")
	var marked []int
	for _, e := range names {
		fd, err := strconv.Atoi(e.Name())
		if err != nil || fd <= 2 {
			continue
		}
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC != 0 {
			continue
		}
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, flags|unix.FD_CLOEXEC); err == nil {
			marked = append(marked, fd)
		}
	}
	err := start()
	for _, fd := range marked {
		if flags, ferr := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); ferr == nil {
			_, _ = unix.FcntlInt(uintptr(fd), unix.F_SETFD, flags&^unix.FD_CLOEXEC)
		}
	}
	return err
}
