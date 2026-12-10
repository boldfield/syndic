package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

// CodeObjectUnavailable is the tool error of v14 section 8, "Reads are inert": an object missing
// from a partial clone is not fetched, and the read that needs it fails with this code.
const CodeObjectUnavailable Code = "object_unavailable"

// readEnvironment is set, over the runner's environment, for every read. GIT_ALLOW_PROTOCOL names
// the transports git may use, and with it set no configuration can allow another; the empty list
// allows none. So no host is contacted, and an object missing from a partial clone is not fetched:
// the fetch git would start for it is refused before it connects, as GIT_NO_LAZY_FETCH (the table
// of keys, remote.<x>.promisor) refuses it before it starts.
var readEnvironment = map[string]string{"GIT_ALLOW_PROTOCOL": ""}

// namedObjectPattern finds the object ids in git's messages.
var namedObjectPattern = regexp.MustCompile(`\b(?:[0-9a-f]{64}|[0-9a-f]{40})\b`)

// maxNamedObjects bounds the object ids of one failed read that are looked up.
const maxNamedObjects = 8

// ErrNotCaptured is returned for a read made before a configuration is adopted: a read runs under
// the captured configuration, with its refusals (v14 section 8, "Reads are inert").
var ErrNotCaptured = errors.New("git: a read runs under a captured configuration, and none is adopted")

// readShape is one form of command that a read may run. A read is accepted only in a form the
// package itself uses, matched component by component: git has options that write a file
// (diff --output), run a program (a --format that verifies a signature) or change a ref or the
// configuration (symbolic-ref with two operands, config --add), so a command's name says nothing
// about whether it is inert. The operations of later milestones add their forms here.
type readShape struct {
	// name says what the package reads with the form.
	name    string
	command string
	// flags are the flags the form may give, each at most once.
	flags []string
	// required are flags the form must give.
	required []string
	// options are the named options the form may give, each at most once, with the test of its
	// value.
	options map[string]func(string) bool
	// revisions is the most revisions the form gives. Each is one object id or one full ref name,
	// never a range, unless ranges is set.
	revisions int
	// ranges lets the one revision be two ids or full ref names joined by ".." or "...".
	ranges bool
	// operands tests the operands; nil allows none.
	operands func([]string) bool
	// stdin lets the form carry standard input, which the package builds from object ids alone.
	stdin bool
	// beforeCapture marks the form that finds the repository, which runs before there is a
	// configuration to capture. It names no object, runs no program and reads no attribute.
	beforeCapture bool
}

var (
	digitsPattern    = regexp.MustCompile(`^[0-9]{1,18}$`)
	abbreviationHex  = regexp.MustCompile(`^[0-9a-f]{4,64}$`)
	isDigits         = digitsPattern.MatchString
	isObjectID       = objectIDPattern.MatchString
	reachabilityRefs = []string{"refs/heads", "refs/remotes", "refs/tags"}
)

// isRefName reports whether v is one full ref name.
func isRefName(v string) bool { return refPattern.MatchString(v) && !strings.Contains(v, "..") }

func exactly(want string) func(string) bool { return func(v string) bool { return v == want } }

// readShapes are the forms of every read the package makes.
var readShapes = []readShape{
	{
		name: "find the repository", command: "rev-parse",
		flags:         []string{"--absolute-git-dir", "--show-toplevel", "--show-prefix"},
		beforeCapture: true,
	},
	{name: "whether a ref exists", command: "rev-parse", flags: []string{"--verify", "--quiet"}, revisions: 1},
	{name: "whether a commit is an ancestor of another", command: "merge-base", flags: []string{"--is-ancestor"}, required: []string{"--is-ancestor"}, revisions: 2},
	{name: "the ref storage", command: "rev-parse", flags: []string{"--show-ref-format"}, required: []string{"--show-ref-format"}},
	{name: "whether an object is present", command: "cat-file", flags: []string{"-e"}, revisions: 1},
	{name: "expand an abbreviated id", command: "rev-parse", options: map[string]func(string) bool{"--disambiguate": abbreviationHex.MatchString}},
	{
		name: "the branch HEAD names", command: "symbolic-ref", flags: []string{"--quiet", "--no-recurse"},
		operands: func(o []string) bool { return slices.Equal(o, []string{"HEAD"}) },
	},
	{
		name: "a commit and its parents", command: "log", flags: []string{"--first-parent"},
		options:   map[string]func(string) bool{"--max-count": isDigits, "--skip": isDigits, "--format": exactly(commitLine)},
		revisions: 1,
	},
	{
		name: "the commits of a log", command: "log",
		options:   map[string]func(string) bool{"--max-count": isDigits, "--skip": isDigits, "--format": exactly(logRecordFormat)},
		revisions: 1,
		// The path the log is limited to, literal, if any.
		operands: func(o []string) bool { return len(o) <= 1 },
	},
	{
		name: "the paths a commit changed", command: "diff-tree",
		flags:     []string{"--no-commit-id", "--name-only", "--root", "--no-renames", "--relative", "-m", "-r", "-z"},
		required:  []string{"--no-commit-id", "--name-only", "--no-renames", "-r", "-z"},
		revisions: 1,
		operands:  func(o []string) bool { return len(o) <= 1 },
	},
	{
		name: "the paths two trees differ in", command: "diff-tree",
		flags:     []string{"--no-commit-id", "--name-only", "--no-renames", "-r", "-z"},
		required:  []string{"--no-commit-id", "--name-only", "--no-renames", "-r", "-z"},
		revisions: 2,
	},
	{
		name: "the patch between two commits", command: "diff-tree",
		flags:    []string{"--patch", "--no-commit-id", "--root", "--no-renames", "--relative", "--no-color", "-r"},
		required: []string{"--patch", "--no-commit-id", "--no-renames", "--relative"},
		options: map[string]func(string) bool{
			"--src-prefix": exactly(diffSrcPrefix), "--dst-prefix": exactly(diffDstPrefix),
		},
		revisions: 2,
		operands:  func(o []string) bool { return len(o) <= 1 },
	},
	{
		name: "whether a commit is reachable", command: "for-each-ref",
		options: map[string]func(string) bool{"--contains": isObjectID, "--count": isDigits, "--format": exactly("%(refname)")},
		operands: func(o []string) bool {
			for _, x := range o {
				if !slices.Contains(reachabilityRefs, x) {
					return false
				}
			}
			return true
		},
	},
	{
		name: "the commits that touch a path", command: "rev-list",
		options:   map[string]func(string) bool{"--max-count": isDigits},
		revisions: 1,
		// A path, which the runner passes after the end of options and literally.
		operands: func(o []string) bool { return len(o) == 1 },
	},
	{
		name: "the stage-0 entries of the index for some paths", command: "ls-files",
		flags:    []string{"--stage", "--full-name", "-z"},
		required: []string{"--stage", "--full-name", "-z"},
		operands: func(o []string) bool { return len(o) > 0 },
	},
	{
		name: "the entries of a commit's tree for some paths", command: "ls-tree",
		flags:     []string{"--full-tree", "-z"},
		required:  []string{"--full-tree", "-z"},
		revisions: 1,
		operands:  func(o []string) bool { return len(o) > 0 },
	},
	{
		name: "every entry of a commit's tree, with sizes", command: "ls-tree",
		flags:     []string{"--full-tree", "-z", "-r", "--long"},
		required:  []string{"--full-tree", "-z", "-r", "--long"},
		revisions: 1,
		operands:  func(o []string) bool { return len(o) <= 1 },
	},
	{
		name: "the upstream of a branch", command: "for-each-ref",
		options:  map[string]func(string) bool{"--format": exactly(upstreamFormat)},
		operands: func(o []string) bool { return len(o) == 1 && isRefName(o[0]) },
	},
	{
		name: "the commits a branch is ahead of and behind its upstream", command: "rev-list",
		flags: []string{"--left-right", "--count"}, required: []string{"--left-right", "--count"},
		revisions: 1, ranges: true,
	},
	{name: "whether the repository is shallow", command: "rev-parse", flags: []string{"--is-shallow-repository"}, required: []string{"--is-shallow-repository"}},
	{
		name: "the remote-tracking refs of a remote", command: "for-each-ref",
		options: map[string]func(string) bool{"--format": exactly(trackingFormat)},
		operands: func(o []string) bool {
			return len(o) == 1 && isRefName(o[0]) && strings.HasPrefix(o[0], "refs/remotes/")
		},
	},
	{
		name: "the commits reachable from some commits and not from others", command: "rev-list",
		flags: []string{"--stdin", "--no-commit-header"}, required: []string{"--stdin", "--no-commit-header"},
		options: map[string]func(string) bool{"--format": exactly(outgoingFormat)},
		stdin:   true,
	},
	{name: "the size of an object", command: "cat-file", flags: []string{"-s"}, required: []string{"-s"}, revisions: 1},
	{name: "the content of an object", command: "cat-file", flags: []string{"-p"}, required: []string{"-p"}, revisions: 1},
}

// matches reports whether c is in the form s.
func (s readShape) matches(c Command) bool {
	if c.Name != s.command || len(c.Parents) != 0 || (len(c.Stdin) != 0 && !s.stdin) || len(c.Revisions) > s.revisions {
		return false
	}
	seen := map[string]bool{}
	for _, f := range c.Flags {
		if seen[f] || !slices.Contains(s.flags, f) {
			return false
		}
		seen[f] = true
	}
	for _, f := range s.required {
		if !seen[f] {
			return false
		}
	}
	for _, o := range c.Options {
		test, ok := s.options[o.Name]
		if seen[o.Name] || !ok || !test(o.Value) {
			return false
		}
		seen[o.Name] = true
	}
	for _, v := range c.Revisions {
		if !isObjectID(v) && !isRefName(v) && (!s.ranges || !validRevision(v)) {
			return false
		}
	}
	if s.operands == nil {
		return len(c.Operands) == 0
	}
	return s.operands(c.Operands)
}

// readShapeOf is the form c is in, if it is in one.
func readShapeOf(c Command) (readShape, bool) {
	for _, s := range readShapes {
		if s.matches(c) {
			return s, true
		}
	}
	return readShape{}, false
}

// read runs c as a read (v14 section 8, "Reads are inert"): under the captured configuration, with
// its refusals and its hash check; with every program the table turns off turned off, replacement
// objects off and optional locks off, as for every process; with no transport allowed, so that no
// host is contacted; and only in a form of readShapes. A command in any other form is ErrArgument
// and starts no process. A read that needed an object the repository does not hold, and that git
// would have fetched from a promisor remote, is object_unavailable.
func (r *Runner) read(ctx context.Context, c Command, timeout time.Duration) (Outcome, error) {
	shape, ok := readShapeOf(c)
	if !ok {
		return Outcome{}, fmt.Errorf("%w: %s in this form is not a read", ErrArgument, c.Name)
	}
	r.mu.Lock()
	captured := r.captured != nil
	r.mu.Unlock()
	if !captured && !shape.beforeCapture {
		return Outcome{}, ErrNotCaptured
	}
	o, err := r.start(ctx, c, timeout, readEnvironment)
	if err != nil {
		// The starter's outcome goes with the error: a process whose wait failed may also be one
		// whose containment is unconfirmed, and the caller is to know it (v14 section 8).
		return o, err
	}
	// A process that could not be confirmed ended is followed by none.
	if o.ExitCode != 0 && !o.TimedOut && !o.ContainmentUnconfirmed && r.namesMissingObject(ctx, o.Stderr, timeout) {
		return o, &refusal{code: CodeObjectUnavailable, msg: fmt.Sprintf("git %s needs an object this partial clone does not hold, and it is not fetched", c.Name)}
	}
	return o, nil
}

// readStream is a read whose standard output goes to w as git produces it. It is for a read of
// one object that the caller already knows the repository holds.
func (r *Runner) readStream(ctx context.Context, c Command, timeout time.Duration, w io.Writer) (Outcome, error) {
	if _, ok := readShapeOf(c); !ok {
		return Outcome{}, fmt.Errorf("%w: %s in this form is not a read", ErrArgument, c.Name)
	}
	r.mu.Lock()
	captured := r.captured != nil
	r.mu.Unlock()
	if !captured {
		return Outcome{}, ErrNotCaptured
	}
	return r.startStream(ctx, c, timeout, readEnvironment, w)
}

// namesMissingObject reports whether a failed read's messages name an object that this partial
// clone does not hold. What git prints for it differs between versions (a refused fetch "from
// promisor remote", "lazy fetching disabled", or only "unable to read tree <id>"), so the object
// itself is looked up, by a presence check that is itself a read and fetches nothing.
func (r *Runner) namesMissingObject(ctx context.Context, stderr []byte, timeout time.Duration) bool {
	r.mu.Lock()
	partial := r.captured != nil && r.captured.partialClone()
	r.mu.Unlock()
	if !partial {
		return false
	}
	ids := namedObjectPattern.FindAllString(string(stderr), -1)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > maxNamedObjects {
		ids = ids[:maxNamedObjects]
	}
	for _, id := range ids {
		// start, not read: a failed lookup is not classified again.
		o, err := r.start(ctx, Command{Name: "cat-file", Flags: []string{"-e"}, Revisions: []string{id}}, timeout, readEnvironment)
		if err == nil && !o.TimedOut && o.ExitCode != 0 {
			return true
		}
	}
	return false
}

// partialClone reports whether the configuration makes the repository a partial clone: it names
// a promisor remote, or the partial clone extension.
func (c *Captured) partialClone() bool {
	for _, e := range c.Entries {
		key := strings.ToLower(e.Key)
		switch {
		case key == "extensions.partialclone":
			if e.Value != "" {
				return true
			}
		case strings.HasPrefix(key, "remote.") && strings.HasSuffix(key, ".promisor"):
			if !e.HasValue || slices.Contains([]string{"true", "yes", "on", "1"}, strings.ToLower(e.Value)) {
				return true
			}
		}
	}
	return false
}
