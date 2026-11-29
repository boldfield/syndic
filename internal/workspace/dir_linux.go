//go:build linux

package workspace

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"golang.org/x/sys/unix"
)

// direntBufSize is how much one getdents call reads. A request that stops
// partway through a buffer has read at most this much past its last entry.
const direntBufSize = 8 << 10

// maxReread is the most entries SeekPos reads again: none, as the kernel's
// d_off resumes at the entry itself.
const maxReread = 0

// maxSkip is the largest Pos.Skip: a d_off needs none.
const maxSkip = 0

// Offsets in struct linux_dirent64.
const (
	direntIno    = 0
	direntOff    = 8
	direntReclen = 16
	direntName   = 19
)

func (p Pos) rereadCost() int { return 0 }

// direntReader reads linux_dirent64 records with getdents64, so each entry's
// position is the kernel's d_off, which lseek on the directory accepts.
type direntReader struct {
	fd   int
	path string
	buf  []byte
	n    int
	off  int
}

func newDir(c *Confined, fd int, path string) *Dir {
	return &Dir{c: c, fd: fd, path: path, r: direntReader{fd: fd, path: path}}
}

func (r *direntReader) next() (Dirent, error) {
	for {
		if r.off >= r.n {
			if r.buf == nil {
				r.buf = make([]byte, direntBufSize)
			}
			n, err := unix.Getdents(r.fd, r.buf)
			if errors.Is(err, unix.EINTR) {
				continue
			}
			if err != nil {
				return Dirent{}, fmt.Errorf("list %q: %w", r.path, err)
			}
			if n <= 0 {
				return Dirent{}, io.EOF
			}
			r.n, r.off = n, 0
		}
		rec := r.buf[r.off:r.n]
		if len(rec) < direntName {
			return Dirent{}, fmt.Errorf("list %q: short directory record", r.path)
		}
		reclen := int(binary.NativeEndian.Uint16(rec[direntReclen:]))
		if reclen < direntName || reclen > len(rec) {
			return Dirent{}, fmt.Errorf("list %q: bad directory record length %d", r.path, reclen)
		}
		r.off += reclen
		ino := binary.NativeEndian.Uint64(rec[direntIno:])
		pos := int64(binary.NativeEndian.Uint64(rec[direntOff:]))
		name := rec[direntName:reclen]
		for i, b := range name {
			if b == 0 {
				name = name[:i]
				break
			}
		}
		if ino == 0 || string(name) == "." || string(name) == ".." {
			continue
		}
		return Dirent{Name: string(name), Pos: Pos{Off: pos}}, nil
	}
}

func (r *direntReader) seek(pos Pos) (int, error) {
	if _, err := unix.Seek(r.fd, pos.Off, io.SeekStart); err != nil {
		return 0, fmt.Errorf("seek %q: %w", r.path, err)
	}
	r.n, r.off = 0, 0
	return 0, nil
}

func (r *direntReader) close() error { return unix.Close(r.fd) }
