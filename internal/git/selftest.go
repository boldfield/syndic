package git

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The marks of the self-test: each configured program, when git runs it, leaves a file of its
// mark's name. A hook leaves "hook-" and its name.
const (
	MarkFSMonitor         = "fsmonitor"
	MarkFilterClean       = "filter-clean"
	MarkFilterSmudge      = "filter-smudge"
	MarkTextConv          = "textconv"
	MarkExternalDiff      = "external-diff"
	MarkSignatureVerifier = "signature-verifier"
	MarkAskPass           = "askpass"
	// MarkConnection is left by the SSH command of the remote a missing object would be fetched
	// from: it is a connection attempt.
	MarkConnection = "connection"
)

// hookNames are the hooks git runs from a hooks directory (githooks(5)). The self-test's repository
// holds every one of them.
var hookNames = []string{
	"applypatch-msg", "pre-applypatch", "post-applypatch", "pre-commit", "pre-merge-commit",
	"prepare-commit-msg", "commit-msg", "post-commit", "pre-rebase", "post-checkout", "post-merge",
	"pre-push", "pre-receive", "update", "proc-receive", "post-receive", "post-update",
	"reference-transaction", "push-to-checkout", "pre-auto-gc", "post-rewrite",
	"sendemail-validate", "fsmonitor-watchman", "p4-changelist", "p4-prepare-changelist",
	"p4-post-changelist", "p4-pre-submit", "post-index-change",
}

// HookMark is the mark the named hook leaves.
func HookMark(hook string) string { return "hook-" + hook }

// SelfTestMarks are every mark the self-test's repository is configured to leave, sorted.
func SelfTestMarks() []string {
	out := []string{MarkFSMonitor, MarkFilterClean, MarkFilterSmudge, MarkTextConv, MarkExternalDiff, MarkSignatureVerifier, MarkAskPass, MarkConnection}
	for _, h := range hookNames {
		out = append(out, HookMark(h))
	}
	slices.Sort(out)
	return out
}

// SelfTestError is a failed self-test: what was found, each sorted.
type SelfTestError struct {
	// Marks are the marks left: a program git ran, or a connection it attempted.
	Marks []string
	// Changed are the paths under .git/, relative to it, that a read added, removed or changed.
	Changed []string
	// Failed are the read operations that did not return what they should, each "name: reason".
	Failed []string
}

// Error implements error.
func (e *SelfTestError) Error() string {
	var parts []string
	if len(e.Marks) > 0 {
		parts = append(parts, "marks left: "+strings.Join(e.Marks, ", "))
	}
	if len(e.Changed) > 0 {
		parts = append(parts, "changed under .git/: "+strings.Join(e.Changed, ", "))
	}
	if len(e.Failed) > 0 {
		parts = append(parts, "operations failed: "+strings.Join(e.Failed, "; "))
	}
	return "git: the read self-test failed: " + strings.Join(parts, "; ")
}

// selfTestFixture is the repository made for the self-test (v14 section 8, "The start self-test").
// It is a partial clone that does not hold the tree of its remote-tracking branch origin/side, of
// a remote whose URL is reached through an SSH command that leaves MarkConnection, and its
// configuration sets every program of the marks.
type selfTestFixture struct {
	binary, path string
	timeout      time.Duration
	// root holds everything: home, the source repository, the work tree, the marker programs and
	// the marks.
	root, home, source, work, bin, marks string
	r                                    *Runner
	// c1, c2 and head (signed) are main's commits, oldest first; head has c2's tree. side is
	// origin/side, on c1, whose tree the clone does not hold.
	c1, c2, head, side string
}

// readOperation is one read operation of the package, as the self-test runs it: run returns an
// error when the operation does not return what it should. Every read operation the package
// offers is in readOperations; the milestones that add one add it there.
type readOperation struct {
	name string
	run  func(ctx context.Context, f *selfTestFixture) error
}

var readOperations = []readOperation{
	{"find the repository", func(ctx context.Context, f *selfTestFixture) error {
		repo, err := f.r.Locate(ctx, f.timeout)
		if err != nil {
			return err
		}
		if want := realPath(f.work); repo.TopLevel != want || repo.Prefix != "" {
			return fmt.Errorf("found %+v, want the top %s", repo, want)
		}
		return nil
	}},
	{"read the state", func(ctx context.Context, f *selfTestFixture) error {
		repo, err := f.r.Locate(ctx, f.timeout)
		if err != nil {
			return err
		}
		s, err := f.r.ReadState(ctx, repo, f.timeout)
		if err != nil {
			return err
		}
		if s.Branch != "refs/heads/main" || s.Tip != f.head || s.Detached || s.UnbornBranch || s.Operation != "" {
			return fmt.Errorf("state %+v, want main at %s", s, f.head)
		}
		return nil
	}},
	{"resolve HEAD", resolveOperation(func(f *selfTestFixture) (string, string) { return "HEAD", f.head })},
	{"resolve a branch with a step", resolveOperation(func(f *selfTestFixture) (string, string) { return "main~1", f.c2 })},
	{"resolve a parent step", resolveOperation(func(f *selfTestFixture) (string, string) { return "HEAD^^", f.c1 })},
	{"resolve an abbreviated id", resolveOperation(func(f *selfTestFixture) (string, string) { return f.head[:12], f.head })},
	{"resolve a remote-tracking branch", resolveOperation(func(f *selfTestFixture) (string, string) { return "origin/side", f.side })},
	{"list the commits that touch a path", func(ctx context.Context, f *selfTestFixture) error {
		ids, err := f.r.CommitsTouching(ctx, f.head, "f2", 10, f.timeout)
		if err != nil {
			return err
		}
		if !slices.Equal(ids, []string{f.c2}) {
			return fmt.Errorf("listed %v, want %s", ids, f.c2)
		}
		return nil
	}},
	{"log, with and without a path", func(ctx context.Context, f *selfTestFixture) error {
		all, err := f.r.Log(ctx, f.head, LogOptions{MaxCount: 10}, f.timeout)
		if err != nil {
			return err
		}
		if len(all.Commits) != 3 || all.Commits[0].ID != f.head || all.Commits[1].ID != f.c2 || all.Commits[2].ID != f.c1 {
			return fmt.Errorf("logged %+v, want %s, %s, %s", all.Commits, f.head, f.c2, f.c1)
		}
		limited, err := f.r.Log(ctx, f.head, LogOptions{Path: "f2", Protected: func(p string) bool { return p == "f1" }}, f.timeout)
		if err != nil {
			return err
		}
		if len(limited.Commits) != 1 || limited.Commits[0].ID != f.c2 {
			return fmt.Errorf("logged %+v for f2, want %s", limited.Commits, f.c2)
		}
		return nil
	}},
	{"diff between two commits", func(ctx context.Context, f *selfTestFixture) error {
		d, err := f.r.Diff(ctx, f.c2, DiffOptions{From: f.c1}, f.timeout)
		if err != nil {
			return err
		}
		if !strings.Contains(d.Patch, "diff --git a/f2 b/f2") || !strings.Contains(d.Patch, "+two") || d.OmittedPaths != 0 {
			return fmt.Errorf("diffed %+v, want the addition of f2", d)
		}
		same, err := f.r.Diff(ctx, f.head, DiffOptions{}, f.timeout)
		if err != nil {
			return err
		}
		if same.Patch != "" {
			return fmt.Errorf("diffed %q for a commit with its parent's tree, want nothing", same.Patch)
		}
		hidden, err := f.r.Diff(ctx, f.c2, DiffOptions{Protected: func(p string) bool { return p == "f2" }}, f.timeout)
		if err != nil {
			return err
		}
		if hidden.Patch != OmittedLine(1)+"\n" || hidden.OmittedPaths != 1 {
			return fmt.Errorf("diffed %+v with f2 protected, want only the count line", hidden)
		}
		return nil
	}},
	{"status of a view against the tip", func(ctx context.Context, f *selfTestFixture) error {
		repo, err := f.r.Locate(ctx, f.timeout)
		if err != nil {
			return err
		}
		view := flatView{"f1": "one\n", "f2": "two, edited\n", "u": "untracked\n"}
		s, err := f.r.Status(ctx, repo, view, StatusOptions{MaxEntries: 100, MaxBytes: 1 << 20}, f.timeout)
		if err != nil {
			return err
		}
		if s.Branch != "refs/heads/main" || s.Tip != f.head || s.Upstream == nil || s.Upstream.Ref != "refs/remotes/origin/main" || s.Upstream.Ahead != 0 || s.Upstream.Behind != 0 {
			return fmt.Errorf("status %+v, want main at %s level with origin/main", s, f.head)
		}
		if len(s.Entries) != 2 || s.Entries[0].Path != "f2" || !slices.Equal(s.Entries[0].States, []string{StatusChanged}) ||
			s.Entries[1].Path != "u" || !slices.Equal(s.Entries[1].States, []string{StatusUntracked}) {
			return fmt.Errorf("status lines %+v, want f2 changed and u untracked", s.Entries)
		}
		return nil
	}},
	{"a missing object is not fetched", func(ctx context.Context, f *selfTestFixture) error {
		_, err := f.r.CommitsTouching(ctx, f.side, "s", 10, f.timeout)
		if CodeOf(err) != CodeObjectUnavailable {
			return fmt.Errorf("returned %v, want %s", err, CodeObjectUnavailable)
		}
		return nil
	}},
}

// resolveOperation is the read operation that resolves a revision and requires the commit it names.
func resolveOperation(rev func(f *selfTestFixture) (text, want string)) func(context.Context, *selfTestFixture) error {
	return func(ctx context.Context, f *selfTestFixture) error {
		text, want := rev(f)
		id, err := f.r.ResolveRevision(ctx, text, f.timeout)
		if err != nil {
			return err
		}
		if id != want {
			return fmt.Errorf("%q resolved to %s, want %s", text, id, want)
		}
		return nil
	}
}

// SelfTest is the start self-test of v14 section 8. In a repository it makes for the test, with a
// filesystem monitor, a filter, a text conversion, an external diff, a signature verifier, an
// ask-pass program and every hook of a hooks directory each set to a program that leaves a mark,
// and a missing object, it runs each read operation of the package with the git at binary, and
// requires no mark, no change under .git/, and no connection attempt. A failure is a
// *SelfTestError; any other error is a failure to make the repository. path is the PATH the
// processes get. It checks that the recorded binary behaves as the implementation expects; it is
// not a proof that no other route exists.
func SelfTest(ctx context.Context, binary, path string, timeout time.Duration) error {
	return runSelfTest(ctx, selfTestConfig{binary: binary, path: path, timeout: timeout}, readOperations)
}

type selfTestConfig struct {
	binary, path string
	timeout      time.Duration
	// starter starts the runner's processes; nil is ExecStarter.
	starter Starter
}

func runSelfTest(ctx context.Context, cfg selfTestConfig, ops []readOperation) error {
	f, err := newSelfTestFixture(ctx, cfg)
	if err != nil {
		return err
	}
	defer f.close()
	before, err := snapshotTree(filepath.Join(f.work, ".git"))
	if err != nil {
		return err
	}
	result := &SelfTestError{}
	for _, op := range ops {
		if err := op.run(ctx, f); err != nil {
			result.Failed = append(result.Failed, op.name+": "+err.Error())
		}
	}
	after, err := snapshotTree(filepath.Join(f.work, ".git"))
	if err != nil {
		return err
	}
	result.Changed = changedPaths(before, after)
	if result.Marks, err = f.marksLeft(); err != nil {
		return err
	}
	if len(result.Marks)+len(result.Changed)+len(result.Failed) > 0 {
		return result
	}
	return nil
}

// newSelfTestFixture makes the self-test's repository and a runner on it under the captured
// configuration.
func newSelfTestFixture(ctx context.Context, cfg selfTestConfig) (_ *selfTestFixture, err error) {
	if cfg.timeout <= 0 {
		return nil, fmt.Errorf("%w: the self-test needs a positive timeout", ErrArgument)
	}
	root, err := os.MkdirTemp("", "syndic-git-selftest-")
	if err != nil {
		return nil, err
	}
	if !plainPathPattern.MatchString(root) {
		// A marker that git runs through a shell is named by its path as one word; a path that a
		// shell would split or expand would leave no mark, and the test would pass.
		_ = os.RemoveAll(root)
		return nil, fmt.Errorf("git: the self-test's directory %q is not a plain path", root)
	}
	f := &selfTestFixture{
		binary: cfg.binary, path: cfg.path, timeout: cfg.timeout, root: root,
		home: filepath.Join(root, "home"), source: filepath.Join(root, "source"), work: filepath.Join(root, "work"),
		bin: filepath.Join(root, "bin"), marks: filepath.Join(root, "marks"),
	}
	defer func() {
		if err != nil {
			f.close()
		}
	}()
	for _, d := range []string{f.home, f.bin, f.marks} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return nil, err
		}
	}
	if err := f.makeHistory(ctx); err != nil {
		return nil, err
	}
	if err := f.makeClone(ctx); err != nil {
		return nil, err
	}
	if err := f.configureMarks(ctx); err != nil {
		return nil, err
	}
	if marks, err := f.marksLeft(); err != nil || len(marks) > 0 {
		return nil, fmt.Errorf("git: making the self-test's repository left marks %v: %v", marks, err)
	}
	f.r, err = NewRunner(Config{
		Binary: cfg.binary, WorkTree: f.work, Starter: cfg.starter, Path: cfg.path,
		OperatorHome: f.home, SystemConfig: filepath.Join(root, "system-config"),
	})
	if err != nil {
		return nil, err
	}
	captured, err := f.r.Capture(ctx, cfg.timeout)
	if err != nil {
		return nil, err
	}
	if err := f.r.Adopt(captured); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *selfTestFixture) close() {
	if f.r != nil {
		_ = f.r.Close()
	}
	_ = os.RemoveAll(f.root)
}

// git runs the binary in dir to make the repository, with no configuration but the repository's
// own and an identity and dates fixed. Nothing of the engine's environment is inherited.
func (f *selfTestFixture) git(ctx context.Context, dir string, stdin []byte, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.binary, args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + f.path, "HOME=" + f.home, "XDG_CONFIG_HOME=" + filepath.Join(f.home, ".config"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull,
		"LC_ALL=C", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=syndic", "GIT_AUTHOR_EMAIL=selftest@example.invalid",
		"GIT_COMMITTER_NAME=syndic", "GIT_COMMITTER_EMAIL=selftest@example.invalid",
		"GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z",
	}
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git: making the self-test's repository: git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// commit writes name and commits it in the source repository.
func (f *selfTestFixture) commit(ctx context.Context, name, content string) (string, error) {
	if err := os.WriteFile(filepath.Join(f.source, name), []byte(content), 0o644); err != nil {
		return "", err
	}
	if _, err := f.git(ctx, f.source, nil, "add", "--", name); err != nil {
		return "", err
	}
	if _, err := f.git(ctx, f.source, nil, "commit", "-q", "--no-verify", "-m", "add "+name); err != nil {
		return "", err
	}
	return f.git(ctx, f.source, nil, "rev-parse", "--verify", "HEAD")
}

// makeHistory makes the source repository: main is c1, c2 and a signed commit with c2's tree; side
// is one commit on c1.
func (f *selfTestFixture) makeHistory(ctx context.Context) error {
	if _, err := f.git(ctx, f.root, nil, "init", "-q", "-b", "main", f.source); err != nil {
		return err
	}
	var err error
	if f.c1, err = f.commit(ctx, "f1", "one\n"); err != nil {
		return err
	}
	if _, err := f.git(ctx, f.source, nil, "checkout", "-q", "-b", "side"); err != nil {
		return err
	}
	if f.side, err = f.commit(ctx, "s", "side\n"); err != nil {
		return err
	}
	if _, err := f.git(ctx, f.source, nil, "checkout", "-q", "main"); err != nil {
		return err
	}
	if f.c2, err = f.commit(ctx, "f2", "two\n"); err != nil {
		return err
	}
	tree, err := f.git(ctx, f.source, nil, "rev-parse", "--verify", f.c2+"^{tree}")
	if err != nil {
		return err
	}
	// A commit with a signature, which showing it with signatures on would give to the verifier.
	signed := "tree " + tree + "\nparent " + f.c2 + "\n" +
		"author syndic <selftest@example.invalid> 1767225600 +0000\n" +
		"committer syndic <selftest@example.invalid> 1767225600 +0000\n" +
		"gpgsig -----BEGIN PGP SIGNATURE-----\n \n iQEzBAABCAAdFiEEc2VsZnRlc3QAAAAAAAAAAAAAAAAAAAAA\n -----END PGP SIGNATURE-----\n" +
		"\nsigned\n"
	if f.head, err = f.git(ctx, f.source, []byte(signed), "hash-object", "-t", "commit", "-w", "--stdin"); err != nil {
		return err
	}
	if _, err := f.git(ctx, f.source, nil, "update-ref", "refs/heads/main", f.head, f.c2); err != nil {
		return err
	}
	for _, kv := range [][2]string{{"uploadpack.allowFilter", "true"}, {"uploadpack.allowAnySHA1InWant", "true"}} {
		if _, err := f.git(ctx, f.source, nil, "config", kv[0], kv[1]); err != nil {
			return err
		}
	}
	return nil
}

// makeClone makes the work tree: a clone that holds no tree or blob but those of main's history,
// which it fetches while making it.
func (f *selfTestFixture) makeClone(ctx context.Context) error {
	if _, err := f.git(ctx, f.root, nil, "clone", "-q", "--no-checkout", "--filter=tree:0", "file://"+f.source, f.work); err != nil {
		return err
	}
	if _, err := f.git(ctx, f.work, nil, "checkout", "-q", "main"); err != nil {
		return err
	}
	_, err := f.git(ctx, f.work, nil, "rev-list", "--objects", "main")
	return err
}

// configureMarks sets every program of the marks, the hooks and the remote's URL.
func (f *selfTestFixture) configureMarks(ctx context.Context) error {
	marker := func(dir, name, mark string) (string, error) {
		p := filepath.Join(dir, name)
		script := "#!/bin/sh\n: > " + shellQuote(filepath.Join(f.marks, mark)) + "\nexit 1\n"
		return p, os.WriteFile(p, []byte(script), 0o755)
	}
	config := [][2]string{
		{"remote.origin.url", "ssh://selftest.invalid/repository.git"},
		{"log.showSignature", "true"},
	}
	for _, kv := range [][2]string{
		{"core.fsmonitor", MarkFSMonitor},
		{"filter.mark.clean", MarkFilterClean},
		{"filter.mark.smudge", MarkFilterSmudge},
		{"diff.mark.textconv", MarkTextConv},
		{"diff.external", MarkExternalDiff},
		{"gpg.program", MarkSignatureVerifier},
		{"core.askPass", MarkAskPass},
		{"core.sshCommand", MarkConnection},
	} {
		p, err := marker(f.bin, kv[1], kv[1])
		if err != nil {
			return err
		}
		// Some of these git runs through a shell and some not; the path is one word to both.
		config = append(config, [2]string{kv[0], p})
	}
	for _, kv := range config {
		if _, err := f.git(ctx, f.work, nil, "config", kv[0], kv[1]); err != nil {
			return err
		}
	}
	gitDir := filepath.Join(f.work, ".git")
	for _, h := range hookNames {
		if _, err := marker(filepath.Join(gitDir, "hooks"), h, HookMark(h)); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(gitDir, "info", "attributes"), []byte("* filter=mark diff=mark\n"), 0o644)
}

// marksLeft are the marks in the marks directory, sorted.
func (f *selfTestFixture) marksLeft() ([]string, error) {
	entries, err := os.ReadDir(f.marks)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out, nil
}

var plainPathPattern = regexp.MustCompile(`^[A-Za-z0-9/._-]+$`)

// shellQuote quotes s as one word of a POSIX shell.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// treeEntry is what the self-test records of a path under .git/: its type and permissions, its
// modification time, and its content or the target of a link.
type treeEntry struct {
	mode    fs.FileMode
	modTime time.Time
	content string
}

// snapshotTree records every path under dir.
func snapshotTree(dir string) (map[string]treeEntry, error) {
	out := map[string]treeEntry{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		e := treeEntry{mode: info.Mode(), modTime: info.ModTime()}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			if e.content, err = os.Readlink(p); err != nil {
				return err
			}
		case info.Mode().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(b)
			e.content = hex.EncodeToString(sum[:])
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = e
		return nil
	})
	if err != nil {
		return nil, errors.Join(errors.New("git: recording .git/"), err)
	}
	return out, nil
}

// changedPaths are the paths added, removed or changed between two snapshots, sorted.
func changedPaths(before, after map[string]treeEntry) []string {
	var out []string
	for p, b := range before {
		if a, ok := after[p]; !ok || a.mode != b.mode || !a.modTime.Equal(b.modTime) || a.content != b.content {
			out = append(out, p)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// flatView is a WorkTreeView of files directly under the root, by name and content, for the
// self-test.
type flatView map[string]string

func (v flatView) Stat(_ context.Context, path string) (ViewKind, int64, error) {
	if path == "" {
		return ViewDir, 0, nil
	}
	if c, ok := v[path]; ok {
		return ViewFile, int64(len(c)), nil
	}
	return ViewAbsent, 0, nil
}

func (v flatView) Open(_ context.Context, path string) (io.ReadCloser, error) {
	c, ok := v[path]
	if !ok {
		return nil, fmt.Errorf("no file %s", path)
	}
	return io.NopCloser(strings.NewReader(c)), nil
}

func (v flatView) List(_ context.Context, dir string) ([]ViewEntry, error) {
	if dir != "" {
		return nil, nil
	}
	var out []ViewEntry
	for name := range v {
		out = append(out, ViewEntry{Name: name, Kind: ViewFile})
	}
	return out, nil
}

func (v flatView) StagedPaths() []string { return nil }
func (v flatView) KnownPaths() []string  { return nil }
