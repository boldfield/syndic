package engine

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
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

// FilesPage is a files reply. NextCursor continues the list; Truncated is
// true when the entries are partial: the scan bound stopped the request, or
// a matching file was left out because no page could carry it with the
// cursor the list needs to go on (listFiles).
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
	var resume []filesLevel
	if req.Cursor != nil {
		levels, err := decodeFilesCursor(*req.Cursor)
		if err != nil {
			r := refusal(wire.ErrorCodeBadRequest)
			r.Detail = strPtr(err.Error())
			return FilesPage{}, r
		}
		resume = levels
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

// filesLevel is one directory on the walk's path: its name in its parent
// ("" for the root), its position (after the last entry consumed) and, while
// it is open, the directory.
type filesLevel struct {
	name string
	path string
	pos  workspace.Pos
	dir  *workspace.Dir
}

// cursorLevel is a filesLevel as the cursor carries it.
type cursorLevel struct {
	N string `json:"n,omitempty"`
	P int64  `json:"p"`
	S int    `json:"s,omitempty"`
}

// encodeFilesCursor encodes the walk's path from the root, each directory
// with its position and the top with topPos, as base64url JSON: the cursor
// is opaque to the client and needs no JSON escaping, so its encoded length
// is its length plus the quotes.
func encodeFilesCursor(stack []filesLevel, topPos workspace.Pos) string {
	levels := make([]cursorLevel, len(stack))
	for i, l := range stack {
		levels[i] = cursorLevel{N: l.name, P: l.pos.Off, S: l.pos.Skip}
	}
	levels[len(levels)-1].P = topPos.Off
	levels[len(levels)-1].S = topPos.Skip
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(levels)
	return base64.RawURLEncoding.EncodeToString(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
}

// decodeFilesCursor checks a cursor: a root level first, then directory
// names that are single valid components, each with a position this
// platform accepts. The directories themselves are checked when the walk
// opens them, through the confined walk.
func decodeFilesCursor(s string) ([]filesLevel, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("malformed files cursor: %w", err)
	}
	var levels []cursorLevel
	if err := json.Unmarshal(b, &levels); err != nil {
		return nil, fmt.Errorf("malformed files cursor: %w", err)
	}
	if len(levels) == 0 || levels[0].N != "" {
		return nil, errors.New("malformed files cursor: no root")
	}
	out := make([]filesLevel, len(levels))
	path := "."
	for i, l := range levels {
		if !(workspace.Pos{Off: l.P, Skip: l.S}).Valid() {
			return nil, errors.New("malformed files cursor: bad position")
		}
		if i > 0 {
			if l.N == "" || l.N == "." || l.N == ".." || strings.Contains(l.N, "/") || !validFileName(l.N) {
				return nil, errors.New("malformed files cursor: bad directory name")
			}
			if path == "." {
				path = l.N
			} else {
				path += "/" + l.N
			}
		}
		out[i] = filesLevel{name: l.N, path: path, pos: workspace.Pos{Off: l.P, Skip: l.S}}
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
// most maxScan entries. examined counts every entry consumed and every entry
// read again to reopen a directory at its position.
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

// pop leaves the top directory; its parent's position is already past it.
func (w *filesWalk) pop() {
	top := &w.stack[len(w.stack)-1]
	if top.dir != nil {
		_ = top.dir.Close()
		top.dir = nil
	}
	w.stack = w.stack[:len(w.stack)-1]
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
// cursor, so each page makes progress; so does every entry a directory
// reopened at its position reads again (none on Linux, at most one buffer on
// macOS). No entry is read once the bound is reached, so a request reads at
// most maxScan entries. A file whose entry alone cannot fit in maxBody is
// left out. A file that fits a complete page but not one that continues is
// returned when the list ends with the page, and otherwise left for the
// next page, where it comes first. Only when it comes first and the list
// still goes on past it is it left out, because no page can carry it with a
// cursor; that page reports Truncated, so the list is never a complete
// listing that omits a match.
func listFiles(c *workspace.Confined, query string, resume []filesLevel, limit, maxScan, maxBody int) (FilesPage, error) {
	w := &filesWalk{c: c, maxScan: maxScan}
	for _, l := range resume {
		l.dir = nil
		w.stack = append(w.stack, l)
	}
	if len(w.stack) == 0 {
		w.stack = []filesLevel{{path: "."}}
	}
	defer w.closeAll()

	q := strings.ToLower(query)
	page := FilesPage{Entries: []FileEntry{}}
	const baseSize = len(`{"entries":[],"truncated":false}`)
	size := baseSize
	cursorCost := func(cur string) int { return len(`,"next_cursor":""`) + len(cur) }
	// start is where this request began; a page that would continue from
	// there again makes no progress.
	start := encodeFilesCursor(w.stack, w.stack[len(w.stack)-1].pos)
	// first is the position before the page's first entry: a request that
	// resumes there lists that entry first.
	var first string
	// safe is the longest prefix of the page that can continue: with the
	// cursor after its last entry, it fits maxBody. The entries past it fit
	// only a complete page; they stay while the walk settles whether the
	// list goes on.
	var safe struct {
		n      int
		cursor string
	}

	// finish ends the page. When the list goes on, the cursor is the current
	// position when it fits with the page; otherwise the page is cut to its
	// safe prefix and continues from there. With no safe prefix, the entries
	// kept fit no page that continues. They are not consumed for that: an
	// empty page continues from before the first of them, so the next page
	// lists it first and may end the list with it in a complete page. Only
	// when this request already began there, so the next would end here
	// again, or when that cursor does not fit, is the entry skipped: an empty
	// page continues past it and reports Truncated, so the list is never a
	// complete listing that omits a match.
	finish := func(more bool) (FilesPage, error) {
		if !more {
			return page, nil
		}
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
			if first != start && baseSize+cursorCost(first) <= maxBody {
				page.Entries = page.Entries[:0]
				page.NextCursor = &first
				return page, nil
			}
			if baseSize+cursorCost(cur) <= maxBody {
				page.Entries = page.Entries[:0]
				page.NextCursor = &cur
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
			return finish(false)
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
			w.consume(ent)
			if err == nil {
				w.push(ent.Name, child)
			}
			continue
		}
		if !strings.Contains(strings.ToLower(rel), q) {
			w.consume(ent)
			continue
		}
		if len(page.Entries) == limit {
			// A further match: the page is full and the list goes on from it.
			return finish(true)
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
				return finish(true)
			}
			// It cannot fit in any page.
			w.consume(ent)
			continue
		}
		// The entry fits. Whether the page can also carry the cursor after
		// it decides only where a continuing page is cut (finish).
		if len(page.Entries) == 0 {
			first = encodeFilesCursor(w.stack, w.stack[len(w.stack)-1].pos)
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
