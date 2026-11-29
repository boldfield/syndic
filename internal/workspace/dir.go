package workspace

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/unix"
)

// Dir is a directory inside the workspace, opened through the confined walk.
// Its entries are read in the file system's own order, one at a time. Each
// entry carries the position after it; a Dir opened again on the same
// directory and moved to that position with SeekPos goes on with the entries
// that follow, so a listing can stop and resume without holding the
// directory open. On Linux and macOS SeekPos reads at most one directory
// buffer again (maxReread entries), so resuming costs bounded work however
// far into the directory the position is; elsewhere a position is a count of
// entries, which SeekPos reads again and drops.
type Dir struct {
	c    *Confined
	fd   int
	path string
	r    direntReader
}

// Dirent is one name read from a Dir, other than "." and "..". Pos is the
// position after it.
type Dirent struct {
	Name string
	Pos  Pos
}

// Pos is a position in a directory: Off is the directory offset SeekPos
// moves to, and Skip is how many records after it SeekPos reads again and
// drops. On Linux Off is the kernel's d_off and Skip is 0; on macOS Off is
// the offset of a getdirentries64 buffer and Skip indexes into it; elsewhere
// Off counts entries from the start and Skip is 0. The zero Pos is the start.
type Pos struct {
	Off  int64
	Skip int
}

// Valid reports whether p can be a position on this platform; a position
// read from outside, such as a cursor, is checked before SeekPos.
func (p Pos) Valid() bool {
	return p.Off >= 0 && p.Skip >= 0 && p.Skip <= maxSkip
}

// EntryInfo is what an entry of a Dir is, from a stat that does not follow a
// symbolic link. Type is "f" for a regular file, "d" for a directory, "l" for
// a symbolic link and "o" for anything else; Size is a regular file's size.
type EntryInfo struct {
	Type string
	Size int64
}

// ErrBadName is returned for a directory entry name that is empty, ".", ".."
// or contains a separator.
var ErrBadName = errors.New("not a single path component")

// OpenDir opens the directory at path ("." is the root) through the same
// confined walk as OpenFile: one component at a time, no symbolic link
// followed, and no path matching a protected pattern.
func (c *Confined) OpenDir(path string) (*Dir, error) {
	fd, norm, err := c.openWalk(path, unix.O_RDONLY|unix.O_DIRECTORY, 0, true)
	if err != nil {
		return nil, err
	}
	return newDir(c, fd, norm), nil
}

// Path is the directory's workspace-relative path; "." is the root.
func (d *Dir) Path() string { return d.path }

// ChildPath is the workspace-relative path of name inside d.
func (d *Dir) ChildPath(name string) string {
	if d.path == "." {
		return name
	}
	return d.path + "/" + name
}

func checkName(name string) error {
	if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
		return fmt.Errorf("%q: %w", name, ErrBadName)
	}
	return nil
}

// Child opens the subdirectory name of d relative to d's descriptor, without
// following a symbolic link, unless its path matches a protected pattern.
func (d *Dir) Child(name string) (*Dir, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	path := d.ChildPath(name)
	if err := d.c.checkProtectedPaths(path); err != nil {
		return nil, err
	}
	fd, err := unix.Openat(d.fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
			var st unix.Stat_t
			if unix.Fstatat(d.fd, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK {
				return nil, fmt.Errorf("open %q: %w: %w", path, ErrSymlink, err)
			}
		}
		return nil, fmt.Errorf("open %q: %w", path, err)
	}
	return newDir(d.c, fd, path), nil
}

// Info stats the entry name of d without following a symbolic link.
func (d *Dir) Info(name string) (EntryInfo, error) {
	if err := checkName(name); err != nil {
		return EntryInfo{}, err
	}
	var st unix.Stat_t
	if err := unix.Fstatat(d.fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return EntryInfo{}, fmt.Errorf("stat %q: %w", d.ChildPath(name), err)
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		return EntryInfo{Type: "f", Size: st.Size}, nil
	case unix.S_IFDIR:
		return EntryInfo{Type: "d"}, nil
	case unix.S_IFLNK:
		return EntryInfo{Type: "l"}, nil
	}
	return EntryInfo{Type: "o"}, nil
}

// Next reads the next entry; it returns io.EOF after the last one.
func (d *Dir) Next() (Dirent, error) { return d.r.next() }

// SeekPos moves to pos, a Pos that an entry of this directory reported (the
// zero Pos is the start). reread is how many directory entries it read again
// to get there; on Linux and macOS it is at most maxReread.
func (d *Dir) SeekPos(pos Pos) (reread int, err error) {
	if !pos.Valid() {
		return 0, fmt.Errorf("seek %q: bad position %+v", d.path, pos)
	}
	return d.r.seek(pos)
}

// Close closes the directory.
func (d *Dir) Close() error { return d.r.close() }
