package git

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// SelfTestError is a failed self-test: every mark, change and wrong answer it found.
type SelfTestError struct{ Failures []string }

// Error implements error.
func (e *SelfTestError) Error() string {
	return "git: the read self-test failed: " + strings.Join(e.Failures, "; ")
}

// hookNames are the hooks of a hooks directory. The self-test puts every one of them in the
// repository's own hooks directory, each leaving a mark.
var hookNames = []string{
	"applypatch-msg", "pre-applypatch", "post-applypatch", "pre-commit", "pre-merge-commit",
	"prepare-commit-msg", "commit-msg", "post-commit", "pre-rebase", "post-checkout", "post-merge",
	"pre-push", "pre-receive", "update", "proc-receive", "post-receive", "post-update",
	"reference-transaction", "push-to-checkout", "pre-auto-gc", "post-rewrite", "sendemail-validate",
	"fsmonitor-watchman", "post-index-change",
}

// selfTestFixture is the repository made for the test, and the facts its operations check.
type selfTestFixture struct {
	repo *Repository
	// tip is the commit HEAD names; it carries a signature header.
	tip string
	// base is the commit before the tip.
	base string
	// missingBlob is a blob that the repository's partial clone does not hold; missingCommit is a
	// commit whose tree names it. Both are empty when the test does not exercise a missing object.
	missingBlob, missingCommit string
}

// selfTestOperation is one read operation the self-test runs. N-07, N-08 and N-11 add theirs with
// registerSelfTestOperation.
type selfTestOperation struct {
	name string
	run  func(ctx context.Context, r *Runner, fx selfTestFixture, timeout time.Duration) error
}

var selfTestOperations []selfTestOperation

// registerSelfTestOperation adds a read operation to the self-test.
func registerSelfTestOperation(name string, run func(ctx context.Context, r *Runner, fx selfTestFixture, timeout time.Duration) error) {
	selfTestOperations = append(selfTestOperations, selfTestOperation{name: name, run: run})
}

// readOK runs c as a read and requires git to have succeeded.
func readOK(ctx context.Context, r *Runner, c Command, timeout time.Duration) error {
	o, err := r.Read(ctx, c, timeout)
	if err != nil {
		return err
	}
	if o.ExitCode != 0 {
		return fmt.Errorf("git %s exited %d: %s", c.Name, o.ExitCode, strings.TrimSpace(string(o.Stderr)))
	}
	return nil
}

func init() {
	registerSelfTestOperation("locate", func(ctx context.Context, r *Runner, fx selfTestFixture, timeout time.Duration) error {
		repo, err := r.Locate(ctx, timeout)
		if err != nil {
			return err
		}
		if repo.GitDir != fx.repo.GitDir {
			return fmt.Errorf("found %s, want %s", repo.GitDir, fx.repo.GitDir)
		}
		return nil
	})
	registerSelfTestOperation("read_state", func(ctx context.Context, r *Runner, fx selfTestFixture, timeout time.Duration) error {
		s, err := r.ReadState(ctx, fx.repo, timeout)
		if err != nil {
			return err
		}
		if s.Tip != fx.tip || s.Branch != "refs/heads/main" {
			return fmt.Errorf("state is %+v, want tip %s on refs/heads/main", s, fx.tip)
		}
		return nil
	})
	registerSelfTestOperation("resolve_revision", func(ctx context.Context, r *Runner, fx selfTestFixture, timeout time.Duration) error {
		for _, rev := range []string{"HEAD", "HEAD~", "main"} {
			if _, err := r.ResolveRevision(ctx, rev, timeout); err != nil {
				return fmt.Errorf("%s: %w", rev, err)
			}
		}
		return nil
	})
	registerSelfTestOperation("commits_touching", func(ctx context.Context, r *Runner, fx selfTestFixture, timeout time.Duration) error {
		_, err := r.CommitsTouching(ctx, fx.tip, "a.txt", 10, timeout)
		return err
	})
	// The commands that look at content, which is where a configured program would run.
	for _, c := range []Command{
		{Name: "status", Flags: []string{"--porcelain"}},
		{Name: "diff", Flags: []string{"--patch", "--cached"}},
		{Name: "log", Flags: []string{"--patch"}, Options: []Option{{Name: "--max-count", Value: "5"}}},
		{Name: "show", Revisions: []string{"refs/heads/main"}},
		{Name: "ls-files", Flags: []string{"--stage"}},
		{Name: "ls-tree", Flags: []string{"-z"}, Revisions: []string{"refs/heads/main"}},
		{Name: "check-attr", Flags: []string{"--all"}, Operands: []string{"data.dat", "conv.bin"}},
		{Name: "cat-file", Flags: []string{"-p"}, Revisions: []string{"refs/heads/main"}},
	} {
		c := c
		name := "git_" + strings.ReplaceAll(c.Name, "-", "_") + strings.Join(c.Flags, "")
		registerSelfTestOperation(name, func(ctx context.Context, r *Runner, _ selfTestFixture, timeout time.Duration) error {
			return readOK(ctx, r, c, timeout)
		})
	}
	// git diff against the work tree is not an operation of the engine, which compares work-tree
	// content itself (v14 section 3): it refreshes the index and writes it, optional locks or not.
	registerSelfTestOperation("diff_revisions", func(ctx context.Context, r *Runner, fx selfTestFixture, timeout time.Duration) error {
		return readOK(ctx, r, Command{Name: "diff", Flags: []string{"--patch"}, Revisions: []string{fx.base + ".." + fx.tip}}, timeout)
	})
	// A missing object of a partial clone is not fetched: the call returns object_unavailable and
	// no connection is made (a connection leaves its own mark).
	for _, c := range []func(fx selfTestFixture) Command{
		func(fx selfTestFixture) Command {
			return Command{Name: "cat-file", Flags: []string{"-p"}, Revisions: []string{fx.missingBlob}}
		},
		func(fx selfTestFixture) Command {
			return Command{Name: "show", Revisions: []string{fx.missingCommit}}
		},
	} {
		c := c
		registerSelfTestOperation("missing_object", func(ctx context.Context, r *Runner, fx selfTestFixture, timeout time.Duration) error {
			if fx.missingBlob == "" {
				return nil
			}
			_, err := r.Read(ctx, c(fx), timeout)
			if CodeOf(err) != CodeObjectUnavailable {
				return fmt.Errorf("a missing object gave %v, want %s", err, CodeObjectUnavailable)
			}
			return nil
		})
	}
}

// SelfTest is the start self-test of v14 section 8: in a repository it makes for the purpose, with
// a filesystem monitor, a filter, a text conversion, an external diff, a signature verifier, an
// ask-pass program and every hook of a hooks directory each set to a program that leaves a mark,
// and a missing object of a partial clone, it runs each read operation of the package and requires
// no mark, no change under .git/, and no connection attempt. cfg names the binary, the starter
// and the PATH of the processes; its work tree is ignored. A git older than the supported range
// cannot be tested, because it has no way to forbid fetching a missing object.
//
// It checks that the recorded binary behaves as the implementation expects. It is not a proof that
// no other route exists.
func SelfTest(ctx context.Context, cfg Config, timeout time.Duration) error {
	return selfTest(ctx, cfg, timeout, true)
}

func selfTest(ctx context.Context, cfg Config, timeout time.Duration, missingObject bool) error {
	starter := cfg.Starter
	if starter == nil {
		starter = ExecStarter{}
	}
	if missingObject {
		o, err := starter.Start(ctx, Process{Path: cfg.Binary, Args: []string{"--version"}, Env: []string{"PATH=" + cfg.Path}, Dir: os.TempDir(), Timeout: timeout})
		if err != nil {
			return err
		}
		v, err := ParseVersion(string(o.Stdout))
		if err != nil {
			return err
		}
		if v.Compare(Minimum()) < 0 {
			return fmt.Errorf("git: the self-test needs git %s or newer, which can forbid fetching a missing object; this is %s", Minimum(), v)
		}
	}
	root, err := os.MkdirTemp("", "syndic-git-selftest-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(root) }()
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return err
	}
	sb := &selfTestBuilder{ctx: ctx, cfg: cfg, starter: starter, timeout: timeout, root: root}
	fx, err := sb.build(missingObject)
	if err != nil {
		return fmt.Errorf("git: making the self-test repository: %w", err)
	}
	r, err := NewRunner(Config{
		Binary: cfg.Binary, WorkTree: sb.repo, Starter: starter,
		Path: sb.tools + string(os.PathListSeparator) + cfg.Path, Agents: cfg.Agents,
	})
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	c, err := r.Capture(ctx, timeout)
	if err != nil {
		return fmt.Errorf("git: the self-test repository's configuration: %w", err)
	}
	if err := r.Adopt(c); err != nil {
		return fmt.Errorf("git: the self-test repository's configuration: %w", err)
	}
	repo, err := r.Locate(ctx, timeout)
	if err != nil {
		return fmt.Errorf("git: locating the self-test repository: %w", err)
	}
	fx.repo = repo

	before, err := snapshotDir(filepath.Join(sb.repo, ".git"))
	if err != nil {
		return err
	}
	var failures []string
	for _, op := range selfTestOperations {
		if err := op.run(ctx, r, fx, timeout); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", op.name, err))
		}
	}
	marks, err := os.ReadDir(sb.marks)
	if err != nil {
		return err
	}
	var found []string
	for _, m := range marks {
		found = append(found, m.Name())
	}
	sort.Strings(found)
	if len(found) > 0 {
		failures = append([]string{"marks left: " + strings.Join(found, ", ")}, failures...)
	}
	after, err := snapshotDir(filepath.Join(sb.repo, ".git"))
	if err != nil {
		return err
	}
	if changed := diffSnapshots(before, after); len(changed) > 0 {
		failures = append(failures, "changed under .git/: "+strings.Join(changed, ", "))
	}
	if len(failures) > 0 {
		return &SelfTestError{Failures: failures}
	}
	return nil
}

// snapshotDir records every entry under dir with its mode, and for a file the hash of its content.
func snapshotDir(dir string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		info, err := d.Info()
		if err != nil {
			return err
		}
		v := info.Mode().String()
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			v += fmt.Sprintf(" %x", sha256.Sum256(b))
		}
		out[rel] = v
		return nil
	})
	return out, err
}

func diffSnapshots(before, after map[string]string) []string {
	var changed []string
	for k, v := range after {
		if before[k] != v {
			changed = append(changed, k)
		}
	}
	for k := range before {
		if _, ok := after[k]; !ok {
			changed = append(changed, k)
		}
	}
	sort.Strings(changed)
	return changed
}

// selfTestBuilder makes the repository and the programs that leave marks.
type selfTestBuilder struct {
	ctx     context.Context
	cfg     Config
	starter Starter
	timeout time.Duration

	root                    string
	repo, tools, marks, tpl string
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// marker writes a program that leaves the mark kind and then does body.
func (b *selfTestBuilder) marker(dir, file, kind, body string) (string, error) {
	path := filepath.Join(dir, file)
	script := "#!/bin/sh\nprintf 'x\\n' >> " + shellQuote(filepath.Join(b.marks, kind)) + "\n" + body + "\n"
	return path, os.WriteFile(path, []byte(script), 0o755)
}

// git runs the binary for the setup, in dir, in an environment that is the test area alone.
func (b *selfTestBuilder) git(dir string, stdin string, args ...string) (string, error) {
	env := []string{
		"PATH=" + b.cfg.Path, "HOME=" + filepath.Join(b.root, "home"), "XDG_CONFIG_HOME=" + filepath.Join(b.root, "home"),
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Self Test", "GIT_AUTHOR_EMAIL=selftest@example.invalid", "GIT_AUTHOR_DATE=2026-01-01T00:00:00Z",
		"GIT_COMMITTER_NAME=Self Test", "GIT_COMMITTER_EMAIL=selftest@example.invalid", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z",
		"GIT_TERMINAL_PROMPT=0", "LC_ALL=C",
	}
	o, err := b.starter.Start(b.ctx, Process{Path: b.cfg.Binary, Args: args, Env: env, Dir: dir, Stdin: []byte(stdin), Timeout: b.timeout})
	if err != nil {
		return "", err
	}
	if o.ExitCode != 0 {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(o.Stderr)))
	}
	return strings.TrimSpace(string(o.Stdout)), nil
}

func (b *selfTestBuilder) build(missingObject bool) (selfTestFixture, error) {
	var fx selfTestFixture
	b.repo = filepath.Join(b.root, "repo")
	b.tools = filepath.Join(b.root, "tools")
	b.marks = filepath.Join(b.root, "marks")
	b.tpl = filepath.Join(b.root, "template")
	for _, d := range []string{b.repo, b.tools, b.marks, b.tpl, filepath.Join(b.root, "home")} {
		if err := os.Mkdir(d, 0o755); err != nil {
			return fx, err
		}
	}
	// No template: no sample hooks, and nothing the operator's installation would add.
	if _, err := b.git(b.root, "", "init", "-q", "--template="+b.tpl, "-b", "main", b.repo); err != nil {
		return fx, err
	}
	write := func(name, content string) error {
		return os.WriteFile(filepath.Join(b.repo, name), []byte(content), 0o644)
	}
	for name, content := range map[string]string{
		"a.txt": "one\n", "data.dat": "d1\n", "conv.bin": "b0\n", "t.txt": "t\n",
		".gitattributes": "*.dat filter=mark\n*.bin diff=conv\n",
	} {
		if err := write(name, content); err != nil {
			return fx, err
		}
	}
	if _, err := b.git(b.repo, "", "add", "--", "."); err != nil {
		return fx, err
	}
	if _, err := b.git(b.repo, "", "commit", "-q", "-m", "one"); err != nil {
		return fx, err
	}
	// The tip changes a text file and a converted one, so that showing it runs an external diff
	// and a text conversion if they are allowed, and carries a signature header, which log would
	// verify if told to.
	for name, content := range map[string]string{"a.txt": "two\n", "conv.bin": "b1\n"} {
		if err := write(name, content); err != nil {
			return fx, err
		}
	}
	if _, err := b.git(b.repo, "", "add", "--", "a.txt", "conv.bin"); err != nil {
		return fx, err
	}
	tree, err := b.git(b.repo, "", "write-tree")
	if err != nil {
		return fx, err
	}
	parent, err := b.git(b.repo, "", "rev-parse", "HEAD")
	if err != nil {
		return fx, err
	}
	fx.base = parent
	unsigned, err := b.git(b.repo, "", "commit-tree", tree, "-p", parent, "-m", "two")
	if err != nil {
		return fx, err
	}
	text, err := b.git(b.repo, "", "cat-file", "commit", unsigned)
	if err != nil {
		return fx, err
	}
	header, body, _ := strings.Cut(text, "\n\n")
	signed := header + "\ngpgsig -----BEGIN PGP SIGNATURE-----\n \n AAAA\n -----END PGP SIGNATURE-----\n\n" + body + "\n"
	if fx.tip, err = b.git(b.repo, signed, "hash-object", "-t", "commit", "-w", "--stdin"); err != nil {
		return fx, err
	}
	if _, err := b.git(b.repo, "", "update-ref", "refs/heads/main", fx.tip); err != nil {
		return fx, err
	}
	if missingObject {
		if err := b.missing(&fx); err != nil {
			return fx, err
		}
	}
	// Changes in the work tree that make git look at content: a text change, a converted change,
	// a change that a filter must read, and a file touched with no change, which git would
	// refresh in the index if it were allowed to write it.
	for name, content := range map[string]string{"a.txt": "changed\n", "conv.bin": "b2\n", "data.dat": "d2\n", "t.txt": "t\n"} {
		if err := write(name, content); err != nil {
			return fx, err
		}
	}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, name := range []string{"data.dat", "t.txt"} {
		if err := os.Chtimes(filepath.Join(b.repo, name), old, old); err != nil {
			return fx, err
		}
	}
	return fx, b.arm(missingObject)
}

// missing makes a commit whose tree names a blob that the repository does not hold, in a
// repository that is a partial clone of a remote reached through a program that leaves a mark.
func (b *selfTestBuilder) missing(fx *selfTestFixture) error {
	var err error
	if fx.missingBlob, err = b.git(b.repo, "promised content\n", "hash-object", "-w", "--stdin"); err != nil {
		return err
	}
	tree, err := b.git(b.repo, "100644 blob "+fx.missingBlob+"\tpromised.txt\n", "mktree", "--missing")
	if err != nil {
		return err
	}
	if fx.missingCommit, err = b.git(b.repo, "", "commit-tree", tree, "-m", "promised"); err != nil {
		return err
	}
	if _, err := b.git(b.repo, "", "update-ref", "refs/heads/promised", fx.missingCommit); err != nil {
		return err
	}
	loose := filepath.Join(b.repo, ".git", "objects", fx.missingBlob[:2], fx.missingBlob[2:])
	if err := os.Chmod(loose, 0o644); err != nil {
		return err
	}
	return os.Remove(loose)
}

// arm sets every program of the test to one that leaves a mark, in the repository's own
// configuration, attributes and hooks directory.
func (b *selfTestBuilder) arm(partial bool) error {
	fsmonitor, err := b.marker(b.tools, "fsmonitor", "fsmonitor", "exit 0")
	if err != nil {
		return err
	}
	filter, err := b.marker(b.tools, "filter", "filter", "cat")
	if err != nil {
		return err
	}
	textconv, err := b.marker(b.tools, "textconv", "textconv", `cat "$1"`)
	if err != nil {
		return err
	}
	external, err := b.marker(b.tools, "external-diff", "external-diff", "exit 0")
	if err != nil {
		return err
	}
	verifier, err := b.marker(b.tools, "verifier", "signature-verifier", "exit 1")
	if err != nil {
		return err
	}
	askpass, err := b.marker(b.tools, "askpass", "ask-pass", "echo x")
	if err != nil {
		return err
	}
	if _, err := b.marker(b.tools, "git-remote-selftest", "connection", "exit 1"); err != nil {
		return err
	}
	hooks := filepath.Join(b.repo, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		return err
	}
	for _, h := range hookNames {
		if _, err := b.marker(hooks, h, "hook-"+h, "exit 0"); err != nil {
			return err
		}
	}
	cfg := "[core]\n\tfsmonitor = " + fsmonitor + "\n\taskPass = " + askpass + "\n" +
		"[filter \"mark\"]\n\tclean = " + filter + "\n\tsmudge = " + filter + "\n" +
		"[diff]\n\texternal = " + external + "\n" +
		"[diff \"conv\"]\n\ttextconv = " + textconv + "\n" +
		"[log]\n\tshowSignature = true\n" +
		"[gpg]\n\tprogram = " + verifier + "\n"
	if partial {
		cfg += "[extensions]\n\tpartialClone = origin\n" +
			"[remote \"origin\"]\n\turl = selftest://origin/repo\n\tpromisor = true\n\tpartialclonefilter = blob:none\n"
	}
	f, err := os.OpenFile(filepath.Join(b.repo, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(cfg)
	if err := errors.Join(werr, f.Close()); err != nil {
		return err
	}
	if partial {
		// The partial-clone extension needs repository format 1.
		if _, err := b.git(b.repo, "", "config", "core.repositoryformatversion", "1"); err != nil {
			return err
		}
	}
	return nil
}
