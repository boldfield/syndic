package workspace

import (
	"errors"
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
		if err := d.SeekPos(all[i].Pos); err != nil {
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
