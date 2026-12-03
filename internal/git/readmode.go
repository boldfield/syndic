package git

import (
	"context"
	"errors"
	"fmt"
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

// lazyFetchMessages are what git prints when a read needed an object that a partial clone does not
// hold and it did not fetch it: with GIT_NO_LAZY_FETCH it says lazy fetching is off; without it the
// refused fetch reports that it could not fetch from the promisor remote. No other failure prints
// either.
var lazyFetchMessages = []string{
	"lazy fetching disabled",
	"from promisor remote",
}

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
	// options are the named options the form may give, each at most once, with the test of its
	// value.
	options map[string]func(string) bool
	// revisions is the most revisions the form gives. Each is one object id or one full ref name,
	// never a range.
	revisions int
	// operands tests the operands; nil allows none.
	operands func([]string) bool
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
	{name: "expand an abbreviated id", command: "rev-parse", options: map[string]func(string) bool{"--disambiguate": abbreviationHex.MatchString}},
	{
		name: "the branch HEAD names", command: "symbolic-ref", flags: []string{"--quiet"},
		operands: func(o []string) bool { return slices.Equal(o, []string{"HEAD"}) },
	},
	{
		name: "a commit and its parents", command: "log", flags: []string{"--first-parent"},
		options:   map[string]func(string) bool{"--max-count": isDigits, "--skip": isDigits, "--format": exactly(commitLine)},
		revisions: 1,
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
}

// matches reports whether c is in the form s.
func (s readShape) matches(c Command) bool {
	if c.Name != s.command || len(c.Parents) != 0 || len(c.Stdin) != 0 || len(c.Revisions) > s.revisions {
		return false
	}
	seen := map[string]bool{}
	for _, f := range c.Flags {
		if seen[f] || !slices.Contains(s.flags, f) {
			return false
		}
		seen[f] = true
	}
	for _, o := range c.Options {
		test, ok := s.options[o.Name]
		if seen[o.Name] || !ok || !test(o.Value) {
			return false
		}
		seen[o.Name] = true
	}
	for _, v := range c.Revisions {
		if !isObjectID(v) && !isRefName(v) {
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
		return Outcome{}, err
	}
	if o.ExitCode != 0 && !o.TimedOut && lazyFetchRefused(o.Stderr) {
		return o, &refusal{code: CodeObjectUnavailable, msg: fmt.Sprintf("git %s needs an object this partial clone does not hold, and it is not fetched", c.Name)}
	}
	return o, nil
}

// lazyFetchRefused reports whether git's messages say it needed an object it did not fetch.
func lazyFetchRefused(stderr []byte) bool {
	for _, m := range lazyFetchMessages {
		if strings.Contains(string(stderr), m) {
			return true
		}
	}
	return false
}
