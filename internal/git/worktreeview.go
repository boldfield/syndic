package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
)

// CodeViewTooLarge is the tool error of v14 section 3, "Bounds": a work-tree comparison that
// would pass git.max_view_entries or git.max_view_bytes stops with it and returns no partial
// result.
const CodeViewTooLarge Code = "view_too_large"

// comparePiece is the most bytes of one file read and compared at a time.
const comparePiece = 32 << 10

// missingSize is what ls-tree --long prints in the size column of a blob it cannot read.
const missingSize = "BAD"

// ViewKind is what a path is in the caller's view.
type ViewKind int

const (
	// ViewAbsent is an observed absence.
	ViewAbsent ViewKind = iota
	// ViewFile is a file whose content the view holds.
	ViewFile
	// ViewDir is a directory.
	ViewDir
)

// ViewEntry is one entry of a directory of the view.
type ViewEntry struct {
	Name string
	Kind ViewKind
}

// WorkTreeView is the caller's view of the work tree, which is what read_file returns for that
// caller: the snapshot record with the staging overlay laid over it (v14 section 3, "git_diff").
// Paths are slash-separated and relative to the workspace root; "" is the root itself. A link or
// a special file is treated as v7 section 5 treats it when a scratch directory is built: the
// implementation reports what it makes of one and nothing else. Every method may observe the
// path through the mechanism of v5 section 6 and so may fail; a failure stops the call.
type WorkTreeView interface {
	// Stat reports the kind of the path and, for a file, its size in bytes, before any of its
	// content is read. Only an observed absence is ViewAbsent.
	Stat(ctx context.Context, path string) (kind ViewKind, size int64, err error)
	// Open returns the content of a file, to be read in pieces.
	Open(ctx context.Context, path string) (io.ReadCloser, error)
	// List returns the entries of a directory.
	List(ctx context.Context, dir string) ([]ViewEntry, error)
	// StagedPaths are the paths the staging overlay holds.
	StagedPaths() []string
	// KnownPaths are the paths for which the snapshot record holds a content or an absence.
	KnownPaths() []string
}

// ViewChangeKind says how a path differs between the commit and the view.
type ViewChangeKind string

const (
	// ViewChanged is a path both have, with different content.
	ViewChanged ViewChangeKind = "changed"
	// ViewDeleted is a path the commit has and the view lacks.
	ViewDeleted ViewChangeKind = "deleted"
	// ViewAdded is a path the view has and the commit lacks.
	ViewAdded ViewChangeKind = "added"
)

// ViewChange is one path that differs.
type ViewChange struct {
	Path string
	Kind ViewChangeKind
	// Ignored is set on an added path of the required set that the walk did not reach, because
	// git's ignore rules exclude it or a directory above it. git_diff reports it as it must;
	// git_status does not list it.
	Ignored bool
}

// IgnoreRecord is one file of ignore rules that a call read, for the result to say where the
// rules came from.
type IgnoreRecord struct {
	// Dir is the directory the rules apply to, relative to the repository's top.
	Dir    string
	Origin string
	Bytes  int
}

// ViewDiffOptions are the arguments of a work-tree comparison.
type ViewDiffOptions struct {
	// From is the resolved id of the commit compared from.
	From string
	// Path limits the comparison to a literal path under the workspace root, normalized as by
	// NormalizePath; empty is the whole workspace root.
	Path string
	// Protected reports whether a path, relative to the workspace root, matches a protected
	// pattern; nil protects none. Such a path is in neither the required nor the discovered set.
	Protected func(path string) bool
	// Outer are the ignore sources that do not come from the view, in precedence order: the
	// .gitignore files above the workspace root (ReadAboveIgnores), the repository's exclude
	// file, then the configured excludes file. Sources not yet Counted are counted against the
	// byte bound before they are used.
	Outer []IgnoreSource
	// MaxEntries and MaxBytes are git.max_view_entries and git.max_view_bytes.
	MaxEntries, MaxBytes int64
}

// ViewDiffResult is the paths that differ between a commit and the view.
type ViewDiffResult struct {
	// Changes are sorted by path.
	Changes []ViewChange
	// Entries and Bytes are what the call counted against the two bounds.
	Entries, Bytes int64
	// IgnoreSources are the files of ignore rules the call used, those of the view and those in
	// Outer.
	IgnoreSources []IgnoreRecord
}

// viewBounds counts one call's entries and bytes.
type viewBounds struct {
	maxEntries, maxBytes int64
	entries, bytes       int64
	seen                 map[string]struct{}
}

func tooLarge(what string, limit int64) error {
	return &refusal{code: CodeViewTooLarge, msg: fmt.Sprintf("the view passes %s of %d", what, limit)}
}

// entry counts a path once.
func (b *viewBounds) entry(path string) error {
	if _, ok := b.seen[path]; ok {
		return nil
	}
	if b.entries >= b.maxEntries {
		return tooLarge("git.max_view_entries", b.maxEntries)
	}
	b.seen[path] = struct{}{}
	b.entries++
	return nil
}

// add counts n bytes of content or of ignore rules.
func (b *viewBounds) add(n int64) error {
	if n < 0 || n > b.maxBytes-b.bytes {
		return tooLarge("git.max_view_bytes", b.maxBytes)
	}
	b.bytes += n
	return nil
}

// treeFile is a file of the commit's tree.
type treeFile struct {
	id   string
	size int64
}

// viewDiff is the state of one comparison.
type viewDiff struct {
	r       *Runner
	view    WorkTreeView
	opts    ViewDiffOptions
	prefix  string
	timeout time.Duration
	bounds  viewBounds
	root    string // opts.Path as a view path, "" for the workspace root
	tree    map[string]treeFile
	// required is every path of the required set.
	required map[string]struct{}
	changes  []ViewChange
	records  []IgnoreRecord
	// reached is the required files the walk found that the ignore rules do not exclude.
	reached map[string]struct{}
}

// DiffView compares commit opts.From with the caller's view of the work tree (v14 section 3,
// "git_diff" without "to"). It reports every path whose view content differs from the commit's by
// raw bytes, every path the commit has and the view lacks, and every path the view has and the
// commit lacks. Required paths are compared whether or not git would ignore them; the walk that
// finds the others does not enter or read an ignored path. A bound passed is view_too_large with
// no partial result; ctx is honoured between entries and between pieces.
func (r *Runner) DiffView(ctx context.Context, repo *Repository, view WorkTreeView, opts ViewDiffOptions, timeout time.Duration) (ViewDiffResult, error) {
	if !objectIDPattern.MatchString(opts.From) {
		return ViewDiffResult{}, fmt.Errorf("%w: %q is not a resolved commit id", ErrArgument, opts.From)
	}
	if opts.MaxEntries <= 0 || opts.MaxBytes <= 0 {
		return ViewDiffResult{}, fmt.Errorf("%w: the view bounds must be positive", ErrArgument)
	}
	if _, ok := r.starter.(StreamStarter); !ok {
		// The commit's side is streamed in pieces (sameContent). A starter that returns its output
		// whole would hold a blob whole and could not be stopped while it was produced, so the call
		// is refused before anything is read, not at the first file that is compared.
		return ViewDiffResult{}, ErrNotStreaming
	}
	d := &viewDiff{
		r: r, view: view, opts: opts, prefix: repo.Prefix, timeout: timeout,
		bounds:   viewBounds{maxEntries: opts.MaxEntries, maxBytes: opts.MaxBytes, seen: map[string]struct{}{}},
		tree:     map[string]treeFile{},
		required: map[string]struct{}{},
		reached:  map[string]struct{}{},
	}
	path := "."
	if opts.Path != "" {
		var err error
		if path, err = NormalizePath(opts.Path); err != nil {
			return ViewDiffResult{}, err
		}
	}
	if path != "." {
		d.root = path
		if d.excluded(path) {
			return ViewDiffResult{}, nil
		}
	}
	if err := d.collectRequired(ctx); err != nil {
		return ViewDiffResult{}, err
	}
	if err := d.compareRequired(ctx); err != nil {
		return ViewDiffResult{}, err
	}
	if err := d.discover(ctx); err != nil {
		return ViewDiffResult{}, err
	}
	for i, c := range d.changes {
		if _, req := d.required[c.Path]; req && c.Kind == ViewAdded {
			if _, ok := d.reached[c.Path]; !ok {
				d.changes[i].Ignored = true
			}
		}
	}
	sort.Slice(d.changes, func(i, j int) bool { return d.changes[i].Path < d.changes[j].Path })
	return ViewDiffResult{Changes: d.changes, Entries: d.bounds.entries, Bytes: d.bounds.bytes, IgnoreSources: d.records}, nil
}

// excluded reports whether a path is in neither set: .git/ or a protected path.
func (d *viewDiff) excluded(path string) bool {
	for _, c := range strings.Split(path, "/") {
		if c == ".git" {
			return true
		}
	}
	return d.opts.Protected != nil && d.opts.Protected(path)
}

// inScope reports whether a path is the compared path or below it.
func (d *viewDiff) inScope(path string) bool {
	return d.root == "" || path == d.root || strings.HasPrefix(path, d.root+"/")
}

func (d *viewDiff) topPath(path string) string {
	switch {
	case d.prefix == "":
		return path
	case path == "":
		return d.prefix
	}
	return d.prefix + "/" + path
}

// require adds a path to the required set, counting it once.
func (d *viewDiff) require(path string) error {
	if !d.inScope(path) || d.excluded(path) {
		return nil
	}
	if _, ok := d.required[path]; ok {
		return nil
	}
	if err := d.bounds.entry(path); err != nil {
		return err
	}
	d.required[path] = struct{}{}
	return nil
}

// collectRequired gathers the commit's tree, the index, the record and the overlay.
func (d *viewDiff) collectRequired(ctx context.Context) error {
	if err := d.readTree(ctx); err != nil {
		return err
	}
	if err := d.readIndex(ctx); err != nil {
		return err
	}
	for _, list := range [][]string{d.view.KnownPaths(), d.view.StagedPaths()} {
		for _, p := range list {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := d.require(strings.Trim(p, "/")); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *viewDiff) readTree(ctx context.Context) error {
	c := Command{Name: "ls-tree", Flags: []string{"--full-tree", "-z", "-r", "--long"}, Revisions: []string{d.opts.From}}
	if op := d.topPath(d.root); op != "" {
		c.Operands = []string{op}
	}
	stdout, ok, stderr, err := d.r.out(ctx, c, d.timeout)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("git: reading the tree of %s failed: %s", d.opts.From, strings.TrimSpace(stderr))
	}
	for _, rec := range strings.Split(stdout, "\x00") {
		if rec == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		meta, top, found := strings.Cut(rec, "\t")
		fields := strings.Fields(meta)
		if !found || len(fields) != 4 {
			return fmt.Errorf("git: unexpected ls-tree output %q", rec)
		}
		if fields[1] != "blob" {
			continue // a submodule is not content of this repository
		}
		path, ok := d.relative(top)
		if !ok || d.excluded(path) || !d.inScope(path) {
			continue
		}
		if fields[3] == missingSize {
			// The size column of a blob the repository does not hold, which in a partial clone with
			// lazy fetching off is not fetched (v14 section 8, "Reads are inert"); git exits zero.
			return &refusal{code: CodeObjectUnavailable, msg: fmt.Sprintf("the tree of %s names blob %s, which this repository does not hold, and it is not fetched", d.opts.From, fields[2])}
		}
		size, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil {
			return fmt.Errorf("git: unexpected ls-tree output %q", rec)
		}
		if err := d.require(path); err != nil {
			return err
		}
		d.tree[path] = treeFile{id: fields[2], size: size}
	}
	return nil
}

// relative turns a path relative to the repository's top into one relative to the workspace
// root; ok is false for a path outside it.
func (d *viewDiff) relative(top string) (string, bool) {
	if d.prefix == "" {
		return top, true
	}
	return strings.CutPrefix(top, d.prefix+"/")
}

// indexOperand is the path the index is listed for, relative to the workspace root where git runs.
func indexOperand(root string) string {
	if root == "" {
		return "."
	}
	return root
}

func (d *viewDiff) readIndex(ctx context.Context) error {
	c := Command{Name: "ls-files", Flags: []string{"--stage", "--full-name", "-z"}, Operands: []string{indexOperand(d.root)}}
	stdout, ok, stderr, err := d.r.out(ctx, c, d.timeout)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("git: reading the index failed: %s", strings.TrimSpace(stderr))
	}
	for _, rec := range strings.Split(stdout, "\x00") {
		if rec == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		meta, top, found := strings.Cut(rec, "\t")
		fields := strings.Fields(meta)
		if !found || len(fields) != 3 {
			return fmt.Errorf("git: unexpected ls-files output %q", rec)
		}
		if fields[0] == "160000" {
			continue
		}
		if path, ok := d.relative(top); ok {
			if err := d.require(path); err != nil {
				return err
			}
		}
	}
	return nil
}

// compareRequired compares each required path, in order, with the view.
func (d *viewDiff) compareRequired(ctx context.Context) error {
	paths := make([]string, 0, len(d.required))
	for p := range d.required {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := d.compare(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// compare settles one required path.
func (d *viewDiff) compare(ctx context.Context, path string) error {
	kind, size, err := d.view.Stat(ctx, path)
	if err != nil {
		return err
	}
	commitFile, inCommit := d.tree[path]
	if kind != ViewFile {
		// Only an observed absence, or a directory in the place of a file, is not a file here.
		if inCommit {
			d.changes = append(d.changes, ViewChange{Path: path, Kind: ViewDeleted})
		}
		return nil
	}
	if err := d.bounds.add(size); err != nil {
		return err
	}
	if inCommit {
		if err := d.bounds.add(commitFile.size); err != nil {
			return err
		}
	}
	rc, err := d.view.Open(ctx, path)
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	if !inCommit {
		if err := drain(ctx, rc, size); err != nil {
			return err
		}
		d.changes = append(d.changes, ViewChange{Path: path, Kind: ViewAdded})
		return nil
	}
	same := size == commitFile.size
	if same {
		if same, err = d.sameContent(ctx, rc, commitFile); err != nil {
			return err
		}
	} else if err := drain(ctx, rc, size); err != nil {
		return err
	}
	if !same {
		d.changes = append(d.changes, ViewChange{Path: path, Kind: ViewChanged})
	}
	return nil
}

// drain reads the content of a file of the view, which is size bytes, in pieces.
func drain(ctx context.Context, rc io.Reader, size int64) error {
	buf := make([]byte, comparePiece)
	for size > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := rc.Read(buf[:min(int64(len(buf)), size)])
		size -= int64(n)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// errDiffers ends the commit's output at the first piece that is not the view's.
var errDiffers = errors.New("git: the content differs")

// pieceComparer is the writer the commit's blob is streamed to. Each piece it is given is
// compared with the next bytes of the view's file, and ctx is honoured between pieces.
type pieceComparer struct {
	ctx  context.Context
	view io.Reader
	buf  []byte
	// err is why the comparer stopped the stream; git, killed by the closed pipe, may report
	// its own failure in its place.
	err error
}

// fill reads exactly len(b) bytes of the view's file, honouring ctx between reads; a file that
// ends first is errDiffers.
func (c *pieceComparer) fill(b []byte) error {
	for len(b) > 0 {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		n, err := c.view.Read(b)
		b = b[n:]
		if err == io.EOF && len(b) > 0 {
			return errDiffers
		}
		if err != nil && err != io.EOF {
			return err
		}
	}
	return nil
}

func (c *pieceComparer) Write(p []byte) (done int, err error) {
	defer func() {
		if err != nil {
			c.err = err
		}
	}()
	for len(p) > 0 {
		if err := c.ctx.Err(); err != nil {
			return done, err
		}
		n := min(len(p), len(c.buf))
		if err := c.fill(c.buf[:n]); err != nil {
			return done, err
		}
		if !bytes.Equal(c.buf[:n], p[:n]) {
			return done, errDiffers
		}
		p = p[n:]
		done += n
	}
	return done, nil
}

// sameContent compares the view's bytes of a file with the commit's, which are of the same size,
// a piece at a time on both sides: the commit's blob is streamed from git, not held.
func (d *viewDiff) sameContent(ctx context.Context, rc io.Reader, f treeFile) (bool, error) {
	if f.size == 0 {
		return true, nil
	}
	cmp := &pieceComparer{ctx: ctx, view: rc, buf: make([]byte, comparePiece)}
	o, err := d.r.readStream(ctx, Command{Name: "cat-file", Flags: []string{"-p"}, Revisions: []string{f.id}}, d.timeout, cmp)
	if cmp.err != nil {
		err = cmp.err
	}
	switch {
	case errors.Is(err, errDiffers):
		return false, nil
	case err != nil:
		return false, err
	case o.TimedOut:
		return false, fmt.Errorf("git: cat-file timed out")
	case o.ExitCode != 0:
		return false, fmt.Errorf("git: reading %s failed: %s", f.id, strings.TrimSpace(string(o.Stderr)))
	}
	// The view's file must end where the commit's does.
	var one [1]byte
	if n, _ := rc.Read(one[:]); n > 0 {
		return false, nil
	}
	return true, nil
}

// readViewFile reads a file of ignore rules from the view in pieces. Its size is counted before
// it is read.
func (d *viewDiff) readViewFile(ctx context.Context, path string, size int64) ([]byte, error) {
	if err := d.bounds.add(size); err != nil {
		return nil, err
	}
	rc, err := d.view.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	var data []byte
	buf := make([]byte, comparePiece)
	for int64(len(data)) < size {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, rerr := rc.Read(buf[:min(int64(len(buf)), size-int64(len(data)))])
		data = append(data, buf[:n]...)
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, rerr
		}
	}
	return data, nil
}

// walk is the discovery of paths that are neither required nor ignored.
type walk struct {
	*viewDiff
	// view .gitignore files, deepest first, of the directory being walked and those above it.
	chain []IgnoreSource
}

func join(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// ignores evaluates the rules of the chain and then those of the other sources.
func (w *walk) ignores(ctx context.Context) (*Ignores, error) {
	sources := append(append([]IgnoreSource(nil), w.chain...), w.opts.Outer...)
	for i := range sources {
		sources[i].Counted = true
	}
	return NewIgnores(ctx, sources, nil)
}

// ignored reports whether the rules of the chain and the other sources ignore a path of the view.
func (w *walk) ignored(ctx context.Context, path string, isDir bool) (bool, error) {
	ig, err := w.ignores(ctx)
	if err != nil {
		return false, err
	}
	return ig.Ignored(ctx, w.topPath(path), isDir)
}

// loadIgnoreFile adds the .gitignore of dir to the chain.
func (w *walk) loadIgnoreFile(ctx context.Context, dir string, size int64) error {
	p := join(dir, ".gitignore")
	data, err := w.readViewFile(ctx, p, size)
	if err != nil {
		return err
	}
	top := w.topPath(dir)
	w.chain = append([]IgnoreSource{{Dir: top, Data: data, Origin: OriginView, Counted: true}}, w.chain...)
	w.records = append(w.records, IgnoreRecord{Dir: top, Origin: OriginView, Bytes: len(data)})
	return nil
}

func (d *viewDiff) discover(ctx context.Context) error {
	for _, s := range d.opts.Outer {
		if !s.Counted {
			if err := d.bounds.add(int64(len(s.Data))); err != nil {
				return err
			}
		}
		d.records = append(d.records, IgnoreRecord{Dir: s.Dir, Origin: s.Origin, Bytes: len(s.Data)})
	}
	w := &walk{viewDiff: d}
	// The .gitignore files of the directories from the workspace root down to the parent of the
	// path govern it, though none of those directories is listed. Each directory is judged by the
	// rules above it before anything in it is looked at: an ignored directory is neither entered
	// nor read, and nothing under it is discovered.
	if d.root != "" {
		comps := strings.Split(d.root, "/")
		for i := 0; i < len(comps); i++ {
			dir := strings.Join(comps[:i], "/")
			if dir != "" {
				if ignored, err := w.ignored(ctx, dir, true); err != nil || ignored {
					return err
				}
			}
			k, sz, err := d.view.Stat(ctx, join(dir, ".gitignore"))
			if err != nil {
				return err
			}
			if k == ViewFile {
				if err := w.loadIgnoreFile(ctx, dir, sz); err != nil {
					return err
				}
			}
		}
	}
	if d.root == "" {
		return w.dir(ctx, d.root)
	}
	kind, size, err := w.rootKind(ctx)
	if err != nil || kind == ViewAbsent {
		return err
	}
	if kind == ViewDir {
		return w.dir(ctx, d.root)
	}
	return w.file(ctx, d.root, size)
}

// rootKind is the kind of the path the call is limited to, judged by the ignore rules before the
// path itself is looked at. A path the rules exclude whether it is a file or a directory is
// ViewAbsent to the walk and is not looked at. Where the rules depend on which it is (a pattern
// for directories only), the kind is taken from the listing of its parent, which the rules do not
// exclude, so the path itself is still not looked at unless it is walked. The entries of that
// listing count against the entry bound.
func (w *walk) rootKind(ctx context.Context) (ViewKind, int64, error) {
	root := w.root
	asDir, err := w.ignored(ctx, root, true)
	if err != nil {
		return ViewAbsent, 0, err
	}
	asFile, err := w.ignored(ctx, root, false)
	if err != nil {
		return ViewAbsent, 0, err
	}
	if asDir && asFile {
		return ViewAbsent, 0, nil
	}
	if !asDir && !asFile {
		return w.view.Stat(ctx, root)
	}
	parent, name := "", root
	if i := strings.LastIndexByte(root, '/'); i >= 0 {
		parent, name = root[:i], root[i+1:]
	}
	entries, err := w.view.List(ctx, parent)
	if err != nil {
		return ViewAbsent, 0, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	// Every entry the listing enumerates is counted, and the call stops on a cancellation between
	// them, before the path is looked at.
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return ViewAbsent, 0, err
		}
		p := join(parent, e.Name)
		if w.excluded(p) {
			continue
		}
		if err := w.bounds.entry(p); err != nil {
			return ViewAbsent, 0, err
		}
	}
	for _, e := range entries {
		if e.Name != name {
			continue
		}
		if e.Kind == ViewDir && !asDir {
			return ViewDir, 0, nil
		}
		if e.Kind == ViewFile && !asFile {
			return w.view.Stat(ctx, root)
		}
		break
	}
	return ViewAbsent, 0, nil
}

// file settles a file the walk found.
func (w *walk) file(ctx context.Context, path string, size int64) error {
	if _, ok := w.required[path]; ok {
		w.reached[path] = struct{}{}
		return nil
	}
	if err := w.bounds.entry(path); err != nil {
		return err
	}
	if err := w.bounds.add(size); err != nil {
		return err
	}
	w.changes = append(w.changes, ViewChange{Path: path, Kind: ViewAdded})
	return nil
}

// dir walks a directory that is not ignored.
func (w *walk) dir(ctx context.Context, dir string) error {
	entries, err := w.view.List(ctx, dir)
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	saved := w.chain
	defer func() { w.chain = saved }()
	// The directory's own rules apply to its entries; the .gitignore of a directory the walk
	// enters is read only now.
	// Its entry is counted, and the call stops on a cancellation, before the file is looked at.
	for _, e := range entries {
		if e.Name != ".gitignore" || e.Kind != ViewFile {
			continue
		}
		p := join(dir, e.Name)
		if err := ctx.Err(); err != nil {
			return err
		}
		if !w.excluded(p) {
			if err := w.bounds.entry(p); err != nil {
				return err
			}
		}
		k, size, err := w.view.Stat(ctx, p)
		if err != nil {
			return err
		}
		if k == ViewFile {
			if err := w.loadIgnoreFile(ctx, dir, size); err != nil {
				return err
			}
		}
	}
	ig, err := w.ignores(ctx)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		p := join(dir, e.Name)
		if w.excluded(p) {
			continue
		}
		if err := w.bounds.entry(p); err != nil {
			return err
		}
		isDir := e.Kind == ViewDir
		ignored, err := ig.Ignored(ctx, w.topPath(p), isDir)
		if err != nil {
			return err
		}
		if _, ok := w.required[p]; ok && !isDir {
			if !ignored {
				w.reached[p] = struct{}{}
			}
			continue
		}
		if ignored {
			continue
		}
		if isDir {
			if err := w.dir(ctx, p); err != nil {
				return err
			}
			continue
		}
		k, size, err := w.view.Stat(ctx, p)
		if err != nil {
			return err
		}
		if k == ViewFile {
			if err := w.file(ctx, p, size); err != nil {
				return err
			}
		}
	}
	return nil
}
