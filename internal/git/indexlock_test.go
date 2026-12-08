package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func lockFixture(t *testing.T, files map[string]string) (*Runner, *Repository, string, string) {
	t.Helper()
	r, repo, tip := commitFixture(t, files)
	return r, repo, repo.TopLevel, tip
}

func blobOf(t *testing.T, dir, content string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "blob")
	if err := os.WriteFile(f, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return rawGit(t, dir, "hash-object", "-w", "--no-filters", f)
}

func takeLock(t *testing.T, r *Runner, repo *Repository) *IndexLock {
	t.Helper()
	l, err := r.LockIndex(repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Release() })
	return l
}

func readIndexFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeIndexWork(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func staged(t *testing.T, l *IndexLock, parent string, paths ...string) []string {
	t.Helper()
	got, err := l.StagedPaths(context.Background(), parent, paths, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestIndexLockExcludesAnIndexWriteAcrossALongWaitAndReleaseLeavesTheIndexUnchanged(t *testing.T) {
	r, repo, dir, tip := lockFixture(t, map[string]string{"a.txt": "one\n", "b.txt": "two\n"})
	before := readIndexFile(t, filepath.Join(repo.GitDir, "index"))
	l := takeLock(t, r, repo)
	writeIndexWork(t, dir, "c.txt", "new\n")
	// The engine journals between steps and may keep the lock for a long time: a number of
	// separate calls under it stand for the wait, and each time another process's write is refused.
	for i := 0; i < 3; i++ {
		cmd := exec.Command("git", "add", "--", "c.txt")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_LITERAL_PATHSPECS=1")
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "index.lock") {
			t.Fatalf("git add under the lock: err %v, output %s", err, out)
		}
		if got := staged(t, l, tip, "a.txt"); len(got) != 0 {
			t.Fatalf("staged = %v", got)
		}
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readIndexFile(t, filepath.Join(repo.GitDir, "index")), before) {
		t.Fatal("the index changed with the lock released unchanged")
	}
	if _, err := os.Stat(l.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock file left: %v", err)
	}
	rawGit(t, dir, "add", "--", "c.txt")
}

func TestIndexLockHeldByAnotherProcessFailsAsGitsDoes(t *testing.T) {
	r, repo, _, _ := lockFixture(t, map[string]string{"a.txt": "one\n"})
	l := takeLock(t, r, repo)
	if _, err := r.LockIndex(repo); !errors.Is(err, ErrIndexLocked) {
		t.Fatalf("second lock: %v", err)
	}
	// The failed attempt took nothing and removed nothing.
	if _, err := os.Stat(l.Path()); err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	l2, err := r.LockIndex(repo)
	if err != nil {
		t.Fatal(err)
	}
	_ = l2.Release()
	// A lock another git process holds is refused the same way.
	if err := os.WriteFile(filepath.Join(repo.GitDir, "index.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := r.LockIndex(repo); !errors.Is(err, ErrIndexLocked) {
		t.Fatalf("lock over a foreign lock: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo.GitDir, "index.lock")); err != nil {
		t.Fatal("the foreign lock file was removed")
	}
}

func TestIndexLockReleaseWithNothingPreparedAndRepeated(t *testing.T) {
	r, repo, _, _ := lockFixture(t, map[string]string{"a.txt": "one\n"})
	l := takeLock(t, r, repo)
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatalf("second release: %v", err)
	}
	if _, err := l.StagedPaths(context.Background(), strings.Repeat("a", 40), []string{"a.txt"}, testTimeout); !errors.Is(err, ErrIndexLockReleased) {
		t.Fatalf("staged after release: %v", err)
	}
	if err := l.WriteIndex(context.Background(), []IndexEntry{{Path: "a.txt", Mode: ModeRegular, Blob: strings.Repeat("a", 40)}}, testTimeout); !errors.Is(err, ErrIndexLockReleased) {
		t.Fatalf("write after release: %v", err)
	}
}

func TestStagedPathsRefusesWhatTheOperatorStagedBeforeTheLock(t *testing.T) {
	r, repo, dir, tip := lockFixture(t, map[string]string{"a.txt": "one\n", "keep.txt": "keep\n", "mode.txt": "m\n", "gone.txt": "g\n", "mod.txt": "m\n"})
	writeIndexWork(t, dir, "a.txt", "staged edit\n")
	writeIndexWork(t, dir, "fresh.txt", "fresh\n")
	writeIndexWork(t, dir, "mod.txt", "modified, not staged\n")
	rawGit(t, dir, "add", "--", "a.txt", "fresh.txt")
	rawGit(t, dir, "update-index", "--chmod=+x", "--", "mode.txt")
	rawGit(t, dir, "rm", "-q", "--cached", "--", "gone.txt")
	l := takeLock(t, r, repo)
	got := staged(t, l, tip, "a.txt", "fresh.txt", "keep.txt", "mode.txt", "gone.txt", "mod.txt", "unknown.txt")
	want := []string{"a.txt", "fresh.txt", "gone.txt", "mode.txt"}
	if !slices.Equal(got, want) {
		t.Fatalf("staged = %v, want %v", got, want)
	}
}

func TestStagedPathsFileWhereTheCommitNeedsADirectoryAndTheReverse(t *testing.T) {
	r, repo, dir, tip := lockFixture(t, map[string]string{"keep.txt": "keep\n"})
	writeIndexWork(t, dir, "a/b", "staged\n")
	writeIndexWork(t, dir, "x/y/z", "deep\n")
	rawGit(t, dir, "add", "--", "a/b", "x/y/z")
	l := takeLock(t, r, repo)
	// The commit needs the file a, and a/b is staged.
	if got := staged(t, l, tip, "a"); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("a: %v", got)
	}
	if got := staged(t, l, tip, "x/y"); !slices.Equal(got, []string{"x/y"}) {
		t.Fatalf("x/y: %v", got)
	}
	// The reverse: the commit needs a/b/c and the file a/b is staged; and the file x is staged.
	if got := staged(t, l, tip, "a/b/c"); !slices.Equal(got, []string{"a/b/c"}) {
		t.Fatalf("a/b/c: %v", got)
	}
	if got := staged(t, l, tip, "a/other"); len(got) != 0 {
		t.Fatalf("a/other: %v", got)
	}
	_ = l.Release()
	rawGit(t, dir, "rm", "-q", "--cached", "-r", "--", "x")
	if err := os.RemoveAll(filepath.Join(dir, "x")); err != nil {
		t.Fatal(err)
	}
	writeIndexWork(t, dir, "x", "a file\n")
	rawGit(t, dir, "add", "--", "x")
	l = takeLock(t, r, repo)
	if got := staged(t, l, tip, "x/y/z"); !slices.Equal(got, []string{"x/y/z"}) {
		t.Fatalf("x/y/z: %v", got)
	}
}

func TestStagedPathsBelowTheTopOfTheWorkTree(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	tip := commitAs(t, dir, "one", "T", "t@example.com", map[string]string{"sub/deep/f.txt": "f\n", "top.txt": "t\n"})
	sub := filepath.Join(dir, "sub", "deep")
	r2, err := NewRunner(Config{Binary: r.binary, WorkTree: sub, Path: os.Getenv("PATH")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r2.Close() })
	adopt(t, r2)
	repo, err := r2.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if repo.Prefix != "sub/deep" {
		t.Fatalf("prefix %q", repo.Prefix)
	}
	writeIndexWork(t, dir, "top.txt", "staged\n")
	rawGit(t, dir, "add", "--", "top.txt")
	l := takeLock(t, r2, repo)
	if got := staged(t, l, tip, "top.txt", "sub/deep/f.txt"); !slices.Equal(got, []string{"top.txt"}) {
		t.Fatalf("staged = %v", got)
	}
}

func TestWriteIndexSetsTheCommittedEntriesAndLeavesTheRestAsItWas(t *testing.T) {
	r, repo, dir, tip := lockFixture(t, map[string]string{"a.txt": "one\n", "b.txt": "two\n", "sub/c.txt": "three\n", "mod.txt": "m\n"})
	hook := filepath.Join(repo.GitDir, "hooks", "post-index-change")
	marker := filepath.Join(t.TempDir(), "ran")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho ran > "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The operator staged one file and modified another; neither is committed.
	writeIndexWork(t, dir, "operator.txt", "mine\n")
	rawGit(t, dir, "add", "--", "operator.txt")
	_ = os.Remove(marker)
	writeIndexWork(t, dir, "mod.txt", "modified\n")
	// The change set's files, as the work tree holds them after the apply.
	writeIndexWork(t, dir, "a.txt", "ONE\n")
	writeIndexWork(t, dir, "new/d.txt", "d\n")
	blobA := blobOf(t, dir, "ONE\n")
	blobD := blobOf(t, dir, "d\n")
	_ = os.Remove(marker)
	treeBefore := rawGit(t, dir, "ls-files", "-s")
	l := takeLock(t, r, repo)
	if got := staged(t, l, tip, "a.txt", "new/d.txt"); len(got) != 0 {
		t.Fatalf("staged = %v", got)
	}
	if err := l.WriteIndex(context.Background(), []IndexEntry{
		{Path: "a.txt", Mode: ModeRegular, Blob: blobA},
		{Path: "new/d.txt", Mode: ModeExecutable, Blob: blobD},
	}, testTimeout); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo.GitDir, "index.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the lock was not released: %v", err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a post-index-change hook ran")
	}
	after := rawGit(t, dir, "ls-files", "-s")
	want := map[string]string{}
	for _, line := range strings.Split(treeBefore, "\n") {
		meta, p, _ := strings.Cut(line, "\t")
		want[p] = meta
	}
	want["a.txt"] = "100644 " + blobA + " 0"
	want["new/d.txt"] = "100755 " + blobD + " 0"
	got := map[string]string{}
	for _, line := range strings.Split(after, "\n") {
		meta, p, _ := strings.Cut(line, "\t")
		got[p] = meta
	}
	if len(got) != len(want) {
		t.Fatalf("index entries:\n%s\nwant %v", after, want)
	}
	for p, m := range want {
		if got[p] != m {
			t.Fatalf("%s: %q, want %q", p, got[p], m)
		}
	}
	if string(readIndexFile(t, filepath.Join(dir, "mod.txt"))) != "modified\n" || string(readIndexFile(t, filepath.Join(dir, "operator.txt"))) != "mine\n" {
		t.Fatal("the work tree changed")
	}
	// A file the operator staged is still staged; one modified is still unstaged.
	status := rawGit(t, dir, "status", "--porcelain")
	if !strings.Contains(status, "A  operator.txt") || !strings.Contains(status, " M mod.txt") {
		t.Fatalf("status:\n%s", status)
	}
	if left, _ := filepath.Glob(filepath.Join(repo.GitDir, "index-prepared-*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestWriteIndexWithNoIndexFileYet(t *testing.T) {
	r, dir := realRunner(t)
	adopt(t, r)
	repo, err := r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	blob := blobOf(t, dir, "x\n")
	l := takeLock(t, r, repo)
	if err := l.WriteIndex(context.Background(), []IndexEntry{{Path: "x.txt", Mode: ModeRegular, Blob: blob}}, testTimeout); err != nil {
		t.Fatal(err)
	}
	if got := rawGit(t, dir, "ls-files", "-s"); !strings.HasPrefix(got, "100644 "+blob+" 0\tx.txt") {
		t.Fatalf("index: %q", got)
	}
}

func TestWriteIndexFailureKeepsTheLockAndTheIndex(t *testing.T) {
	r, repo, _, _ := lockFixture(t, map[string]string{"a.txt": "one\n"})
	before := readIndexFile(t, filepath.Join(repo.GitDir, "index"))
	l := takeLock(t, r, repo)
	err := l.WriteIndex(context.Background(), []IndexEntry{{Path: "a.txt", Mode: ModeRegular, Blob: strings.Repeat("0", 40)}}, testTimeout)
	if err == nil {
		t.Fatal("a blob that does not exist was written")
	}
	if _, err := os.Stat(l.Path()); err != nil {
		t.Fatalf("the lock was dropped: %v", err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readIndexFile(t, filepath.Join(repo.GitDir, "index")), before) {
		t.Fatal("the index changed")
	}
	if left, _ := filepath.Glob(filepath.Join(repo.GitDir, "index-prepared-*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestWriteIndexRefusesWhatIsNotARegularEntry(t *testing.T) {
	r, repo, _, _ := lockFixture(t, map[string]string{"a.txt": "one\n"})
	l := takeLock(t, r, repo)
	for _, e := range []IndexEntry{
		{Path: "a.txt", Mode: "120000", Blob: strings.Repeat("a", 40)},
		{Path: "a.txt", Mode: ModeRegular, Blob: "--cacheinfo"},
		{Path: "../a.txt", Mode: ModeRegular, Blob: strings.Repeat("a", 40)},
	} {
		if err := l.WriteIndex(context.Background(), []IndexEntry{e}, testTimeout); !errors.Is(err, ErrArgument) {
			var ref *refusal
			if !errors.As(err, &ref) || ref.code != CodeBadPath {
				t.Fatalf("%v: %v, want ErrArgument or a bad_path refusal", e, err)
			}
		}
	}
}

func TestWriteIndexKeepsAnOperatorModificationMadeInTheTickOfTheirLastIndexWrite(t *testing.T) {
	r, repo, dir, _ := lockFixture(t, map[string]string{"a.txt": "one\n"})
	past := time.Date(2020, 1, 2, 3, 4, 5, 6, time.UTC)
	// The staged file carries the past mtime when it is added, so the cached stat
	// data matches the file and only the racy-clean check can reveal a later edit.
	writeIndexWork(t, dir, "op.txt", "aaaa\n")
	if err := os.Chtimes(filepath.Join(dir, "op.txt"), past, past); err != nil {
		t.Fatal(err)
	}
	rawGit(t, dir, "add", "--", "op.txt")
	// The operator rewrites the file, same size, in the very tick the index was written.
	writeIndexWork(t, dir, "op.txt", "bbbb\n")
	for _, p := range []string{filepath.Join(dir, "op.txt"), filepath.Join(repo.GitDir, "index")} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	writeIndexWork(t, dir, "a.txt", "ONE\n")
	blob := blobOf(t, dir, "ONE\n")
	l := takeLock(t, r, repo)
	if err := l.WriteIndex(context.Background(), []IndexEntry{{Path: "a.txt", Mode: ModeRegular, Blob: blob}}, testTimeout); err != nil {
		t.Fatal(err)
	}
	if status := rawGit(t, dir, "status", "--porcelain"); !strings.Contains(status, "AM op.txt") {
		t.Fatalf("status:\n%s", status)
	}
}

func TestStagedPathsAcrossTheOperandBatchBoundary(t *testing.T) {
	files := map[string]string{}
	var paths []string
	for i := 0; i < maxTreeOperands+1; i++ {
		p := fmt.Sprintf("a/f%03d", i)
		files[p] = "x\n"
		paths = append(paths, p)
	}
	r, repo, _, tip := lockFixture(t, files)
	l := takeLock(t, r, repo)
	if got := staged(t, l, tip, paths...); len(got) != 0 {
		t.Fatalf("staged = %v", got)
	}
}
