package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitRuns runs git in the fixture's repository and reports whether it succeeded.
func (f *configFixture) gitRuns(args ...string) ([]byte, error) {
	cmd := exec.Command(f.r.binary, args...)
	cmd.Dir = f.tree
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + f.home, "XDG_CONFIG_HOME=" + filepath.Join(f.home, ".config"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull,
	}
	return cmd.CombinedOutput()
}

const selectedRemote = "[remote \"origin\"]\n\turl = /srv/r.git\n"

// An entry git's reading of the remotes stops on refuses the plan though it belongs to no remote or
// branch the plan uses: git reads it on every fetch and push, and fails.
func TestPlanRefusesRemoteConfigurationGitCannotRead(t *testing.T) {
	for name, tc := range map[string]struct {
		config, key string
		// since is the first git version that reads the key, where it is newer than the minimum.
		since string
	}{
		"valueless insteadOf":                 {"[url \"https://h/\"]\n\tinsteadOf\n", "url.https://h/.insteadof", ""},
		"valueless pushInsteadOf":             {"[url \"https://h/\"]\n\tpushInsteadOf\n", "url.https://h/.pushinsteadof", ""},
		"other remote's url":                  {"[remote \"other\"]\n\turl\n", "remote.other.url", ""},
		"other remote's pushurl":              {"[remote \"other\"]\n\turl = /srv/o.git\n\tpushurl\n", "remote.other.pushurl", ""},
		"other remote's fetch":                {"[remote \"other\"]\n\tfetch\n", "remote.other.fetch", ""},
		"other remote's vcs":                  {"[remote \"other\"]\n\tvcs\n", "remote.other.vcs", ""},
		"other remote's proxy":                {"[remote \"other\"]\n\tproxy\n", "remote.other.proxy", ""},
		"uploadpack":                          {"[remote \"origin\"]\n\tuploadpack\n", "remote.origin.uploadpack", ""},
		"remote.pushDefault":                  {"[remote]\n\tpushDefault\n", "remote.pushdefault", ""},
		"other branch's merge":                {"[branch \"b\"]\n\tmerge\n", "branch.b.merge", ""},
		"other branch's remote":               {"[branch \"b\"]\n\tremote\n", "branch.b.remote", ""},
		"pushRemote":                          {"[branch \"main\"]\n\tpushRemote\n", "branch.main.pushremote", ""},
		"unnamed branch":                      {"[branch \"\"]\n\tremote = origin\n", "branch..remote", ""},
		"other remote's prune":                {"[remote \"other\"]\n\tprune = maybe\n", "remote.other.prune", ""},
		"skipFetchAll":                        {"[remote \"other\"]\n\tskipFetchAll = 2x\n", "remote.other.skipfetchall", ""},
		"bad fetch refspec":                   {"[remote \"other\"]\n\tfetch = a:b:c\n", "remote.other.fetch", ""},
		"glob to no glob":                     {"[remote \"other\"]\n\tfetch = refs/heads/*:refs/x\n", "remote.other.fetch", ""},
		"bad push refspec":                    {"[remote \"origin\"]\n\tpush = refs/heads/a:\n", "remote.origin.push", ""},
		"empty negative fetch":                {"[remote \"origin\"]\n\tfetch = ^\n", "remote.origin.fetch", ""},
		"other remote's empty negative fetch": {"[remote \"other\"]\n\tfetch = ^\n", "remote.other.fetch", ""},
		"valueless negotiationRestrict":       {"[remote \"other\"]\n\tnegotiationRestrict\n", "remote.other.negotiationrestrict", "2.56.0"},
		"valueless negotiationInclude":        {"[remote \"other\"]\n\tnegotiationInclude\n", "remote.other.negotiationinclude", "2.56.0"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newConfigFixture(t, "")
			_, err := planOf(t, f, selectedRemote+tc.config, mainState, "origin")
			wantRefusedKey(t, err, tc.key)
			if tc.since != "" && gitVersion(t, f).Compare(mustParseVersion(tc.since)) < 0 {
				t.Skipf("git older than %s does not read %s", tc.since, tc.key)
			}
			if out, err := f.gitRuns("remote", "get-url", "origin"); err == nil {
				t.Errorf("git reads the remote: %s", out)
			}
		})
	}
}

// What git's reading of the remotes passes over, or accepts, does not refuse the plan.
func TestPlanAcceptsRemoteConfigurationGitReads(t *testing.T) {
	for name, config := range map[string]string{
		"unknown remote key":     "[remote \"other\"]\n\tfoo\n",
		"remote name with slash": "[remote \"/srv/x\"]\n\turl\n",
		"empty url":              "[remote \"other\"]\n\turl =\n",
		"empty merge":            "[branch \"b\"]\n\tmerge =\n",
		"unknown branch key":     "[branch \"b\"]\n\tdescription\n",
		"two-level branch key":   "[branch]\n\tautoSetupMerge\n",
		"unknown url key":        "[url \"https://h/\"]\n\tfoo\n",
		"valueless boolean":      "[remote \"other\"]\n\tprune\n",
		"refspecs":               "[remote \"origin\"]\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n\tfetch = ^refs/heads/x\n\tpush = :\n\tpush = HEAD\n\tpush = @:refs/heads/a\n\tpush = :refs/heads/gone\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := newConfigFixture(t, "")
			p, err := planOf(t, f, selectedRemote+config, mainState, "origin")
			if err != nil || p.PushURL.WithUserInfo() != "/srv/r.git" {
				t.Fatalf("plan = %+v, err = %v", p, err)
			}
			if out, err := f.gitRuns("remote", "get-url", "origin"); err != nil {
				t.Errorf("git does not read the remote: %v %s", err, out)
			}
		})
	}
}

// Hexadecimal strings of an object id's length under each object format: both are valid ref names,
// and each is an object name under its own format alone.
var (
	sha1Hex   = "0123456789abcdef0123456789abcdef01234567"
	sha256Hex = sha1Hex + "89abcdef0123456789abcdef"
)

// objectFormats are the object formats a repository can be made under, with the length of a
// hexadecimal object id under each.
var objectFormats = map[string]int{"sha1": sha1HexSize, "sha256": sha256HexSize}

// A negative refspec whose source is exactly a hexadecimal object id is refused as git refuses it:
// at the length of the repository's own object format. Under SHA-256, 64 hexadecimal characters are
// an object name and 40 are a ref name; under SHA-1 the reverse. The refusal holds for a fetch and
// a push refspec, on the selected remote and on any other.
func TestPlanNegativeRefspecObjectNameFollowsTheRepositoryFormat(t *testing.T) {
	for format, hexSize := range objectFormats {
		objectName, refName := sha1Hex, sha256Hex
		if hexSize == sha256HexSize {
			objectName, refName = sha256Hex, sha1Hex
		}
		for _, remote := range []string{"origin", "other"} {
			for _, kind := range []string{"fetch", "push"} {
				t.Run(format+"/"+remote+"/"+kind, func(t *testing.T) {
					f := newConfigFixtureOf(t, "", format)
					if got := f.capture(t).objectIDHexSize(); got != hexSize {
						t.Fatalf("objectIDHexSize = %d, want %d", got, hexSize)
					}
					section := "[remote \"" + remote + "\"]\n"
					_, err := planOf(t, f, selectedRemote+section+"\t"+kind+" = ^"+objectName+"\n", mainState, "origin")
					wantRefusedKey(t, err, "remote."+remote+"."+kind)
					if out, err := f.gitRuns("remote", "get-url", "origin"); err == nil {
						t.Errorf("git reads the remote: %s", out)
					}

					f = newConfigFixtureOf(t, "", format)
					p, err := planOf(t, f, selectedRemote+section+"\t"+kind+" = ^"+refName+"\n", mainState, "origin")
					if err != nil || p.PushURL.WithUserInfo() != "/srv/r.git" {
						t.Fatalf("plan = %+v, err = %v", p, err)
					}
					if out, err := f.gitRuns("remote", "get-url", "origin"); err != nil {
						t.Errorf("git does not read the remote: %v %s", err, out)
					}
				})
			}
		}
	}
}

// The object format is the one git reports for the repository at the capture; a Captured built
// without a capture is read as SHA-1.
func TestObjectIDHexSize(t *testing.T) {
	for format, want := range map[string]int{"": sha1HexSize, "sha1": sha1HexSize, "sha256": sha256HexSize} {
		if got := (&Captured{objectFormat: format}).objectIDHexSize(); got != want {
			t.Errorf("objectIDHexSize(%q) = %d, want %d", format, got, want)
		}
	}
}

// The repository's format is the one its own configuration file declares. git reads that file
// alone for the format and does not follow an include, so an extensions.objectformat that an
// included file sets reaches the entries at local scope and changes nothing: a negative refspec's
// object name keeps the length of the repository's own format, on the selected remote and on any
// other, as git has it.
func TestPlanObjectFormatIsTheRepositoryFileNotAnInclude(t *testing.T) {
	for format, hexSize := range objectFormats {
		objectName, refName, other := sha1Hex, sha256Hex, "sha256"
		if hexSize == sha256HexSize {
			objectName, refName, other = sha256Hex, sha1Hex, "sha1"
		}
		for _, remote := range []string{"origin", "other"} {
			for _, kind := range []string{"fetch", "push"} {
				t.Run(format+"/"+remote+"/"+kind, func(t *testing.T) {
					newFixture := func() *configFixture {
						f := newConfigFixtureOf(t, "", format)
						inc := filepath.Join(f.home, "included")
						if err := os.WriteFile(inc, []byte("[extensions]\n\tobjectFormat = "+other+"\n"), 0o644); err != nil {
							t.Fatal(err)
						}
						f.appendRepoConfig(t, "[include]\n\tpath = "+inc+"\n")
						return f
					}
					f := newFixture()
					c := f.capture(t)
					included := false
					for _, e := range c.Entries {
						if sameKey(e.Key, "extensions.objectformat") && e.Value == other && e.Scope == "local" {
							included = true
						}
					}
					if !included {
						t.Fatalf("the included format is not in the entries at local scope: %+v", c.Entries)
					}
					if got := strings.TrimSpace(f.git(t, "rev-parse", "--show-object-format")); got != format {
						t.Fatalf("git rev-parse --show-object-format = %q, want %q", got, format)
					}
					if got := c.objectIDHexSize(); got != hexSize {
						t.Fatalf("objectIDHexSize = %d, want %d", got, hexSize)
					}

					section := "[remote \"" + remote + "\"]\n"
					_, err := planOf(t, f, selectedRemote+section+"\t"+kind+" = ^"+objectName+"\n", mainState, "origin")
					wantRefusedKey(t, err, "remote."+remote+"."+kind)
					if out, err := f.gitRuns("remote", "get-url", "origin"); err == nil {
						t.Errorf("git reads the remote: %s", out)
					}

					f = newFixture()
					p, err := planOf(t, f, selectedRemote+section+"\t"+kind+" = ^"+refName+"\n", mainState, "origin")
					if err != nil || p.PushURL.WithUserInfo() != "/srv/r.git" {
						t.Fatalf("plan = %+v, err = %v", p, err)
					}
					if out, err := f.gitRuns("remote", "get-url", "origin"); err != nil {
						t.Errorf("git does not read the remote: %v %s", err, out)
					}
				})
			}
		}
	}
}

// validRefspec agrees with git, which reads a remote's fetch and push refspecs on every fetch and
// push and stops on one it cannot parse, under each object format.
func TestValidRefspecAgreesWithGit(t *testing.T) {
	for format, hexSize := range objectFormats {
		t.Run(format, func(t *testing.T) { testValidRefspecAgreesWithGit(t, format, hexSize) })
	}
}

func testValidRefspecAgreesWithGit(t *testing.T, format string, hexSize int) {
	f := newConfigFixtureOf(t, "", format)
	f.appendRepoConfig(t, selectedRemote)
	specs := []string{
		"", ":", "+:", "^:", "refs/heads/a", "+refs/heads/a:refs/remotes/o/a", "a", "a:b", "a:", ":b",
		"a:b:c", "refs/heads/*:refs/remotes/o/*", "refs/heads/*:refs/x", "refs/x:refs/heads/*",
		"refs/heads/*", "^refs/heads/x", "^refs/heads/*", "^a:b", "@", "@:refs/heads/a",
		"HEAD", "refs/heads/a b", "refs/heads/a~1", "refs/heads/a^", "refs/heads/a..b", "refs/heads/.a",
		"refs/heads/a.lock", "refs/heads/a.", "refs/heads//a", "refs/heads/a/", "/refs/heads/a",
		"refs/heads/a@{1}", "refs/heads/a?", "refs/heads/[a]", "refs/heads/a\\b",
		"refs/*/x/*:refs/*/y/*", "refs/heads/a*b:refs/heads/c*d", sha1Hex, "^" + sha1Hex, sha1Hex + ":refs/heads/x",
		"^", "+", "^" + sha1Hex + "zz", "^" + sha1Hex[1:], sha256Hex, "^" + sha256Hex, sha256Hex + ":refs/heads/x",
		"^" + sha256Hex + "zz", "^" + sha256Hex[1:], "^" + strings.ToUpper(sha1Hex), "^" + strings.ToUpper(sha256Hex),
		"^@", "^refs/heads/a.lock", "^refs/heads/*/x/*",
		"main~2:refs/heads/x", "@{-1}:refs/heads/x", "refs/heads/ä",
	}
	for _, spec := range specs {
		for _, kind := range []string{"fetch", "push"} {
			_, err := f.gitRuns("-c", "remote.origin."+kind+"="+spec, "remote", "get-url", "origin")
			if got := validRefspec(spec, kind == "fetch", hexSize); got != (err == nil) {
				t.Errorf("%s %q: valid = %v, git: %v", kind, spec, got, err)
			}
		}
	}
}
