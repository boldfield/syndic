package instructions

// The location test (v15 section 4). For a protected file and a writable
// root, both opened, the root is seen to reach the file when the file's
// directory, or any directory met by walking from it through each parent to
// the filesystem root, is the same directory as the root by device and inode;
// or when the file has more than one hard link. The walk follows parents as
// the kernel gives them, so it sees through symbolic links and through
// spellings that differ only in letter case on a case-insensitive filesystem.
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

// Locate walks from the directory of the open file f through each parent to
// the filesystem root. The directory is opened from f's name and must hold a
// file with f's device and inode; otherwise, as for any step that fails, the
// result is ErrWalkIncomplete.
func Locate(f *os.File) (*Location, error) {
	var fst unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &fst); err != nil {
		return nil, ErrWalkIncomplete
	}
	loc := &Location{links: uint64(fst.Nlink)}
	dir := filepath.Dir(f.Name())
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, ErrWalkIncomplete
	}
	var nst unix.Stat_t
	if err := unix.Fstatat(fd, filepath.Base(f.Name()), &nst, unix.AT_SYMLINK_NOFOLLOW); err != nil ||
		uint64(nst.Dev) != uint64(fst.Dev) || uint64(nst.Ino) != uint64(fst.Ino) {
		_ = unix.Close(fd)
		return nil, ErrWalkIncomplete
	}
	for i := 0; i < maxWalkDepth; i++ {
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			_ = unix.Close(fd)
			return nil, ErrWalkIncomplete
		}
		loc.dirs = append(loc.dirs, dirID{uint64(st.Dev), uint64(st.Ino)})
		parent, err := unix.Openat(fd, "..", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		_ = unix.Close(fd)
		if err != nil {
			return nil, ErrWalkIncomplete
		}
		var pst unix.Stat_t
		if err := unix.Fstat(parent, &pst); err != nil {
			_ = unix.Close(parent)
			return nil, ErrWalkIncomplete
		}
		if uint64(pst.Dev) == uint64(st.Dev) && uint64(pst.Ino) == uint64(st.Ino) {
			// The filesystem root is its own parent.
			_ = unix.Close(parent)
			return loc, nil
		}
		fd = parent
	}
	_ = unix.Close(fd)
	return nil, ErrWalkIncomplete
}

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
	id := dirID{uint64(st.Dev), uint64(st.Ino)}
	for _, d := range l.dirs {
		if d == id {
			return SeenToReach
		}
	}
	return NotSeenToReach
}
