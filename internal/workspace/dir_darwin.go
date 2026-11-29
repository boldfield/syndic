//go:build darwin

package workspace

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unsafe"

	"golang.org/x/sys/unix"
)

// direntBufSize is how much one getdirentries64 call reads. A request that
// stops partway through a buffer has read at most this much past its last
// entry, and SeekPos reads at most this much again.
const direntBufSize = 8 << 10

// direntMinReclen is the size of the smallest struct direntry record: its
// 21-byte header and a one-byte name with its NUL, rounded up to 8.
const direntMinReclen = 24

// maxReread is the most entries SeekPos reads again: the records of one
// buffer.
const maxReread = direntBufSize / direntMinReclen

// maxSkip is the largest Pos.Skip: the records of one buffer.
const maxSkip = maxReread

// Offsets in struct direntry (getdirentries64).
const (
	direntIno    = 0
	direntReclen = 16
	direntNamlen = 18
	direntName   = 21
)

func (p Pos) rereadCost() int { return p.Skip }

// direntReader reads struct direntry records with getdirentries64, the call
// libc's readdir makes. A position is the directory offset a buffer was read
// from and how many of its records come before the entry, the same cookie
// libc's telldir and seekdir use, so SeekPos reads one buffer again at most
// rather than every entry before the position.
type direntReader struct {
	fd   int
	path string
	buf  []byte
	n    int
	off  int
	base int64 // the directory offset buf was read from
	rec  int   // records of buf consumed
}

func newDir(c *Confined, fd int, path string) *Dir {
	return &Dir{c: c, fd: fd, path: path, r: direntReader{fd: fd, path: path}}
}

// fill reads the next buffer; it returns io.EOF at the end of the directory.
func (r *direntReader) fill() error {
	if r.buf == nil {
		r.buf = make([]byte, direntBufSize)
	}
	for {
		var base int64
		n, _, errno := unix.Syscall6(unix.SYS_GETDIRENTRIES64, uintptr(r.fd),
			uintptr(unsafe.Pointer(&r.buf[0])), uintptr(len(r.buf)), uintptr(unsafe.Pointer(&base)), 0, 0)
		if errno == unix.EINTR {
			continue
		}
		if errno != 0 {
			return fmt.Errorf("list %q: %w", r.path, errno)
		}
		if int(n) <= 0 {
			r.n, r.off, r.rec = 0, 0, 0
			return io.EOF
		}
		r.n, r.off, r.rec, r.base = int(n), 0, 0, base
		return nil
	}
}

// record consumes the next record of buf, which must not be exhausted.
func (r *direntReader) record() (ino uint64, name []byte, err error) {
	rec := r.buf[r.off:r.n]
	if len(rec) < direntName {
		return 0, nil, fmt.Errorf("list %q: short directory record", r.path)
	}
	reclen := int(binary.NativeEndian.Uint16(rec[direntReclen:]))
	namlen := int(binary.NativeEndian.Uint16(rec[direntNamlen:]))
	if reclen < direntName || reclen > len(rec) || direntName+namlen > reclen {
		return 0, nil, fmt.Errorf("list %q: bad directory record length %d", r.path, reclen)
	}
	r.off += reclen
	r.rec++
	return binary.NativeEndian.Uint64(rec[direntIno:]), rec[direntName : direntName+namlen], nil
}

func (r *direntReader) next() (Dirent, error) {
	for {
		if r.off >= r.n {
			if err := r.fill(); err != nil {
				return Dirent{}, err
			}
		}
		ino, name, err := r.record()
		if err != nil {
			return Dirent{}, err
		}
		if ino == 0 || string(name) == "." || string(name) == ".." {
			continue
		}
		return Dirent{Name: string(name), Pos: Pos{Off: r.base, Skip: r.rec}}, nil
	}
}

func (r *direntReader) seek(pos Pos) (int, error) {
	if _, err := unix.Seek(r.fd, pos.Off, io.SeekStart); err != nil {
		return 0, fmt.Errorf("seek %q: %w", r.path, err)
	}
	r.n, r.off, r.rec = 0, 0, 0
	if pos.Skip == 0 {
		return 0, nil
	}
	if err := r.fill(); err != nil {
		if errors.Is(err, io.EOF) {
			return 0, nil
		}
		return 0, err
	}
	reread := 0
	for r.rec < pos.Skip && r.off < r.n {
		if _, _, err := r.record(); err != nil {
			return reread, err
		}
		reread++
	}
	return reread, nil
}

func (r *direntReader) close() error { return unix.Close(r.fd) }
