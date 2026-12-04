package git

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// diffSrcPrefix and diffDstPrefix are the prefixes of the two sides in a patch's headers, written
// by the engine so that no configuration (diff.noprefix, diff.mnemonicPrefix) changes the form
// that Diff reads the paths from.
const (
	diffSrcPrefix = "a/"
	diffDstPrefix = "b/"
)

// DiffOptions are the arguments of git_diff, with a commit to compare, that the engine resolves
// before git runs.
type DiffOptions struct {
	// From is the resolved id of the commit to compare from; empty is the first parent of the
	// commit compared to, or, for a commit with no parent, nothing (the empty tree).
	From string
	// Path limits the diff to a literal path under the workspace root; empty is no limit.
	Path string
	// Protected reports whether a path, relative to the workspace root, matches a protected
	// pattern; nil protects none.
	Protected func(path string) bool
}

// DiffResult is the diff between two commits.
type DiffResult struct {
	// Patch is the unified diff, limited to the workspace root's subtree with paths relative to
	// it. A file git treats as binary is a line "binary <path>" in place of its patch. When
	// OmittedPaths is not zero, the last line is the one that gives that number.
	Patch string
	// OmittedPaths is the number of distinct protected paths, on either side, that were left out.
	OmittedPaths int
}

// OmittedLine is the line that ends a result that left n paths out (v14 section 3, "Protected
// paths").
func OmittedLine(n int) string {
	return fmt.Sprintf("%d protected paths left out", n)
}

// Diff returns the unified diff from commit opts.From to commit to (v14 section 3, "git_diff"):
// no renames are detected, no external diff, text conversion or filter runs, a binary file is
// reported by name, and a path that a protected pattern matches is left out on both sides, with
// the count at the end. to is a resolved commit id. A Path that a protected pattern matches is
// not_found.
func (r *Runner) Diff(ctx context.Context, to string, opts DiffOptions, timeout time.Duration) (DiffResult, error) {
	if !objectIDPattern.MatchString(to) {
		return DiffResult{}, fmt.Errorf("%w: %q is not a resolved commit id", ErrArgument, to)
	}
	if opts.From != "" && !objectIDPattern.MatchString(opts.From) {
		return DiffResult{}, fmt.Errorf("%w: %q is not a resolved commit id", ErrArgument, opts.From)
	}
	var path string
	if opts.Path != "" {
		var err error
		if path, err = NormalizePath(opts.Path); err != nil {
			return DiffResult{}, err
		}
		if opts.Protected != nil && path != "." && opts.Protected(path) {
			return DiffResult{}, &refusal{code: CodeNotFound, msg: fmt.Sprintf("%s does not exist", path)}
		}
	}
	revisions := []string{to}
	switch from := opts.From; {
	case from != "":
		revisions = []string{from, to}
	default:
		_, parents, err := r.commitOf(ctx, to, 0, timeout)
		if err != nil {
			return DiffResult{}, err
		}
		if len(parents) > 0 {
			revisions = []string{parents[0], to}
		}
	}
	c := Command{
		Name:      "diff-tree",
		Flags:     []string{"--patch", "--no-commit-id", "--root", "--no-renames", "--relative", "--no-color", "-r"},
		Options:   []Option{{Name: "--src-prefix", Value: diffSrcPrefix}, {Name: "--dst-prefix", Value: diffDstPrefix}},
		Revisions: revisions,
	}
	if path != "" && path != "." {
		c.Operands = []string{path}
	}
	stdout, ok, stderr, err := r.out(ctx, c, timeout)
	if err != nil {
		return DiffResult{}, err
	}
	if !ok {
		return DiffResult{}, fmt.Errorf("git: diff failed: %s", strings.TrimSpace(stderr))
	}
	return filterPatch(stdout, opts.Protected)
}

// filterPatch splits a patch into its files, leaves out those of a protected path, and replaces
// the patch of a binary file with a line naming it.
func filterPatch(patch string, protected func(string) bool) (DiffResult, error) {
	var out strings.Builder
	omitted := map[string]bool{}
	for _, section := range splitPatch(patch) {
		path, err := sectionPath(section)
		if err != nil {
			return DiffResult{}, err
		}
		if protected != nil && protected(path) {
			omitted[path] = true
			continue
		}
		if isBinarySection(section) {
			out.WriteString("binary " + path + "\n")
			continue
		}
		out.WriteString(section)
	}
	if len(omitted) > 0 {
		out.WriteString(OmittedLine(len(omitted)) + "\n")
	}
	return DiffResult{Patch: out.String(), OmittedPaths: len(omitted)}, nil
}

const patchHeader = "diff --git "

// splitPatch cuts a patch before each file header. A line of a hunk begins with a space, "+", "-"
// or a backslash, so a line that begins with the header is always a header.
func splitPatch(patch string) []string {
	var out []string
	for patch != "" {
		next := strings.Index(patch, "\n"+patchHeader)
		if next < 0 {
			return append(out, patch)
		}
		out = append(out, patch[:next+1])
		patch = patch[next+1:]
	}
	return out
}

// sectionPath is the path a file's patch is of, from its header "diff --git a/X b/X" (renames are
// not detected, so both sides name the same path), unquoted when git quoted it.
func sectionPath(section string) (string, error) {
	line, _, _ := strings.Cut(section, "\n")
	rest, ok := strings.CutPrefix(line, patchHeader)
	if !ok {
		return "", fmt.Errorf("git: unexpected diff output %q", line)
	}
	if strings.HasPrefix(rest, `"`) {
		quoted, err := strconv.QuotedPrefix(rest)
		if err != nil {
			return "", fmt.Errorf("git: unexpected diff header %q", line)
		}
		name, err := strconv.Unquote(quoted)
		if err != nil || !strings.HasPrefix(name, diffSrcPrefix) {
			return "", fmt.Errorf("git: unexpected diff header %q", line)
		}
		return strings.TrimPrefix(name, diffSrcPrefix), nil
	}
	// a/X b/X: the two names are the same length, so the path is half of what is left once the
	// prefixes and the space are taken away.
	n := len(rest) - len(diffSrcPrefix) - len(diffDstPrefix) - 1
	if n <= 0 || n%2 != 0 || !strings.HasPrefix(rest, diffSrcPrefix) {
		return "", fmt.Errorf("git: unexpected diff header %q", line)
	}
	n /= 2
	name := rest[len(diffSrcPrefix) : len(diffSrcPrefix)+n]
	if rest[len(diffSrcPrefix)+n:] != " "+diffDstPrefix+name {
		return "", fmt.Errorf("git: unexpected diff header %q", line)
	}
	return name, nil
}

// isBinarySection reports whether git printed no patch for the file because it treats it as
// binary.
func isBinarySection(section string) bool {
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "Binary files ") || l == "GIT binary patch" {
			return true
		}
		if strings.HasPrefix(l, "@@") {
			return false
		}
	}
	return false
}
