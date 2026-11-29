//go:build !linux && !darwin

package workspace

import (
	"fmt"
	"io"
	"math"
	"os"
)

// direntBatch is how many names one read takes.
const direntBatch = 256

// maxReread is negative: SeekPos reads every entry before the position again.
const maxReread = -1

// maxSkip is the largest Pos.Skip: a count needs none.
const maxSkip = 0

func (p Pos) rereadCost() int {
	if p.Off > math.MaxInt32 {
		return math.MaxInt32
	}
	return int(p.Off)
}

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
	return Dirent{Name: name, Pos: Pos{Off: r.pos}}, nil
}

func (r *direntReader) seek(pos Pos) (int, error) {
	if _, err := r.f.Seek(0, io.SeekStart); err != nil {
		return 0, fmt.Errorf("seek %q: %w", r.path, err)
	}
	r.names, r.i, r.pos = nil, 0, 0
	reread := 0
	for r.pos < pos.Off {
		if _, err := r.next(); err != nil {
			if err == io.EOF {
				return reread, nil
			}
			return reread, err
		}
		reread++
	}
	return reread, nil
}

func (r *direntReader) close() error { return r.f.Close() }
