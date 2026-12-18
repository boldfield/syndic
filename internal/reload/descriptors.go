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
// afterIdentifyHook is a test seam between identifying a descriptor and marking it.
var afterIdentifyHook func(fd int)

func startWithoutInheritance(start func() error) error {
	names, _ := os.ReadDir("/dev/fd")
	type markedFD struct {
		fd       int
		dev, ino uint64
	}
	var marked []markedFD
	for _, e := range names {
		fd, err := strconv.Atoi(e.Name())
		if err != nil || fd <= 2 {
			continue
		}
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC != 0 {
			continue
		}
		// Identify the descriptor before marking it and again after, and
		// remember it only when both agree: if the number was closed and
		// reused in between, the replacement stays close-on-exec (the safe
		// direction) and is never made inheritable again.
		var before, after unix.Stat_t
		if unix.Fstat(fd, &before) != nil {
			continue
		}
		if afterIdentifyHook != nil {
			afterIdentifyHook(fd)
		}
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, flags|unix.FD_CLOEXEC); err != nil {
			continue
		}
		if unix.Fstat(fd, &after) == nil && before.Dev == after.Dev && before.Ino == after.Ino {
			marked = append(marked, markedFD{fd, uint64(before.Dev), uint64(before.Ino)}) //nolint:unconvert // width differs by platform
		}
	}
	err := start()
	for _, m := range marked {
		fd := m.fd
		// Only the descriptor that was marked; the number may have been reused.
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || uint64(st.Dev) != m.dev || uint64(st.Ino) != m.ino { //nolint:unconvert
			continue
		}
		if flags, ferr := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); ferr == nil {
			_, _ = unix.FcntlInt(uintptr(fd), unix.F_SETFD, flags&^unix.FD_CLOEXEC)
		}
	}
	return err
}
