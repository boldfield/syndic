package git

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// planOf resolves the plan of the fixture's repository with the configuration appended to it.
func planOf(t *testing.T, f *configFixture, repoConfig string, state State, defaultRemote string) (Plan, error) {
	t.Helper()
	f.appendRepoConfig(t, repoConfig)
	return f.r.ResolvePlan(f.capture(t), &Repository{GitDir: filepath.Join(f.tree, ".git"), TopLevel: f.tree}, state, defaultRemote)
}

var mainState = State{Branch: "refs/heads/main", Tip: strings.Repeat("a", 40)}

func wantPlanCode(t *testing.T, err error, code Code) {
	t.Helper()
	if err == nil || CodeOf(err) != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
}

func wantRefusedKey(t *testing.T, err error, key string) {
	t.Helper()
	var re *RefusedError
	if !errors.As(err, &re) || re.Code != CodeConfigRefused || re.Key != key {
		t.Fatalf("err = %v, want config_refused naming %s", err, key)
	}
}

// gitURLs is what git itself reports as the remote's URLs, fetch or push.
func gitURLs(t *testing.T, f *configFixture, remote string, push bool) []string {
	t.Helper()
	args := []string{"remote", "get-url", "--all", remote}
	if push {
		args = []string{"remote", "get-url", "--push", "--all", remote}
	}
	return strings.Fields(f.git(t, args...))
}

// requireGitAtLeastMinimum skips a comparison with git's own reading on a git older than the
// supported range, whose reading of the configuration differs.
func requireGitAtLeastMinimum(t *testing.T, f *configFixture) {
	t.Helper()
	if v := gitVersion(t, f); v.Compare(Minimum()) < 0 {
		t.Skipf("git %s is older than %s", v, Minimum())
	}
}

// gitVersion is the version of the git the fixture runs.
func gitVersion(t *testing.T, f *configFixture) Version {
	t.Helper()
	v, err := ParseVersion(f.git(t, "version"))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPlanUsesTheUpstreamRemoteAndBranch(t *testing.T) {
	f := newConfigFixture(t, "")
	p, err := planOf(t, f, `[remote "up"]
	url = https://example.com/r.git
[remote "other"]
	url = https://example.com/o.git
[branch "main"]
	remote = up
	merge = refs/heads/trunk
`, mainState, "other")
	if err != nil {
		t.Fatal(err)
	}
	want := Plan{
		Identity: filepath.Join(f.tree, ".git"), SourceBranch: "refs/heads/main", SourceTip: mainState.Tip, Remote: "up",
		FetchURL: "https://example.com/r.git", PushURL: "https://example.com/r.git", DestinationRef: "refs/heads/trunk", HasUpstream: true,
	}
	if p != want {
		t.Errorf("plan = %+v, want %+v", p, want)
	}
}

func TestPlanWithoutUpstreamUsesTheConfiguredRemoteAndTheSameName(t *testing.T) {
	f := newConfigFixture(t, "")
	p, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n", State{Branch: "refs/heads/feature/x", Tip: mainState.Tip}, "origin")
	if err != nil {
		t.Fatal(err)
	}
	if p.Remote != "origin" || p.DestinationRef != "refs/heads/feature/x" || p.HasUpstream || p.FetchURL != "https://example.com/r.git" {
		t.Errorf("plan = %+v", p)
	}
}

func TestPlanUpstreamNeedsRemoteAndMerge(t *testing.T) {
	const remotes = "[remote \"origin\"]\n\turl = https://example.com/r.git\n[remote \"up\"]\n\turl = https://example.com/u.git\n"
	for name, branch := range map[string]string{
		"remote only": "[branch \"main\"]\n\tremote = up\n",
		"merge only":  "[branch \"main\"]\n\tmerge = refs/heads/trunk\n",
		"other case":  "[branch \"Main\"]\n\tremote = up\n\tmerge = refs/heads/trunk\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := newConfigFixture(t, "")
			p, err := planOf(t, f, remotes+branch, mainState, "origin")
			if err != nil || p.HasUpstream || p.Remote != "origin" || p.DestinationRef != "refs/heads/main" {
				t.Errorf("plan = %+v, err = %v", p, err)
			}
		})
	}
}

func TestPlanUpstreamTakesTheLastRemoteAndTheFirstMerge(t *testing.T) {
	f := newConfigFixture(t, "")
	p, err := planOf(t, f, `[remote "up"]
	url = https://example.com/u.git
[branch "main"]
	remote = origin
	remote = up
	merge = refs/heads/first
	merge = refs/heads/second
`, mainState, "origin")
	if err != nil || p.Remote != "up" || p.DestinationRef != "refs/heads/first" {
		t.Fatalf("plan = %+v, err = %v", p, err)
	}
}

func TestPlanRefusesAnUpstreamGitCannotUse(t *testing.T) {
	const up = "[remote \"up\"]\n\turl = https://example.com/u.git\n[remote \"origin\"]\n\turl = https://example.com/r.git\n"
	for name, tc := range map[string]struct{ branch, key string }{
		"local":            {"\tremote = .\n\tmerge = refs/heads/trunk\n", "branch.main.remote"},
		"empty remote":     {"\tremote =\n\tmerge = refs/heads/trunk\n", "branch.main.remote"},
		"remote no value":  {"\tremote\n\tmerge = refs/heads/trunk\n", "branch.main.remote"},
		"merge no value":   {"\tremote = up\n\tmerge\n", "branch.main.merge"},
		"short merge":      {"\tremote = up\n\tmerge = trunk\n", "branch.main.merge"},
		"tag merge":        {"\tremote = up\n\tmerge = refs/tags/v1\n", "branch.main.merge"},
		"lock component":   {"\tremote = up\n\tmerge = refs/heads/bad.lock\n", "branch.main.merge"},
		"trailing slash":   {"\tremote = up\n\tmerge = refs/heads/foo/\n", "branch.main.merge"},
		"empty component":  {"\tremote = up\n\tmerge = refs/heads//foo\n", "branch.main.merge"},
		"dot component":    {"\tremote = up\n\tmerge = refs/heads/.foo\n", "branch.main.merge"},
		"trailing dot":     {"\tremote = up\n\tmerge = refs/heads/foo.\n", "branch.main.merge"},
		"bad remote name":  {"\tremote = a..b\n\tmerge = refs/heads/trunk\n", "branch.main.remote"},
		"URL as remote":    {"\tremote = https://example.com/u.git\n\tmerge = refs/heads/trunk\n", "branch.main.remote"},
		"no branch at all": {"\tremote = up\n\tmerge = refs/heads/\n", "branch.main.merge"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newConfigFixture(t, "")
			_, err := planOf(t, f, up+"[branch \"main\"]\n"+tc.branch, mainState, "origin")
			wantRefusedKey(t, err, tc.key)
		})
	}
}

func TestPlanNoRemote(t *testing.T) {
	for name, tc := range map[string]struct{ config, remote string }{
		"none configured":   {"[remote \"origin\"]\n\turl = https://example.com/r.git\n", ""},
		"absent":            {"", "origin"},
		"other case":        {"[remote \"Origin\"]\n\turl = https://example.com/r.git\n", "origin"},
		"no url":            {"[remote \"origin\"]\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n", "origin"},
		"pushurl only":      {"[remote \"origin\"]\n\tpushurl = https://example.com/r.git\n", "origin"},
		"invalid name":      {"", "a..b"},
		"upstream no url":   {"[remote \"origin\"]\n\turl = https://example.com/r.git\n[branch \"main\"]\n\tremote = up\n\tmerge = refs/heads/main\n", "origin"},
		"empty url alone":   {"[remote \"origin\"]\n\turl =\n", "origin"},
		"empty url clears":  {"[remote \"origin\"]\n\turl = https://example.com/a.git\n\turl =\n", "origin"},
		"empty after clear": {"[remote \"origin\"]\n\turl = https://example.com/a.git\n\turl =\n\tpushurl = https://example.com/a.git\n", "origin"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newConfigFixture(t, "")
			_, err := planOf(t, f, tc.config, mainState, tc.remote)
			wantPlanCode(t, err, CodeNoRemote)
		})
	}
}

func TestPlanURLWithoutValueIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	_, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n\tpushurl\n", mainState, "origin")
	wantRefusedKey(t, err, "remote.origin.pushurl")
}

// Acceptance, "Push": mirror_remote. Each form git reads as true is a mirror; git's own push
// mirrors with each of them.
func TestPlanMirrorRemoteIsRefused(t *testing.T) {
	// -2147483648 and -2097152k are the minimum of an int, which git 2.50 and later read as true.
	for _, v := range []string{"", "true", "YES", "on", "1", "-1", "1k", "0x10", "010", "1G", "2147483647", "-2147483648", "-2097152k"} {
		t.Run(v, func(t *testing.T) {
			f := newConfigFixture(t, "")
			line := "\tmirror = " + v + "\n"
			if v == "" {
				line = "\tmirror\n"
			}
			_, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n"+line, mainState, "origin")
			wantPlanCode(t, err, CodeMirrorRemote)
		})
	}
	for _, v := range []string{"false", "No", "off", "0", "0k", "0x0", "\"\""} {
		t.Run(v, func(t *testing.T) {
			f := newConfigFixture(t, "")
			if _, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n\tmirror = "+v+"\n", mainState, "origin"); err != nil {
				t.Errorf("mirror = %s refused: %v", v, err)
			}
		})
	}
	// The last setting is the one in effect, and another remote's setting is not this one's.
	f := newConfigFixture(t, "")
	_, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n\tmirror = false\n\tmirror = true\n[remote \"Origin\"]\n\tmirror = false\n", mainState, "origin")
	wantPlanCode(t, err, CodeMirrorRemote)
}

func TestPlanMirrorValueGitRejectsIsRefused(t *testing.T) {
	for _, v := range []string{"maybe", "1x", "08", "0x", "99999999999", "3g", "2147483648", "-2147483649", "-2097153k", "0x80000000"} {
		t.Run(v, func(t *testing.T) {
			f := newConfigFixture(t, "")
			_, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n\tmirror = "+v+"\n", mainState, "origin")
			wantRefusedKey(t, err, "remote.origin.mirror")
			// git itself will not read it.
			cmd := exec.Command(f.r.binary, "config", "--bool", "remote.origin.mirror")
			cmd.Dir, cmd.Env = f.tree, []string{"HOME=" + f.home, "GIT_CONFIG_NOSYSTEM=1"}
			if out, err := cmd.CombinedOutput(); err == nil {
				t.Errorf("git reads %q as %s", v, out)
			}
		})
	}
}

// signedMinimumSince is the first git that accepts the minimum of an int (-2147483648) as a value:
// parse.c git_parse_signed bounds a negative value by (-max - 1) / factor from 2.50.0, and by
// -max / factor before. The engine reads the value as the newest checked version does.
const signedMinimumSince = "2.50.0"

func TestParseGitBoolAgreesWithGit(t *testing.T) {
	f := newConfigFixture(t, "")
	minimumAccepted := gitVersion(t, f).Compare(mustParseVersion(signedMinimumSince)) >= 0
	for _, v := range []string{
		"true", "Off", "", "0", "7", "-3", "1k", "1M", "0x1F", "017", "0x", "08", "1kk", " 1", "+2",
		"2147483647", "2147483648", "2097152k", "2097151k", "-2147483647", "-2147483649", "-2097153k", "-0x80000001",
		// The minimum of an int, in three spellings: compared only with a git that reads it.
		"-2147483648", "-2097152k", "-0x80000000",
	} {
		if !minimumAccepted && (v == "-2147483648" || v == "-2097152k" || v == "-0x80000000") {
			continue
		}
		e := ConfigEntry{Key: "x.y", Value: v, HasValue: true}
		got, ok := parseGitBool(e)
		cmd := exec.Command(f.r.binary, "-c", "x.y="+v, "config", "--bool", "x.y")
		cmd.Dir, cmd.Env = f.tree, []string{"HOME=" + f.home, "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.Output()
		if (err == nil) != ok {
			t.Errorf("%q: ok = %v, git: %v %s", v, ok, err, out)
			continue
		}
		if ok && (strings.TrimSpace(string(out)) == "true") != got {
			t.Errorf("%q: %v, git %s", v, got, out)
		}
	}
}

// Acceptance, "Push": multiple_push_urls.
func TestPlanMultiplePushURLs(t *testing.T) {
	const head = "[remote \"origin\"]\n\turl = https://example.com/r.git\n"
	for name, config := range map[string]string{
		"two pushurls":   head + "\tpushurl = https://example.com/r.git\n\tpushurl = https://example.com/s.git\n",
		"two urls":       head + "\turl = https://example.com/s.git\n",
		"two rewritten":  head + "\turl = https://example.com/s.git\n[url \"ssh://h/\"]\n\tpushInsteadOf = https://example.com/\n",
		"one per remote": head + "\tpushurl = https://example.com/r.git\n\tpushurl = https://example.com/r.git\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := newConfigFixture(t, "")
			_, err := planOf(t, f, config, mainState, "origin")
			wantPlanCode(t, err, CodeMultiplePushURLs)
			if n := len(gitURLs(t, f, "origin", true)); n < 2 {
				t.Errorf("git pushes to %d URLs", n)
			}
		})
	}
	// One pushurl replaces two urls; the fetch reads from the first url.
	f := newConfigFixture(t, "")
	p, err := planOf(t, f, head+"\turl = https://example.com/s.git\n\tpushurl = https://example.com/r.git\n", mainState, "origin")
	if err != nil || p.PushURL != "https://example.com/r.git" {
		t.Errorf("plan = %+v, err = %v", p, err)
	}
}

// Acceptance, "Push": a pushurl and a pushInsteadOf rewrite are shown as the effective URL. The plan
// agrees with git's own reading, on filesystem remotes.
func TestPlanPushURLAndPushInsteadOfAreTheEffectiveURL(t *testing.T) {
	remote := filepath.Join(t.TempDir(), "remote.git")
	for name, tc := range map[string]struct {
		config string
		push   string
		fetch  string
	}{
		"pushurl": {
			config: "[remote \"origin\"]\n\turl = " + remote + "\n\tpushurl = " + remote + "\n",
			push:   remote, fetch: remote,
		},
		"pushurl rewritten by insteadOf": {
			config: "[url \"" + filepath.Dir(remote) + "/\"]\n\tinsteadOf = here:\n[remote \"origin\"]\n\turl = " + remote + "\n\tpushurl = here:remote.git\n",
			push:   remote, fetch: remote,
		},
		"pushInsteadOf": {
			config: "[url \"" + filepath.Dir(remote) + "/\"]\n\tpushInsteadOf = there:\n\tinsteadOf = there:\n[remote \"origin\"]\n\turl = there:remote.git\n",
			push:   remote, fetch: remote,
		},
		"pushInsteadOf to itself": {
			config: "[url \"" + remote + "\"]\n\tpushInsteadOf = " + remote + "\n[remote \"origin\"]\n\turl = " + remote + "\n\turl = /elsewhere.git\n",
			push:   remote, fetch: remote,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newConfigFixture(t, "")
			p, err := planOf(t, f, tc.config, mainState, "origin")
			if err != nil {
				t.Fatal(err)
			}
			if p.PushURL.String() != tc.push || p.FetchURL.String() != tc.fetch {
				t.Errorf("plan = %+v", p)
			}
			if got := gitURLs(t, f, "origin", true); len(got) != 1 || got[0] != p.PushURL.WithUserInfo() {
				t.Errorf("git pushes to %q, plan %q", got, p.PushURL)
			}
			if got := gitURLs(t, f, "origin", false); got[0] != p.FetchURL.WithUserInfo() {
				t.Errorf("git fetches from %q, plan %q", got, p.FetchURL)
			}
		})
	}
}

// Acceptance, "Push": split_endpoints. The refusal shows both effective URLs, as git reads them.
func TestPlanSplitEndpoints(t *testing.T) {
	for name, config := range map[string]string{
		"pushurl":       "[remote \"origin\"]\n\turl = /srv/a.git\n\tpushurl = /srv/b.git\n",
		"pushInsteadOf": "[url \"/srv/b\"]\n\tpushInsteadOf = /srv/a\n[remote \"origin\"]\n\turl = /srv/a.git\n",
		"one of two":    "[url \"/srv/b\"]\n\tpushInsteadOf = /srv/a\n[remote \"origin\"]\n\turl = /srv/a.git\n\turl = /srv/c.git\n",
		"user-info":     "[remote \"origin\"]\n\turl = https://alice@example.com/r.git\n\tpushurl = https://bob@example.com/r.git\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := newConfigFixture(t, "")
			_, err := planOf(t, f, config, mainState, "origin")
			wantPlanCode(t, err, CodeSplitEndpoints)
			var se *SplitEndpointsError
			if !errors.As(err, &se) {
				t.Fatalf("err = %T", err)
			}
			push, fetch := gitURLs(t, f, "origin", true), gitURLs(t, f, "origin", false)
			if len(push) != 1 || push[0] != se.Plan.PushURL.WithUserInfo() || fetch[0] != se.Plan.FetchURL.WithUserInfo() {
				t.Errorf("git: fetch %q push %q; refusal %+v", fetch, push, se.Plan)
			}
			if !strings.Contains(err.Error(), se.Plan.PushURL.String()) || strings.Contains(err.Error(), "alice@") || strings.Contains(err.Error(), "bob@") {
				t.Errorf("refusal = %v", err)
			}
		})
	}
}

func TestPlanInsteadOfRewritesBothEndpoints(t *testing.T) {
	f := newConfigFixture(t, "")
	p, err := planOf(t, f, "[url \"https://real.example.com/\"]\n\tinsteadOf = short:\n[url \"https://real.example.com/x\"]\n\tinsteadOf = sh\n[remote \"origin\"]\n\turl = short:r.git\n", mainState, "origin")
	if err != nil {
		t.Fatal(err)
	}
	if p.FetchURL != "https://real.example.com/r.git" || p.PushURL != p.FetchURL {
		t.Errorf("plan = %+v", p)
	}
	if got := gitURLs(t, f, "origin", false); got[0] != string(p.FetchURL) {
		t.Errorf("git says %q", got)
	}
}

// v14 section 8: a URL the engine has resolved is passed as resolved, and refused if the
// configuration would rewrite it again.
func TestPlanResolvedURLRewrittenAgainIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	_, err := planOf(t, f, "[url \"ssh://git@host/\"]\n\tinsteadOf = host:\n[url \"https://host/\"]\n\tinsteadOf = ssh://git@host/\n[remote \"origin\"]\n\turl = host:r.git\n", mainState, "origin")
	wantRefusedKey(t, err, "url.https://host/.insteadof")

	// The push URL, which the push passes with pushInsteadOf in effect.
	f = newConfigFixture(t, "")
	_, err = planOf(t, f, "[url \"ssh://h/\"]\n\tpushInsteadOf = https://h/\n[remote \"origin\"]\n\turl = https://h/r.git\n\tpushurl = https://h/r.git\n", mainState, "origin")
	wantRefusedKey(t, err, "url.ssh://h/.pushinsteadof")
}

func TestPlanResolvedURLThatNamesARemoteIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	_, err := planOf(t, f, "[remote \"origin\"]\n\turl = /srv/r.git\n[remote \"/srv/r.git\"]\n\turl = /srv/other.git\n", mainState, "origin")
	wantRefusedKey(t, err, "remote./srv/r.git.url")
}

func TestPlanRefusesWhatCheckConfigurationRefuses(t *testing.T) {
	f := newConfigFixture(t, "")
	_, err := planOf(t, f, "[remote \"origin\"]\n\turl = /srv/r.git\n[core]\n\tgitProxy = /bin/true\n", mainState, "origin")
	wantPlanCode(t, err, CodeConfigRefused)
}

// v14 section 6 relies on the supported range, git 2.46 and later, where an empty url or pushurl
// clears the list. The plan follows it; where the installed git is in that range, git agrees.
func TestPlanEmptyURLValueClearsTheList(t *testing.T) {
	const head = "[remote \"origin\"]\n"
	const a, b = "\turl = /srv/a.git\n", "\turl = /srv/b.git\n"
	for name, tc := range map[string]struct{ config, fetch, push string }{
		"cleared then new": {head + a + "\turl =\n" + b, "/srv/b.git", "/srv/b.git"},
		"cleared pushurl":  {head + a + "\tpushurl = /srv/x.git\n\tpushurl =\n", "/srv/a.git", "/srv/a.git"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newConfigFixture(t, "")
			p, err := planOf(t, f, tc.config, mainState, "origin")
			if err != nil || p.FetchURL.WithUserInfo() != tc.fetch || p.PushURL.WithUserInfo() != tc.push {
				t.Fatalf("plan = %+v, err = %v", p, err)
			}
			requireGitAtLeastMinimum(t, f)
			if got := gitURLs(t, f, "origin", true); len(got) != 1 || got[0] != tc.push {
				t.Errorf("git pushes to %q", got)
			}
		})
	}
}

// A pushInsteadOf whose base is empty maps a url to the empty string, which clears the push list as
// an empty pushurl does (remote.c add_pushurl, git 2.46 and later). A push list that ends empty
// falls back to the urls (push_url_of_remote): the remote still has its URLs, so the plan is not
// no_remote. Where the installed git is in the supported range, git agrees.
func TestPlanEmptyPushInsteadOfAliasFallsBackToTheURLs(t *testing.T) {
	const r, other = "/srv/r.git", "/srv/other.git"
	t.Run("one url", func(t *testing.T) {
		// The push list falls back to the url, as git's does. The plan is still refused, under
		// section 8: the URL so resolved is one the configuration would rewrite again (to the empty
		// string) when the push passes it, so it is config_refused naming the pushInsteadOf, and
		// not no_remote.
		f := newConfigFixture(t, "")
		f.appendRepoConfig(t, "[url \"\"]\n\tpushInsteadOf = "+r+"\n[remote \"origin\"]\n\turl = "+r+"\n")
		c := f.capture(t)
		if got := pushURLList(c, []string{r}, nil); len(got) != 1 || got[0] != r {
			t.Errorf("push list = %q, want the url", got)
		}
		_, err := f.r.ResolvePlan(c, &Repository{GitDir: filepath.Join(f.tree, ".git"), TopLevel: f.tree}, mainState, "origin")
		wantRefusedKey(t, err, "url..pushinsteadof")
		requireGitAtLeastMinimum(t, f)
		if got := gitURLs(t, f, "origin", true); len(got) != 1 || got[0] != r {
			t.Errorf("git pushes to %q", got)
		}
	})
	t.Run("one url rewritten by insteadOf", func(t *testing.T) {
		// The pushInsteadOf matches the url as written and not the URL insteadOf makes of it, so
		// the URL the fallback gives is not rewritten again, and the plan is usable.
		f := newConfigFixture(t, "")
		p, err := planOf(t, f, "[url \"\"]\n\tpushInsteadOf = short:r.git\n[url \"/srv/\"]\n\tinsteadOf = short:\n[remote \"origin\"]\n\turl = short:r.git\n", mainState, "origin")
		if err != nil || p.FetchURL.WithUserInfo() != r || p.PushURL.WithUserInfo() != r {
			t.Fatalf("plan = %+v, err = %v", p, err)
		}
		requireGitAtLeastMinimum(t, f)
		if got := gitURLs(t, f, "origin", true); len(got) != 1 || got[0] != r {
			t.Errorf("git pushes to %q", got)
		}
		if got := gitURLs(t, f, "origin", false); len(got) != 1 || got[0] != r {
			t.Errorf("git fetches from %q", got)
		}
	})
	t.Run("cleared after a selected url", func(t *testing.T) {
		// The first url is selected by a pushInsteadOf; the second maps to the empty string and
		// clears what was selected. Git then pushes to both urls, so the plan is multiple_push_urls.
		f := newConfigFixture(t, "")
		_, err := planOf(t, f, "[url \""+r+"\"]\n\tpushInsteadOf = "+r+"\n[url \"\"]\n\tpushInsteadOf = "+other+"\n[remote \"origin\"]\n\turl = "+r+"\n\turl = "+other+"\n", mainState, "origin")
		wantPlanCode(t, err, CodeMultiplePushURLs)
		requireGitAtLeastMinimum(t, f)
		if got := gitURLs(t, f, "origin", true); len(got) != 2 {
			t.Errorf("git pushes to %q", got)
		}
	})
	t.Run("cleared then selected again", func(t *testing.T) {
		// After the clearing, a later url that a pushInsteadOf matches is the whole push list.
		f := newConfigFixture(t, "")
		_, err := planOf(t, f, "[url \"\"]\n\tpushInsteadOf = "+other+"\n[url \""+r+"\"]\n\tpushInsteadOf = "+r+"\n[remote \"origin\"]\n\turl = "+other+"\n\turl = "+r+"\n", mainState, "origin")
		wantPlanCode(t, err, CodeSplitEndpoints)
		var se *SplitEndpointsError
		if !errors.As(err, &se) || se.Plan.PushURL.WithUserInfo() != r || se.Plan.FetchURL.WithUserInfo() != other {
			t.Fatalf("err = %v", err)
		}
		requireGitAtLeastMinimum(t, f)
		if got := gitURLs(t, f, "origin", true); len(got) != 1 || got[0] != r {
			t.Errorf("git pushes to %q", got)
		}
	})
}

// Acceptance, "Push": a remote URL with user-info is given without it.
func TestPlanUserInfoIsGivenWithoutIt(t *testing.T) {
	f := newConfigFixture(t, "")
	p, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://alice:s3cret@example.com/r.git\n", mainState, "origin")
	if err != nil {
		t.Fatal(err)
	}
	if p.FetchURL.WithUserInfo() != "https://alice:s3cret@example.com/r.git" || p.PushURL.WithUserInfo() != p.FetchURL.WithUserInfo() {
		t.Errorf("full form = %q, %q", p.FetchURL.WithUserInfo(), p.PushURL.WithUserInfo())
	}
	for _, s := range []string{p.FetchURL.WithoutUserInfo(), p.PushURL.WithoutUserInfo(), p.FetchURL.String(), p.PushURL.String()} {
		if s != "https://example.com/r.git" {
			t.Errorf("displayed form = %q", s)
		}
	}
	other := p
	other.FetchURL, other.PushURL = "https://example.com/r.git", "https://example.com/r.git"
	if p.Hash() != other.Hash() {
		t.Error("the hash depends on the user-info")
	}
}

func TestEndpointWithoutUserInfo(t *testing.T) {
	for in, want := range map[string]string{
		"https://u:p@h/a@b":            "https://h/a@b",
		"https://u@h:8443/p":           "https://h:8443/p",
		"https://h/p":                  "https://h/p",
		"ssh://git@h/p":                "ssh://h/p",
		"git@h:o/r.git":                "git@h:o/r.git",
		"/srv/repo":                    "/srv/repo",
		"file:///srv/a@b":              "file:///srv/a@b",
		"https://h/p?x=a@b":            "https://h/p?x=a@b",
		"https://u:p@h/p#f@x":          "https://h/p#f@x",
		"https://a@b@h/p":              "https://h/p",
		"https://u:p@h":                "https://h",
		"helper::https://u:t@h/r.git":  "helper::https://h/r.git",
		"https://u:p@h?q":              "https://h?q",
		"ssh://user@[::1]:22/repo.git": "ssh://[::1]:22/repo.git",
	} {
		if got := Endpoint(in).WithoutUserInfo(); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestPlanHashCoversEveryValueAndTheEvidence(t *testing.T) {
	base := Plan{
		Identity: "/r/.git", SourceBranch: "refs/heads/main", SourceTip: "t", Remote: "origin",
		FetchURL: "https://h/r", PushURL: "https://h/r", DestinationRef: "refs/heads/main", HasUpstream: true,
	}
	if again := base; again.Hash() != base.Hash() || len(base.Hash()) != 64 {
		t.Fatal("the hash is not a deterministic SHA-256")
	}
	seen := map[string]string{"base": base.Hash()}
	for name, vary := range map[string]func(*Plan){
		"identity": func(p *Plan) { p.Identity = "/x/.git" },
		"branch":   func(p *Plan) { p.SourceBranch = "refs/heads/dev" },
		"tip":      func(p *Plan) { p.SourceTip = "u" },
		"remote":   func(p *Plan) { p.Remote = "up" },
		"fetch":    func(p *Plan) { p.FetchURL = "https://h/s" },
		"push":     func(p *Plan) { p.PushURL = "https://h/s" },
		"dest":     func(p *Plan) { p.DestinationRef = "refs/heads/dev" },
		"upstream": func(p *Plan) { p.HasUpstream = false },
		"shifted":  func(p *Plan) { p.Identity, p.SourceBranch = "/r/.gitrefs/heads/main", "" },
	} {
		p := base
		vary(&p)
		h := p.Hash()
		for other, o := range seen {
			if h == o {
				t.Errorf("%s hashes as %s", name, other)
			}
		}
		seen[name] = h
	}

	withCommit, err := base.HashWithEvidence(PushEvidence{FetchNumber: 1, DestinationCommit: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if withCommit == base.Hash() {
		t.Error("the evidence does not change the hash")
	}
	evidence := map[string]string{"commit": withCommit}
	for name, e := range map[string]PushEvidence{
		"number":       {FetchNumber: 2, DestinationCommit: "c"},
		"other commit": {FetchNumber: 1, DestinationCommit: "d"},
		"absent":       {FetchNumber: 1, DestinationAbsent: true},
	} {
		h, err := base.HashWithEvidence(e)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for other, o := range evidence {
			if h == o {
				t.Errorf("%s hashes as %s", name, other)
			}
		}
		evidence[name] = h
	}
	for _, e := range []PushEvidence{{}, {FetchNumber: 1}, {DestinationCommit: "c"}, {FetchNumber: 1, DestinationCommit: "c", DestinationAbsent: true}} {
		if _, err := base.HashWithEvidence(e); err == nil {
			t.Errorf("evidence %+v accepted", e)
		}
	}
}

func TestPlanDetachedAndUnbornHaveNone(t *testing.T) {
	f := newConfigFixture(t, "")
	f.appendRepoConfig(t, "[remote \"origin\"]\n\turl = /srv/r.git\n")
	c := f.capture(t)
	if _, err := f.r.ResolvePlan(c, &Repository{}, State{Detached: true, Tip: "t"}, "origin"); err == nil {
		t.Error("a detached HEAD has a plan")
	}
	_, err := f.r.ResolvePlan(c, &Repository{}, State{UnbornBranch: true, Branch: "refs/heads/main"}, "origin")
	wantPlanCode(t, err, CodeUnbornBranch)
}
