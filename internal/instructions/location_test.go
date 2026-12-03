package instructions

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func openDirForTest(t *testing.T, path string) *os.File {
	t.Helper()
	d, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// protectedFile makes <tmp>/a/b/protected and returns it open with the
// directory names above it.
func protectedFile(t *testing.T) (f *os.File, tmp string) {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err = os.OpenFile(filepath.Join(tmp, "a", "b", "protected"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f, tmp
}

func mustLocate(t *testing.T, f *os.File) *Location {
	t.Helper()
	loc, err := Locate(f)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestRootSeenToReachFileDirectoryAndEveryAncestor(t *testing.T) {
	f, tmp := protectedFile(t)
	loc := mustLocate(t, f)
	for _, dir := range []string{
		filepath.Join(tmp, "a", "b"), filepath.Join(tmp, "a"), tmp, "/",
	} {
		if got := loc.Check(openDirForTest(t, dir)); got != SeenToReach {
			t.Errorf("root %s: got %v, want seen", dir, got)
		}
	}
}

func TestRootNotSeenToReachSiblingOrDescendant(t *testing.T) {
	f, tmp := protectedFile(t)
	if err := os.MkdirAll(filepath.Join(tmp, "a", "sibling"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, "a", "b", "below"), 0o755); err != nil {
		t.Fatal(err)
	}
	loc := mustLocate(t, f)
	for _, dir := range []string{
		filepath.Join(tmp, "a", "sibling"), filepath.Join(tmp, "a", "b", "below"),
	} {
		if got := loc.Check(openDirForTest(t, dir)); got != NotSeenToReach {
			t.Errorf("root %s: got %v, want not seen", dir, got)
		}
	}
}

func TestRootThatIsSymbolicLinkToAncestorIsSeenToReach(t *testing.T) {
	f, tmp := protectedFile(t)
	other := t.TempDir()
	link := filepath.Join(other, "link")
	if err := os.Symlink(filepath.Join(tmp, "a"), link); err != nil {
		t.Fatal(err)
	}
	loc := mustLocate(t, f)
	if got := loc.Check(openDirForTest(t, link)); got != SeenToReach {
		t.Fatalf("got %v, want seen", got)
	}
}

func TestFileOpenedThroughSymbolicLinkedParentIsWalkedAsTheKernelGivesIt(t *testing.T) {
	f, tmp := protectedFile(t)
	other := t.TempDir()
	link := filepath.Join(other, "alias")
	if err := os.Symlink(filepath.Join(tmp, "a"), link); err != nil {
		t.Fatal(err)
	}
	g, err := os.Open(filepath.Join(link, "b", "protected"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	loc := mustLocate(t, g)
	if got := loc.Check(openDirForTest(t, filepath.Join(tmp, "a"))); got != SeenToReach {
		t.Fatalf("got %v, want seen", got)
	}
	_ = f
}

func TestRootNamedByDifferentLetterCaseIsSeenToReachOnCaseInsensitiveFilesystem(t *testing.T) {
	f, tmp := protectedFile(t)
	upper := filepath.Join(tmp, "A")
	if _, err := os.Stat(upper); err != nil {
		t.Skip("filesystem is case sensitive: " + err.Error())
	}
	loc := mustLocate(t, f)
	if got := loc.Check(openDirForTest(t, upper)); got != SeenToReach {
		t.Fatalf("got %v, want seen", got)
	}
}

func TestHardLinkCountIsReportedSeparately(t *testing.T) {
	f, tmp := protectedFile(t)
	if mustLocate(t, f).HasMultipleLinks() {
		t.Fatal("one link reported as several")
	}
	elsewhere := filepath.Join(t.TempDir(), "second")
	if err := os.Link(filepath.Join(tmp, "a", "b", "protected"), elsewhere); err != nil {
		t.Skip("cannot make a hard link: " + err.Error())
	}
	loc := mustLocate(t, f)
	if !loc.HasMultipleLinks() {
		t.Fatal("second hard link not reported")
	}
	// The link count says nothing about the walk.
	if got := loc.Check(openDirForTest(t, filepath.Dir(elsewhere))); got != NotSeenToReach {
		t.Fatalf("got %v, want not seen", got)
	}
}

func TestRootThatCouldNotBeOpenedIsUnchecked(t *testing.T) {
	f, _ := protectedFile(t)
	loc := mustLocate(t, f)
	if got := loc.Check(nil); got != Unchecked {
		t.Fatalf("got %v, want unchecked", got)
	}
	if Unchecked == NotSeenToReach || Unchecked == SeenToReach || SeenToReach == NotSeenToReach {
		t.Fatal("results merged")
	}
}

func TestRootThatIsNotADirectoryIsUnchecked(t *testing.T) {
	f, _ := protectedFile(t)
	if got := mustLocate(t, f).Check(f); got != Unchecked {
		t.Fatalf("got %v, want unchecked", got)
	}
}

func TestWalkThatCannotBeCompletedIsDistinct(t *testing.T) {
	f, tmp := protectedFile(t)
	// The name no longer leads to the open file.
	path := filepath.Join(tmp, "a", "b", "protected")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Locate(f); err != ErrWalkIncomplete {
		t.Fatalf("got %v, want ErrWalkIncomplete", err)
	}
	// The directory cannot be opened at all.
	if err := os.RemoveAll(filepath.Join(tmp, "a")); err != nil {
		t.Fatal(err)
	}
	if _, err := Locate(f); err != ErrWalkIncomplete {
		t.Fatalf("got %v, want ErrWalkIncomplete", err)
	}
}

func TestWalkRefusesNameThatLeadsToAnotherFile(t *testing.T) {
	f, tmp := protectedFile(t)
	path := filepath.Join(tmp, "a", "b", "protected")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Locate(f); err != ErrWalkIncomplete {
		t.Fatalf("got %v, want ErrWalkIncomplete", err)
	}
}

// Known limit (v15 section 4): a bind mount, in either direction, is not
// seen. This test asserts nothing as a protection; it is skipped because
// mounting needs privilege the tests do not have and must not use.
func TestKnownLimitBindMountNotSeen(t *testing.T) {
	t.Skip("known limit: a bind mount in either direction is not seen; arranging one needs mount privilege")
}

// Known limit: write access kept through an open descriptor after the second
// name is removed is not seen. The root holds a second name for the file,
// opens it for writing, then removes the name; the test sees nothing and the
// descriptor still writes the file.
func TestKnownLimitOpenDescriptorKeptAfterSecondNameRemoved(t *testing.T) {
	f, tmp := protectedFile(t)
	root := filepath.Join(t.TempDir(), "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(root, "second")
	if err := os.Link(filepath.Join(tmp, "a", "b", "protected"), second); err != nil {
		t.Skip("cannot make a hard link: " + err.Error())
	}
	kept, err := os.OpenFile(second, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = kept.Close() }()
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	loc := mustLocate(t, f)
	if loc.HasMultipleLinks() || loc.Check(openDirForTest(t, root)) != NotSeenToReach {
		t.Fatal("limit not as stated: the test saw the kept descriptor")
	}
	if _, err := kept.WriteString("written"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(tmp, "a", "b", "protected")); string(b) != "written" {
		t.Fatalf("kept descriptor did not write the file: %q", b)
	}
}

// Known limit: write access kept through a writable shared mapping after the
// second name is removed is not seen.
func TestKnownLimitWritableSharedMappingKeptAfterSecondNameRemoved(t *testing.T) {
	f, tmp := protectedFile(t)
	if err := f.Truncate(4096); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(root, "second")
	if err := os.Link(filepath.Join(tmp, "a", "b", "protected"), second); err != nil {
		t.Skip("cannot make a hard link: " + err.Error())
	}
	w, err := os.OpenFile(second, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	mem, err := unix.Mmap(int(w.Fd()), 0, 4096, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		_ = w.Close()
		t.Skip("cannot map the file: " + err.Error())
	}
	defer func() { _ = unix.Munmap(mem) }()
	_ = w.Close()
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	loc := mustLocate(t, f)
	if loc.HasMultipleLinks() || loc.Check(openDirForTest(t, root)) != NotSeenToReach {
		t.Fatal("limit not as stated: the test saw the kept mapping")
	}
	mem[0] = 'X'
	buf := make([]byte, 1)
	if _, err := f.ReadAt(buf, 0); err != nil || buf[0] != 'X' {
		t.Fatalf("mapping did not write the file: %v %q", err, buf)
	}
}
