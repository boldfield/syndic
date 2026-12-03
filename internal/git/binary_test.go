package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// isolate points HOME and every git configuration variable at the test's temporary area, so no
// test reads or changes the developer's own git configuration.
func isolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	t.Setenv("GIT_CONFIG_SYSTEM", filepath.Join(home, "gitconfig-system"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	return home
}

// fakeGit writes, in dir, a git that prints the given version line.
func fakeGit(t *testing.T, dir, versionLine string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake git is a shell script")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "git")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho '"+versionLine+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseVersion(t *testing.T) {
	cases := map[string]Version{
		"git version 2.46.0\n":                    {2, 46, 0},
		"git version 2.39.5 (Apple Git-154)":      {2, 39, 5},
		"git version 2.50.1 (Apple Git-157)\r\n":  {2, 50, 1},
		"git version 2.52.0.windows.1":            {2, 52, 0},
		"git version 2.53.0-rc1":                  {2, 53, 0},
		"git version 2.50":                        {2, 50, 0},
		"git version 10.123.45":                   {10, 123, 45},
		"git version 2.47.1\nsecond line ignored": {2, 47, 1},
	}
	for in, want := range cases {
		got, err := ParseVersion(in)
		if err != nil || got != want {
			t.Errorf("ParseVersion(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "hg version 1.0", "git version x.y", "git version 2", "version 2.46.0"} {
		if _, err := ParseVersion(bad); err == nil {
			t.Errorf("ParseVersion(%q) succeeded", bad)
		}
	}
}

func TestRecordedRange(t *testing.T) {
	if Minimum() != (Version{2, 46, 0}) {
		t.Errorf("minimum = %v", Minimum())
	}
	if Minimum().Compare(NewestChecked()) > 0 {
		t.Errorf("minimum %v is newer than the newest checked %v", Minimum(), NewestChecked())
	}
}

// Acceptance, "Configuration and environment": a git newer than the verified range is
// git_unsupported and runs with allow_unverified_git = true; a git older than the minimum is
// git_unsupported with the setting both ways.
func TestDecide(t *testing.T) {
	cases := []struct {
		version string
		allow   bool
		want    Code
	}{
		{"1.8.0", false, CodeUnsupported},
		{"1.8.0", true, CodeUnsupported},
		{"2.45.0", false, CodeUnsupported},
		{"2.45.9", false, CodeUnsupported},
		{"2.45.9", true, CodeUnsupported},
		{"2.46.0", false, ""},
		{"2.46.0", true, ""},
		{"2.50.9", false, ""},
		{NewestCheckedVersion, false, ""},
		{NewestCheckedVersion, true, ""},
		{"2.56.2", false, CodeUnsupported},
		{"2.56.2", true, ""},
		{"2.98.0", false, CodeUnsupported},
		{"2.98.0", true, ""},
		{"3.0.0", false, CodeUnsupported},
		{"3.0.0", true, ""},
	}
	for _, c := range cases {
		if got := Decide(mustParseVersion(c.version), true, c.allow); got != c.want {
			t.Errorf("Decide(%s, allow=%v) = %q, want %q", c.version, c.allow, got, c.want)
		}
	}
	for _, allow := range []bool{false, true} {
		if got := Decide(Version{}, false, allow); got != CodeUnavailable {
			t.Errorf("missing git, allow=%v: %q, want %q", allow, got, CodeUnavailable)
		}
	}
}

// The decision driven through Locate by fake version strings, vendor suffixes included.
func TestCheckWithFakeBinaries(t *testing.T) {
	isolate(t)
	cases := []struct {
		line  string
		allow bool
		want  Code
	}{
		{"git version 2.45.2 (Apple Git-154)", true, CodeUnsupported},
		{"git version 2.46.0 (Apple Git-157)", false, ""},
		{"git version 2.57.0", false, CodeUnsupported},
		{"git version 2.57.0", true, ""},
	}
	for _, c := range cases {
		dir := t.TempDir()
		fakeGit(t, dir, c.line)
		b, code, err := Check(context.Background(), dir, c.allow)
		if err != nil {
			t.Fatalf("%q: %v", c.line, err)
		}
		if code != c.want {
			t.Errorf("%q allow=%v: %q, want %q", c.line, c.allow, code, c.want)
		}
		if b.VersionText != c.line {
			t.Errorf("version text %q, want %q", b.VersionText, c.line)
		}
	}
}

func TestCheckMissing(t *testing.T) {
	isolate(t)
	// The working directory has no git, so the empty PATH, which is the current directory, finds
	// none either.
	t.Chdir(t.TempDir())
	for _, pathList := range []string{"", t.TempDir()} {
		_, code, err := Check(context.Background(), pathList, true)
		if code != CodeUnavailable || !errors.Is(err, ErrNotFound) {
			t.Errorf("PATH %q: %q, %v; want %q, ErrNotFound", pathList, code, err, CodeUnavailable)
		}
	}
}

func TestCheckUnreadableVersionIsUnavailable(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	fakeGit(t, dir, "not a git")
	_, code, err := Check(context.Background(), dir, false)
	if code != CodeUnavailable || err == nil {
		t.Fatalf("%q, %v; want %q and an error", code, err, CodeUnavailable)
	}
}

func TestLocateSearchesGivenPathInOrder(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	notExec := filepath.Join(root, "noexec")
	if err := os.MkdirAll(notExec, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notExec, "git"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	isDir := filepath.Join(root, "isdir")
	if err := os.MkdirAll(filepath.Join(isDir, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	first := fakeGit(t, filepath.Join(root, "first"), "git version 2.47.0")
	fakeGit(t, filepath.Join(root, "second"), "git version 2.48.0")
	pathList := filepath.Join(root, "absent") + string(os.PathListSeparator) +
		notExec + string(os.PathListSeparator) +
		isDir + string(os.PathListSeparator) +
		filepath.Join(root, "first") + string(os.PathListSeparator) +
		filepath.Join(root, "second")
	b, err := Locate(context.Background(), pathList)
	if err != nil {
		t.Fatal(err)
	}
	if b.Path != first || b.Version != (Version{2, 47, 0}) {
		t.Fatalf("got %+v, want %s at 2.47.0", b, first)
	}
}

func TestLocateRelativeAndEmptyComponents(t *testing.T) {
	isolate(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	abs := filepath.Join(root, "abs")
	fakeGit(t, abs, "git version 2.49.0")
	sep := string(os.PathListSeparator)

	// A relative component, before a later absolute one, is used and made absolute.
	tools := fakeGit(t, filepath.Join(root, "tools"), "git version 2.48.0")
	b, err := Locate(context.Background(), "tools"+sep+abs)
	if err != nil {
		t.Fatal(err)
	}
	if b.Path != tools || b.Version != (Version{2, 48, 0}) {
		t.Fatalf("relative component: got %+v, want %s", b, tools)
	}

	// An empty component is the current directory, searched in its place in the order.
	b, err = Locate(context.Background(), abs+sep+sep+"tools")
	if err != nil {
		t.Fatal(err)
	}
	if b.Path != filepath.Join(abs, "git") {
		t.Fatalf("absolute before empty: got %s", b.Path)
	}
	cwd := fakeGit(t, root, "git version 2.47.3")
	// A wholly empty PATH is one empty component, the current directory, as it is to a shell.
	for _, pathList := range []string{"", sep, sep + abs, sep + "tools", "." + sep + abs} {
		b, err = Locate(context.Background(), pathList)
		if err != nil {
			t.Fatal(err)
		}
		if b.Path != cwd || b.Version != (Version{2, 47, 3}) {
			t.Fatalf("PATH %q: got %+v, want %s", pathList, b, cwd)
		}
	}
}

// One test runs the real binary.
func TestLocateRealBinary(t *testing.T) {
	isolate(t)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	b, code, err := Check(context.Background(), filepath.Dir(real), false)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(b.Path) || b.Version.Major < 2 || b.VersionText == "" {
		t.Fatalf("got %+v", b)
	}
	// The real binary's decision agrees with the recorded range, whichever side it is on.
	switch {
	case b.Version.Compare(Minimum()) < 0, b.Version.Compare(NewestChecked()) > 0:
		if code != CodeUnsupported {
			t.Fatalf("git %s outside the range: %q, want %q", b.Version, code, CodeUnsupported)
		}
	case code != "":
		t.Fatalf("git %s inside the range: %q", b.Version, code)
	}
}
