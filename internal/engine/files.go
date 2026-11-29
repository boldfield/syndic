package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/boldfield/syndic/internal/wire"
	"github.com/boldfield/syndic/internal/workspace"
)

// File list limits are design constants (v6 section 3, File list).
const (
	MaxFilesLimit      = 200
	MaxFilesExamined   = 20000
	filesFrameOverhead = 1024 // room for the envelope around the reply
)

// FileEntry is one selectable file: a workspace-relative path and its size.
type FileEntry struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// FilesRequest is files{workspace, query, cursor?, limit?}.
type FilesRequest struct {
	Workspace string
	Query     string
	Cursor    string
	Limit     int // 0 means MaxFilesLimit
}

// FilesReply is {entries, next_cursor?, truncated}. A next_cursor continues the
// listing; Truncated says the scan bound stopped the walk, so the list is
// partial.
type FilesReply struct {
	Entries    []FileEntry `json:"entries"`
	NextCursor *string     `json:"next_cursor,omitempty"`
	Truncated  bool        `json:"truncated"`
}

// EnumerateFiles lists the workspace's regular files whose path contains the
// query, case-insensitively. The workspace is the explicit absolute path of the
// request and is opened with the roster's protected patterns; nothing outside
// it is reached. It reads no file content and records no observation.
func (e *Engine) EnumerateFiles(req FilesRequest) (FilesReply, *wire.Error, error) {
	if req.Workspace == "" || !filepath.IsAbs(req.Workspace) {
		r := refusal(wire.ErrorCodeBadRequest)
		r.Detail = strPtr("workspace must be an absolute path")
		return FilesReply{}, r, nil
	}
	if req.Limit < 0 || req.Limit > MaxFilesLimit {
		r := refusal(wire.ErrorCodeBadRequest)
		r.Detail = strPtr(fmt.Sprintf("limit must be at most %d", MaxFilesLimit))
		return FilesReply{}, r, nil
	}
	var patterns []string
	if e.roster != nil && e.roster.Tools != nil {
		patterns = e.roster.Tools.ProtectedPaths
	}
	c, err := workspace.OpenConfined(req.Workspace, patterns)
	if err != nil {
		r := refusal(wire.ErrorCodeBadRequest)
		r.Detail = strPtr("workspace cannot be opened")
		return FilesReply{}, r, nil
	}
	defer func() { _ = c.Close() }()
	reply, err := listFiles(c, req, MaxFilesExamined, wire.MaxFrameBytes-filesFrameOverhead)
	if err != nil {
		return FilesReply{}, nil, err
	}
	return reply, nil, nil
}

type filesWalk struct {
	c       *workspace.Confined
	query   string // lower-cased
	limit   int
	maxScan int
	maxSize int // encoded size the reply may reach

	cursor   []string // components of the resume point
	examined int
	size     int
	last     string // last completed path
	lastRet  string // last returned path
	entries  []FileEntry
	more     bool // a further match exists past the page
	scanStop bool // the scan bound stopped the walk
	frameCut bool
}

// listFiles walks depth-first, each directory in byte order of names, so the
// order of paths is the order of the walk. The cursor is the last path the walk
// completed; a page resumes strictly after it.
func listFiles(c *workspace.Confined, req FilesRequest, maxScan, maxSize int) (FilesReply, error) {
	w := &filesWalk{
		c:       c,
		query:   strings.ToLower(req.Query),
		limit:   req.Limit,
		maxScan: maxScan,
		maxSize: maxSize,
		last:    req.Cursor,
	}
	if w.limit == 0 {
		w.limit = MaxFilesLimit
	}
	if req.Cursor != "" {
		w.cursor = strings.Split(req.Cursor, "/")
	}
	w.size = len(`{"entries":[],"truncated":false,"next_cursor":""}`)
	if err := w.dir(".", 0); err != nil && !errors.Is(err, errFilesStop) {
		return FilesReply{}, err
	}
	reply := FilesReply{Entries: w.entries, Truncated: w.scanStop}
	if reply.Entries == nil {
		reply.Entries = []FileEntry{}
	}
	switch {
	case w.more || w.frameCut:
		reply.NextCursor = strPtr(w.lastRet)
	case w.scanStop && w.last != "":
		reply.NextCursor = strPtr(w.last)
	}
	return reply, nil
}

var errFilesStop = errors.New("files walk stopped")

func validFileName(name string) bool {
	if name == "" || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// dir lists the directory at rel (its depth is the number of components of rel).
func (w *filesWalk) dir(rel string, depth int) error {
	d, err := w.c.OpenDir(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, workspace.ErrProtected) ||
			errors.Is(err, workspace.ErrSymlink) || errors.Is(err, workspace.ErrSymlinkOnPath) ||
			errors.Is(err, unix.ENOTDIR) {
			return nil // gone, protected or swapped for a link since it was listed
		}
		if rel == "." {
			return err
		}
		return nil // unreadable subdirectory: not selectable
	}
	defer func() { _ = d.Close() }()
	// The walk order needs the directory's names sorted, so one directory is
	// read whole; the examined bound counts the entries consumed from it.
	names, err := d.Readdirnames(-1)
	if err != nil {
		return nil
	}
	sort.Strings(names)

	resume := ""
	hasResume := depth < len(w.cursor)
	if hasResume {
		resume = w.cursor[depth]
	}
	for _, name := range names {
		descendOnly := false
		if hasResume {
			if name < resume {
				continue
			}
			if name == resume {
				if depth == len(w.cursor)-1 {
					continue // the cursor itself is done
				}
				descendOnly = true
			}
		}
		// Every entry the walk consumes counts toward the bound, whatever
		// becomes of it.
		if w.examined >= w.maxScan {
			w.scanStop = true
			return errFilesStop
		}
		w.examined++
		if !validFileName(name) {
			continue
		}
		child := name
		if rel != "." {
			child = rel + "/" + name
		}
		if descendOnly {
			if err := w.dir(child, depth+1); err != nil {
				return err
			}
			continue
		}
		if w.c.IsProtected(child) {
			w.last = child
			continue
		}
		var st unix.Stat_t
		if err := unix.Fstatat(int(d.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			continue // removed while listing
		}
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFDIR:
			if err := w.dir(child, depth+1); err != nil {
				return err
			}
		case unix.S_IFREG:
			if strings.Contains(strings.ToLower(child), w.query) {
				if err := w.add(child, st.Size); err != nil {
					return err
				}
			}
		}
		w.last = child
	}
	return nil
}

// add returns the entry to the page, or stops the walk when the page is full:
// at the limit, or when the encoded reply would pass the frame cap.
func (w *filesWalk) add(path string, size int64) error {
	if len(w.entries) >= w.limit {
		w.more = true
		return errFilesStop
	}
	enc, err := json.Marshal(FileEntry{Path: path, Size: size})
	if err != nil {
		return err
	}
	cur, err := json.Marshal(path)
	if err != nil {
		return err
	}
	// The entry, its separator and the encoded cursor it might force.
	cost := len(enc) + 1 + len(cur)
	if w.size+cost > w.maxSize {
		if len(w.entries) == 0 {
			return nil // a path too deep for any frame is not selectable
		}
		w.frameCut = true
		return errFilesStop
	}
	w.size += len(enc) + 1
	w.entries = append(w.entries, FileEntry{Path: path, Size: size})
	w.lastRet = path
	return nil
}
