//go:build !linux

package workspace

import (
	"fmt"
	"io"
	"os"
)

// direntBatch is how many names one read takes.
const direntBatch = 256

// direntReader reads names through os.File; a position is the count of
// entries read, and seek reads that many again from the start.
type direntReader struct {
	f     *os.File
	path  string
	names []string
	i     int
	pos   int64
}

func newDir(c *Confined, fd int, path string) *Dir {
	return &Dir{c: c, fd: fd, path: path, r: direntReader{f: os.NewFile(uintptr(fd), path), path: path}}
}

func (r *direntReader) next() (Dirent, error) {
	for r.i >= len(r.names) {
		names, err := r.f.Readdirnames(direntBatch)
		if err == io.EOF || (err == nil && len(names) == 0) {
			return Dirent{}, io.EOF
		}
		if err != nil {
			return Dirent{}, fmt.Errorf("list %q: %w", r.path, err)
		}
		r.names, r.i = names, 0
	}
	name := r.names[r.i]
	r.i++
	r.pos++
	return Dirent{Name: name, Pos: r.pos}, nil
}

func (r *direntReader) seek(pos int64) error {
	if _, err := r.f.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("seek %q: %w", r.path, err)
	}
	r.names, r.i, r.pos = nil, 0, 0
	for r.pos < pos {
		if _, err := r.next(); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
	return nil
}

func (r *direntReader) close() error { return r.f.Close() }
