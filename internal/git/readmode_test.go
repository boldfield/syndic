package git

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// adopt captures the repository's configuration and runs every later process of r under it.
func adopt(t *testing.T, r *Runner) {
	t.Helper()
	c, err := r.Capture(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Adopt(c); err != nil {
		t.Fatal(err)
	}
}

// notReads are commands in forms that write, run a program or contact a host, though the command's
// name is one a read uses or could use.
func notReads(gitDir string) map[string]Command {
	head := "0123456789abcdef0123456789abcdef01234567"
	return map[string]Command{
		"config --add":                       {Name: "config", Flags: []string{"--add"}, Operands: []string{"review.probe", "value"}},
		"config --list":                      {Name: "config", Flags: []string{"--list"}},
		"symbolic-ref with a target":         {Name: "symbolic-ref", Operands: []string{"refs/heads/alias", "refs/heads/main"}},
		"symbolic-ref of another ref":        {Name: "symbolic-ref", Flags: []string{"--quiet"}, Operands: []string{"refs/heads/x"}},
		"symbolic-ref --delete":              {Name: "symbolic-ref", Flags: []string{"--delete"}, Operands: []string{"HEAD"}},
		"diff --output":                      {Name: "diff", Options: []Option{{Name: "--output", Value: filepath.Join(gitDir, "probe")}}, Revisions: []string{head}},
		"log --output":                       {Name: "log", Options: []Option{{Name: "--output", Value: filepath.Join(gitDir, "probe")}, {Name: "--format", Value: commitLine}}},
		"show":                               {Name: "show", Options: []Option{{Name: "--format", Value: commitLine}}, Revisions: []string{head}},
		"diff-tree":                          {Name: "diff-tree", Revisions: []string{head}},
		"log --format=%G?":                   {Name: "log", Options: []Option{{Name: "--format", Value: "%G?"}}, Revisions: []string{head}},
		"log --format with a signature":      {Name: "log", Options: []Option{{Name: "--max-count", Value: "1"}, {Name: "--format", Value: "%H %P %GG"}}},
		"log --show-signature":               {Name: "log", Flags: []string{"--show-signature"}, Options: []Option{{Name: "--format", Value: commitLine}}},
		"log -p":                             {Name: "log", Flags: []string{"--patch"}, Options: []Option{{Name: "--format", Value: commitLine}}},
		"log of a range":                     {Name: "log", Options: []Option{{Name: "--format", Value: commitLine}}, Revisions: []string{head + ".." + head}},
		"log of two revisions":               {Name: "log", Options: []Option{{Name: "--format", Value: commitLine}}, Revisions: []string{head, "refs/heads/main"}},
		"log with a repeated option":         {Name: "log", Options: []Option{{Name: "--format", Value: commitLine}, {Name: "--format", Value: commitLine}}},
		"log with a negative count":          {Name: "log", Options: []Option{{Name: "--max-count", Value: "-1"}, {Name: "--format", Value: commitLine}}},
		"for-each-ref --format=%(signature)": {Name: "for-each-ref", Options: []Option{{Name: "--format", Value: "%(signature)"}}},
		"for-each-ref of another namespace":  {Name: "for-each-ref", Options: []Option{{Name: "--format", Value: "%(refname)"}}, Operands: []string{"refs/stash"}},
		"rev-list with two paths":            {Name: "rev-list", Revisions: []string{head}, Operands: []string{"a", "b"}},
		"rev-list --objects":                 {Name: "rev-list", Flags: []string{"--objects"}, Revisions: []string{head}, Operands: []string{"a"}},
		"rev-parse --git-path":               {Name: "rev-parse", Options: []Option{{Name: "--git-path", Value: "x"}}},
		"rev-parse --disambiguate of text":   {Name: "rev-parse", Options: []Option{{Name: "--disambiguate", Value: "main"}}},
		"rev-parse with parents":             {Name: "rev-parse", Flags: []string{"--verify"}, Parents: []string{head}},
		"rev-parse with input":               {Name: "rev-parse", Flags: []string{"--verify"}, Stdin: []byte("x")},
		"cat-file --textconv":                {Name: "cat-file", Flags: []string{"--textconv"}, Revisions: []string{head}},
		"cat-file --filters":                 {Name: "cat-file", Flags: []string{"--filters"}, Revisions: []string{head}},
		"ls-files without --stage":           {Name: "ls-files", Flags: []string{"--full-name", "-z"}, Operands: []string{"a"}},
		"status":                             {Name: "status"},
		"fetch":                              {Name: "fetch", Operands: []string{"/tmp/remote", "refs/heads/main"}},
		"ls-remote":                          {Name: "ls-remote", Operands: []string{"/tmp/remote"}},
		"update-ref":                         {Name: "update-ref", Operands: []string{"refs/heads/x", head}},
	}
}

func TestReadRefusesEveryOtherForm(t *testing.T) {
	s := &recordingStarter{}
	r, tree := newTestRunner(t, s, nil)
	for name, c := range notReads(filepath.Join(tree, ".git")) {
		if _, err := r.read(context.Background(), c, time.Second); !errors.Is(err, ErrArgument) {
			t.Errorf("%s: err = %v, want ErrArgument", name, err)
		}
	}
	if s.calls != 0 {
		t.Errorf("%d processes started for forms that are not reads", s.calls)
	}
}

func TestReadRefusesWritingFormsAndLeavesGitDirUnchanged(t *testing.T) {
	// On a real repository, with the forms the reviewers of an earlier attempt showed writing
	// under .git/ through a read: each is refused before git starts, and .git/ is as it was.
	h := newHistory(t)
	gitDir := filepath.Join(h.dir, ".git")
	before, err := snapshotTree(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range notReads(gitDir) {
		if _, err := h.r.read(context.Background(), c, testTimeout); !errors.Is(err, ErrArgument) {
			t.Errorf("%s: err = %v, want ErrArgument", name, err)
		}
	}
	after, err := snapshotTree(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	if changed := changedPaths(before, after); len(changed) != 0 {
		t.Errorf("changed under .git/: %v", changed)
	}
}

func TestReadNeedsACapturedConfiguration(t *testing.T) {
	s := &recordingStarter{}
	r, _ := newTestRunner(t, s, nil)
	log := Command{Name: "log", Options: []Option{{Name: "--max-count", Value: "1"}, {Name: "--format", Value: commitLine}}}
	if _, err := r.read(context.Background(), log, time.Second); !errors.Is(err, ErrNotCaptured) {
		t.Errorf("err = %v, want ErrNotCaptured", err)
	}
	if s.calls != 0 {
		t.Fatalf("%d processes started", s.calls)
	}
	// Finding the repository comes before there is a configuration to capture.
	locate := Command{Name: "rev-parse", Flags: []string{"--absolute-git-dir", "--show-toplevel", "--show-prefix"}}
	if _, err := r.read(context.Background(), locate, time.Second); err != nil {
		t.Fatal(err)
	}
	if s.calls != 1 {
		t.Errorf("%d processes started, want 1", s.calls)
	}
}

func TestReadAllowsNoTransport(t *testing.T) {
	s := &recordingStarter{}
	r, _ := newTestRunner(t, s, nil)
	t.Setenv("GIT_ALLOW_PROTOCOL", "ssh:file")
	locate := Command{Name: "rev-parse", Flags: []string{"--absolute-git-dir", "--show-toplevel", "--show-prefix"}}
	if _, err := r.read(context.Background(), locate, time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), Command{Name: "status"}, time.Second); err != nil {
		t.Fatal(err)
	}
	read, run := envMap(s.got[0].Env), envMap(s.got[1].Env)
	if v, ok := read["GIT_ALLOW_PROTOCOL"]; !ok || v != "" {
		t.Errorf("read: GIT_ALLOW_PROTOCOL = %q, %v; want set and empty", v, ok)
	}
	if read["GIT_NO_LAZY_FETCH"] != "1" || read["GIT_OPTIONAL_LOCKS"] != "0" || read["GIT_NO_REPLACE_OBJECTS"] != "1" {
		t.Errorf("read environment: %v", read)
	}
	// A fetch or a push needs its transport; only a read is given none.
	if v, ok := run["GIT_ALLOW_PROTOCOL"]; ok {
		t.Errorf("run: GIT_ALLOW_PROTOCOL = %q, inherited or set", v)
	}
	if !slices.Contains(s.got[0].Args, "--no-optional-locks") || !slices.Contains(s.got[0].Args, "--no-replace-objects") {
		t.Errorf("read args = %v", s.got[0].Args)
	}
}

func TestReadShapesCoverThePackagesReads(t *testing.T) {
	// Every form in the table is one the package uses: a read through the runner of the history
	// fixture exercises them, and each is accepted.
	h := newHistory(t)
	ctx := context.Background()
	repo, err := h.r.Locate(ctx, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.r.ReadState(ctx, repo, testTimeout); err != nil {
		t.Fatal(err)
	}
	for _, rev := range []string{"HEAD~1^2", "main", h.c2[:7]} {
		if _, err := h.resolve(t, rev); err != nil {
			t.Fatalf("%s: %v", rev, err)
		}
	}
	if _, err := h.r.CommitsTouching(ctx, h.c3, "a.txt", 5, testTimeout); err != nil {
		t.Fatal(err)
	}
	if _, err := h.r.CommitsTouching(ctx, h.c3, "a.txt", -1, testTimeout); !errors.Is(err, ErrArgument) {
		t.Errorf("a negative count: err = %v, want ErrArgument", err)
	}
}
