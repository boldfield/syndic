package git

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// fixtureFiles are the files of the ignore fixture: negations, directory patterns, anchored
// patterns, wildcards, escapes and nested files, with the .gitignore files that govern them.
var fixtureFiles = map[string]string{
	".gitignore":          "# a comment\n*.log\n!keep.log\n/build\ntmp/\n**/cache\ndocs/**/draft.md\nsecret?.txt\n[ab]x.dat\n\\#hash\n\\!bang\nspace\\ \ntrail   \nlead/*.o\nout/**\n!out/keep\n*.tmp\r\nmid**dle\n",
	"sub/.gitignore":      "!*.log\n/only-here\nnested/\n*.bak\n!important.bak\n",
	"sub/deep/.gitignore": "*.md\n!README.md\n",
	"vendor/.gitignore":   "*\n!.gitignore\n!keepme/\n",
	"info-exclude":        "from-exclude.txt\n",
	"global-excludes":     "from-global.txt\n!sub/from-global.txt\n",
}

var fixturePaths = []string{
	"a.log", "keep.log", "x/a.log", "x/keep.log", "build/out.o", "y/build", "x/build/y",
	"tmp/a", "y/tmp", "x/tmp/b", "cache", "x/cache", "x/y/cache/z", "docs/draft.md",
	"docs/a/b/draft.md", "docs/a/draft.md.bak", "secretA.txt", "secret.txt", "secretAB.txt",
	"ax.dat", "bx.dat", "cx.dat", "#hash", "!bang", "space ", "space", "trail", "trail   ",
	"lead/a.o", "x/lead/a.o", "lead/sub/a.o", "out/a", "out/keep", "out/d/keep", "y/out", "a.tmp",
	"middle", "midXYdle", "mid/dle", "sub/a.log", "sub/keep.log", "sub/only-here",
	"sub/x/only-here", "sub/y/nested", "sub/nested/f", "sub/x/nested/f", "sub/a.bak",
	"sub/important.bak", "sub/deep/a.md", "sub/deep/README.md", "sub/deep/x/README.md",
	"sub/deep/x/b.md", "sub/cache", "vendor/a", "vendor/.gitignore", "vendor/keepme/f",
	"vendor/other/f", "from-exclude.txt", "x/from-exclude.txt", "from-global.txt",
	"sub/from-global.txt", "plain.txt", "sub/plain.txt",
}

// writeFixture writes the fixture's files and directories under dir.
func writeFixture(t *testing.T, dir string, paths []string) {
	t.Helper()
	for _, p := range paths {
		full := filepath.Join(dir, p)
		if strings.HasSuffix(p, "/") {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(full); err == nil {
			continue
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// checkIgnore asks git which of the paths, relative to dir, it ignores, ignoring the index.
func checkIgnore(t *testing.T, dir, excludesFile string, paths []string) map[string]bool {
	t.Helper()
	cmd := exec.Command("git", "-c", "core.excludesFile="+excludesFile, "check-ignore", "--no-index", "--stdin", "-z")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			t.Fatalf("git check-ignore: %v\n%s", err, errb.String())
		}
	}
	got := map[string]bool{}
	for _, p := range strings.Split(out.String(), "\x00") {
		if p != "" {
			got[p] = true
		}
	}
	return got
}

// isDirPath reports whether some other path of the fixture lies under p.
func isDirPath(p string, all []string) bool {
	for _, o := range all {
		if strings.HasPrefix(o, p+"/") {
			return true
		}
	}
	return false
}

func TestIgnoreEvaluationAgreesWithGitCheckIgnore(t *testing.T) {
	isolate(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	repo := t.TempDir()
	rawGit(t, repo, "init", "-q")
	areas := t.TempDir()
	excludesFile := filepath.Join(areas, "global-excludes")
	var sources []IgnoreSource
	for _, dir := range []string{"sub/deep", "sub", "vendor", ""} {
		name := ignoreFileName(dir)
		sources = append(sources, IgnoreSource{Dir: dir, Data: []byte(fixtureFiles[name]), Origin: OriginView})
		if err := os.MkdirAll(filepath.Join(repo, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, name), []byte(fixtureFiles[name]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte(fixtureFiles["info-exclude"]), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(excludesFile, []byte(fixtureFiles["global-excludes"]), 0o644); err != nil {
		t.Fatal(err)
	}
	sources = append(sources,
		IgnoreSource{Data: []byte(fixtureFiles["info-exclude"]), Origin: OriginExclude},
		IgnoreSource{Data: []byte(fixtureFiles["global-excludes"]), Origin: OriginExcludesFile})
	writeFixture(t, repo, fixturePaths)

	var counted int
	ig, err := NewIgnores(context.Background(), sources, func(n int) error { counted += n; return nil })
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	for _, s := range sources {
		want += len(s.Data)
	}
	if counted != want {
		t.Errorf("counted %d bytes of rules, want %d", counted, want)
	}

	// Git is asked about every path and every directory that holds one.
	var queries []string
	seen := map[string]bool{}
	for _, p := range fixturePaths {
		queries = append(queries, p)
		for i := 0; i < len(p); i++ {
			if p[i] == '/' && !seen[p[:i]] {
				seen[p[:i]] = true
				queries = append(queries, p[:i])
			}
		}
	}
	sort.Strings(queries)
	gitSays := checkIgnore(t, repo, excludesFile, queries)
	for _, q := range queries {
		got, err := ig.Ignored(context.Background(), q, isDirPath(q, fixturePaths))
		if err != nil {
			t.Fatal(err)
		}
		if got != gitSays[q] {
			t.Errorf("%q: engine ignored=%v, git ignored=%v", q, got, gitSays[q])
		}
	}
}

// runnerAt is a Runner whose work tree is dir, under a captured configuration.
func runnerAt(t *testing.T, dir string) *Runner {
	t.Helper()
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	bin, _ = filepath.Abs(bin)
	r, err := NewRunner(Config{Binary: bin, WorkTree: dir, Path: os.Getenv("PATH")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	adopt(t, r)
	return r
}

func TestIgnoreRuleAboveTheWorkspaceRootIsReadThroughGit(t *testing.T) {
	r, tree := realRunner(t)
	rawGit(t, tree, "checkout", "-q", "-b", "main")
	// "mid/ws" is the workspace root: a rule at the repository's top, one in "mid", and one in the
	// root itself.
	inWS := "in-ws.txt\n"
	paths := []string{
		"above-ignored.txt", "mid/ws/above-ignored.txt", "mid/ws/a.log", "mid/ws/keep.log", "mid/ws/d/a.log",
		"mid/ws/x.gen", "mid/ws/sub/b.gen", "mid/ws/sub/keep.gen", "mid/ws/plain.txt", "mid/ws/in-ws.txt", "mid/other.gen",
	}
	ws := filepath.Join(tree, "mid", "ws")
	top := "*.log\n!mid/ws/keep.log\nabove-ignored.txt\n"
	mid := "*.gen\n!keep.gen\n"
	writeFixture(t, tree, paths)
	for name, content := range map[string]string{".gitignore": top, "mid/.gitignore": mid, "mid/ws/.gitignore": inWS} {
		if err := os.WriteFile(filepath.Join(tree, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The index and the tip hold the rules; the work tree is then changed so that it differs from
	// both, which git-reading must not notice. The middle rule file is staged with a new rule on
	// top of the tip's, the top's is committed and then edited in the work tree only.
	rawGit(t, tree, "add", ".gitignore", "mid/.gitignore", "mid/ws/.gitignore")
	rawGit(t, tree, "commit", "-q", "-m", "rules")
	staged := mid + "*.stagedonly\n"
	if err := os.WriteFile(filepath.Join(tree, "mid", ".gitignore"), []byte(staged), 0o644); err != nil {
		t.Fatal(err)
	}
	rawGit(t, tree, "add", "mid/.gitignore")
	if err := os.WriteFile(filepath.Join(tree, ".gitignore"), []byte("*\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "mid", ".gitignore"), []byte("*\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// What git says is decided from a repository whose work tree holds the rules as the index
	// and the tip do.
	reference := t.TempDir()
	rawGit(t, reference, "init", "-q")
	writeFixture(t, reference, append(paths, "mid/ws/x.stagedonly"))
	for name, content := range map[string]string{".gitignore": top, "mid/.gitignore": staged, "mid/ws/.gitignore": inWS} {
		if err := os.WriteFile(filepath.Join(reference, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	adopt(t, r)
	// The workspace root is mid/ws: a runner of its own, in that directory.
	wsRunner := runnerAt(t, ws)
	ctx := context.Background()
	repo, err := wsRunner.Locate(ctx, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if repo.Prefix != "mid/ws" {
		t.Fatalf("prefix = %q", repo.Prefix)
	}
	tip, err := wsRunner.ResolveRevision(ctx, "HEAD", testTimeout)
	if err != nil {
		t.Fatal(err)
	}

	var counted int
	count := func(n int) error { counted += n; return nil }
	above, err := wsRunner.ReadAboveIgnores(ctx, repo, tip, count, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if !above.ReadThroughGit {
		t.Error("the result does not say the rules were read through git")
	}
	if len(above.Sources) != 2 || above.Sources[0].Dir != "mid" || above.Sources[0].Origin != OriginIndex ||
		above.Sources[1].Dir != "" || above.Sources[1].Origin != OriginIndex {
		t.Fatalf("sources = %+v", above.Sources)
	}
	if string(above.Sources[0].Data) != staged || string(above.Sources[1].Data) != top {
		t.Errorf("rules read are not the index's: %q, %q", above.Sources[0].Data, above.Sources[1].Data)
	}
	if counted != len(staged)+len(top) {
		t.Errorf("counted %d, want %d", counted, len(staged)+len(top))
	}

	view := IgnoreSource{Dir: repo.Prefix, Data: []byte(inWS), Origin: OriginView}
	ig, err := NewIgnores(ctx, append([]IgnoreSource{view}, above.Sources...), count)
	if err != nil {
		t.Fatal(err)
	}
	if counted != len(staged)+len(top)+len(inWS) {
		t.Errorf("counted %d after parsing, want the view's rules added once", counted)
	}
	queries := append([]string(nil), paths...)
	queries = append(queries, "mid/ws/x.stagedonly", "mid/ws/sub")
	gitSays := checkIgnore(t, reference, filepath.Join(reference, "none"), queries)
	for _, q := range queries {
		got, err := ig.Ignored(ctx, q, isDirPath(q, queries))
		if err != nil {
			t.Fatal(err)
		}
		if got != gitSays[q] {
			t.Errorf("%q: engine ignored=%v, git ignored=%v", q, got, gitSays[q])
		}
	}
	if !gitSays["above-ignored.txt"] || !gitSays["mid/ws/a.log"] || gitSays["mid/ws/keep.log"] || !gitSays["mid/ws/x.stagedonly"] {
		t.Errorf("the fixture does not exercise the rules above the workspace: %v", gitSays)
	}

	// With no index entry for a rule file, the tip's is read.
	rawGit(t, tree, "rm", "-q", "-f", "--cached", "mid/.gitignore")
	above, err = wsRunner.ReadAboveIgnores(ctx, repo, tip, nil, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if len(above.Sources) != 2 || above.Sources[0].Origin != OriginTip || string(above.Sources[0].Data) != mid {
		t.Fatalf("sources = %+v", above.Sources)
	}
	// With no tip either, there is nothing for it.
	above, err = wsRunner.ReadAboveIgnores(ctx, repo, "", nil, testTimeout)
	if err != nil || len(above.Sources) != 1 || above.Sources[0].Dir != "" {
		t.Fatalf("no tip: %+v, %v", above, err)
	}
	// A workspace at the top has nothing above it.
	topRepo := &Repository{GitDir: repo.GitDir, TopLevel: repo.TopLevel}
	above, err = wsRunner.ReadAboveIgnores(ctx, topRepo, tip, nil, testTimeout)
	if err != nil || len(above.Sources) != 0 || !above.ReadThroughGit {
		t.Fatalf("top: %+v, %v", above, err)
	}
}

func TestIgnoreIndexEntryThatIsNotARegularFileHidesTheTips(t *testing.T) {
	r, tree := realRunner(t)
	commitFile(t, tree, ".gitignore", "from-tip\n")
	tip := commitFile(t, tree, "ws/f.txt", "x")
	// The index's .gitignore is replaced by a link, which git does not read as rules.
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("elsewhere"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := rawGit(t, tree, "hash-object", "-w", "--", target)
	rawGit(t, tree, "update-index", "--cacheinfo", "120000,"+link+",.gitignore")
	if mode := rawGit(t, tree, "ls-files", "--stage", "--", ".gitignore"); !strings.HasPrefix(mode, "120000 ") {
		t.Fatalf("index entry = %q", mode)
	}
	adopt(t, r)
	wsRunner := runnerAt(t, filepath.Join(tree, "ws"))
	ctx := context.Background()
	repo, err := wsRunner.Locate(ctx, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	var counted int
	above, err := wsRunner.ReadAboveIgnores(ctx, repo, tip, func(n int) error { counted += n; return nil }, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if len(above.Sources) != 0 || counted != 0 || !above.ReadThroughGit {
		t.Fatalf("a link in the index fell back to the tip: %+v, counted %d", above.Sources, counted)
	}
}

func TestDoubleStarAfterALiteralIsAnOrdinaryStar(t *testing.T) {
	// gitignore(5): a "**" that does not make a whole path component is an ordinary "*", which
	// does not cross a slash. Git 2.56 agrees; git 2.39 matches more, so these patterns are left
	// out of the check-ignore comparison and asserted here.
	ctx := context.Background()
	ig, err := NewIgnores(ctx, []IgnoreSource{{Data: []byte("pre**/tail\nq/r**/s\n")}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		"pre/tail": true, "prex/tail": true, "pre/x/tail": false, "pre/x/y/tail": false,
		"q/r/s": true, "q/rz/s": true, "q/r/x/s": false, "q/rz/x/s": false,
	} {
		got, err := ig.Ignored(ctx, path, false)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%q: ignored=%v, want %v", path, got, want)
		}
	}
}

func TestIgnoreBoundsAndCancellation(t *testing.T) {
	ctx := context.Background()
	errBound := errors.New("view_too_large")
	var asked []int
	_, err := NewIgnores(ctx, []IgnoreSource{
		{Data: []byte("abc\n")},
		{Dir: "d", Data: []byte("defgh\n")},
		{Data: []byte("never\n")},
	}, func(n int) error {
		asked = append(asked, n)
		if len(asked) == 2 {
			return errBound
		}
		return nil
	})
	if !errors.Is(err, errBound) || len(asked) != 2 || asked[0] != 4 || asked[1] != 6 {
		t.Fatalf("err = %v, asked = %v", err, asked)
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := NewIgnores(done, []IgnoreSource{{Data: []byte("a\n")}}, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("parsing under a cancelled context: %v", err)
	}
	ig, err := NewIgnores(ctx, []IgnoreSource{{Data: []byte("a\n")}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ig.Ignored(done, "a", false); !errors.Is(err, context.Canceled) {
		t.Errorf("evaluating under a cancelled context: %v", err)
	}
	// A cancellation between two files stops before the second is counted.
	between, stop := context.WithCancel(ctx)
	var counts int
	_, err = NewIgnores(between, []IgnoreSource{{Data: []byte("a\n")}, {Data: []byte("b\n")}}, func(int) error {
		counts++
		stop()
		return nil
	})
	if !errors.Is(err, context.Canceled) || counts != 1 {
		t.Errorf("err = %v, counts = %d", err, counts)
	}
}

func TestIgnoreBoundIsCheckedBeforeAFileIsReadThroughGit(t *testing.T) {
	r, tree := realRunner(t)
	commitFile(t, tree, ".gitignore", "*.log\n")
	commitFile(t, tree, "ws/f.txt", "x")
	adopt(t, r)
	wsRunner := runnerAt(t, filepath.Join(tree, "ws"))
	repo, err := wsRunner.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	errBound := errors.New("over")
	var asked int
	_, err = wsRunner.ReadAboveIgnores(context.Background(), repo, "", func(n int) error { asked = n; return errBound }, testTimeout)
	if !errors.Is(err, errBound) || asked != len("*.log\n") {
		t.Errorf("err = %v, asked = %d", err, asked)
	}
}

func TestWildmatchRules(t *testing.T) {
	for _, tc := range []struct {
		pattern, text  string
		pathname, want bool
	}{
		{"*.log", "a.log", false, true},
		{"a?c", "abc", true, true},
		{"a?c", "a/c", true, false},
		{"a*c", "a/c", true, false},
		{"a*c", "a/c", false, true},
		{"**/foo", "foo", true, true},
		{"**/foo", "a/b/foo", true, true},
		{"a/**", "a/b/c", true, true},
		{"a/**", "a", true, false},
		{"a/**/b", "a/b", true, true},
		{"a/**/b", "a/x/y/b", true, true},
		{"a**b", "a/b", true, false},
		{"a**b", "axxb", true, true},
		{"[a-c]x", "bx", true, true},
		{"[!a-c]x", "bx", true, false},
		{"[^a-c]x", "dx", true, true},
		{"[]]", "]", true, true},
		{"[[:digit:]]", "7", true, true},
		{"[[:digit:]]", "a", true, false},
		{"[[:nope:]]", "a", true, false},
		{"a[", "a[", true, false},
		{`\*`, "*", true, true},
		{`\*`, "a", true, false},
		{`a\ b`, "a b", true, true},
		{"*/b", "a/b", true, true},
		{"*/b", "a/c/b", true, false},
	} {
		if got := wildmatch(tc.pattern, tc.text, tc.pathname); got != tc.want {
			t.Errorf("wildmatch(%q, %q, pathname=%v) = %v, want %v", tc.pattern, tc.text, tc.pathname, got, tc.want)
		}
	}
}

func TestIgnoreLinesAreParsedAsGitParsesThem(t *testing.T) {
	for _, tc := range []struct {
		line string
		want ignorePattern
		ok   bool
	}{
		{"", ignorePattern{}, false},
		{"# note", ignorePattern{}, false},
		{`\#x`, ignorePattern{text: `\#x`}, true},
		{"!x", ignorePattern{text: "x", negate: true}, true},
		{`\!x`, ignorePattern{text: `\!x`}, true},
		{"x   ", ignorePattern{text: "x"}, true},
		{`x\ `, ignorePattern{text: `x\ `}, true},
		{"d/", ignorePattern{text: "d", dirOnly: true}, true},
		{"/a", ignorePattern{text: "a", slash: true}, true},
		{"a/b", ignorePattern{text: "a/b", slash: true}, true},
		{"/", ignorePattern{}, false},
	} {
		got, ok := parseIgnoreLine(tc.line)
		if ok != tc.ok || got != tc.want {
			t.Errorf("%q: %+v, %v; want %+v, %v", tc.line, got, ok, tc.want, tc.ok)
		}
	}
}
