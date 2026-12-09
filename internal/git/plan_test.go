package git

import (
	"errors"
	"strings"
	"testing"
)

// planOf resolves the plan of the fixture's repository with the configuration written to it.
func planOf(t *testing.T, f *configFixture, repoConfig string, state State, def string) (Plan, error) {
	t.Helper()
	f.appendRepoConfig(t, repoConfig)
	c := f.capture(t)
	return ResolvePlan(c, &Repository{GitDir: f.tree + "/.git", TopLevel: f.tree}, state, def)
}

var mainState = State{Branch: "refs/heads/main", Tip: strings.Repeat("a", 40)}

func wantCode(t *testing.T, err error, code Code) {
	t.Helper()
	if err == nil || CodeOf(err) != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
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
	if p.Remote != "up" || p.DestinationRef != "refs/heads/trunk" || !p.HasUpstream ||
		p.SourceBranch != "refs/heads/main" || p.SourceTip != mainState.Tip || p.Identity != f.tree+"/.git" ||
		p.FetchURL.WithUserInfo() != "https://example.com/r.git" || p.PushURL != p.FetchURL {
		t.Errorf("plan = %+v", p)
	}
}

func TestPlanWithoutUpstreamUsesTheDefaultRemoteAndTheSameName(t *testing.T) {
	f := newConfigFixture(t, "")
	p, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n", State{Branch: "refs/heads/feature/x", Tip: mainState.Tip}, "origin")
	if err != nil {
		t.Fatal(err)
	}
	if p.Remote != "origin" || p.DestinationRef != "refs/heads/feature/x" || p.HasUpstream {
		t.Errorf("plan = %+v", p)
	}
}

func TestNoRemoteIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	_, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n", mainState, "")
	wantCode(t, err, CodeNoRemote)
	_, err = planOf(t, f, "", mainState, "absent")
	wantCode(t, err, CodeNoRemote)
}

func TestMirrorRemoteIsRefused(t *testing.T) {
	for _, v := range []string{"true", "yes", "1"} {
		f := newConfigFixture(t, "")
		_, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n\tmirror = "+v+"\n", mainState, "origin")
		wantCode(t, err, CodeMirrorRemote)
	}
	f := newConfigFixture(t, "")
	if _, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n\tmirror = false\n", mainState, "origin"); err != nil {
		t.Errorf("mirror = false refused: %v", err)
	}
}

func TestMultiplePushURLsIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	_, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n\tpushurl = https://a.example.com/r.git\n\tpushurl = https://b.example.com/r.git\n", mainState, "origin")
	wantCode(t, err, CodeMultiplePushURLs)
	// Two urls and no pushurl: git pushes to both.
	f = newConfigFixture(t, "")
	_, err = planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n\turl = https://example.com/s.git\n", mainState, "origin")
	wantCode(t, err, CodeMultiplePushURLs)
	// One pushurl overrides two urls.
	f = newConfigFixture(t, "")
	_, err = planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n\turl = https://example.com/s.git\n\tpushurl = https://example.com/r.git\n", mainState, "origin")
	if err != nil {
		t.Errorf("one pushurl refused: %v", err)
	}
}

func TestPushURLAndPushInsteadOfAreTheEffectiveURL(t *testing.T) {
	// A pushurl equal to the fetch URL after rewriting.
	f := newConfigFixture(t, "")
	p, err := planOf(t, f, "[url \"https://real.example.com/\"]\n\tinsteadOf = short:\n[remote \"origin\"]\n\turl = https://real.example.com/r.git\n\tpushurl = short:r.git\n", mainState, "origin")
	if err != nil {
		t.Fatal(err)
	}
	if p.PushURL.WithUserInfo() != "https://real.example.com/r.git" {
		t.Errorf("push URL = %q", p.PushURL)
	}
	if got := strings.TrimSpace(f.git(t, "remote", "get-url", "--push", "origin")); got != p.PushURL.WithUserInfo() {
		t.Errorf("git says %q, plan %q", got, p.PushURL)
	}
	// pushInsteadOf alone makes the endpoints differ: the refusal shows both effective URLs.
	f = newConfigFixture(t, "")
	_, err = planOf(t, f, "[url \"ssh://git@example.com/\"]\n\tpushInsteadOf = https://example.com/\n[remote \"origin\"]\n\turl = https://example.com/r.git\n", mainState, "origin")
	wantCode(t, err, CodeSplitEndpoints)
	var se *SplitEndpointsError
	if !errors.As(err, &se) || se.Plan.FetchURL.WithUserInfo() != "https://example.com/r.git" || se.Plan.PushURL.WithUserInfo() != "ssh://git@example.com/r.git" {
		t.Fatalf("err = %v", err)
	}
	if got := strings.TrimSpace(f.git(t, "remote", "get-url", "--push", "origin")); got != se.Plan.PushURL.WithUserInfo() {
		t.Errorf("git says %q, plan %q", got, se.Plan.PushURL)
	}
}

func TestInsteadOfRewritesBothEndpoints(t *testing.T) {
	f := newConfigFixture(t, "")
	p, err := planOf(t, f, "[url \"https://real.example.com/\"]\n\tinsteadOf = short:\n[remote \"origin\"]\n\turl = short:r.git\n", mainState, "origin")
	if err != nil {
		t.Fatal(err)
	}
	if p.FetchURL != "https://real.example.com/r.git" || p.PushURL != p.FetchURL {
		t.Errorf("plan = %+v", p)
	}
	if got := strings.TrimSpace(f.git(t, "remote", "get-url", "origin")); got != string(p.FetchURL) {
		t.Errorf("git says %q", got)
	}
}

func TestSplitEndpointsFromPushURL(t *testing.T) {
	f := newConfigFixture(t, "")
	_, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n\tpushurl = https://example.com/other.git\n", mainState, "origin")
	wantCode(t, err, CodeSplitEndpoints)
	if !strings.Contains(err.Error(), "https://example.com/other.git") {
		t.Errorf("the refusal does not show the push URL: %v", err)
	}
}

func TestResolvedURLRewrittenAgainIsConfigRefused(t *testing.T) {
	f := newConfigFixture(t, "[url \"ssh://git@host/\"]\n\tinsteadOf = host:\n[url \"https://host/\"]\n\tinsteadOf = ssh://git@host/\n")
	_, err := planOf(t, f, "[remote \"origin\"]\n\turl = host:r.git\n", mainState, "origin")
	wantCode(t, err, CodeConfigRefused)
}

func TestUserInfoIsGivenWithoutIt(t *testing.T) {
	f := newConfigFixture(t, "")
	p, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://alice:s3cret@example.com/r.git\n", mainState, "origin")
	if err != nil {
		t.Fatal(err)
	}
	if p.FetchURL.WithUserInfo() != "https://alice:s3cret@example.com/r.git" {
		t.Errorf("full form = %q", p.FetchURL.WithUserInfo())
	}
	for _, s := range []string{p.FetchURL.WithoutUserInfo(), p.PushURL.String(), p.FetchURL.String()} {
		if s != "https://example.com/r.git" {
			t.Errorf("displayed form = %q", s)
		}
	}
	if strings.Contains(p.Hash(), "s3cret") {
		t.Error("hash shows the secret")
	}
}

func TestWithoutUserInfoForms(t *testing.T) {
	for in, want := range map[string]string{
		"https://u:p@h/a@b":   "https://h/a@b",
		"https://u@h:8443/p":  "https://h:8443/p",
		"https://h/p":         "https://h/p",
		"ssh://git@h/p":       "ssh://h/p",
		"git@h:o/r.git":       "git@h:o/r.git",
		"/srv/repo":           "/srv/repo",
		"https://h/p?x=a@b":   "https://h/p?x=a@b",
		"https://u:p@h/p#f@x": "https://h/p#f@x",
		"https://a@b@h/p":     "https://h/p",
	} {
		if got := Endpoint(in).WithoutUserInfo(); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestPlanHashCoversEveryValueAndTheEvidence(t *testing.T) {
	base := Plan{Identity: "/r/.git", SourceBranch: "refs/heads/main", SourceTip: "t", Remote: "origin",
		FetchURL: "https://h/r", PushURL: "https://h/r", DestinationRef: "refs/heads/main", HasUpstream: true}
	seen := map[string]string{"base": base.Hash()}
	if base.Hash() != seen["base"] {
		t.Fatal("hash is not deterministic")
	}
	vary := map[string]func(*Plan){
		"identity": func(p *Plan) { p.Identity = "/x/.git" },
		"branch":   func(p *Plan) { p.SourceBranch = "refs/heads/dev" },
		"tip":      func(p *Plan) { p.SourceTip = "u" },
		"remote":   func(p *Plan) { p.Remote = "up" },
		"fetch":    func(p *Plan) { p.FetchURL = "https://h/s" },
		"push":     func(p *Plan) { p.PushURL = "https://h/s" },
		"dest":     func(p *Plan) { p.DestinationRef = "refs/heads/dev" },
		"upstream": func(p *Plan) { p.HasUpstream = false },
	}
	for name, f := range vary {
		p := base
		f(&p)
		h := p.Hash()
		for other, o := range seen {
			if h == o {
				t.Errorf("%s hashes as %s", name, other)
			}
		}
		seen[name] = h
	}
	a, err := base.HashWithEvidence(PushEvidence{FetchNumber: 1, DestinationCommit: "c"})
	if err != nil {
		t.Fatal(err)
	}
	for name, e := range map[string]PushEvidence{
		"number": {FetchNumber: 2, DestinationCommit: "c"},
		"commit": {FetchNumber: 1, DestinationCommit: "d"},
		"absent": {FetchNumber: 1, DestinationAbsent: true},
	} {
		b, err := base.HashWithEvidence(e)
		if err != nil || b == a || b == base.Hash() {
			t.Errorf("%s: %v %v", name, b == a, err)
		}
	}
	if a == base.Hash() {
		t.Error("evidence does not change the hash")
	}
	for _, e := range []PushEvidence{{}, {FetchNumber: 1}, {FetchNumber: 1, DestinationCommit: "c", DestinationAbsent: true}} {
		if _, err := base.HashWithEvidence(e); err == nil {
			t.Errorf("evidence %+v accepted", e)
		}
	}
}

func TestDetachedAndUnbornHaveNoPlan(t *testing.T) {
	c := &Captured{}
	if _, err := ResolvePlan(c, &Repository{}, State{Detached: true, Tip: "t"}, "origin"); err == nil {
		t.Error("detached")
	}
	_, err := ResolvePlan(c, &Repository{}, State{UnbornBranch: true, Branch: "refs/heads/main"}, "origin")
	wantCode(t, err, CodeUnbornBranch)
}

func TestPlanSubsectionsAreCaseSensitive(t *testing.T) {
	f := newConfigFixture(t, "")
	_, err := planOf(t, f, "[remote \"Origin\"]\n\turl = https://example.com/r.git\n", mainState, "origin")
	wantCode(t, err, CodeNoRemote)

	f = newConfigFixture(t, "")
	_, err = planOf(t, f, "[remote \"Origin\"]\n\turl = https://example.com/a.git\n[remote \"origin\"]\n\turl = https://example.com/r.git\n\tpushurl = https://example.com/r.git\n", mainState, "origin")
	if err != nil {
		t.Errorf("differently cased remotes were combined: %v", err)
	}

	f = newConfigFixture(t, "")
	p, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n[branch \"Main\"]\n\tremote = other\n\tmerge = refs/heads/trunk\n", mainState, "origin")
	if err != nil || p.HasUpstream || p.Remote != "origin" {
		t.Errorf("plan = %+v, err = %v", p, err)
	}
}

func TestPlanEmptyURLValueClearsTheList(t *testing.T) {
	const head = "[remote \"origin\"]\n"
	const a, b = "\turl = https://example.com/a.git\n", "\turl = https://example.com/b.git\n"
	for name, tc := range map[string]struct {
		config string
		code   Code
		url    string
	}{
		"empty alone":      {head + "\turl =\n", CodeNoRemote, ""},
		"cleared":          {head + a + "\turl =\n", CodeNoRemote, ""},
		"cleared then new": {head + a + "\turl =\n" + b, "", "https://example.com/b.git"},
		"cleared pushurl":  {head + a + "\tpushurl = https://example.com/x.git\n\tpushurl =\n", "", "https://example.com/a.git"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newConfigFixture(t, "")
			p, err := planOf(t, f, tc.config, mainState, "origin")
			if tc.code != "" {
				wantCode(t, err, tc.code)
				return
			}
			if err != nil || p.FetchURL.WithUserInfo() != tc.url || p.PushURL.WithUserInfo() != tc.url {
				t.Errorf("plan = %+v, err = %v", p, err)
			}
		})
	}
}

func TestPlanPushInsteadOfToItselfStillSelectsTheURL(t *testing.T) {
	f := newConfigFixture(t, "")
	p, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://a.example.com/r.git\n\turl = https://b.example.com/r.git\n[url \"https://a.example.com/\"]\n\tpushInsteadOf = https://a.example.com/\n", mainState, "origin")
	if err != nil || p.PushURL.WithUserInfo() != "https://a.example.com/r.git" {
		t.Errorf("plan = %+v, err = %v", p, err)
	}
}

func TestPlanRefusesMergeRefsGitRejects(t *testing.T) {
	for _, merge := range []string{"refs/heads/bad.lock", "refs/heads/foo/", "refs/heads//foo", "refs/heads/.foo", "refs/heads/foo."} {
		f := newConfigFixture(t, "")
		_, err := planOf(t, f, "[remote \"up\"]\n\turl = https://example.com/u.git\n[branch \"main\"]\n\tremote = up\n\tmerge = "+merge+"\n", mainState, "origin")
		var re *RefusedError
		if !errors.As(err, &re) || re.Code != CodeConfigRefused || re.Key != "branch.main.merge" {
			t.Errorf("%s: err = %v", merge, err)
		}
	}
}

func TestPlanRefusesALocalUpstream(t *testing.T) {
	f := newConfigFixture(t, "")
	_, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n[branch \"main\"]\n\tremote = .\n\tmerge = refs/heads/trunk\n", mainState, "origin")
	var re *RefusedError
	if !errors.As(err, &re) || re.Code != CodeConfigRefused || re.Key != "branch.main.remote" {
		t.Errorf("err = %v", err)
	}
}

func TestPlanUpstreamNeedsRemoteAndMerge(t *testing.T) {
	f := newConfigFixture(t, "")
	p, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://example.com/r.git\n[remote \"up\"]\n\turl = https://example.com/u.git\n[branch \"main\"]\n\tremote = up\n", mainState, "origin")
	if err != nil || p.HasUpstream || p.Remote != "origin" || p.DestinationRef != "refs/heads/main" {
		t.Errorf("plan = %+v, err = %v", p, err)
	}
}

func TestPlanUpstreamUsesTheFirstMergeValue(t *testing.T) {
	f := newConfigFixture(t, "")
	p, err := planOf(t, f, "[remote \"up\"]\n\turl = https://example.com/u.git\n[branch \"main\"]\n\tremote = up\n\tmerge = refs/heads/first\n\tmerge = refs/heads/second\n", mainState, "origin")
	if err != nil || p.DestinationRef != "refs/heads/first" {
		t.Errorf("plan = %+v, err = %v", p, err)
	}
}

func TestPlanRefusesAMergeThatIsNotABranch(t *testing.T) {
	f := newConfigFixture(t, "")
	_, err := planOf(t, f, "[remote \"up\"]\n\turl = https://example.com/u.git\n[branch \"main\"]\n\tremote = up\n\tmerge = trunk\n", mainState, "origin")
	var re *RefusedError
	if !errors.As(err, &re) || re.Code != CodeConfigRefused || re.Key != "branch.main.merge" {
		t.Errorf("err = %v", err)
	}
}

func TestPlanPushInsteadOfCountsOnlyTheUrlsItRewrites(t *testing.T) {
	f := newConfigFixture(t, "")
	_, err := planOf(t, f, "[remote \"origin\"]\n\turl = https://a.example.com/r.git\n\turl = https://b.example.com/r.git\n[url \"ssh://git@a.example.com/\"]\n\tpushInsteadOf = https://a.example.com/\n", mainState, "origin")
	var se *SplitEndpointsError
	if !errors.As(err, &se) {
		t.Errorf("err = %v, want split_endpoints", err)
	}
}
