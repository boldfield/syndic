package instructions

// The location test (v15 section 4). For a protected file and a writable
// root, both opened, the root is seen to reach the file when the file's
// directory, or any directory met by walking from it through each parent to
// the filesystem root, is the same directory as the root by device and inode.
// Section 4 also counts a file with more than one hard link as seen to
// reach; that is reported separately (HasMultipleLinks), and the caller
// combines it with Check. The walk follows parents as the kernel gives them,
// so it sees through symbolic links and through spellings that differ only
// in letter case on a case-insensitive filesystem.
//
// It does not see:
//   - a bind mount or other mount alias, in either direction: the file's
//     directory mounted somewhere inside the root, or the root reaching the
//     file's real location while the file was opened through a mount
//     elsewhere;
//   - on a backend that grants a sandbox access by path (macOS), a directory
//     at a granted path that someone outside the sandbox replaces after the
//     test;
//   - write access acquired before the test and kept: an open descriptor or a
//     writable shared mapping obtained through a name since removed.
//
// A fourth case is a check that could not be made: a root that could not be
// opened (Unchecked), or a walk from the file's directory that could not be
// completed (ErrWalkIncomplete). A root that is not checked is not thereby
// shown to be harmless. The test claims nothing beyond this.

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Reach is the result of the location test for one root. The three values
// are never merged.
type Reach int

const (
	// NotSeenToReach: the root was opened and the walk did not meet it.
	NotSeenToReach Reach = iota
	// SeenToReach: the root is the file's directory or one of its ancestors.
	SeenToReach
	// Unchecked: the root could not be opened, so nothing was tested.
	Unchecked
)

func (r Reach) String() string {
	switch r {
	case NotSeenToReach:
		return "not_seen"
	case SeenToReach:
		return "seen"
	case Unchecked:
		return "unchecked"
	}
	return "unknown"
}

// ErrWalkIncomplete is returned when the walk from the file's own directory
// could not be completed.
var ErrWalkIncomplete = errors.New("walk from the file's directory could not be completed")

// maxWalkDepth bounds the walk so a damaged tree cannot make it run forever.
const maxWalkDepth = 4096

type dirID struct{ dev, ino uint64 }

// Location holds the directories met walking from a protected file's
// directory to the filesystem root, and the file's link count.
type Location struct {
	dirs  []dirID
	links uint64
}

// walkFS is the part of the filesystem the walk uses. The real one is
// unixFS; tests give the walk a fake one so that a failure at any step, and
// the view a mount gives, can be arranged deterministically.
type walkFS interface {
	openDir(path string) (walkDir, error)
}

// walkDir is one open directory.
type walkDir interface {
	id() (dirID, error)
	// entry identifies the name inside the directory without following a
	// final link.
	entry(name string) (dirID, error)
	// parent opens ".." as the kernel gives it.
	parent() (walkDir, error)
	close()
}

// Locate walks from the directory of the open file f through each parent to
// the filesystem root. The directory is opened from f's name and must hold a
// file with f's device and inode; otherwise, as for any step that fails, the
// result is ErrWalkIncomplete.
func Locate(f *os.File) (*Location, error) {
	var fst unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &fst); err != nil {
		return nil, ErrWalkIncomplete
	}
	return locate(unixFS{}, f.Name(), dirID{uint64(fst.Dev), uint64(fst.Ino)}, uint64(fst.Nlink))
}

func locate(fsys walkFS, name string, file dirID, links uint64) (*Location, error) {
	loc := &Location{links: links}
	d, err := fsys.openDir(filepath.Dir(name))
	if err != nil {
		return nil, ErrWalkIncomplete
	}
	if got, err := d.entry(filepath.Base(name)); err != nil || got != file {
		d.close()
		return nil, ErrWalkIncomplete
	}
	for i := 0; i < maxWalkDepth; i++ {
		self, err := d.id()
		if err != nil {
			d.close()
			return nil, ErrWalkIncomplete
		}
		loc.dirs = append(loc.dirs, self)
		p, err := d.parent()
		d.close()
		if err != nil {
			return nil, ErrWalkIncomplete
		}
		pid, err := p.id()
		if err != nil {
			p.close()
			return nil, ErrWalkIncomplete
		}
		if pid == self {
			// The filesystem root is its own parent.
			p.close()
			return loc, nil
		}
		d = p
	}
	d.close()
	return nil, ErrWalkIncomplete
}

type unixFS struct{}

func (unixFS) openDir(path string) (walkDir, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return unixDir(fd), nil
}

type unixDir int

func (d unixDir) id() (dirID, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(d), &st); err != nil {
		return dirID{}, err
	}
	return dirID{uint64(st.Dev), uint64(st.Ino)}, nil
}

func (d unixDir) entry(name string) (dirID, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(d), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return dirID{}, err
	}
	return dirID{uint64(st.Dev), uint64(st.Ino)}, nil
}

func (d unixDir) parent() (walkDir, error) {
	fd, err := unix.Openat(int(d), "..", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return unixDir(fd), nil
}

func (d unixDir) close() { _ = unix.Close(int(d)) }

// HasMultipleLinks reports whether the file has more than one hard link.
// It is separate from the walk.
func (l *Location) HasMultipleLinks() bool { return l.links > 1 }

// Check applies the test to one root. A nil root is a root that could not be
// opened and is Unchecked.
func (l *Location) Check(root *os.File) Reach {
	if root == nil {
		return Unchecked
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(root.Fd()), &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return Unchecked
	}
	return l.reach(dirID{uint64(st.Dev), uint64(st.Ino)})
}

// reach compares an opened root's identity with each directory of the walk.
func (l *Location) reach(root dirID) Reach {
	for _, d := range l.dirs {
		if d == root {
			return SeenToReach
		}
	}
	return NotSeenToReach
}
