package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// Codes of the refusals of v14 section 5 that building the commit object raises.
const (
	// CodeNoIdentity is "a repository with no identity", which is refused with the reason.
	CodeNoIdentity Code = "no_identity"
	// CodeNothingToCommit is "no path remains".
	CodeNothingToCommit Code = "nothing_to_commit"
)

// ExclusionReason says why a path of a change set is not in the commit (v14 section 5, "Which
// paths").
type ExclusionReason string

// The reasons, in the order the delta lists them, which is the order they are decided in.
const (
	ReasonNestedRepository ExclusionReason = "nested_repository"
	ReasonIgnored          ExclusionReason = "ignored"
	ReasonNotRegular       ExclusionReason = "not_regular"
	ReasonConverted        ExclusionReason = "converted"
	ReasonUnchanged        ExclusionReason = "unchanged"
)

// Modes of the two entries the engine commits.
const (
	ModeRegular    = "100644"
	ModeExecutable = "100755"
)

// maxTreeOperands bounds the paths given to one ls-tree or check-attr process.
const maxTreeOperands = 200

// CommitPath is one path of the change set whose outcome is applied, with the bytes the reviewers
// saw.
type CommitPath struct {
	// Path is relative to the top of the repository's work tree, slash-separated.
	Path  string
	Bytes []byte
	// Mode is the mode of a created path: ModeRegular or ModeExecutable. A path the parent has
	// takes the parent's mode and this is not looked at. Any other mode is not a regular file.
	Mode string
}

// CommitInput is what the commit is made from.
type CommitInput struct {
	// Parent is the resolved id of the commit the new one is made on.
	Parent string
	Paths  []CommitPath
	// Message is the commit's message, written as it is: no cleanup runs.
	Message []byte
	// Ignores evaluates git's ignore rules for the paths the parent does not hold; nil ignores
	// none.
	Ignores *Ignores
	// NestedRepository reports whether the directory, relative to the top, holds a repository of
	// its own (a ".git" entry); nil reports none. A directory the parent holds as a submodule is
	// known without it.
	NestedRepository func(ctx context.Context, dir string) (bool, error)
}

// PathExclusion is a path left out of the commit, with the reason.
type PathExclusion struct {
	Path   string
	Reason ExclusionReason
}

// BuiltCommit is a commit object that has been written and nothing else: no ref, the operator's
// index and the work tree are as they were.
type BuiltCommit struct {
	ID, Tree, Parent string
	// Paths are the paths the commit holds, sorted.
	Paths []string
	// Excluded are the paths left out, sorted by path.
	Excluded []PathExclusion
	// Signed is true when the configured program signed the commit.
	Signed bool
}

type objectEntry struct{ mode, typ, id string }

type commitIdentity struct{ authorName, authorEmail, committerName, committerEmail string }

// BuildCommit makes the commit object of v14 section 5, "How the commit is made", steps 1 to 4,
// from the parent's tree and the reviewed bytes. It runs under the configuration the runner has
// adopted. It writes blobs, a tree and the commit object into the object store, and an index file
// in the runner's own directory that it removes; it reads neither the operator's index nor the
// work tree and changes no ref. With no path remaining it returns the exclusions and the refusal
// nothing_to_commit.
func (r *Runner) BuildCommit(ctx context.Context, repo *Repository, in CommitInput, timeout time.Duration) (*BuiltCommit, error) {
	r.mu.Lock()
	c := r.captured
	r.mu.Unlock()
	if c == nil {
		return nil, ErrNotCaptured
	}
	if !objectIDPattern.MatchString(in.Parent) {
		return nil, fmt.Errorf("%w: %q is not a resolved commit id", ErrArgument, in.Parent)
	}
	paths, err := sortedCommitPaths(in.Paths)
	if err != nil {
		return nil, err
	}
	ident, err := c.identity()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(r.root, "commit-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	b := &commitBuild{r: r, repo: repo, in: in, c: c, timeout: timeout, index: filepath.Join(dir, "index")}
	return b.build(ctx, paths, ident)
}

func sortedCommitPaths(in []CommitPath) ([]CommitPath, error) {
	paths := slices.Clone(in)
	sort.Slice(paths, func(i, j int) bool { return paths[i].Path < paths[j].Path })
	for i, p := range paths {
		if err := checkCommitPath(p.Path); err != nil {
			return nil, err
		}
		if i > 0 && paths[i-1].Path == p.Path {
			return nil, fmt.Errorf("%w: path %q is given twice", ErrArgument, p.Path)
		}
	}
	return paths, nil
}

func checkCommitPath(p string) error {
	bad := func(why string) error { return &refusal{code: CodeBadPath, msg: fmt.Sprintf("path %q %s", p, why)} }
	if p == "" || strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") || strings.IndexByte(p, 0) >= 0 {
		return bad("is not a path relative to the top of the work tree")
	}
	for _, comp := range strings.Split(p, "/") {
		if comp == "" || comp == "." || comp == ".." || strings.EqualFold(comp, ".git") {
			return bad("holds a component a commit cannot")
		}
	}
	return nil
}

type commitBuild struct {
	r       *Runner
	repo    *Repository
	in      CommitInput
	c       *Captured
	timeout time.Duration
	index   string
	scratch map[string]string // object-store variables while paths are only being classified

	parent map[string]objectEntry
	blobs  map[string]string
	bytes  map[string][]byte
	mode   map[string]string
}

func (b *commitBuild) build(ctx context.Context, paths []CommitPath, ident commitIdentity) (*BuiltCommit, error) {
	if err := b.readParent(ctx, paths); err != nil {
		return nil, err
	}
	var excluded []PathExclusion
	var candidates []string
	b.blobs, b.bytes, b.mode = map[string]string{}, map[string][]byte{}, map[string]string{}
	for _, p := range paths {
		reason, err := b.structural(ctx, p)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			excluded = append(excluded, PathExclusion{Path: p.Path, Reason: reason})
			continue
		}
		b.bytes[p.Path] = p.Bytes
		if e, ok := b.parent[p.Path]; ok {
			b.mode[p.Path] = e.mode
		} else {
			b.mode[p.Path] = p.Mode
		}
		candidates = append(candidates, p.Path)
	}
	// Until the remaining paths are known, blobs go to a scratch object directory in front of the
	// repository's own, so a path left out leaves nothing in the repository.
	if err := b.useScratch(ctx); err != nil {
		return nil, err
	}
	for _, p := range candidates {
		id, err := b.writeBlob(ctx, b.bytes[p])
		if err != nil {
			return nil, err
		}
		b.blobs[p] = id
	}

	// Which paths the repository would convert on commit is decided on the new tree's own
	// attribute files, so the tree is built, the attributes asked of it, and the converted paths
	// taken out; a converted path can be an attribute file itself, so this repeats until none is.
	active := candidates
	for len(active) > 0 {
		if err := b.buildIndex(ctx, active); err != nil {
			return nil, err
		}
		attrs, err := b.attributes(ctx, active)
		if err != nil {
			return nil, err
		}
		var keep []string
		for _, p := range active {
			conv, err := b.c.converts(attrs[p], b.bytes[p], func() (bool, error) { return b.parentHasCRLF(ctx, p) })
			if err != nil {
				return nil, err
			}
			if conv {
				excluded = append(excluded, PathExclusion{Path: p, Reason: ReasonConverted})
				continue
			}
			keep = append(keep, p)
		}
		if len(keep) == len(active) {
			break
		}
		active = keep
	}
	var remaining []string
	for _, p := range active {
		if e, ok := b.parent[p]; ok && e.id == b.blobs[p] {
			excluded = append(excluded, PathExclusion{Path: p, Reason: ReasonUnchanged})
			continue
		}
		remaining = append(remaining, p)
	}
	sort.Slice(excluded, func(i, j int) bool { return excluded[i].Path < excluded[j].Path })
	res := &BuiltCommit{Parent: b.in.Parent, Excluded: excluded, Paths: remaining}
	if len(remaining) == 0 {
		return res, &refusal{code: CodeNothingToCommit, msg: "no path of the change set remains to be committed"}
	}

	b.scratch = nil
	for _, p := range remaining {
		if _, err := b.writeBlob(ctx, b.bytes[p]); err != nil {
			return nil, err
		}
	}
	if err := b.buildIndex(ctx, remaining); err != nil {
		return nil, err
	}
	out, err := b.run(ctx, Command{Name: "write-tree"}, true)
	if err != nil {
		return nil, err
	}
	tree := strings.TrimSpace(string(out))
	if !objectIDPattern.MatchString(tree) {
		return nil, fmt.Errorf("git: unexpected write-tree output %q", out)
	}
	res.Tree = tree
	if err := b.checkTree(ctx, tree, remaining); err != nil {
		return nil, err
	}
	signed, err := b.commit(ctx, res, ident)
	if err != nil {
		return nil, err
	}
	res.Signed = signed
	return res, nil
}

// readParent reads the parent's entries at each path and at every directory above one.
func (b *commitBuild) readParent(ctx context.Context, paths []CommitPath) error {
	seen := map[string]bool{}
	var operands []string
	for _, p := range paths {
		comps := strings.Split(p.Path, "/")
		for i := 1; i <= len(comps); i++ {
			q := strings.Join(comps[:i], "/")
			if !seen[q] {
				seen[q] = true
				operands = append(operands, q)
			}
		}
	}
	sort.Strings(operands)
	b.parent = map[string]objectEntry{}
	for len(operands) > 0 {
		n := min(len(operands), maxTreeOperands)
		entries, err := b.r.treeEntries(ctx, b.in.Parent, operands[:n], b.timeout)
		if err != nil {
			return err
		}
		for k, v := range entries {
			b.parent[k] = v
		}
		operands = operands[n:]
	}
	return nil
}

// treeEntries reads the entries of a tree-ish at exactly the given paths.
func (r *Runner) treeEntries(ctx context.Context, tree string, paths []string, timeout time.Duration) (map[string]objectEntry, error) {
	stdout, ok, stderr, err := r.out(ctx, Command{Name: "ls-tree", Flags: []string{"--full-tree", "-z"}, Revisions: []string{tree}, Operands: paths}, timeout)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("git: reading the tree of %s failed: %s", tree, strings.TrimSpace(stderr))
	}
	out := map[string]objectEntry{}
	for _, rec := range strings.Split(stdout, "\x00") {
		if rec == "" {
			continue
		}
		meta, path, found := strings.Cut(rec, "\t")
		fields := strings.Fields(meta)
		if !found || len(fields) != 3 {
			return nil, fmt.Errorf("git: unexpected ls-tree output %q", rec)
		}
		out[path] = objectEntry{mode: fields[0], typ: fields[1], id: fields[2]}
	}
	return out, nil
}

// structural decides the reasons that need no blob and no attribute: nested_repository, ignored
// and not_regular, in that order.
func (b *commitBuild) structural(ctx context.Context, p CommitPath) (ExclusionReason, error) {
	comps := strings.Split(p.Path, "/")
	prefixes := make([]string, 0, len(comps)-1)
	for i := 1; i < len(comps); i++ {
		prefixes = append(prefixes, strings.Join(comps[:i], "/"))
	}
	for _, q := range prefixes {
		if e, ok := b.parent[q]; ok && e.typ == "commit" {
			return ReasonNestedRepository, nil
		}
		if b.in.NestedRepository != nil {
			nested, err := b.in.NestedRepository(ctx, q)
			if err != nil {
				return "", err
			}
			if nested {
				return ReasonNestedRepository, nil
			}
		}
	}
	held, isHeld := b.parent[p.Path]
	if !isHeld && b.in.Ignores != nil {
		ignored, err := b.in.Ignores.Ignored(ctx, p.Path, false)
		if err != nil {
			return "", err
		}
		if ignored {
			return ReasonIgnored, nil
		}
	}
	for _, q := range prefixes {
		if e, ok := b.parent[q]; ok && e.typ != "tree" {
			return ReasonNotRegular, nil
		}
	}
	if isHeld {
		if held.typ != "blob" || !regularMode(held.mode) {
			return ReasonNotRegular, nil
		}
	} else if !regularMode(p.Mode) {
		return ReasonNotRegular, nil
	}
	return "", nil
}

// run starts a command that may write, under the captured configuration, with no transport
// allowed, and with the engine's own index file when withIndex is set. A process that does not
// exit zero is an error.
func (b *commitBuild) run(ctx context.Context, c Command, withIndex bool) ([]byte, error) {
	return b.runWith(ctx, c, withIndex, nil)
}

func (b *commitBuild) runWith(ctx context.Context, c Command, withIndex bool, extra map[string]string) ([]byte, error) {
	env := map[string]string{}
	for k, v := range readEnvironment {
		env[k] = v
	}
	if withIndex {
		env["GIT_INDEX_FILE"] = b.index
	}
	for k, v := range b.scratch {
		env[k] = v
	}
	for k, v := range extra {
		env[k] = v
	}
	o, err := b.r.start(ctx, c, b.timeout, env)
	if err != nil {
		return nil, err
	}
	if o.TimedOut {
		return nil, fmt.Errorf("git: %s timed out", c.Name)
	}
	if o.ExitCode != 0 {
		return nil, fmt.Errorf("git: %s failed: exit %d: %s", c.Name, o.ExitCode, strings.TrimSpace(string(o.Stderr)))
	}
	return o.Stdout, nil
}

// writeBlob writes one blob from the bytes, with no filter and no conversion, into whichever
// object store the build is using.
func (b *commitBuild) writeBlob(ctx context.Context, data []byte) (string, error) {
	out, err := b.run(ctx, Command{Name: "hash-object", Flags: []string{"-w", "--stdin", "--no-filters"}, Stdin: data}, false)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(out))
	if !objectIDPattern.MatchString(id) {
		return "", fmt.Errorf("git: unexpected hash-object output %q", out)
	}
	return id, nil
}

// useScratch points the object store at an empty directory that has the repository's own as an
// alternate: reads see every object, writes land only in the scratch directory.
func (b *commitBuild) useScratch(ctx context.Context) error {
	out, err := b.run(ctx, Command{Name: "rev-parse", Flags: []string{"--git-common-dir"}}, false)
	if err != nil {
		return err
	}
	real := strings.TrimSpace(string(out))
	if !filepath.IsAbs(real) {
		real = filepath.Join(b.r.workTree, real)
	}
	real = filepath.Join(real, "objects")
	dir := filepath.Join(filepath.Dir(b.index), "objects")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b.scratch = map[string]string{"GIT_OBJECT_DIRECTORY": dir, "GIT_ALTERNATE_OBJECT_DIRECTORIES": real}
	return nil
}

// buildIndex makes the engine's own index file hold the parent's tree with the given paths set to
// their blobs. The operator's index is not read.
func (b *commitBuild) buildIndex(ctx context.Context, paths []string) error {
	if err := os.Remove(b.index); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := b.run(ctx, Command{Name: "read-tree", Revisions: []string{b.in.Parent}}, true); err != nil {
		return err
	}
	if len(paths) == 0 {
		return nil
	}
	var info bytes.Buffer
	for _, p := range paths {
		fmt.Fprintf(&info, "%s %s\t%s\x00", b.mode[p], b.blobs[p], p)
	}
	_, err := b.run(ctx, Command{Name: "update-index", Flags: []string{"-z", "--index-info"}, Stdin: info.Bytes()}, true)
	return err
}

// attributes asks git for every attribute of the paths as the engine's index, which holds the new
// tree, and the attribute files outside the tree give them. No program runs: check-attr reads
// files only. Paths are given relative to the directory git runs in.
func (b *commitBuild) attributes(ctx context.Context, paths []string) (map[string]map[string]string, error) {
	prefix := ""
	if b.repo != nil {
		prefix = b.repo.Prefix
	}
	out := map[string]map[string]string{}
	for len(paths) > 0 {
		n := min(len(paths), maxTreeOperands)
		var stdin bytes.Buffer
		given := map[string]string{}
		for _, p := range paths[:n] {
			rel := relativeTo(prefix, p)
			given[rel] = p
			stdin.WriteString(rel)
			stdin.WriteByte(0)
		}
		stdout, err := b.run(ctx, Command{Name: "check-attr", Flags: []string{"--cached", "--all", "--stdin", "-z"}, Stdin: stdin.Bytes()}, true)
		if err != nil {
			return nil, err
		}
		fields := strings.Split(string(stdout), "\x00")
		if len(fields) > 0 && fields[len(fields)-1] == "" {
			fields = fields[:len(fields)-1]
		}
		if len(fields)%3 != 0 {
			return nil, fmt.Errorf("git: unexpected check-attr output")
		}
		for i := 0; i < len(fields); i += 3 {
			p, ok := given[fields[i]]
			if !ok {
				return nil, fmt.Errorf("git: check-attr answered for %q, which was not asked", fields[i])
			}
			if out[p] == nil {
				out[p] = map[string]string{}
			}
			out[p][fields[i+1]] = fields[i+2]
		}
		paths = paths[n:]
	}
	return out, nil
}

// relativeTo is the path, which is relative to the top, relative to dir, which is too.
func relativeTo(dir, path string) string {
	if dir == "" {
		return path
	}
	d, p := strings.Split(dir, "/"), strings.Split(path, "/")
	i := 0
	for i < len(d) && i < len(p)-1 && d[i] == p[i] {
		i++
	}
	return strings.Repeat("../", len(d)-i) + strings.Join(p[i:], "/")
}

// parentHasCRLF is git's has_crlf_in_index (convert.c) for a path: the operator's index holds the
// parent's entry at every remaining path, so the blob asked of is the parent's. It is text, not
// binary, holding a carriage return followed by a line feed.
func (b *commitBuild) parentHasCRLF(ctx context.Context, path string) (bool, error) {
	e, ok := b.parent[path]
	if !ok || e.typ != "blob" {
		return false, nil
	}
	data, err := b.r.readBlob(ctx, e.id, nil, b.timeout)
	if err != nil {
		return false, err
	}
	return !looksBinary(data) && bytes.Contains(data, []byte("\r\n")), nil
}

// converts reports whether the repository would convert the bytes on commit, by the attributes
// and the line-ending settings, with no program run (v14 section 5, "Deciding converted"): a
// filter, ident or working-tree-encoding attribute, or line-ending conversion that applies and
// bytes that hold a carriage return followed by a line feed. As in git (convert.c, crlf_to_git),
// automatic conversion does not apply to binary content, nor to a path whose indexed blob already
// holds CRLF text; indexCRLF reports the latter and is asked only when it decides the answer.
func (c *Captured) converts(attrs map[string]string, data []byte, indexCRLF func() (bool, error)) (bool, error) {
	set := func(name string) bool {
		v, ok := attrs[name]
		return ok && v != "unset" && v != "unspecified"
	}
	if set("filter") || set("ident") || set("working-tree-encoding") {
		return true, nil
	}
	action := ""
	for _, name := range []string{"text", "crlf"} {
		switch attrs[name] {
		case "set", "input":
			action = "text"
		case "unset":
			action = "binary"
		case "auto":
			action = "auto"
		}
		if action != "" {
			break
		}
	}
	if action == "" && (attrs["eol"] == "lf" || attrs["eol"] == "crlf") {
		action = "text"
	}
	if action == "" {
		if mode := c.autocrlf(); mode == "true" || mode == "input" {
			action = "auto"
		} else {
			action = "binary"
		}
	}
	if action == "binary" || !bytes.Contains(data, []byte("\r\n")) {
		return false, nil
	}
	if action == "auto" {
		if looksBinary(data) {
			return false, nil
		}
		crlf, err := indexCRLF()
		if err != nil || crlf {
			return false, err
		}
	}
	return true, nil
}

// looksBinary is git's test for content that automatic conversion leaves alone (convert.c,
// gather_stats and convert_is_binary): a NUL byte, a carriage return that no line feed follows,
// or control characters outnumbering the printable ones by enough. As in git, a final Ctrl-Z
// (a DOS end-of-file mark) is not counted as a control character.
func looksBinary(data []byte) bool {
	var printable, nonprintable int
	for i := 0; i < len(data); i++ {
		ch := data[i]
		switch {
		case ch == '\r':
			if i+1 < len(data) && data[i+1] == '\n' {
				i++
				continue
			}
			return true
		case ch == '\n':
		case ch == 0:
			return true
		case ch == 127:
			nonprintable++
		case ch < 32:
			switch ch {
			case '\b', '\t', 033, '\f':
				printable++
			default:
				nonprintable++
			}
		default:
			printable++
		}
	}
	if len(data) > 0 && data[len(data)-1] == 032 {
		nonprintable--
	}
	return printable>>7 < nonprintable
}

// lastValue is the effective value of a key: the last entry git read. ok is false when there is
// none.
func (c *Captured) lastValue(key string) (e ConfigEntry, ok bool) {
	for _, x := range c.Entries {
		if strings.EqualFold(x.Key, key) {
			e, ok = x, true
		}
	}
	return e, ok
}

func configBool(e ConfigEntry) bool {
	if !e.HasValue {
		return true
	}
	switch strings.ToLower(e.Value) {
	case "true", "yes", "on":
		return true
	}
	var n int
	if _, err := fmt.Sscanf(e.Value, "%d", &n); err == nil {
		return n != 0
	}
	return false
}

// autocrlf is "true", "input" or "false", from core.autocrlf.
func (c *Captured) autocrlf() string {
	e, ok := c.lastValue("core.autocrlf")
	switch {
	case !ok:
		return "false"
	case e.HasValue && strings.EqualFold(e.Value, "input"):
		return "input"
	case configBool(e):
		return "true"
	}
	return "false"
}

// identity is the author and the committer from the captured configuration. Nothing is guessed
// from the host or the user's account; without a name and an address the commit is refused.
func (c *Captured) identity() (commitIdentity, error) {
	pick := func(keys ...string) (string, string) {
		for _, k := range keys {
			if e, ok := c.lastValue(k); ok && e.HasValue && strings.TrimSpace(e.Value) != "" {
				return e.Value, k
			}
		}
		return "", keys[len(keys)-1]
	}
	var id commitIdentity
	var missing []string
	for _, f := range []struct {
		dst  *string
		keys []string
	}{
		{&id.authorName, []string{"author.name", "user.name"}},
		{&id.authorEmail, []string{"author.email", "user.email"}},
		{&id.committerName, []string{"committer.name", "user.name"}},
		{&id.committerEmail, []string{"committer.email", "user.email"}},
	} {
		v, key := pick(f.keys...)
		if v == "" {
			missing = append(missing, key)
		}
		*f.dst = v
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		missing = slices.Compact(missing)
		return commitIdentity{}, &refusal{code: CodeNoIdentity, msg: "the configuration holds no " + strings.Join(missing, " and no ")}
	}
	return id, nil
}

// checkTree requires that the new tree differs from the parent's in exactly the paths, and that
// each holds the blob and the mode it was given.
func (b *commitBuild) checkTree(ctx context.Context, tree string, paths []string) error {
	stdout, ok, stderr, err := b.r.out(ctx, Command{
		Name: "diff-tree", Flags: []string{"--no-commit-id", "--name-only", "--no-renames", "-r", "-z"},
		Revisions: []string{b.in.Parent, tree},
	}, b.timeout)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("git: comparing the trees failed: %s", strings.TrimSpace(stderr))
	}
	var changed []string
	for _, p := range strings.Split(stdout, "\x00") {
		if p != "" {
			changed = append(changed, p)
		}
	}
	sort.Strings(changed)
	want := slices.Clone(paths)
	sort.Strings(want)
	if !slices.Equal(changed, want) {
		return fmt.Errorf("git: the new tree differs from the parent's in %q, not in exactly %q", changed, want)
	}
	for len(want) > 0 {
		n := min(len(want), maxTreeOperands)
		entries, err := b.r.treeEntries(ctx, tree, want[:n], b.timeout)
		if err != nil {
			return err
		}
		for _, p := range want[:n] {
			e := entries[p]
			if e.typ != "blob" || e.mode != b.mode[p] || e.id != b.blobs[p] {
				return fmt.Errorf("git: the new tree holds %s %s for %q, not the reviewed bytes as %s", e.mode, e.id, p, b.mode[p])
			}
		}
		want = want[n:]
	}
	return nil
}

// commit creates the commit object: the tree, the one parent, the message as it is and the
// identity of the configuration, signed when signing is configured.
func (b *commitBuild) commit(ctx context.Context, res *BuiltCommit, ident commitIdentity) (signed bool, err error) {
	cmd := Command{Name: "commit-tree", Parents: []string{b.in.Parent}, Revisions: []string{res.Tree}, Stdin: b.in.Message}
	if e, ok := b.c.lastValue("commit.gpgsign"); ok && configBool(e) {
		signed = true
		if k, ok := b.c.lastValue("user.signingkey"); ok && k.HasValue && k.Value != "" {
			cmd.Options = []Option{{Name: "--gpg-sign", Value: expandHome(k.Value, b.c.operatorHome)}}
		} else {
			cmd.Flags = []string{"--gpg-sign"}
		}
	}
	out, err := b.runWith(ctx, cmd, false, map[string]string{
		"GIT_AUTHOR_NAME": ident.authorName, "GIT_AUTHOR_EMAIL": ident.authorEmail,
		"GIT_COMMITTER_NAME": ident.committerName, "GIT_COMMITTER_EMAIL": ident.committerEmail,
	})
	if err != nil {
		return false, err
	}
	id := strings.TrimSpace(string(out))
	if !objectIDPattern.MatchString(id) {
		return false, fmt.Errorf("git: unexpected commit-tree output %q", out)
	}
	res.ID = id
	obj, ok, stderr, err := b.r.out(ctx, Command{Name: "cat-file", Flags: []string{"-p"}, Revisions: []string{id}}, b.timeout)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, fmt.Errorf("git: reading the commit failed: %s", strings.TrimSpace(stderr))
	}
	if err := checkCommitObject(obj, res.Tree, b.in.Parent, ident, b.in.Message); err != nil {
		return false, err
	}
	return signed, nil
}

// checkCommitObject requires that a commit object holds what the engine gave and nothing more: the
// tree, the one parent, an author and a committer, a signature if signed, and the message as it
// was given. A header the engine did not ask for (an encoding, say) or an altered message is an
// error.
func checkCommitObject(obj, tree, parent string, ident commitIdentity, message []byte) error {
	head, body, found := strings.Cut(obj, "\n\n")
	if !found {
		return errors.New("git: the commit object has no message")
	}
	var trees, parents, authors, committers []string
	for _, line := range strings.Split(head, "\n") {
		if strings.HasPrefix(line, " ") {
			continue // a continuation of a signature
		}
		name, value, _ := strings.Cut(line, " ")
		switch name {
		case "tree":
			trees = append(trees, value)
		case "parent":
			parents = append(parents, value)
		case "author":
			authors = append(authors, value)
		case "committer":
			committers = append(committers, value)
		case "gpgsig", "gpgsig-sha256":
		default:
			return fmt.Errorf("git: the commit object holds a %q header the engine did not ask for", name)
		}
	}
	if !slices.Equal(trees, []string{tree}) || !slices.Equal(parents, []string{parent}) || len(authors) != 1 || len(committers) != 1 {
		return errors.New("git: the commit object is not the tree and the one parent it was made from")
	}
	if plainIdentity(ident.authorName, ident.authorEmail) && !strings.HasPrefix(authors[0], ident.authorName+" <"+ident.authorEmail+"> ") {
		return fmt.Errorf("git: the commit's author %q is not the configured identity", authors[0])
	}
	if plainIdentity(ident.committerName, ident.committerEmail) && !strings.HasPrefix(committers[0], ident.committerName+" <"+ident.committerEmail+"> ") {
		return fmt.Errorf("git: the commit's committer %q is not the configured identity", committers[0])
	}
	if body != string(message) {
		return errors.New("git: the commit's message is not the message given")
	}
	return nil
}

// plainIdentity reports whether git writes the name and address as they are: it removes angle
// brackets and line feeds, and leading and trailing punctuation and space, from a name.
func plainIdentity(name, email string) bool {
	const crud = ".,:;<>\"\\' \t\n"
	for _, v := range []string{name, email} {
		if strings.ContainsAny(v, "<>\n") || strings.Trim(v, crud) != v {
			return false
		}
	}
	return true
}
