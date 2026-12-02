package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestParseVersionIgnoresVendorSuffixes(t *testing.T) {
	cases := map[string]Version{
		"git version 2.51.0\n":                   {2, 51, 0},
		"git version 2.39.5 (Apple Git-154)":     {2, 39, 5},
		"git version 2.52.0.windows.1":           {2, 52, 0},
		"git version 2.53.0-rc1":                 {2, 53, 0},
		"git version 2.50":                       {2, 50, 0},
		"git version 2.43.0 (Apple Git-157)\r\n": {2, 43, 0},
	}
	for in, want := range cases {
		got, err := ParseVersion(in)
		if err != nil || got != want {
			t.Errorf("ParseVersion(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "hg version 1.0", "git version x.y"} {
		if _, err := ParseVersion(bad); err == nil {
			t.Errorf("ParseVersion(%q) succeeded", bad)
		}
	}
}

func TestDecideWithFakeVersions(t *testing.T) {
	cases := []struct {
		version  string
		allow    bool
		wantCode string
	}{
		{"2.45.9", false, CodeUnsupported},
		{"2.45.9", true, CodeUnsupported}, // older than the minimum: the override never helps
		{"1.8.0", true, CodeUnsupported},
		{MinimumVersion, false, ""},
		{"2.46.0", false, ""},
		{"2.50.9", false, ""},
		{NewestCheckedVersion, false, ""},
		{"2.52.1", false, CodeUnsupported},
		{"2.52.1", true, ""},
		{"3.0.0", false, CodeUnsupported},
		{"3.0.0", true, ""},
	}
	for _, c := range cases {
		err := Decide(mustParse(c.version), false, c.allow)
		got := ""
		if err != nil {
			got = err.Code
		}
		if got != c.wantCode {
			t.Errorf("Decide(%s, allow=%v) = %q, want %q", c.version, c.allow, got, c.wantCode)
		}
	}
	for _, allow := range []bool{false, true} {
		if err := Decide(Version{}, true, allow); err == nil || err.Code != CodeUnavailable {
			t.Errorf("missing git, allow=%v: got %v, want %s", allow, err, CodeUnavailable)
		}
	}
}

func TestRangeIsOrdered(t *testing.T) {
	if Minimum().Compare(NewestChecked()) > 0 {
		t.Fatal("minimum is newer than the newest checked version")
	}
}

func TestLocateMissing(t *testing.T) {
	_, err := Locate(context.Background(), t.TempDir())
	if !IsCode(err, CodeUnavailable) {
		t.Fatalf("got %v, want %s", err, CodeUnavailable)
	}
	_, err = Locate(context.Background(), "")
	if !IsCode(err, CodeUnavailable) {
		t.Fatalf("empty PATH: got %v, want %s", err, CodeUnavailable)
	}
}

func TestLocateUsesGivenPathAndReadsVersion(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho 'git version 2.51.2 (Apple Git-157)'\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := Locate(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if b.Path != filepath.Join(dir, "git") || b.Version != (Version{2, 51, 2}) {
		t.Fatalf("got %+v", b)
	}
}

func TestLocateRealBinary(t *testing.T) {
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	b, err := Locate(context.Background(), filepath.Dir(real))
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(b.Path) || b.Version.Major < 2 {
		t.Fatalf("got %+v", b)
	}
	// The real binary's decision must agree with the recorded range, whichever side it is on.
	_, err = Check(context.Background(), filepath.Dir(real), false)
	switch {
	case b.Version.Compare(Minimum()) < 0 && !IsCode(err, CodeUnsupported):
		t.Fatalf("old git %s: got %v", b.Version, err)
	case b.Version.Compare(NewestChecked()) > 0 && !IsCode(err, CodeUnsupported):
		t.Fatalf("new git %s: got %v", b.Version, err)
	case b.Version.Compare(Minimum()) >= 0 && b.Version.Compare(NewestChecked()) <= 0 && err != nil:
		t.Fatalf("in-range git %s: got %v", b.Version, err)
	}
}
