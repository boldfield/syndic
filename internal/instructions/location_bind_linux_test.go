//go:build linux

package instructions

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const (
	bindChildEnv  = "SYNDIC_BIND_MOUNT_CHILD"
	bindChildSkip = 77
)

// runBindMountChild re-executes the test binary in a new user and mount
// namespace, where the child may bind mount without host privilege, and runs
// one direction there. It skips with the reason where that cannot be arranged.
func runBindMountChild(t *testing.T, direction string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestBindMountChild$", "-test.v")
	cmd.Env = append(os.Environ(), bindChildEnv+"="+direction)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		return
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		// The namespace could not be made: the child never ran.
		t.Skip("cannot arrange a bind mount: " + err.Error())
	}
	if ee.ExitCode() == bindChildSkip {
		t.Skip("cannot arrange a bind mount: " + strings.TrimSpace(string(out)))
	}
	t.Fatalf("%v\n%s", err, out)
}

// Known limit (v15 section 4): a bind mount is not seen, the file's directory
// mounted inside the root. Writing through the mount reaches the file; the
// test does not see the root.
func TestKnownLimitBindMountInsideRootNotSeenOnKernel(t *testing.T) {
	runBindMountChild(t, "inside-root")
}

// Known limit: a bind mount is not seen, the root reaching the file's real
// location while the file was opened through a mount elsewhere.
func TestKnownLimitFileOpenedThroughMountNotSeenOnKernel(t *testing.T) {
	runBindMountChild(t, "opened-through-mount")
}

// TestBindMountChild is the body run inside the namespace; it does nothing
// in an ordinary run.
func TestBindMountChild(t *testing.T) {
	direction := os.Getenv(bindChildEnv)
	if direction == "" {
		t.Skip("helper for the bind mount tests")
	}
	if err := bindMountScenario(t, direction); err != "" {
		if strings.HasPrefix(err, "skip: ") {
			_, _ = os.Stdout.WriteString(strings.TrimPrefix(err, "skip: ") + "\n")
			os.Exit(bindChildSkip)
		}
		t.Fatal(err)
	}
}

// unmountAtCleanup removes the mount before the temporary directory is
// removed: cleanups run last registered first, and the directory's cleanup
// was registered before the mount was made.
func unmountAtCleanup(t *testing.T, target string) {
	t.Cleanup(func() {
		if err := syscall.Unmount(target, syscall.MNT_DETACH); err != nil {
			t.Errorf("unmount %s: %v", target, err)
		}
	})
}

func bindMountScenario(t *testing.T, direction string) string {
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		return "skip: " + err.Error()
	}
	// Keep our mounts from propagating and give the child a private view.
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return "skip: " + err.Error()
	}
	realDir := filepath.Join(tmp, "real", "dir")
	rootR := filepath.Join(tmp, "root")
	mountPoint := filepath.Join(rootR, "dir")
	elsewhere := filepath.Join(tmp, "elsewhere", "dir")
	for _, d := range []string{realDir, mountPoint, elsewhere} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return "skip: " + err.Error()
		}
	}
	protected := filepath.Join(realDir, "protected")
	if err := os.WriteFile(protected, []byte("original"), 0o600); err != nil {
		return "skip: " + err.Error()
	}
	var open, writeThrough, rootDir string
	switch direction {
	case "inside-root":
		if err := syscall.Mount(realDir, mountPoint, "", syscall.MS_BIND, ""); err != nil {
			return "skip: " + err.Error()
		}
		unmountAtCleanup(t, mountPoint)
		open, writeThrough, rootDir = protected, filepath.Join(mountPoint, "protected"), rootR
	case "opened-through-mount":
		if err := syscall.Mount(realDir, elsewhere, "", syscall.MS_BIND, ""); err != nil {
			return "skip: " + err.Error()
		}
		unmountAtCleanup(t, elsewhere)
		// The root is the real parent of the real directory.
		open, writeThrough, rootDir = filepath.Join(elsewhere, "protected"), protected, filepath.Dir(realDir)
	default:
		return "unknown direction " + direction
	}
	f, err := os.OpenFile(open, os.O_RDWR, 0)
	if err != nil {
		return err.Error()
	}
	defer func() { _ = f.Close() }()
	root, err := os.Open(rootDir)
	if err != nil {
		return err.Error()
	}
	defer func() { _ = root.Close() }()
	loc, err := Locate(f)
	if err != nil {
		return "Locate: " + err.Error()
	}
	if got := loc.Check(root); got != NotSeenToReach {
		return "limit not as stated: Check returned " + got.String()
	}
	// The root does reach the file: a write through the other name lands.
	if err := os.WriteFile(writeThrough, []byte("changed"), 0); err != nil {
		return err.Error()
	}
	b, err := os.ReadFile(protected)
	if err != nil || string(b) != "changed" {
		return "write through the mount did not reach the file"
	}
	return ""
}
