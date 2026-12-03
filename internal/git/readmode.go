package git

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// CodeObjectUnavailable is the tool error of a read that needs an object a partial clone does not
// hold (v14 section 8, "Reads are inert").
const CodeObjectUnavailable Code = "object_unavailable"

// readCommands are the commands a read may run. A read runs nothing that writes: no fetch, push,
// commit or index change.
var readCommands = map[string]bool{
	"cat-file": true, "check-attr": true, "config": true, "diff": true, "diff-tree": true,
	"for-each-ref": true, "log": true, "ls-files": true, "ls-tree": true, "merge-base": true,
	"rev-list": true, "rev-parse": true, "show": true, "status": true, "symbolic-ref": true,
	"version": true,
}

// Read runs a read: git under the captured configuration with its refusals, so that it runs no
// configured program (hooks, the filesystem monitor, filters, external diff, text conversion,
// signature verification, ask-pass), contacts no host, enters no submodule, uses no replacement
// object, and writes nothing under .git/. Those are the runner's fixed environment, global
// options and the table of keys, which every process has; Read adds that the command must be a
// read, and that an object a partial clone lacks, which git is forbidden to fetch
// (GIT_NO_LAZY_FETCH), is the refusal object_unavailable rather than a failure of git.
func (r *Runner) Read(ctx context.Context, c Command, timeout time.Duration) (Outcome, error) {
	if !readCommands[c.Name] {
		return Outcome{}, fmt.Errorf("%w: %q is not a read", ErrArgument, c.Name)
	}
	if err := readShape(c); err != nil {
		return Outcome{}, err
	}
	o, err := r.Run(ctx, c, timeout)
	if err != nil || o.TimedOut || o.ExitCode == 0 {
		return o, err
	}
	if r.missingObject(string(o.Stderr)) {
		return o, &refusal{code: CodeObjectUnavailable, msg: fmt.Sprintf("git %s needs an object this repository does not hold", c.Name)}
	}
	return o, nil
}

// readForms are, per command, the only flags and option names a read may carry: the forms the
// package uses and their plain relatives. Anything else is refused before a process starts,
// because git has options that write a file (diff, log and show take --output), run a program or
// change state, and a command's name alone does not say which form is asked for.
var readForms = map[string]struct{ flags, options []string }{
	"cat-file":     {[]string{"-p", "-e", "-t", "-s"}, nil},
	"check-attr":   {[]string{"--all"}, nil},
	"config":       {[]string{"--list", "--show-origin", "--show-scope", "-z"}, nil},
	"diff":         {[]string{"--patch", "--cached", "--name-only", "--name-status", "--numstat", "--stat", "--raw", "--first-parent"}, []string{"--unified", "--diff-filter"}},
	"diff-tree":    {[]string{"-r", "--root", "--name-only", "--name-status", "--no-commit-id", "--patch"}, []string{"--diff-filter"}},
	"for-each-ref": {nil, []string{"--contains", "--count", "--format", "--sort"}},
	"log":          {[]string{"--patch", "--first-parent", "--name-only", "--name-status", "--no-merges", "--reverse"}, []string{"--max-count", "--format", "--skip", "--diff-filter"}},
	"ls-files":     {[]string{"--stage", "--cached", "--others", "--modified", "--deleted", "-z"}, nil},
	"ls-tree":      {[]string{"-z", "-r", "-t", "-l", "--name-only", "--full-tree"}, nil},
	"merge-base":   {[]string{"--is-ancestor", "--all"}, nil},
	"rev-list":     {[]string{"--first-parent", "--no-merges", "--reverse", "--count"}, []string{"--max-count", "--skip"}},
	"rev-parse":    {[]string{"--absolute-git-dir", "--git-common-dir", "--show-toplevel", "--show-prefix", "--verify", "--quiet"}, []string{"--disambiguate"}},
	"show":         {[]string{"--patch", "--name-only", "--name-status", "--no-patch", "--stat"}, []string{"--format"}},
	"status":       {[]string{"--porcelain", "--branch", "--short"}, nil},
	"symbolic-ref": {[]string{"--quiet", "--short"}, nil},
	"version":      {nil, nil},
}

// readShape refuses what is not a read form: a flag or option outside the command's readForms, a
// parent, config other than a listing (--add, --unset, a name and a value, and so on), and
// symbolic-ref with a target.
func readShape(c Command) error {
	form := readForms[c.Name]
	for _, f := range c.Flags {
		if !containsFlag(form.flags, f) {
			return fmt.Errorf("%w: git %s %s is not a read", ErrArgument, c.Name, f)
		}
	}
	for _, o := range c.Options {
		if !containsFlag(form.options, o.Name) {
			return fmt.Errorf("%w: git %s %s is not a read", ErrArgument, c.Name, o.Name)
		}
	}
	if len(c.Parents) > 0 {
		return fmt.Errorf("%w: git %s with parents is not a read", ErrArgument, c.Name)
	}
	switch c.Name {
	case "config":
		if len(c.Operands) != 0 || len(c.Revisions) != 0 || !containsFlag(c.Flags, "--list") {
			return fmt.Errorf("%w: git config is a read only as a listing", ErrArgument)
		}
	case "symbolic-ref":
		if len(c.Operands) != 1 || len(c.Revisions) != 0 {
			return fmt.Errorf("%w: git symbolic-ref is a read only with one name", ErrArgument)
		}
	}
	return nil
}

func containsFlag(flags []string, f string) bool {
	for _, x := range flags {
		if x == f {
			return true
		}
	}
	return false
}

// missingObjectMessages are what git says of an object it may not fetch. The first is its own
// statement that lazy fetching is off; the rest are how a command reports a missing object, which
// only counts in a partial clone, where a missing object is expected.
const lazyFetchOff = "lazy fetching disabled"

var missingObjectMessages = []string{
	"unable to read ", "could not fetch ", "bad object ", "missing blob object", "missing tree object",
	"could not read ", "promisor", "unable to find ", "not a valid object name",
}

// missingObject reports whether a failed read's messages say that it needed an object it may not
// fetch.
func (r *Runner) missingObject(stderr string) bool {
	msg := strings.ToLower(stderr)
	if strings.Contains(msg, lazyFetchOff) {
		return true
	}
	if !r.partialClone() {
		return false
	}
	for _, m := range missingObjectMessages {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}

// partialClone reports whether the captured configuration says the repository is a partial
// clone: a promisor remote, or the partial-clone extension.
func (r *Runner) partialClone() bool {
	r.mu.Lock()
	c := r.captured
	r.mu.Unlock()
	if c == nil {
		return false
	}
	for _, e := range c.Entries {
		key := strings.ToLower(e.Key)
		if key == "extensions.partialclone" || (strings.HasPrefix(key, "remote.") && strings.HasSuffix(key, ".promisor") && strings.EqualFold(e.Value, "true")) {
			return true
		}
	}
	return false
}
