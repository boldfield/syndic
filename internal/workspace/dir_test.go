package workspace

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func readAllNames(t *testing.T, d *Dir) []Dirent {
	t.Helper()
	var out []Dirent
	for {
		e, err := d.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
}

// A directory opened again and moved to an entry's position goes on with
// the entries after it, in the same order; "." and ".." are never read.
func TestDirResumesAtPosition(t *testing.T) {
	root := t.TempDir()
	var want []string
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		if err := os.WriteFile(filepath.Join(root, n), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		want = append(want, n)
	}
	c, err := OpenConfined(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	d, err := c.OpenDir(".")
	if err != nil {
		t.Fatal(err)
	}
	all := readAllNames(t, d)
	_ = d.Close()
	var names []string
	for _, e := range all {
		names = append(names, e.Name)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("names = %q", names)
	}
	for i := range all {
		d, err := c.OpenDir(".")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.SeekPos(all[i].Pos); err != nil {
			t.Fatal(err)
		}
		rest := readAllNames(t, d)
		_ = d.Close()
		if len(rest) != len(all)-i-1 {
			t.Fatalf("after %d: %d entries, want %d", i, len(rest), len(all)-i-1)
		}
		for j, e := range rest {
			if e.Name != all[i+1+j].Name {
				t.Fatalf("after %d: entry %d is %q, want %q", i, j, e.Name, all[i+1+j].Name)
			}
		}
	}
}

// Child opens a subdirectory relative to its parent and refuses a symbolic
// link, a protected path and a name that is not one component; Info does
// not follow a link.
func TestDirChildIsConfined(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	for _, d := range []string{"sub", ".git"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "f"), []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "out")); err != nil {
		t.Fatal(err)
	}
	c, err := OpenConfined(root, []string{".git/"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	d, err := c.OpenDir(".")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()

	sub, err := d.Child("sub")
	if err != nil {
		t.Fatal(err)
	}
	if sub.Path() != "sub" || sub.ChildPath("f") != "sub/f" {
		t.Fatalf("paths %q %q", sub.Path(), sub.ChildPath("f"))
	}
	info, err := sub.Info("f")
	if err != nil || info.Type != "f" || info.Size != 3 {
		t.Fatalf("info = %+v, %v", info, err)
	}
	_ = sub.Close()

	if _, err := d.Child("out"); !errors.Is(err, ErrSymlink) {
		t.Fatalf("symlink child: %v", err)
	}
	if info, err := d.Info("out"); err != nil || info.Type != "l" {
		t.Fatalf("symlink info = %+v, %v", info, err)
	}
	if _, err := d.Child(".git"); !errors.Is(err, ErrProtected) {
		t.Fatalf("protected child: %v", err)
	}
	if _, err := c.OpenDir(".git"); !errors.Is(err, ErrProtected) {
		t.Fatalf("protected OpenDir: %v", err)
	}
	for _, n := range []string{"", ".", "..", "sub/x"} {
		if _, err := d.Child(n); !errors.Is(err, ErrBadName) {
			t.Fatalf("Child(%q): %v", n, err)
		}
	}
}

// Resuming deep into a large directory reads at most the position's
// RereadCost entries again (and never more than MaxSeekReread), wherever
// the position is, and goes on with exactly the entries after it. The
// observer sees every entry read, those read again included. The names are
// long enough that the directory spans many read buffers.
func TestDirResumeRereadIsBounded(t *testing.T) {
	if MaxSeekReread < 0 {
		t.Skip("this platform resumes by reading every earlier entry again")
	}
	n := 3000
	if testing.Short() {
		n = 600
	}
	root := t.TempDir()
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("%05d-%s", i, strings.Repeat("x", 40))
		if err := os.WriteFile(filepath.Join(root, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c, err := OpenConfined(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	seen := 0
	c.SetDirEntryObserver(func() { seen++ })
	d, err := c.OpenDir(".")
	if err != nil {
		t.Fatal(err)
	}
	all := readAllNames(t, d)
	_ = d.Close()
	if len(all) != n || seen != n {
		t.Fatalf("%d entries, %d seen, want %d", len(all), seen, n)
	}
	for _, i := range []int{0, 1, n / 3, n / 2, n - 2, n - 1} {
		if !all[i].Pos.Valid() {
			t.Fatalf("entry %d: position %+v is not valid", i, all[i].Pos)
		}
		d, err := c.OpenDir(".")
		if err != nil {
			t.Fatal(err)
		}
		seen = 0
		reread, err := d.SeekPos(all[i].Pos)
		if err != nil {
			t.Fatal(err)
		}
		if reread > all[i].Pos.RereadCost() || reread > MaxSeekReread || seen != reread {
			t.Fatalf("resume after entry %d read %d entries again (seen %d), cost %d, bound %d",
				i, reread, seen, all[i].Pos.RereadCost(), MaxSeekReread)
		}
		rest := readAllNames(t, d)
		_ = d.Close()
		if len(rest) != n-i-1 {
			t.Fatalf("after %d: %d entries, want %d", i, len(rest), n-i-1)
		}
		if seen != reread+len(rest) {
			t.Fatalf("after %d: observer saw %d entries, want %d", i, seen, reread+len(rest))
		}
		for j, e := range rest {
			if e.Name != all[i+1+j].Name {
				t.Fatalf("after %d: entry %d is %q, want %q", i, j, e.Name, all[i+1+j].Name)
			}
		}
	}
	if (Pos{Off: -1}).Valid() || (Pos{Skip: -1}).Valid() || (Pos{Skip: maxSkip + 1}).Valid() {
		t.Fatal("an out-of-range position is valid")
	}
	d, err = c.OpenDir(".")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	if _, err := d.SeekPos(Pos{Skip: maxSkip + 1}); err == nil {
		t.Fatal("SeekPos accepted an invalid position")
	}
}
