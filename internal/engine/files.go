package engine

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/boldfield/syndic/internal/wire"
	"github.com/boldfield/syndic/internal/workspace"
)

// File list bounds (v6 section 3): a page holds at most MaxFilesLimit
// entries, and a request examines at most MaxFilesScan directory entries.
const (
	MaxFilesLimit = 200
	MaxFilesScan  = 20000
)

// A request that reopens its cursor's directory charges the entries read
// again to its bound (workspace.Pos.RereadCost); the bound must leave room
// for the largest such reread, or a cursor could never be resumed.
var _ [MaxFilesScan - workspace.MaxSeekReread - 1]struct{}

// maxOpenFileDirs is how many directories of the walk stay open at once. A
// deeper directory's ancestors are closed and opened again through the
// confined walk when the walk returns to them.
const maxOpenFileDirs = 16

// FilesRequest is a files request (v6 section 3): Workspace is the absolute
// workspace path, as submit carries it.
type FilesRequest struct {
	Workspace string
	Query     string
	Cursor    *string
	Limit     *int
}

// FileEntry is one regular file of the list: its workspace-relative path and
// its size.
type FileEntry struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// FilesPage is a files reply. NextCursor continues the list. Truncated is
// true when the entries are partial: the scan bound stopped the request, or
// a matching file was skipped because no page could carry it, alone or
// together with the cursor the list needs to go on (listFiles). A page that
// says Truncated false leaves no match out, so a list whose pages all say
// false is complete.
type FilesPage struct {
	Entries    []FileEntry `json:"entries"`
	NextCursor *string     `json:"next_cursor,omitempty"`
	Truncated  bool        `json:"truncated"`
}

// FilesLimit resolves the optional files.limit to the page size, as
// conversations.limit does: absent or non-positive is MaxFilesLimit, and a
// larger value is clamped to it.
func FilesLimit(limit *int) int {
	if limit == nil || *limit <= 0 || *limit > MaxFilesLimit {
		return MaxFilesLimit
	}
	return *limit
}

// FilesBodyBudget is how many bytes the encoded FilesPage may take for its
// reply to request id to fit in one frame, as the wire Writer writes it
// (version set, newline included).
func FilesBodyBudget(id string) int {
	f, err := wire.NewReply(id, json.RawMessage(`{}`))
	if err != nil {
		return 0
	}
	f.V = wire.ProtocolVersion
	data, err := json.Marshal(f)
	if err != nil {
		return 0
	}
	return wire.MaxFrameBytes - (len(data) - len(`{}`) + 1)
}

// EnumerateFiles answers a files request: the regular files of the
// workspace whose path contains the query, case-insensitively, walked with
// the confined walk of v5 section 6 under the roster's protected patterns.
// It reads no file content and records nothing. The encoded page is at
// most maxBody bytes (FilesBodyBudget). A refusal is a *wire.Error.
func (e *Engine) EnumerateFiles(req FilesRequest, maxBody int) (FilesPage, error) {
	if req.Workspace == "" || !filepath.IsAbs(req.Workspace) {
		r := refusal(wire.ErrorCodeBadRequest)
		r.Detail = strPtr("workspace must be an absolute path")
		return FilesPage{}, r
	}
	var resume []workspace.Pos
	if req.Cursor != nil {
		positions, err := decodeFilesCursor(*req.Cursor)
		if err != nil {
			r := refusal(wire.ErrorCodeBadRequest)
			r.Detail = strPtr(err.Error())
			return FilesPage{}, r
		}
		resume = positions
	}
	var patterns []string
	if e.roster.Tools != nil {
		patterns = e.roster.Tools.ProtectedPaths
	}
	c, err := workspace.OpenConfined(filepath.Clean(req.Workspace), patterns)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOTDIR) {
			r := refusal(wire.ErrorCodeWorkspaceMissing)
			r.Detail = strPtr(err.Error())
			return FilesPage{}, r
		}
		return FilesPage{}, err
	}
	defer func() { _ = c.Close() }()
	return listFiles(c, req.Query, resume, FilesLimit(req.Limit), MaxFilesScan, maxBody)
}

// filesFrameRefusal is a page that cannot fit in maxBody even holding
// nothing but its cursor.
func filesFrameRefusal() *wire.Error {
	r := refusal(wire.ErrorCodeFrame)
	r.Detail = strPtr("files cursor exceeds the frame limit")
	return r
}

// filesScanRefusal is a cursor deeper than the scan bound can resume:
// resuming reads one entry for each directory on the cursor's path, and the
// request must still be able to read one entry after it.
func filesScanRefusal() *wire.Error {
	r := refusal(wire.ErrorCodeBadRequest)
	r.Detail = strPtr("files cursor cannot be resumed within the scan bound")
	return r
}

// filesLevel is one directory on the walk's path: its name in its parent
// ("" for the root), its workspace-relative path, its positions and, while
// it is open, the directory. pos is the position a cursor records for the
// level: while a child directory is on the path above it, the position
// before the child's entry, so that resuming reads that entry and enters
// the child again; otherwise the position after the last entry consumed.
// after is the position past the child's entry, which pos becomes when the
// child is left.
type filesLevel struct {
	name  string
	path  string
	pos   workspace.Pos
	after workspace.Pos
	dir   *workspace.Dir
}

// encodeFilesCursor encodes the walk's path from the root as the position
// of each directory on it, with topPos for the top: two unsigned varints
// per level (Pos.Off, Pos.Skip), in base64url. It carries no name or path,
// so its length grows with the depth of the walk and not with the length of
// the paths, and an entry that fits a page alone fits with its cursor in
// every realistic tree. The cursor is opaque to the client and needs no
// JSON escaping, so its encoded length is its length plus the quotes.
func encodeFilesCursor(stack []filesLevel, topPos workspace.Pos) string {
	buf := make([]byte, 0, 4*len(stack))
	for i, l := range stack {
		pos := l.pos
		if i == len(stack)-1 {
			pos = topPos
		}
		buf = binary.AppendUvarint(buf, uint64(pos.Off))
		buf = binary.AppendUvarint(buf, uint64(pos.Skip))
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// decodeFilesCursor checks a cursor and returns its positions, root first,
// each one this platform accepts. The directories they lead through are
// found when the walk resumes, through the confined walk.
func decodeFilesCursor(s string) ([]workspace.Pos, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("malformed files cursor: %w", err)
	}
	var out []workspace.Pos
	for len(b) > 0 {
		off, n := binary.Uvarint(b)
		if n <= 0 || off > math.MaxInt64 {
			return nil, errors.New("malformed files cursor: bad offset")
		}
		b = b[n:]
		skip, m := binary.Uvarint(b)
		if m <= 0 || skip > math.MaxInt32 {
			return nil, errors.New("malformed files cursor: bad skip")
		}
		b = b[m:]
		p := workspace.Pos{Off: int64(off), Skip: int(skip)}
		if !p.Valid() {
			return nil, errors.New("malformed files cursor: bad position")
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, errors.New("malformed files cursor: no root")
	}
	return out, nil
}

// validFileName reports whether a name may appear in the list: valid UTF-8
// with no control character (v6 section 3).
func validFileName(name string) bool {
	if !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// filesWalk is one request's walk: a depth-first traversal in each
// directory's own order, resumable at any consumed entry, that examines at
// most maxScan entries. examined counts every entry consumed, every entry
// read again to resume a cursor and every entry read again to reopen a
// directory at its position.
type filesWalk struct {
	c        *workspace.Confined
	stack    []filesLevel
	examined int
	maxScan  int
}

func (w *filesWalk) closeAll() {
	for i := range w.stack {
		if w.stack[i].dir != nil {
			_ = w.stack[i].dir.Close()
			w.stack[i].dir = nil
		}
	}
}

// pop leaves the top directory; its parent goes on past the entry the top
// was entered through.
func (w *filesWalk) pop() {
	top := &w.stack[len(w.stack)-1]
	if top.dir != nil {
		_ = top.dir.Close()
		top.dir = nil
	}
	w.stack = w.stack[:len(w.stack)-1]
	if len(w.stack) > 0 {
		parent := &w.stack[len(w.stack)-1]
		parent.pos = parent.after
	}
}

// push enters dir, closing the shallowest open ancestor once more than
// maxOpenFileDirs are open.
func (w *filesWalk) push(name string, dir *workspace.Dir) {
	w.stack = append(w.stack, filesLevel{name: name, path: dir.Path(), dir: dir})
	open := 0
	for i := range w.stack {
		if w.stack[i].dir != nil {
			open++
		}
	}
	for i := 0; open > maxOpenFileDirs && i < len(w.stack)-1; i++ {
		if w.stack[i].dir != nil {
			_ = w.stack[i].dir.Close()
			w.stack[i].dir = nil
			open--
		}
	}
}

// enter counts the top directory's entry ent as examined and descends into
// child, the directory it names. The top's position stays before ent while
// child is on the path, so a cursor taken inside child leads back through
// ent, and moves past it when child is left (pop).
func (w *filesWalk) enter(ent workspace.Dirent, child *workspace.Dir) {
	w.examined++
	w.stack[len(w.stack)-1].after = ent.Pos
	w.push(ent.Name, child)
}

// enterable opens the entry ent of dir as a directory the walk may enter,
// or returns nil for an entry that is none: a name the list leaves out, a
// protected path, anything other than a directory, or a directory that is
// gone or may not be entered.
func (w *filesWalk) enterable(dir *workspace.Dir, ent workspace.Dirent) (*workspace.Dir, error) {
	if !validFileName(ent.Name) || w.c.IsProtected(dir.ChildPath(ent.Name)) {
		return nil, nil
	}
	info, err := dir.Info(ent.Name)
	if err != nil || info.Type != "d" {
		if err != nil && !gone(err) {
			return nil, err
		}
		return nil, nil
	}
	child, err := dir.Child(ent.Name)
	if err != nil {
		if gone(err) {
			return nil, nil
		}
		return nil, err
	}
	return child, nil
}

// resume rebuilds the walk's path from a cursor's positions. At each level
// but the last, the directory is moved to its position and the entry there,
// the directory the cursor's path went through, is read and entered again;
// the last level is moved to its position. Every entry read again counts as
// examined, and the bound is checked before each level with what its seek
// reads again and the one entry the request must still be able to read: a
// cursor deeper than that is refused (filesScanRefusal). Where the entry at
// a level's position is no longer a directory the walk may enter, the path
// ends there and the walk goes on from that entry, reading it again; where
// a directory on the path has no entry at its position any more, the walk
// goes on after it in its parent.
func (w *filesWalk) resume(levels []workspace.Pos) error {
	root, err := w.c.OpenDir(".")
	if err != nil {
		return err
	}
	w.stack = []filesLevel{{path: ".", dir: root}}
	for i, pos := range levels {
		top := &w.stack[len(w.stack)-1]
		if w.examined+pos.RereadCost()+1 > w.maxScan {
			return filesScanRefusal()
		}
		n, err := top.dir.SeekPos(pos)
		w.examined += n
		if err != nil {
			return err
		}
		top.pos = pos
		if i == len(levels)-1 {
			return nil
		}
		ent, err := top.dir.Next()
		if err == io.EOF {
			w.pop()
			return nil
		}
		if err != nil {
			return err
		}
		child, err := w.enterable(top.dir, ent)
		if err != nil {
			return err
		}
		if child == nil {
			w.examined++
			_ = top.dir.Close()
			top.dir = nil
			return nil
		}
		w.enter(ent, child)
	}
	return nil
}

// gone reports an error that means a directory or entry is no longer there
// to list, or is not one the walk may enter.
func gone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOTDIR) ||
		errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) ||
		errors.Is(err, workspace.ErrSymlink) || errors.Is(err, workspace.ErrSymlinkOnPath) ||
		errors.Is(err, workspace.ErrProtected)
}

// peek returns the next entry of the walk without consuming it: the top
// directory's recorded position stays before it, so the entry is read again
// if the page stops here. Exhausted directories are left on the way, and a
// closed one is opened again at its position. The bound is checked before
// every read and before every reopen, with what the reopen reads again:
// stopped is true when the next step would pass it, and the stack's
// positions then are the cursor. ok is false at the end of the walk.
func (w *filesWalk) peek() (ent workspace.Dirent, ok, stopped bool, err error) {
	for len(w.stack) > 0 {
		top := &w.stack[len(w.stack)-1]
		if top.dir == nil {
			if w.examined+top.pos.RereadCost() > w.maxScan {
				return workspace.Dirent{}, false, true, nil
			}
			d, err := w.c.OpenDir(top.path)
			if err != nil {
				if gone(err) {
					w.pop()
					continue
				}
				return workspace.Dirent{}, false, false, err
			}
			n, err := d.SeekPos(top.pos)
			w.examined += n
			if err != nil {
				_ = d.Close()
				return workspace.Dirent{}, false, false, err
			}
			top.dir = d
		}
		if w.examined >= w.maxScan {
			return workspace.Dirent{}, false, true, nil
		}
		ent, err := top.dir.Next()
		if err == io.EOF {
			w.pop()
			continue
		}
		if err != nil {
			return workspace.Dirent{}, false, false, err
		}
		return ent, true, false, nil
	}
	return workspace.Dirent{}, false, false, nil
}

// consume counts the peeked entry ent as examined and moves the top
// directory's position past it.
func (w *filesWalk) consume(ent workspace.Dirent) {
	w.examined++
	w.stack[len(w.stack)-1].pos = ent.Pos
}

// listFiles walks c from resume (the root when empty) and returns one page:
// at most limit matching regular files, at most maxScan entries examined,
// and an encoded page of at most maxBody bytes. Every entry consumed counts
// toward maxScan, including the ones that are left out, and moves the
// cursor, so each page makes progress; so does every entry read again to
// resume the cursor (one for each directory on its path, with what
// reopening a directory at its position reads again: none on Linux, at most
// one buffer on macOS). No entry is read once the bound is reached, so a
// request reads at most maxScan entries.
//
// The frame cap is applied as the project owner ruled on 2026-11-29
// (docs/design/open-questions.md, OQ-9). A match that fits a complete page
// but not one that continues is returned when the list ends with the page.
// When the scan bound stopped the page instead, the match comes first on the
// next page, which ends the list with it if the walk ends within its bound.
// A match that no page can carry together with a continuation cursor, or
// that cannot fit a page even alone, is skipped, and the page that skipped
// it reports Truncated. Only that entry is skipped: the page continues from
// the position immediately after it, never past a later match that a page
// could carry. No match is ever left out of a page that says Truncated
// false.
func listFiles(c *workspace.Confined, query string, resume []workspace.Pos, limit, maxScan, maxBody int) (FilesPage, error) {
	w := &filesWalk{c: c, maxScan: maxScan, stack: []filesLevel{{path: "."}}}
	defer w.closeAll()
	if len(resume) > 0 {
		if err := w.resume(resume); err != nil {
			return FilesPage{}, err
		}
	}

	q := strings.ToLower(query)
	page := FilesPage{Entries: []FileEntry{}}
	const baseSize = len(`{"entries":[],"truncated":false}`)
	size := baseSize
	cursorCost := func(cur string) int { return len(`,"next_cursor":""`) + len(cur) }
	// start is where this request began; a page that would continue from
	// there again makes no progress.
	var start string
	if len(w.stack) > 0 {
		start = encodeFilesCursor(w.stack, w.stack[len(w.stack)-1].pos)
	}
	// first and second are the positions before the page's first and second
	// entries: a request that resumes there lists that entry first.
	var first, second string
	// safe is the longest prefix of the page that can continue: with the
	// cursor after its last entry, it fits maxBody. The entries past it fit
	// only a complete page; they stay while the walk settles whether the
	// list goes on.
	var safe struct {
		n      int
		cursor string
	}

	// finish ends a page the list goes on past, or that the scan bound
	// stopped (stopped). The cursor is the current position when it fits
	// with the page; otherwise the page is cut to its safe prefix and
	// continues from there. With no safe prefix, the first entry can share
	// no page with a continuation. When the bound stopped the walk and the
	// request did not begin at that entry, the page is emptied and continues
	// from before it: the next page lists it first, and ends the list with it
	// if the walk ends within its bound. Otherwise the entry is skipped, and
	// only it: the page is emptied, continues from immediately after it
	// (before the second entry when there is one) and reports Truncated.
	finish := func(stopped bool) (FilesPage, error) {
		top := w.stack[len(w.stack)-1]
		cur := encodeFilesCursor(w.stack, top.pos)
		if size+cursorCost(cur) <= maxBody {
			page.NextCursor = &cur
			return page, nil
		}
		if safe.n > 0 {
			page.Entries = page.Entries[:safe.n]
			page.NextCursor = &safe.cursor
			return page, nil
		}
		if len(page.Entries) > 0 {
			if stopped && first != start && baseSize+cursorCost(first) <= maxBody {
				page.Entries = page.Entries[:0]
				page.NextCursor = &first
				return page, nil
			}
			after := cur
			if len(page.Entries) > 1 {
				after = second
			}
			if baseSize+cursorCost(after) <= maxBody {
				page.Entries = page.Entries[:0]
				page.NextCursor = &after
				page.Truncated = true
				return page, nil
			}
		}
		return FilesPage{}, filesFrameRefusal()
	}

	for {
		ent, ok, stopped, err := w.peek()
		if err != nil {
			return FilesPage{}, err
		}
		if stopped {
			page.Truncated = true
			return finish(true)
		}
		if !ok {
			return page, nil
		}
		dir := w.stack[len(w.stack)-1].dir
		rel := dir.ChildPath(ent.Name)
		if !validFileName(ent.Name) || c.IsProtected(rel) {
			w.consume(ent)
			continue
		}
		info, err := dir.Info(ent.Name)
		if err != nil && !gone(err) {
			return FilesPage{}, err
		}
		if err != nil || info.Type == "l" || info.Type == "o" {
			w.consume(ent)
			continue
		}
		if info.Type == "d" {
			child, err := dir.Child(ent.Name)
			if err != nil && !gone(err) {
				return FilesPage{}, err
			}
			if err != nil {
				w.consume(ent)
			} else {
				w.enter(ent, child)
			}
			continue
		}
		if !strings.Contains(strings.ToLower(rel), q) {
			w.consume(ent)
			continue
		}
		if len(page.Entries) == limit {
			// A further match: the page is full and the list goes on from it.
			return finish(false)
		}
		entry := FileEntry{Path: rel, Size: info.Size}
		b, err := json.Marshal(entry)
		if err != nil {
			return FilesPage{}, err
		}
		cost := len(b)
		if len(page.Entries) > 0 {
			cost++
		}
		if size+cost > maxBody {
			if len(page.Entries) > 0 {
				// The frame is full; the list goes on from this entry.
				return finish(false)
			}
			// No page can carry the entry even alone: it is skipped, and
			// the page says so.
			w.consume(ent)
			page.Truncated = true
			continue
		}
		// The entry fits. Whether the page can also carry the cursor after
		// it decides only where a continuing page is cut (finish).
		switch len(page.Entries) {
		case 0:
			first = encodeFilesCursor(w.stack, w.stack[len(w.stack)-1].pos)
		case 1:
			second = encodeFilesCursor(w.stack, w.stack[len(w.stack)-1].pos)
		}
		next := encodeFilesCursor(w.stack, ent.Pos)
		w.consume(ent)
		page.Entries = append(page.Entries, entry)
		size += cost
		if size+cursorCost(next) <= maxBody {
			safe.n, safe.cursor = len(page.Entries), next
		}
	}
}
