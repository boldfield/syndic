// Package git runs the real git binary for the v14 delta. It links no git library and knows
// nothing of the engine, the journal or the wire: what it needs from them it takes as arguments.
package git

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Code is a refusal code of the v14 delta.
type Code string

// The codes of v14 section 2, "Binaries" and "Versions".
const (
	CodeUnavailable Code = "git_unavailable"
	CodeUnsupported Code = "git_unsupported"
)

// The recorded range of git versions (v14 section 2, "Versions").
//
// MinimumVersion is the oldest git that has both abilities the delta cannot do without:
//   - ref transactions that verify and update a symbolic ref: Git 2.46.0 release notes,
//     "Updates to symbolic refs can now be made as a part of ref transaction." and
//     "\"git update-ref --stdin\" learned to handle transactional updates of symbolic-refs."
//     (the symref-verify and symref-update commands);
//   - a switch that forbids fetching a missing object: Git 2.45.0 release notes,
//     "\"git --no-lazy-fetch cmd\" allows to run \"cmd\" while disabling lazy fetching of objects
//     from the promisor remote, which may be handy for debugging."
//
// The later of the two releases, 2.46.0, is the minimum.
//
// NewestCheckedVersion is the newest git against which section 8's table of configuration keys is
// checked: Git 2.56.1, the newest release when the range was recorded. A newer git is refused
// unless allow_unverified_git is true, because it may run programs the table does not know of.
const (
	MinimumVersion       = "2.46.0"
	NewestCheckedVersion = "2.56.1"
)

var (
	minimum       = mustParseVersion(MinimumVersion)
	newestChecked = mustParseVersion(NewestCheckedVersion)
)

// Minimum returns MinimumVersion as a Version.
func Minimum() Version { return minimum }

// NewestChecked returns NewestCheckedVersion as a Version.
func NewestChecked() Version { return newestChecked }

// Version is a git release number.
type Version struct {
	Major, Minor, Patch int
}

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch) }

// Compare returns -1, 0 or 1 as v is older than, the same as, or newer than o.
func (v Version) Compare(o Version) int {
	for _, p := range [...][2]int{{v.Major, o.Major}, {v.Minor, o.Minor}, {v.Patch, o.Patch}} {
		switch {
		case p[0] < p[1]:
			return -1
		case p[0] > p[1]:
			return 1
		}
	}
	return 0
}

var versionPattern = regexp.MustCompile(`^git version (\d+)\.(\d+)(?:\.(\d+))?(?:$|[^\d])`)

// ParseVersion reads the first line of `git --version`. What follows the numbers, such as a vendor
// suffix "(Apple Git-157)" or a ".windows.1" tail, is accepted and ignored.
func ParseVersion(output string) (Version, error) {
	line, _, _ := strings.Cut(output, "\n")
	line = strings.TrimSpace(line)
	m := versionPattern.FindStringSubmatch(line)
	if m == nil {
		return Version{}, fmt.Errorf("unrecognised git version output %q", line)
	}
	nums := [3]int{}
	for i, s := range m[1:] {
		if s == "" {
			continue
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			return Version{}, fmt.Errorf("unrecognised git version output %q: %w", line, err)
		}
		nums[i] = n
	}
	return Version{Major: nums[0], Minor: nums[1], Patch: nums[2]}, nil
}

func mustParseVersion(s string) Version {
	v, err := ParseVersion("git version " + s)
	if err != nil {
		panic(err)
	}
	return v
}

// Binary is a git found on a PATH.
type Binary struct {
	Path        string  // absolute
	Version     Version // as parsed
	VersionText string  // the first line of `git --version`, as printed
}

// ErrNotFound is returned by Locate when no git is on the PATH it was given.
var ErrNotFound = errors.New("git not found on PATH")

// Locate finds git on pathList, a list in the platform's PATH syntax that is searched instead of
// the process's own PATH, and reads its version. Components are searched in order; an empty
// component is the current directory and a relative one is taken from the current directory, as
// a shell does, and the result is made absolute. An empty pathList is one empty component, so it
// is the current directory. A missing git is ErrNotFound.
func Locate(ctx context.Context, pathList string) (Binary, error) {
	path, err := lookPath(pathList)
	if err != nil {
		return Binary{}, err
	}
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return Binary{}, fmt.Errorf("running %s --version: %w", path, err)
	}
	v, err := ParseVersion(string(out))
	if err != nil {
		return Binary{}, fmt.Errorf("%s: %w", path, err)
	}
	line, _, _ := strings.Cut(string(out), "\n")
	return Binary{Path: path, Version: v, VersionText: strings.TrimSpace(line)}, nil
}

func lookPath(pathList string) (string, error) {
	dirs := filepath.SplitList(pathList)
	if pathList == "" {
		// filepath.SplitList returns no components for an empty list; a shell reads it as one
		// empty component.
		dirs = []string{""}
	}
	for _, dir := range dirs {
		if dir == "" {
			dir = "."
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			continue
		}
		// An absolute name is not searched for: exec.LookPath only applies the platform's test
		// of an executable file to it.
		if p, err := exec.LookPath(filepath.Join(abs, "git")); err == nil {
			return p, nil
		}
	}
	return "", ErrNotFound
}

// Decide says whether this delta may use a git of version v. found is false when no git was
// found, which is git_unavailable. Older than the minimum is git_unsupported whatever
// allowUnverified says; newer than the newest checked version is git_unsupported unless
// allowUnverified is true, which lifts that bound and nothing else. The empty Code means git may
// be used.
func Decide(v Version, found, allowUnverified bool) Code {
	switch {
	case !found:
		return CodeUnavailable
	case v.Compare(minimum) < 0:
		return CodeUnsupported
	case v.Compare(newestChecked) > 0 && !allowUnverified:
		return CodeUnsupported
	}
	return ""
}

// Check locates git on pathList and decides whether it may be used. A git that cannot be found,
// or whose version cannot be read, is git_unavailable; err then says why. The Binary is returned
// whenever one was read, also when it is refused, so that it can be recorded.
func Check(ctx context.Context, pathList string, allowUnverified bool) (Binary, Code, error) {
	b, err := Locate(ctx, pathList)
	if err != nil {
		return Binary{}, CodeUnavailable, err
	}
	return b, Decide(b.Version, true, allowUnverified), nil
}
