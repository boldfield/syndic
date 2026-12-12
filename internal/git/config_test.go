package git

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// configFixture is a repository in a temporary directory, with the operator's home and system
// configuration in the same area.
type configFixture struct {
	r       *Runner
	tree    string
	home    string
	gitFile string // the repository's configuration file
}

func newConfigFixture(t *testing.T, globalConfig string) *configFixture {
	t.Helper()
	return newConfigFixtureOf(t, globalConfig, "")
}

// newConfigFixtureOf is newConfigFixture with the repository made under the named object format
// ("sha1" or "sha256"); "" is git's default.
func newConfigFixtureOf(t *testing.T, globalConfig, objectFormat string) *configFixture {
	t.Helper()
	home := isolate(t)
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	bin, _ = filepath.Abs(bin)
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(globalConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	tree := t.TempDir()
	initArgs := []string{"init", "-q"}
	if objectFormat != "" {
		initArgs = append(initArgs, "--object-format="+objectFormat)
	}
	init := exec.Command(bin, append(initArgs, tree)...)
	// The repository is made under the temporary area alone: no ambient git variable, and no
	// system or user configuration (a template directory there would shape the repository).
	init.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull,
	}
	if out, err := init.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	r, err := NewRunner(Config{
		Binary: bin, WorkTree: tree, Path: os.Getenv("PATH"),
		OperatorHome: home, SystemConfig: filepath.Join(home, "gitconfig-system"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return &configFixture{r: r, tree: tree, home: home, gitFile: filepath.Join(tree, ".git", "config")}
}

func (f *configFixture) appendRepoConfig(t *testing.T, text string) {
	t.Helper()
	fh, err := os.OpenFile(f.gitFile, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fh.Close() }()
	if _, err := fh.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func (f *configFixture) capture(t *testing.T) *Captured {
	t.Helper()
	c, err := f.r.Capture(context.Background(), 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (f *configFixture) run(t *testing.T, args ...string) (Outcome, error) {
	t.Helper()
	c := Command{Name: "config"}
	for _, a := range args {
		if strings.HasPrefix(a, "--") {
			c.Flags = append(c.Flags, a)
		} else {
			c.Operands = append(c.Operands, a)
		}
	}
	return f.r.Run(context.Background(), c, 30*time.Second)
}

func requireRefused(t *testing.T, err error, file string) {
	t.Helper()
	var re *RefusedError
	if !errors.As(err, &re) || re.Code != CodeConfigRefused {
		t.Fatalf("err = %v, want config_refused", err)
	}
	if file != "" && re.File != file {
		t.Errorf("refused file = %q, want %q", re.File, file)
	}
}

func TestCaptureRecordsOriginsAndEveryFileInEffect(t *testing.T) {
	f := newConfigFixture(t, "[user]\n\tname = Operator\n")
	inc := filepath.Join(f.home, "included")
	if err := os.WriteFile(inc, []byte("[credential]\n\thelper = from-include\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.appendRepoConfig(t, "[include]\n\tpath = "+inc+"\n")
	c := f.capture(t)

	origins := map[string]string{}
	for _, e := range c.Entries {
		origins[e.Key+"="+e.Value] = e.Origin + "|" + e.Scope
	}
	if got := origins["user.name=Operator"]; got != filepath.Join(f.home, ".gitconfig")+"|global" {
		t.Errorf("user.name origin = %q", got)
	}
	if got := origins["credential.helper=from-include"]; got != inc+"|local" {
		t.Errorf("included value origin = %q", got)
	}
	has := func(p string) bool {
		for _, x := range c.Files {
			if x == p {
				return true
			}
		}
		return false
	}
	for _, p := range []string{f.gitFile, filepath.Join(f.home, ".gitconfig"), inc} {
		if !has(p) {
			t.Errorf("file %s is not among the files in effect: %v", p, c.Files)
		}
	}
	if err := c.Verify(); err != nil {
		t.Errorf("fresh capture does not verify: %v", err)
	}
}

func TestOperationFileHoldsOnlyWhatTheDeltaUses(t *testing.T) {
	f := newConfigFixture(t, `[user]
	name = Operator
	email = op@example.com
	signingkey = ABCD
[gpg]
	format = ssh
[gpg "ssh"]
	program = /usr/bin/ssh-keygen
[core]
	sshCommand = ssh -i key
	autocrlf = input
	pager = evil
[url "git@host:"]
	insteadOf = https://host/
[credential]
	helper = store
[credential "https://host"]
	helper = "quoted \"helper\""
[alias]
	co = checkout
[core]
	fsmonitor = /bin/evil
`)
	f.appendRepoConfig(t, "[credential]\n\thelper = repo-helper\n")
	c := f.capture(t)
	body := string(c.OperationFile())
	for _, want := range []string{"Operator", "op@example.com", "ABCD", "ssh-keygen", "ssh -i key", "autocrlf", "git@host:", "store", `\"helper\"`} {
		if !strings.Contains(body, want) {
			t.Errorf("operation file lacks %q:\n%s", want, body)
		}
	}
	for _, bad := range []string{"evil", "checkout", "fsmonitor", "pager", "repo-helper"} {
		if strings.Contains(body, bad) {
			t.Errorf("operation file holds %q:\n%s", bad, body)
		}
	}
	// What was written is what git reads back.
	if err := f.r.Adopt(c); err != nil {
		t.Fatal(err)
	}
	// The value is in the file and passed again explicitly (the table of keys); the one in effect
	// is the last.
	out, err := f.run(t, "--get", "credential.https://host.helper")
	if err != nil || out.ExitCode != 0 || strings.TrimSpace(string(out.Stdout)) != `quoted "helper"` {
		t.Errorf("helper read back: %v %+v %s", err, out, out.Stdout)
	}
}

func TestOperationFileReplacesSystemAndUserConfiguration(t *testing.T) {
	f := newConfigFixture(t, "[user]\n\tname = Operator\n[alias]\n\tco = checkout\n")
	c := f.capture(t)
	if err := f.r.Adopt(c); err != nil {
		t.Fatal(err)
	}
	out, err := f.run(t, "--list", "--show-origin")
	if err != nil {
		t.Fatal(err)
	}
	s := string(out.Stdout)
	if !strings.Contains(s, "Operator") || strings.Contains(s, "alias.co") {
		t.Errorf("effective configuration:\n%s", s)
	}
	if strings.Contains(s, filepath.Join(f.home, ".gitconfig")) {
		t.Errorf("the user's own file is still read:\n%s", s)
	}
}

func TestCredentialHelperAtCaptureIsPassedOnce(t *testing.T) {
	f := newConfigFixture(t, "[credential]\n\thelper = from-user\n")
	f.appendRepoConfig(t, "[credential]\n\thelper = from-repo\n")
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatal(err)
	}
	out, err := f.run(t, "--get-all", "credential.helper")
	if err != nil || out.ExitCode != 0 {
		t.Fatalf("%v %+v", err, out)
	}
	if got := effectiveList(out.Stdout); len(got) != 2 || got[0] != "from-user" || got[1] != "from-repo" {
		t.Errorf("helpers = %v, want each once", got)
	}
}

// effectiveList is a list key as git reads it from the output of "config --get-all": an empty
// value empties the list, and a value the explicit configuration passes again after that reset is
// read once.
func effectiveList(out []byte) []string {
	var got []string
	for _, v := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		if v == "" {
			got = nil
			continue
		}
		got = append(got, v)
	}
	return got
}

func TestSecondCredentialHelperAfterCaptureIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	f.appendRepoConfig(t, "[credential]\n\thelper = first\n")
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.run(t, "--get-all", "credential.helper"); err != nil {
		t.Fatalf("before the change: %v", err)
	}
	f.appendRepoConfig(t, "[credential]\n\thelper = second\n")
	_, err := f.run(t, "--get-all", "credential.helper")
	requireRefused(t, err, f.gitFile)
}

func TestFileThatDidNotExistAtCaptureIsRefusedWhenCreated(t *testing.T) {
	f := newConfigFixture(t, "")
	inc := filepath.Join(f.home, "later")
	f.appendRepoConfig(t, "[include]\n\tpath = "+inc+"\n")
	c := f.capture(t)
	if err := os.WriteFile(inc, []byte("[credential]\n\thelper = late\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	requireRefused(t, c.Verify(), inc)
}

func TestAttributesFileChangeAfterCaptureIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	info := filepath.Join(f.tree, ".git", "info")
	if err := os.MkdirAll(info, 0o755); err != nil {
		t.Fatal(err)
	}
	attrs := filepath.Join(info, "attributes")
	if err := os.WriteFile(attrs, []byte("*.txt text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(attrs, []byte("*.txt filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := f.run(t, "--list")
	requireRefused(t, err, attrs)
}

func TestNamedAttributesFileChangeAfterCaptureIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	named := filepath.Join(f.home, "my-attributes")
	if err := os.WriteFile(named, []byte("*.txt text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.appendRepoConfig(t, "[core]\n\tattributesFile = "+named+"\n")
	c := f.capture(t)
	if err := os.WriteFile(named, []byte("*.txt filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	requireRefused(t, c.Verify(), named)
}

func TestResolvedURLRewrittenAgainIsRefused(t *testing.T) {
	f := newConfigFixture(t, `[url "ssh://git@host/"]
	insteadOf = host:
[url "https://host/"]
	pushInsteadOf = ssh://git@host/
`)
	c := f.capture(t)
	if rewritten, changed := c.ResolvedURLRewrite("host:repo", false); !changed || rewritten != "ssh://git@host/repo" {
		t.Errorf("fetch rewrite = %q, %v", rewritten, changed)
	}
	if err := c.CheckResolvedURL("ssh://git@host/repo", false); err != nil {
		t.Errorf("a fetch URL that only a push rule matches is refused: %v", err)
	}
	err := c.CheckResolvedURL("ssh://git@host/repo", true)
	var re *RefusedError
	if !errors.As(err, &re) || re.Code != CodeConfigRefused || re.Key != "url.https://host/.pushinsteadof" {
		t.Errorf("push of a URL the configuration would rewrite again: %v", err)
	}
	if err := c.CheckResolvedURL("https://host/repo", true); err != nil {
		t.Errorf("a URL nothing matches is refused: %v", err)
	}
}

func TestLongestInsteadOfPrefixWins(t *testing.T) {
	c := &Captured{Entries: []ConfigEntry{
		{Key: "url.A/.insteadof", Value: "x:", HasValue: true},
		{Key: "url.B/.insteadof", Value: "x:y/", HasValue: true},
	}}
	if got, _ := c.ResolvedURLRewrite("x:y/z", false); got != "B/z" {
		t.Errorf("rewrite = %q", got)
	}
}

func TestPlainRunnerIsUnchanged(t *testing.T) {
	s := &recordingStarter{}
	r, _ := newTestRunner(t, s, nil)
	if _, err := r.Run(context.Background(), Command{Name: "status"}, time.Second); err != nil {
		t.Fatal(err)
	}
	if got := envMap(s.got[0].Env)["GIT_CONFIG_GLOBAL"]; got != os.DevNull {
		t.Errorf("GIT_CONFIG_GLOBAL = %q without a capture", got)
	}
}

// configChangingStarter changes the repository's configuration when the process is started, which
// is after the comparison that Run makes.
type configChangingStarter struct {
	file string
	text string
}

func (s configChangingStarter) Start(ctx context.Context, p Process) (Outcome, error) {
	fh, err := os.OpenFile(s.file, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return Outcome{}, err
	}
	_, werr := fh.WriteString(s.text)
	_ = fh.Close()
	if werr != nil {
		return Outcome{}, werr
	}
	return ExecStarter{}.Start(ctx, p)
}

// TestKnownResidualConfigChangedAfterComparison is a known residual, not a pass: the hash check
// narrows the chance that the configuration changed and does not enforce it. A change made after
// the comparison and before git reads its files is not seen (v14 section 8, "The window that
// remains"; section 15, O6).
func TestKnownResidualConfigChangedAfterComparison(t *testing.T) {
	f := newConfigFixture(t, "")
	f.r.starter = configChangingStarter{file: f.gitFile, text: "[credential]\n\thelper = added-in-the-window\n"}
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatal(err)
	}
	out, err := f.run(t, "--get-all", "credential.helper")
	if err != nil {
		t.Fatalf("the comparison refused, but the window is after it: %v", err)
	}
	if !strings.Contains(string(out.Stdout), "added-in-the-window") {
		t.Fatalf("git did not read the changed file: %s", out.Stdout)
	}
	t.Log("KNOWN RESIDUAL: configuration changed after the comparison was used by git")
	// The next process compares again and sees it.
	_, err = f.run(t, "--list")
	requireRefused(t, err, f.gitFile)
}

// attributesAfterAdopt runs a real git process after Adopt and returns what check-attr prints.
func attributesAfterAdopt(t *testing.T, f *configFixture) string {
	t.Helper()
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatal(err)
	}
	out, err := f.r.Run(context.Background(), Command{Name: "check-attr", Flags: []string{"--all"}, Operands: []string{"a.txt"}}, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return string(out.Stdout)
}

func TestHomeRelativeAttributesFileStillAppliesAfterAdopt(t *testing.T) {
	f := newConfigFixture(t, "[core]\n\tattributesFile = ~/attrs\n")
	if err := os.WriteFile(filepath.Join(f.home, "attrs"), []byte("*.txt foo=bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := attributesAfterAdopt(t, f); !strings.Contains(got, "foo: bar") {
		t.Errorf("check-attr = %q, want foo: bar", got)
	}
}

func TestRepositoryLocalHomeRelativeAttributesFileStillAppliesAfterAdopt(t *testing.T) {
	f := newConfigFixture(t, "")
	if err := os.WriteFile(filepath.Join(f.home, "attrs"), []byte("*.txt foo=bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.appendRepoConfig(t, "[core]\n\tattributesFile = ~/attrs\n")
	if got := attributesAfterAdopt(t, f); !strings.Contains(got, "foo: bar") {
		t.Errorf("check-attr = %q, want foo: bar", got)
	}
}

func TestRelativeAttributesFileOutsideTheTreeStillAppliesAfterAdopt(t *testing.T) {
	f := newConfigFixture(t, "")
	attrs := filepath.Join(filepath.Dir(f.tree), filepath.Base(f.tree)+"-attrs")
	if err := os.WriteFile(attrs, []byte("*.txt foo=bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(attrs) })
	if err := os.WriteFile(filepath.Join(f.home, ".gitconfig"), []byte("[core]\n\tattributesFile = ../"+filepath.Base(attrs)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := f.capture(t)
	if !slices.Contains(c.AttributeFiles, attrs) {
		t.Errorf("attribute files = %v, want %s among them", c.AttributeFiles, attrs)
	}
	if got := attributesAfterAdopt(t, f); !strings.Contains(got, "foo: bar") {
		t.Errorf("check-attr = %q, want foo: bar", got)
	}
	if err := os.WriteFile(attrs, []byte("*.txt filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := f.run(t, "--list")
	requireRefused(t, err, attrs)
}

func TestDefaultAttributesFileStillAppliesAfterAdopt(t *testing.T) {
	f := newConfigFixture(t, "")
	dir := filepath.Join(f.home, ".config", "git")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "attributes"), []byte("*.txt foo=bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := attributesAfterAdopt(t, f); !strings.Contains(got, "foo: bar") {
		t.Errorf("check-attr = %q, want foo: bar", got)
	}
}

func TestHomeRelativePathsAreResolvedInTheOperationFile(t *testing.T) {
	f := newConfigFixture(t, "[core]\n\tsshCommand = ssh -i ~/.ssh/key\n[user]\n\tsigningKey = ~/.ssh/sign.pub\n")
	got := string(f.capture(t).OperationFile())
	for _, want := range []string{"ssh -i " + f.home + "/.ssh/key", f.home + "/.ssh/sign.pub"} {
		if !strings.Contains(got, want) {
			t.Errorf("operation file lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "~/") {
		t.Errorf("operation file still holds ~/:\n%s", got)
	}
}

func TestUserHomeAttributesFileStillAppliesAfterAdoptAndIsHashed(t *testing.T) {
	// Git itself expands "~user" while it reads the configuration, so the user must exist; the
	// lookup maps the current user to a temporary home, which no git process would find.
	u, err := user.Current()
	if err != nil || u.Username == "" || strings.Contains(u.Username, "/") {
		t.Skip("no current user to name")
	}
	f := newConfigFixture(t, "[core]\n\tattributesFile = ~"+u.Username+"/attrs\n")
	friend := t.TempDir()
	saved := lookupUserHome
	lookupUserHome = func(name string) (string, error) {
		if name != u.Username {
			return "", errors.New("no such user")
		}
		return friend, nil
	}
	t.Cleanup(func() { lookupUserHome = saved })
	attrs := filepath.Join(friend, "attrs")
	if err := os.WriteFile(attrs, []byte("*.txt foo=bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c := f.capture(t); !slices.Contains(c.AttributeFiles, attrs) {
		t.Errorf("attribute files = %v, want %s among them", c.AttributeFiles, attrs)
	}
	if got := attributesAfterAdopt(t, f); !strings.Contains(got, "foo: bar") {
		t.Errorf("check-attr = %q, want foo: bar", got)
	}
	if err := os.WriteFile(attrs, []byte("*.txt filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = f.run(t, "--list")
	requireRefused(t, err, attrs)
}

func TestExpandUserPathFollowsGit(t *testing.T) {
	saved := lookupUserHome
	lookupUserHome = func(name string) (string, error) {
		if name != "friend" {
			return "", errors.New("no such user")
		}
		return "/homes/friend", nil
	}
	t.Cleanup(func() { lookupUserHome = saved })
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"~/a", "/op/a", true},
		{"~", "/op", true},
		{"~friend/a", "/homes/friend/a", true},
		{"~friend", "/homes/friend", true},
		{"~nobody/a", "", false},
		{"/abs/a", "/abs/a", true},
		{"rel/a", "rel/a", true},
	} {
		got, ok := expandUserPath(tc.in, "/op")
		if got != tc.want || ok != tc.ok {
			t.Errorf("expandUserPath(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestUserHomeLookupIsTheSystemsByDefault(t *testing.T) {
	u, err := user.Current()
	if err != nil || u.Username == "" || u.HomeDir == "" || strings.Contains(u.Username, "/") {
		t.Skip("no current user to look up")
	}
	got, ok := expandUserPath("~"+u.Username+"/attrs", "/op")
	if !ok || got != filepath.Join(u.HomeDir, "attrs") {
		t.Errorf("expandUserPath = %q, %v; want %q", got, ok, filepath.Join(u.HomeDir, "attrs"))
	}
}

// TestSystemAttributesFileIsNotRead: the system attributes file is not among the files the capture
// hashes, so no process may read it; a change to it after the capture can then affect nothing.
// The file's location is compiled into git and lies outside the temporary area, so the test does
// not write it: it asserts the variable that turns it off, and, where git can report the file it
// would read (git var GIT_ATTR_SYSTEM, git 2.42 and later), that git reports none under the
// runner's environment.
func TestSystemAttributesFileIsNotRead(t *testing.T) {
	f := newConfigFixture(t, "")
	before := envMap(f.r.environment())
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatal(err)
	}
	after := envMap(f.r.environment())
	for name, env := range map[string]map[string]string{"before Adopt": before, "after Adopt": after} {
		if env["GIT_ATTR_NOSYSTEM"] != "1" {
			t.Errorf("%s: GIT_ATTR_NOSYSTEM = %q, want 1", name, env["GIT_ATTR_NOSYSTEM"])
		}
	}
	systemAttributes := func(env map[string]string) (string, bool) {
		var flat []string
		for k, v := range env {
			flat = append(flat, k+"="+v)
		}
		cmd := exec.Command(f.r.binary, "var", "GIT_ATTR_SYSTEM")
		cmd.Dir, cmd.Env = f.tree, flat
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err == nil
	}
	enabled := maps.Clone(after)
	delete(enabled, "GIT_ATTR_NOSYSTEM")
	if path, ok := systemAttributes(enabled); !ok || path == "" {
		t.Log("this git cannot report its system attributes file; the variable alone is asserted")
		return
	}
	if path, ok := systemAttributes(after); ok || path != "" {
		t.Errorf("git var GIT_ATTR_SYSTEM under the runner's environment = %q, want none", path)
	}
}
