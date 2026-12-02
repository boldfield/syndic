// Package git finds and runs the real git binary for the v14 delta. It links no git library and
// knows nothing of the engine, the journal or the wire.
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

// Refusal codes of the v14 delta, section 2, "Binaries" and "Versions".
const (
	CodeUnavailable = "git_unavailable"
	CodeUnsupported = "git_unsupported"
)

// The supported range of git versions.
//
// MinimumVersion is the oldest git with both abilities the delta cannot do without:
//   - ref transactions that verify and update a symbolic ref (the symref-verify and symref-update
//     commands of `git update-ref --stdin`), introduced in the Git 2.46.0 release notes ("git update-ref --stdin" learned to handle
//     transactional updates of symbolic-refs); and
//   - the global switch `--no-lazy-fetch`, which forbids fetching a missing object from a promisor
//     remote, introduced in the Git 2.45.0 release notes.
//
// The later of the two, 2.46.0, is the minimum.
//
// NewestCheckedVersion is the newest git against which section 8's table of configuration keys was
// checked (Git 2.52.0 release notes). A newer git is refused unless allow_unverified_git is true,
// because a later git can add a way to run a program that the table does not know of.
const (
	MinimumVersion       = "2.46.0"
	NewestCheckedVersion = "2.52.0"
)

// Version is a git version number: major, minor and patch.
type Version struct {
	Major, Minor, Patch int
}

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch) }

// Compare returns -1, 0 or 1 as v is older than, equal to or newer than o.
func (v Version) Compare(o Version) int {
	for _, p := range [][2]int{{v.Major, o.Major}, {v.Minor, o.Minor}, {v.Patch, o.Patch}} {
		if p[0] < p[1] {
			return -1
		}
		if p[0] > p[1] {
			return 1
		}
	}
	return 0
}

var versionLine = regexp.MustCompile(`^git version (\d+)\.(\d+)(?:\.(\d+))?`)

// ParseVersion reads the output of `git --version`. Anything after the numbers (a release
// candidate marker, a vendor suffix such as "(Apple Git-157)", a ".windows.1" tail) is ignored.
func ParseVersion(output string) (Version, error) {
	m := versionLine.FindStringSubmatch(strings.TrimSpace(output))
	if m == nil {
		return Version{}, fmt.Errorf("unrecognised git version output %q", output)
	}
	var v Version
	v.Major, _ = strconv.Atoi(m[1])
	v.Minor, _ = strconv.Atoi(m[2])
	if m[3] != "" {
		v.Patch, _ = strconv.Atoi(m[3])
	}
	return v, nil
}

func mustParse(s string) Version {
	v, err := ParseVersion("git version " + s)
	if err != nil {
		panic(err)
	}
	return v
}

// Minimum and NewestChecked return the recorded range.
func Minimum() Version       { return mustParse(MinimumVersion) }
func NewestChecked() Version { return mustParse(NewestCheckedVersion) }

// Binary is a located git: its absolute path and version.
type Binary struct {
	Path    string
	Version Version
}

// Locate finds git on the given PATH (a list in the platform's PATH syntax, not the process's own
// environment) and reads its version. A missing binary, or one whose version cannot be read, is an
// *Error with code git_unavailable.
func Locate(ctx context.Context, path string) (Binary, error) {
	abs, err := lookPath(path)
	if err != nil {
		return Binary{}, &Error{Code: CodeUnavailable, Message: err.Error()}
	}
	out, err := exec.CommandContext(ctx, abs, "--version").Output()
	if err != nil {
		return Binary{}, &Error{Code: CodeUnavailable, Message: fmt.Sprintf("running %s --version: %v", abs, err)}
	}
	v, err := ParseVersion(string(out))
	if err != nil {
		return Binary{}, &Error{Code: CodeUnavailable, Message: err.Error()}
	}
	return Binary{Path: abs, Version: v}, nil
}

func lookPath(path string) (string, error) {
	name := "git"
	for _, dir := range filepath.SplitList(path) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		// exec.LookPath with a single-directory PATH applies the platform's executable rules.
		p, err := lookIn(dir, name)
		if err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("git not found on PATH")
}

func lookIn(dir, name string) (string, error) {
	return exec.LookPath(filepath.Join(dir, name))
}

// Error is a refusal carrying one of the delta's codes.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Decide says whether this delta may use a git of version v. missing is true when no git was found.
// Older than the minimum is git_unsupported whatever allowUnverified says; newer than the newest
// checked version is git_unsupported unless allowUnverified is true, which lifts that bound and
// nothing else. It returns nil when git may be used.
func Decide(v Version, missing, allowUnverified bool) *Error {
	if missing {
		return &Error{Code: CodeUnavailable, Message: "git not found"}
	}
	if v.Compare(Minimum()) < 0 {
		return &Error{Code: CodeUnsupported, Message: fmt.Sprintf("git %s is older than the minimum %s", v, MinimumVersion)}
	}
	if v.Compare(NewestChecked()) > 0 && !allowUnverified {
		return &Error{Code: CodeUnsupported, Message: fmt.Sprintf("git %s is newer than the newest checked version %s; set allow_unverified_git to run it", v, NewestCheckedVersion)}
	}
	return nil
}

// Check locates git on path and decides whether it may be used. A nil error means it may.
func Check(ctx context.Context, path string, allowUnverified bool) (Binary, error) {
	b, err := Locate(ctx, path)
	if err != nil {
		return Binary{}, err
	}
	if e := Decide(b.Version, false, allowUnverified); e != nil {
		return b, e
	}
	return b, nil
}

// IsCode reports whether err is an *Error with the given code.
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}
