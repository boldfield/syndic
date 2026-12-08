package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrIndexLocked is returned when another process holds git's lock on the index, as git's own
// "Unable to create '.../index.lock': File exists" is. Nothing is retried (v14 section 8).
var ErrIndexLocked = errors.New("git: the index is locked by another process")

// ErrIndexLockReleased is returned for a call on a lock that has been released.
var ErrIndexLockReleased = errors.New("git: the index lock has been released")

// IndexEntry is one entry the engine puts in the index: a committed path set to its blob.
type IndexEntry struct {
	// Path is relative to the top of the work tree, slash-separated.
	Path string
	// Mode is ModeRegular or ModeExecutable.
	Mode string
	// Blob is the object id of the committed blob.
	Blob string
}

// IndexLock is git's lock on this work tree's index (v14 section 5, "How the commit is made", steps
// 6 and 9), taken as git takes it: the file "index.lock" beside the index, created exclusively. It
// is held across calls until it is released in exactly one of two ways: WriteIndex puts a new index
// in place, Release leaves the index as it was. It reads no ref and no HEAD. It is safe for use by
// several goroutines.
type IndexLock struct {
	r        *Runner
	repo     *Repository
	index    string
	lockPath string

	mu   sync.Mutex
	file *os.File // nil once released
}

// LockIndex takes the lock on repo's index. A lock another process holds is ErrIndexLocked.
func (r *Runner) LockIndex(repo *Repository) (*IndexLock, error) {
	if repo == nil || !filepath.IsAbs(repo.GitDir) {
		return nil, fmt.Errorf("%w: the repository has no absolute git directory", ErrArgument)
	}
	index := filepath.Join(repo.GitDir, "index")
	lockPath := index + ".lock"
	f, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("%w: unable to create '%s': File exists", ErrIndexLocked, lockPath)
		}
		return nil, err
	}
	return &IndexLock{r: r, repo: repo, index: index, lockPath: lockPath, file: f}, nil
}

// Path is the lock file's path.
func (l *IndexLock) Path() string { return l.lockPath }

// Release lets the lock go with the index unchanged. It may be called at any point before the
// write, whether or not anything was prepared, and again after the lock is released, which does
// nothing.
func (l *IndexLock) Release() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.releaseLocked()
}

func (l *IndexLock) releaseLocked() error {
	if l.file == nil {
		return nil
	}
	_ = l.file.Close()
	l.file = nil
	if err := os.Remove(l.lockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// StagedPaths reports, under the lock, which of paths the operator has staged: a path whose index
// entry differs from the parent commit's (no entry where the parent has one, an entry where it has
// none, another mode or blob, or an unmerged entry), or for which the index holds an entry at one
// of its leading components or beneath it (v14 section 5, `path_staged`). Paths are relative to
// the top of the work tree. The result is sorted. The parent is an object id; no ref is read.
func (l *IndexLock) StagedPaths(ctx context.Context, parent string, paths []string, timeout time.Duration) ([]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil, ErrIndexLockReleased
	}
	if !objectIDPattern.MatchString(parent) {
		return nil, fmt.Errorf("%w: %q is not a resolved commit id", ErrArgument, parent)
	}
	for _, p := range paths {
		if err := checkCommitPath(p); err != nil {
			return nil, err
		}
	}
	paths = slices.Clone(paths)
	sort.Strings(paths)
	paths = slices.Compact(paths)
	if len(paths) == 0 {
		return nil, nil
	}
	parentEntries := map[string]objectEntry{}
	for rest := paths; len(rest) > 0; {
		n := min(len(rest), maxTreeOperands)
		got, err := l.r.treeEntries(ctx, parent, rest[:n], timeout)
		if err != nil {
			return nil, err
		}
		for k, v := range got {
			parentEntries[k] = v
		}
		rest = rest[n:]
	}
	indexEntries, err := l.readEntries(ctx, paths, timeout)
	if err != nil {
		return nil, err
	}
	var staged []string
	for _, p := range paths {
		if l.stagedAt(p, parentEntries, indexEntries) {
			staged = append(staged, p)
		}
	}
	return staged, nil
}

// indexRecord is one line of ls-files --stage.
type indexRecord struct {
	mode, id string
	stage    string
}

// readEntries lists the index entries at each path, at each of its leading components and beneath
// it. A path is given relative to the directory git runs in, which may be below the top.
func (l *IndexLock) readEntries(ctx context.Context, paths []string, timeout time.Duration) (map[string][]indexRecord, error) {
	seen := map[string]bool{}
	var operands []string
	add := func(top string) {
		if seen[top] {
			return
		}
		seen[top] = true
		operands = append(operands, l.fromWorkspace(top))
	}
	for _, p := range paths {
		add(p)
		for i := 0; i < len(p); i++ {
			if p[i] == '/' {
				add(p[:i])
			}
		}
	}
	out := map[string][]indexRecord{}
	// Operands overlap (a leading component lists what lies beneath it), so a record can come back in
	// more than one batch; only a record's first appearance counts, and records of different stages
	// differ and stay.
	listed := map[string]bool{}
	for rest := operands; len(rest) > 0; {
		n := min(len(rest), maxTreeOperands)
		stdout, ok, stderr, err := l.r.out(ctx, Command{Name: "ls-files", Flags: []string{"--stage", "--full-name", "-z"}, Operands: rest[:n]}, timeout)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("git: reading the index failed: %s", strings.TrimSpace(stderr))
		}
		for _, rec := range strings.Split(stdout, "\x00") {
			if rec == "" {
				continue
			}
			if listed[rec] {
				continue
			}
			listed[rec] = true
			meta, path, found := strings.Cut(rec, "\t")
			fields := strings.Fields(meta)
			if !found || len(fields) != 3 {
				return nil, fmt.Errorf("git: unexpected ls-files output %q", rec)
			}
			out[path] = append(out[path], indexRecord{mode: fields[0], id: fields[1], stage: fields[2]})
		}
		rest = rest[n:]
	}
	return out, nil
}

// fromWorkspace turns a path relative to the top into one relative to the directory git runs in.
func (l *IndexLock) fromWorkspace(top string) string {
	if l.repo.Prefix == "" {
		return top
	}
	depth := strings.Count(l.repo.Prefix, "/") + 1
	return strings.Repeat("../", depth) + top
}

// stagedAt applies the rule of path_staged to one path.
func (l *IndexLock) stagedAt(p string, parent map[string]objectEntry, index map[string][]indexRecord) bool {
	for i := 0; i < len(p); i++ {
		if p[i] == '/' {
			if len(index[p[:i]]) > 0 {
				return true
			}
		}
	}
	for path := range index {
		if strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	have, held := parent[p]
	recs := index[p]
	switch {
	case len(recs) == 0:
		return held
	case len(recs) > 1 || recs[0].stage != "0":
		return true
	case !held:
		return true
	}
	return recs[0].mode != have.mode || recs[0].id != have.id
}

// WriteIndex writes, under the lock, the index with the entry of each committed path set to its
// blob and every other entry as it was, and releases the lock by putting that index in place. No
// hook runs. If it fails before the index is in place the lock is still held and the index is as it
// was; the caller releases it.
func (l *IndexLock) WriteIndex(ctx context.Context, entries []IndexEntry, timeout time.Duration) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return ErrIndexLockReleased
	}
	if len(entries) == 0 {
		return l.releaseLocked()
	}
	var info bytes.Buffer
	for _, e := range entries {
		if err := checkCommitPath(e.Path); err != nil {
			return err
		}
		if e.Mode != ModeRegular && e.Mode != ModeExecutable {
			return fmt.Errorf("%w: mode %q is not a regular file's", ErrArgument, e.Mode)
		}
		if !objectIDPattern.MatchString(e.Blob) {
			return fmt.Errorf("%w: blob %q is not an object id", ErrArgument, e.Blob)
		}
		fmt.Fprintf(&info, "%s %s\t%s\x00", e.Mode, e.Blob, e.Path)
	}
	l.r.mu.Lock()
	captured := l.r.captured != nil
	l.r.mu.Unlock()
	if !captured {
		return ErrNotCaptured
	}
	tmp, err := os.CreateTemp(l.repo.GitDir, "index-prepared-")
	if err != nil {
		return err
	}
	prepared := tmp.Name()
	defer func() { _ = os.Remove(prepared) }()
	copied, err := copyIndex(l.index, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if copied {
		// Git trusts an entry's cached stat data only when it is older than the index file, and
		// smudges it when it is not. The copy keeps the original's time so that update-index judges
		// the entries as git would have judged them on the index itself.
		fi, err := os.Stat(l.index)
		if err != nil {
			return err
		}
		if err := os.Chtimes(prepared, fi.ModTime(), fi.ModTime()); err != nil {
			return err
		}
	}
	if !copied {
		// No index yet: git makes one where there is no file, and an empty file is not an index.
		if err := os.Remove(prepared); err != nil {
			return err
		}
	}
	if info.Len() > 0 {
		env := map[string]string{"GIT_INDEX_FILE": prepared}
		for k, v := range readEnvironment {
			env[k] = v
		}
		o, err := l.r.start(ctx, Command{Name: "update-index", Flags: []string{"-z", "--index-info"}, Stdin: info.Bytes()}, timeout, env)
		if err != nil {
			return err
		}
		if o.TimedOut {
			return errors.New("git: update-index timed out")
		}
		if o.ExitCode != 0 {
			return fmt.Errorf("git: update-index failed: exit %d: %s", o.ExitCode, strings.TrimSpace(string(o.Stderr)))
		}
	}
	// Put the prepared index over the lock file, which stays ours until the last rename, and then
	// the lock file over the index: git's own commit of a lock file.
	if err := os.Rename(prepared, l.lockPath); err != nil {
		return err
	}
	if err := os.Rename(l.lockPath, l.index); err != nil {
		return err
	}
	_ = l.file.Close()
	l.file = nil
	return nil
}

// copyIndex copies the index file into w and reports whether there was one.
func copyIndex(index string, w io.Writer) (bool, error) {
	f, err := os.Open(index)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer func() { _ = f.Close() }()
	_, err = io.Copy(w, f)
	return err == nil, err
}
