package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Codes of the refusals of v14 sections 3 and 5 that this file raises.
const (
	CodeNoRepository        Code = "no_repository"
	CodeBadRevision         Code = "bad_revision"
	CodeBadPath             Code = "bad_path"
	CodeUnbornBranch        Code = "unborn_branch"
	CodeOperationInProgress Code = "operation_in_progress"
)

// maxRevisionBytes is the length bound of a revision (v14 section 3, "Revisions").
const maxRevisionBytes = 200

// Repository is the repository whose work tree contains the workspace root.
type Repository struct {
	// GitDir is the absolute path of the git directory: the repository's identity (v14 section 5).
	GitDir string
	// TopLevel is the absolute path of the work tree's top, as git reports it.
	TopLevel string
	// Prefix is the workspace root's path relative to the work tree, slash-separated, without a
	// trailing slash; empty when the workspace root is the top of the work tree.
	Prefix string
}

// ErrNoRepository is returned by Locate when no work tree contains the workspace root.
var ErrNoRepository = &RefusedError{Code: CodeNoRepository}

func badRevision(format string, a ...any) error {
	return &refusal{code: CodeBadRevision, msg: fmt.Sprintf(format, a...)}
}

// refusal is a refusal of the delta with a message, matched by its code.
type refusal struct {
	code Code
	msg  string
}

func (e *refusal) Error() string { return string(e.code) + ": " + e.msg }

// CodeOf returns the code of a refusal of this package, or "" for any other error.
func CodeOf(err error) Code {
	var rf *refusal
	if errors.As(err, &rf) {
		return rf.code
	}
	var re *RefusedError
	if errors.As(err, &re) {
		return re.Code
	}
	var se *SplitEndpointsError
	if errors.As(err, &se) {
		return CodeSplitEndpoints
	}
	return ""
}

// out runs c as a read and returns its standard output. A process that did not exit zero is
// returned as ok == false with its messages, not as an error.
func (r *Runner) out(ctx context.Context, c Command, timeout time.Duration) (stdout string, ok bool, stderr string, err error) {
	o, err := r.read(ctx, c, timeout)
	if err != nil {
		return "", false, "", err
	}
	if o.TimedOut {
		return "", false, "", fmt.Errorf("git: %s timed out", c.Name)
	}
	return string(o.Stdout), o.ExitCode == 0, string(o.Stderr), nil
}

// Locate finds the repository whose work tree contains the runner's directory, which is the
// workspace root. With none it returns ErrNoRepository. A bare repository, or a directory inside
// a git directory, has no work tree and is no repository here.
func (r *Runner) Locate(ctx context.Context, timeout time.Duration) (*Repository, error) {
	stdout, ok, stderr, err := r.out(ctx, Command{Name: "rev-parse", Flags: []string{"--absolute-git-dir", "--show-toplevel", "--show-prefix"}}, timeout)
	if err != nil {
		return nil, err
	}
	if !ok {
		if strings.Contains(stderr, "not a git repository") || strings.Contains(stderr, "must be run in a work tree") {
			return nil, ErrNoRepository
		}
		return nil, fmt.Errorf("git: finding the repository failed: %s", strings.TrimSpace(stderr))
	}
	lines := strings.Split(stdout, "\n")
	if len(lines) != 4 || lines[3] != "" || lines[0] == "" || lines[1] == "" {
		return nil, fmt.Errorf("git: unexpected rev-parse output %q", stdout)
	}
	return &Repository{GitDir: lines[0], TopLevel: lines[1], Prefix: strings.TrimSuffix(lines[2], "/")}, nil
}

// State is what the engine checks of a repository before it writes (v14 section 5, "Checks before
// anything is written") and what git_status reports first (section 3).
type State struct {
	// UnbornBranch is true when the repository has no commit yet.
	UnbornBranch bool
	// Operation is "merge", "rebase", "cherry-pick", "revert" or "bisect" when one is unfinished,
	// and empty otherwise.
	Operation string
	// Branch is the checked-out branch's full name ("refs/heads/main"); empty when detached.
	Branch string
	// Detached is true when no branch is checked out.
	Detached bool
	// Tip is the commit id HEAD names; empty on an unborn branch.
	Tip string
}

// ReadState reports the state of repo.
func (r *Runner) ReadState(ctx context.Context, repo *Repository, timeout time.Duration) (State, error) {
	var s State
	s.Operation = operationInProgress(repo.GitDir)
	stdout, ok, stderr, err := r.out(ctx, Command{Name: "symbolic-ref", Flags: []string{"--quiet"}, Operands: []string{"HEAD"}}, timeout)
	if err != nil {
		return State{}, err
	}
	if ok {
		s.Branch = strings.TrimSpace(stdout)
		if !strings.HasPrefix(s.Branch, "refs/heads/") || !refPattern.MatchString(s.Branch) || strings.Contains(s.Branch, "..") {
			return State{}, fmt.Errorf("git: HEAD names %q, which is not a branch the engine can name", s.Branch)
		}
		// HEAD names a branch with no commit: the repository is unborn.
		_, exists, _, err := r.out(ctx, Command{Name: "rev-parse", Flags: []string{"--verify", "--quiet"}, Revisions: []string{s.Branch}}, timeout)
		if err != nil {
			return State{}, err
		}
		if !exists {
			s.UnbornBranch = true
			return s, nil
		}
	} else {
		if strings.TrimSpace(stderr) != "" {
			return State{}, fmt.Errorf("git: reading HEAD failed: %s", strings.TrimSpace(stderr))
		}
		s.Detached = true
	}
	id, _, err := r.headCommit(ctx, timeout)
	if err != nil {
		return State{}, err
	}
	s.Tip = id
	return s, nil
}

// operationInProgress names the unfinished operation git records in its directory, or "".
func operationInProgress(gitDir string) string {
	exists := func(name string) bool {
		_, err := os.Lstat(filepath.Join(gitDir, name))
		return err == nil
	}
	switch {
	case exists("MERGE_HEAD"):
		return "merge"
	// rebase-apply is also left by git am, which is reported as a rebase.
	case exists("rebase-merge"), exists("rebase-apply"):
		return "rebase"
	case exists("CHERRY_PICK_HEAD"):
		return "cherry-pick"
	case exists("REVERT_HEAD"):
		return "revert"
	case exists("BISECT_LOG"):
		return "bisect"
	}
	// A sequence of picks or reverts that stopped between commits leaves only its todo list.
	if b, err := os.ReadFile(filepath.Join(gitDir, "sequencer", "todo")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			word, _, _ := strings.Cut(strings.TrimSpace(line), " ")
			switch word {
			case "", "#":
			case "pick", "p":
				return "cherry-pick"
			case "revert":
				return "revert"
			}
		}
	}
	return ""
}

// commitLine is the output format that gives a commit's id and its parents' ids on one line.
const commitLine = "%H %P"

// parseCommitLine splits the one line of commitLine.
func parseCommitLine(stdout string) (id string, parents []string, err error) {
	f := strings.Fields(stdout)
	if len(f) == 0 {
		return "", nil, errors.New("git: no commit in the output")
	}
	for _, x := range f {
		if !objectIDPattern.MatchString(x) {
			return "", nil, fmt.Errorf("git: unexpected commit output %q", stdout)
		}
	}
	return f[0], f[1:], nil
}

// headCommit is the commit HEAD names. git log with no revision reads HEAD, which is how the
// engine, whose revisions are never the text "HEAD", asks for it.
func (r *Runner) headCommit(ctx context.Context, timeout time.Duration) (string, []string, error) {
	stdout, ok, stderr, err := r.out(ctx, Command{Name: "log", Options: []Option{{Name: "--max-count", Value: "1"}, {Name: "--format", Value: commitLine}}}, timeout)
	if err != nil {
		return "", nil, err
	}
	if !ok {
		return "", nil, badRevision("HEAD names no commit: %s", strings.TrimSpace(stderr))
	}
	return parseCommitLine(stdout)
}

// commitOf peels an object id or a full ref name to a commit, with its parents. A name that is
// no commit, or an object that is missing, is bad_revision.
func (r *Runner) commitOf(ctx context.Context, rev string, skip uint64, timeout time.Duration) (string, []string, error) {
	opts := []Option{{Name: "--max-count", Value: "1"}, {Name: "--format", Value: commitLine}}
	flags := []string(nil)
	if skip > 0 {
		flags = []string{"--first-parent"}
		opts = append(opts, Option{Name: "--skip", Value: strconv.FormatUint(skip, 10)})
	}
	stdout, ok, _, err := r.out(ctx, Command{Name: "log", Flags: flags, Options: opts, Revisions: []string{rev}}, timeout)
	if err != nil {
		return "", nil, err
	}
	if !ok {
		return "", nil, badRevision("%s is not a commit", rev)
	}
	if strings.TrimSpace(stdout) == "" {
		return "", nil, badRevision("%s has no such ancestor", rev)
	}
	return parseCommitLine(stdout)
}

var (
	revisionPattern = regexp.MustCompile(`^(HEAD|[0-9A-Fa-f]{4,64}|[A-Za-z0-9._/-]+)((?:[~^][0-9]*)*)$`)
	hexBasePattern  = regexp.MustCompile(`^[0-9A-Fa-f]{4,64}$`)
	stepPattern     = regexp.MustCompile(`[~^][0-9]*`)
)

// ParsedRevision is a revision of v14 section 3 taken apart by the engine: git never sees the
// text.
type ParsedRevision struct {
	Base  string
	Steps []RevisionStep
}

// RevisionStep is one "~" or "^"; N is its count, 1 when no digits were written.
type RevisionStep struct {
	Tilde bool
	N     uint64
}

// ParseRevision checks the grammar of section 3 and nothing more: a base followed by any number of
// steps, at most 200 bytes. Anything else is bad_revision.
func ParseRevision(rev string) (ParsedRevision, error) {
	if len(rev) == 0 || len(rev) > maxRevisionBytes {
		return ParsedRevision{}, badRevision("a revision is 1 to %d bytes", maxRevisionBytes)
	}
	m := revisionPattern.FindStringSubmatch(rev)
	if m == nil {
		return ParsedRevision{}, badRevision("%q is not a base followed by steps", rev)
	}
	base := m[1]
	if base != "HEAD" && !hexBasePattern.MatchString(base) {
		if strings.HasPrefix(base, "-") || strings.HasPrefix(base, "refs/") || strings.Contains(base, "..") {
			return ParsedRevision{}, badRevision("%q is not a name the engine resolves", base)
		}
	}
	p := ParsedRevision{Base: base}
	for _, s := range stepPattern.FindAllString(m[2], -1) {
		step := RevisionStep{Tilde: s[0] == '~', N: 1}
		if len(s) > 1 {
			n, err := strconv.ParseUint(s[1:], 10, 63)
			if err != nil {
				return ParsedRevision{}, badRevision("step %q is out of range", s)
			}
			step.N = n
		}
		p.Steps = append(p.Steps, step)
	}
	return p, nil
}

// ResolveRevision resolves rev to one commit id under v14 section 3: the engine parses it, resolves
// the base (HEAD, then a hexadecimal id, then a name as refs/heads/, refs/remotes/ or refs/tags/,
// in that order), applies the steps, and requires the commit to be reachable from a local branch,
// a remote-tracking branch or a tag. The id, never the text, is what later commands receive. Any
// failure is bad_revision.
func (r *Runner) ResolveRevision(ctx context.Context, rev string, timeout time.Duration) (string, error) {
	p, err := ParseRevision(rev)
	if err != nil {
		return "", err
	}
	id, parents, err := r.resolveBase(ctx, p.Base, timeout)
	if err != nil {
		return "", err
	}
	for _, s := range p.Steps {
		switch {
		case s.N == 0:
		case s.Tilde:
			if id, parents, err = r.commitOf(ctx, id, s.N, timeout); err != nil {
				return "", err
			}
		default:
			if s.N > uint64(len(parents)) {
				return "", badRevision("%s has no parent %d", id, s.N)
			}
			if id, parents, err = r.commitOf(ctx, parents[s.N-1], 0, timeout); err != nil {
				return "", err
			}
		}
	}
	if err := r.requireReachable(ctx, id, timeout); err != nil {
		return "", err
	}
	return id, nil
}

func (r *Runner) resolveBase(ctx context.Context, base string, timeout time.Duration) (string, []string, error) {
	switch {
	case base == "HEAD":
		return r.headCommit(ctx, timeout)
	case hexBasePattern.MatchString(base):
		return r.resolveHex(ctx, strings.ToLower(base), timeout)
	}
	for _, prefix := range []string{"refs/heads/", "refs/remotes/", "refs/tags/"} {
		ref := prefix + base
		if !refPattern.MatchString(ref) {
			continue
		}
		_, exists, _, err := r.out(ctx, Command{Name: "rev-parse", Flags: []string{"--verify", "--quiet"}, Revisions: []string{ref}}, timeout)
		if err != nil {
			return "", nil, err
		}
		if exists {
			return r.commitOf(ctx, ref, 0, timeout)
		}
	}
	return "", nil, badRevision("%q names no branch, remote-tracking branch or tag", base)
}

// resolveHex takes a full object id as it is and expands an abbreviation, which must be unique.
func (r *Runner) resolveHex(ctx context.Context, hex string, timeout time.Duration) (string, []string, error) {
	if !objectIDPattern.MatchString(hex) {
		stdout, ok, _, err := r.out(ctx, Command{Name: "rev-parse", Options: []Option{{Name: "--disambiguate", Value: hex}}}, timeout)
		if err != nil {
			return "", nil, err
		}
		ids := strings.Fields(stdout)
		if !ok || len(ids) != 1 || !objectIDPattern.MatchString(ids[0]) {
			return "", nil, badRevision("%q is not the prefix of exactly one object", hex)
		}
		hex = ids[0]
	}
	return r.commitOf(ctx, hex, 0, timeout)
}

// requireReachable refuses a commit that no local branch, remote-tracking branch or tag reaches:
// the stash, the reflog and unreachable objects.
func (r *Runner) requireReachable(ctx context.Context, id string, timeout time.Duration) error {
	stdout, ok, _, err := r.out(ctx, Command{
		Name:     "for-each-ref",
		Options:  []Option{{Name: "--contains", Value: id}, {Name: "--count", Value: "1"}, {Name: "--format", Value: "%(refname)"}},
		Operands: []string{"refs/heads", "refs/remotes", "refs/tags"},
	}, timeout)
	if err != nil {
		return err
	}
	if !ok || strings.TrimSpace(stdout) == "" {
		return badRevision("%s is not reachable from a branch, a remote-tracking branch or a tag", id)
	}
	return nil
}

// NormalizePath normalizes a path argument as read_file does: slash-separated, relative to the
// workspace root, "." for the root itself, and never leaving the root. The result is passed to git
// as a literal path (the runner turns pathspec magic and wildcards off).
func NormalizePath(p string) (string, error) {
	if p == "" {
		return "", &refusal{code: CodeBadPath, msg: "path must not be empty"}
	}
	if strings.HasPrefix(p, "/") {
		return "", &refusal{code: CodeBadPath, msg: fmt.Sprintf("path %q must be relative to the workspace root", p)}
	}
	if strings.IndexByte(p, 0) >= 0 {
		return "", &refusal{code: CodeBadPath, msg: "path contains a NUL byte"}
	}
	var comps []string
	for _, c := range strings.Split(p, "/") {
		switch c {
		case "", ".":
		case "..":
			return "", &refusal{code: CodeBadPath, msg: fmt.Sprintf("path %q leaves the workspace", p)}
		default:
			comps = append(comps, c)
		}
	}
	if len(comps) == 0 {
		return ".", nil
	}
	return strings.Join(comps, "/"), nil
}

// CommitsTouching lists, newest first, the commits reachable from the resolved commit id that
// touch path, at most max of them. path is normalized by NormalizePath and is literal.
func (r *Runner) CommitsTouching(ctx context.Context, id, path string, max int, timeout time.Duration) ([]string, error) {
	if !objectIDPattern.MatchString(id) {
		return nil, fmt.Errorf("%w: %q is not a resolved commit id", ErrArgument, id)
	}
	p, err := NormalizePath(path)
	if err != nil {
		return nil, err
	}
	stdout, ok, stderr, err := r.out(ctx, Command{
		Name:      "rev-list",
		Options:   []Option{{Name: "--max-count", Value: strconv.Itoa(max)}},
		Revisions: []string{id},
		Operands:  []string{p},
	}, timeout)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("git: listing commits failed: %s", strings.TrimSpace(stderr))
	}
	return strings.Fields(stdout), nil
}
