package git

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Status states of a path, in the order a line lists them.
const (
	StatusChanged   = "changed"
	StatusDeleted   = "deleted"
	StatusUntracked = "untracked"
	StatusStaged    = "staged"
	StatusConflict  = "conflict"
)

// upstreamFormat is the output format that gives a branch's upstream ref and the name of its
// remote, separated by a NUL.
const upstreamFormat = "%(upstream)%00%(upstream:remotename)"

// emptyTreeIDs are the ids of the empty tree in each object format, which git holds without the
// object being stored.
var emptyTreeIDs = []string{
	"4b825dc642cb6eb9a060e54bf8d69288fbee4904",
	"6ef19b41225c5369f1c104d45d8d85efa9b057b53b14b4b9b939dd74decc5321",
}

// StatusOptions are the arguments of git_status that the engine supplies.
type StatusOptions struct {
	// Protected reports whether a path, relative to the workspace root, matches a protected
	// pattern; nil protects none.
	Protected func(path string) bool
	// Outer are the ignore sources that do not come from the view (see ViewDiffOptions).
	Outer []IgnoreSource
	// MaxEntries and MaxBytes are git.max_view_entries and git.max_view_bytes.
	MaxEntries, MaxBytes int64
	// LastFetched gives the time the named remote was last fetched, which only the caller knows;
	// nil, or false, is a remote never fetched, or not known to have been.
	LastFetched func(remote string) (time.Time, bool)
}

// Upstream is the branch a checked-out branch tracks.
type Upstream struct {
	// Ref is the full name of the remote-tracking ref, and Remote the remote it belongs to.
	Ref, Remote string
	// Gone is true when the ref no longer exists locally; there are then no counts.
	Gone bool
	// Ahead and Behind count commits as the local remote-tracking ref stands.
	Ahead, Behind int
	// FetchedAt is when the remote was last fetched, when Fetched.
	FetchedAt time.Time
	Fetched   bool
}

// StatusEntry is one path whose state differs from the tip commit.
type StatusEntry struct {
	Path string
	// States are the Status* constants that hold for the path, in the order they are declared.
	States []string
}

// StatusResult is the result of git_status.
type StatusResult struct {
	// Branch is the checked-out branch's full name; empty when Detached.
	Branch   string
	Detached bool
	// Unborn is true when the branch has no commit; Tip is then empty.
	Unborn bool
	Tip    string
	// Operation is the unfinished operation, if any (see State).
	Operation string
	// Upstream is nil when no branch is checked out or it tracks nothing.
	Upstream *Upstream
	// Entries are sorted by path.
	Entries []StatusEntry
	// OmittedPaths is the number of distinct protected paths whose difference from the tip is
	// known from the index and that were left out. A protected path is not looked at in the view
	// at all, so one that differs only there is not counted. It is for the line OmittedLine
	// gives.
	OmittedPaths int
	// IgnoreSources are the files of ignore rules the comparison used.
	IgnoreSources []IgnoreRecord
}

// Status reports the state of the repository (v14 section 3, "git_status"): the branch, the tip,
// the upstream with its counts, and a line per path that differs from the tip. changed, deleted
// and untracked come from the comparison of the caller's view with the tip under the bounds of
// opts (DiffView); staged and conflict come from git's index by object id alone. Ignored paths
// are not listed, and protected paths are left out.
func (r *Runner) Status(ctx context.Context, repo *Repository, view WorkTreeView, opts StatusOptions, timeout time.Duration) (StatusResult, error) {
	state, err := r.ReadState(ctx, repo, timeout)
	if err != nil {
		return StatusResult{}, err
	}
	res := StatusResult{Branch: state.Branch, Detached: state.Detached, Unborn: state.UnbornBranch, Tip: state.Tip, Operation: state.Operation}
	from := state.Tip
	if state.UnbornBranch {
		if from, err = r.emptyTree(ctx, timeout); err != nil {
			return StatusResult{}, err
		}
	}
	diff, err := r.DiffView(ctx, repo, view, ViewDiffOptions{
		From: from, Protected: opts.Protected, Outer: opts.Outer, MaxEntries: opts.MaxEntries, MaxBytes: opts.MaxBytes,
	}, timeout)
	if err != nil {
		return StatusResult{}, err
	}
	res.IgnoreSources = diff.IgnoreSources
	if state.Branch != "" && !state.UnbornBranch {
		if res.Upstream, err = r.upstream(ctx, state.Branch, opts.LastFetched, timeout); err != nil {
			return StatusResult{}, err
		}
	}
	tree, err := r.statusTree(ctx, repo, from, timeout)
	if err != nil {
		return StatusResult{}, err
	}
	index, conflicts, err := r.statusIndex(ctx, repo, timeout)
	if err != nil {
		return StatusResult{}, err
	}

	omitted := map[string]bool{}
	states := map[string]map[string]bool{}
	mark := func(path, state string) {
		if opts.Protected != nil && opts.Protected(path) {
			omitted[path] = true
			return
		}
		if states[path] == nil {
			states[path] = map[string]bool{}
		}
		states[path][state] = true
	}
	for _, c := range diff.Changes {
		switch c.Kind {
		case ViewChanged:
			mark(c.Path, StatusChanged)
		case ViewDeleted:
			mark(c.Path, StatusDeleted)
		case ViewAdded:
			// A path the index holds is not untracked: it is staged.
			if _, ok := index[c.Path]; !ok && !conflicts[c.Path] && !c.Ignored {
				mark(c.Path, StatusUntracked)
			}
		}
	}
	for path, id := range index {
		if tip, ok := tree[path]; !ok || tip != id {
			mark(path, StatusStaged)
		}
	}
	for path := range tree {
		if _, ok := index[path]; !ok && !conflicts[path] {
			mark(path, StatusStaged)
		}
	}
	for path := range conflicts {
		mark(path, StatusConflict)
	}
	for path, set := range states {
		e := StatusEntry{Path: path}
		for _, s := range []string{StatusChanged, StatusDeleted, StatusUntracked, StatusStaged, StatusConflict} {
			if set[s] {
				e.States = append(e.States, s)
			}
		}
		res.Entries = append(res.Entries, e)
	}
	sort.Slice(res.Entries, func(i, j int) bool { return res.Entries[i].Path < res.Entries[j].Path })
	res.OmittedPaths = len(omitted)
	return res, nil
}

// emptyTree is the id of the empty tree in the repository's object format.
func (r *Runner) emptyTree(ctx context.Context, timeout time.Duration) (string, error) {
	for _, id := range emptyTreeIDs {
		_, ok, _, err := r.out(ctx, Command{Name: "cat-file", Flags: []string{"-e"}, Revisions: []string{id}}, timeout)
		if err != nil {
			return "", err
		}
		if ok {
			return id, nil
		}
	}
	return "", fmt.Errorf("git: the empty tree is unknown to this repository")
}

// upstream reads what the branch tracks, and how far apart the two are as the local
// remote-tracking ref stands.
func (r *Runner) upstream(ctx context.Context, branch string, lastFetched func(string) (time.Time, bool), timeout time.Duration) (*Upstream, error) {
	stdout, ok, stderr, err := r.out(ctx, Command{
		Name: "for-each-ref", Options: []Option{{Name: "--format", Value: upstreamFormat}}, Operands: []string{branch},
	}, timeout)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("git: reading the upstream failed: %s", strings.TrimSpace(stderr))
	}
	ref, remote, _ := strings.Cut(strings.TrimSuffix(stdout, "\n"), "\x00")
	if ref == "" {
		return nil, nil
	}
	if !isRefName(ref) {
		return nil, fmt.Errorf("git: the upstream %q is not a ref name the engine can use", ref)
	}
	u := &Upstream{Ref: ref, Remote: remote}
	if lastFetched != nil {
		u.FetchedAt, u.Fetched = lastFetched(remote)
	}
	_, exists, _, err := r.out(ctx, Command{Name: "rev-parse", Flags: []string{"--verify", "--quiet"}, Revisions: []string{ref}}, timeout)
	if err != nil {
		return nil, err
	}
	if !exists {
		u.Gone = true
		return u, nil
	}
	stdout, ok, stderr, err = r.out(ctx, Command{
		Name: "rev-list", Flags: []string{"--left-right", "--count"}, Revisions: []string{branch + "..." + ref},
	}, timeout)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("git: counting against the upstream failed: %s", strings.TrimSpace(stderr))
	}
	counts := strings.Fields(stdout)
	if len(counts) != 2 {
		return nil, fmt.Errorf("git: unexpected rev-list output %q", stdout)
	}
	if u.Ahead, err = strconv.Atoi(counts[0]); err != nil {
		return nil, fmt.Errorf("git: unexpected rev-list output %q", stdout)
	}
	if u.Behind, err = strconv.Atoi(counts[1]); err != nil {
		return nil, fmt.Errorf("git: unexpected rev-list output %q", stdout)
	}
	return u, nil
}

// topRelative turns a path relative to the repository's top into one relative to the workspace
// root; ok is false for a path outside it.
func (repo *Repository) topRelative(top string) (string, bool) {
	if repo.Prefix == "" {
		return top, true
	}
	return strings.CutPrefix(top, repo.Prefix+"/")
}

// statusTree maps each file of the tree under the workspace root to its object id.
func (r *Runner) statusTree(ctx context.Context, repo *Repository, tree string, timeout time.Duration) (map[string]string, error) {
	c := Command{Name: "ls-tree", Flags: []string{"--full-tree", "-z", "-r", "--long"}, Revisions: []string{tree}}
	if repo.Prefix != "" {
		c.Operands = []string{repo.Prefix}
	}
	stdout, ok, stderr, err := r.out(ctx, c, timeout)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("git: reading the tree of %s failed: %s", tree, strings.TrimSpace(stderr))
	}
	out := map[string]string{}
	for _, rec := range strings.Split(stdout, "\x00") {
		if rec == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		meta, top, found := strings.Cut(rec, "\t")
		fields := strings.Fields(meta)
		if !found || len(fields) != 4 {
			return nil, fmt.Errorf("git: unexpected ls-tree output %q", rec)
		}
		if fields[1] != "blob" {
			continue
		}
		if path, ok := repo.topRelative(top); ok {
			out[path] = fields[2]
		}
	}
	return out, nil
}

// statusIndex maps each file of the index's stage 0 under the workspace root to its object id, and
// lists the paths that have an entry at a higher stage: those are in conflict.
func (r *Runner) statusIndex(ctx context.Context, repo *Repository, timeout time.Duration) (map[string]string, map[string]bool, error) {
	stdout, ok, stderr, err := r.out(ctx, Command{Name: "ls-files", Flags: []string{"--stage", "--full-name", "-z"}, Operands: []string{"."}}, timeout)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, fmt.Errorf("git: reading the index failed: %s", strings.TrimSpace(stderr))
	}
	index := map[string]string{}
	conflicts := map[string]bool{}
	for _, rec := range strings.Split(stdout, "\x00") {
		if rec == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		meta, top, found := strings.Cut(rec, "\t")
		fields := strings.Fields(meta)
		if !found || len(fields) != 3 {
			return nil, nil, fmt.Errorf("git: unexpected ls-files output %q", rec)
		}
		if fields[0] == "160000" {
			continue
		}
		path, ok := repo.topRelative(top)
		if !ok {
			continue
		}
		if fields[2] == "0" {
			index[path] = fields[1]
		} else {
			conflicts[path] = true
		}
	}
	return index, conflicts, nil
}
