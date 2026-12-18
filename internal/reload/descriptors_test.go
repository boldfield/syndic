//go:build unix

package reload

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// A descriptor number closed and reused between identification and marking
// must not be made inheritable by the restore.
func TestReusedDescriptorIsNotMadeInheritable(t *testing.T) {
	orig, err := os.CreateTemp(t.TempDir(), "orig")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = orig.Close() }()
	other, err := os.CreateTemp(t.TempDir(), "other")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	fd, err := unix.Dup(int(orig.Fd())) // inheritable: no close-on-exec
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()

	afterIdentifyHook = func(n int) {
		if n != fd {
			return
		}
		// The number is reused by a different file, without close-on-exec.
		if err := unix.Dup2(int(other.Fd()), fd); err != nil {
			t.Error(err)
		}
	}
	defer func() { afterIdentifyHook = nil }()

	if err := startWithoutInheritance(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	if err != nil {
		t.Fatal(err)
	}
	if flags&unix.FD_CLOEXEC == 0 {
		t.Fatal("the replacement descriptor was made inheritable")
	}
}
