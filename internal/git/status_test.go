package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func statusOpts(o StatusOptions) StatusOptions {
	if o.MaxEntries == 0 {
		o.MaxEntries = 1000
	}
	if o.MaxBytes == 0 {
		o.MaxBytes = 1 << 20
	}
	return o
}

// statusLines renders the entries as "path state,state".
func statusLines(res StatusResult) []string {
	var out []string
	for _, e := range res.Entries {
		out = append(out, e.Path+" "+strings.Join(e.States, ","))
	}
	return out
}

func wantStatus(t *testing.T, res StatusResult, want ...string) {
	t.Helper()
	sort.Strings(want)
	got := statusLines(res)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("status lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func writeWork(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runStatus(t *testing.T, r *Runner, repo *Repository, view WorkTreeView, o StatusOptions) StatusResult {
	t.Helper()
	res, err := r.Status(context.Background(), repo, view, statusOpts(o), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestStatusCleanTree(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a.txt": "a\n", "sub/b.txt": "b\n"})
	res := runStatus(t, r, repo, newFakeView(t, map[string]string{"a.txt": "a\n", "sub/b.txt": "b\n"}), StatusOptions{})
	wantStatus(t, res)
	if res.Branch != "refs/heads/main" || res.Detached || res.Unborn || res.Tip != tip || res.Upstream != nil || res.OmittedPaths != 0 {
		t.Fatalf("status %+v, want main at %s with no upstream", res, tip)
	}
}

func TestStatusStagedModifiedUntrackedAndIgnored(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{
		".gitignore": "*.log\n", "same.txt": "s\n", "edit.txt": "old\n", "gone.txt": "g\n", "stage.txt": "old\n", "drop.txt": "d\n",
	})
	dir := repo.TopLevel
	writeWork(t, dir, "stage.txt", "staged\n")
	rawGit(t, dir, "add", "--", "stage.txt")
	rawGit(t, dir, "rm", "-q", "--cached", "--", "drop.txt")
	writeWork(t, dir, "fresh.txt", "f\n")
	rawGit(t, dir, "add", "--", "fresh.txt")
	view := newFakeView(t, map[string]string{
		".gitignore": "*.log\n", "same.txt": "s\n", "edit.txt": "new\n", "stage.txt": "staged\n", "fresh.txt": "f\n",
		"untracked.txt": "u\n", "noise.log": "ignored\n", "drop.txt": "d\n",
	})
	res := runStatus(t, r, repo, view, StatusOptions{})
	wantStatus(t, res,
		"edit.txt changed",
		"gone.txt deleted",
		"stage.txt changed,staged",
		"fresh.txt staged",
		"drop.txt staged",
		"untracked.txt untracked",
	)
	if res.Tip != tip {
		t.Fatalf("tip %s, want %s", res.Tip, tip)
	}
}

func TestStatusStagedFileIsComparedByContentWithTheCommit(t *testing.T) {
	r, repo, _ := viewFixture(t, map[string]string{"f.txt": "committed\n"})
	dir := repo.TopLevel
	writeWork(t, dir, "f.txt", "staged\n")
	rawGit(t, dir, "add", "--", "f.txt")
	// The view holds the committed bytes: the path is staged and not changed.
	res := runStatus(t, r, repo, newFakeView(t, map[string]string{"f.txt": "committed\n"}), StatusOptions{})
	wantStatus(t, res, "f.txt staged")
	// The view holds other bytes: the path is changed as well.
	res = runStatus(t, r, repo, newFakeView(t, map[string]string{"f.txt": "staged\n"}), StatusOptions{})
	wantStatus(t, res, "f.txt changed,staged")
}

func TestStatusConflict(t *testing.T) {
	r, repo, _ := viewFixture(t, map[string]string{"c.txt": "base\n", "ok.txt": "ok\n"})
	dir := repo.TopLevel
	rawGit(t, dir, "checkout", "-q", "-b", "other")
	commitFile(t, dir, "c.txt", "theirs\n")
	rawGit(t, dir, "checkout", "-q", "main")
	commitFile(t, dir, "c.txt", "ours\n")
	cmd := gitFails(dir, "merge", "other")
	if !cmd {
		t.Fatal("the merge did not conflict")
	}
	conflicted, err := os.ReadFile(filepath.Join(dir, "c.txt"))
	if err != nil {
		t.Fatal(err)
	}
	view := newFakeView(t, map[string]string{"c.txt": string(conflicted), "ok.txt": "ok\n"})
	res := runStatus(t, r, repo, view, StatusOptions{})
	wantStatus(t, res, "c.txt changed,conflict")
	if res.Operation != "merge" {
		t.Fatalf("operation %q, want merge", res.Operation)
	}
}

// gitFails runs git in dir, under the isolated environment, and reports whether it exited non-zero.
func gitFails(dir string, args ...string) bool {
	cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_LITERAL_PATHSPECS=1")
	return cmd.Run() != nil
}

func TestStatusProtectedPathIsAbsent(t *testing.T) {
	r, repo, _ := viewFixture(t, map[string]string{"secret/key": "k\n", "open.txt": "o\n", "secret/other": "x\n"})
	dir := repo.TopLevel
	writeWork(t, dir, "secret/other", "staged\n")
	rawGit(t, dir, "add", "--", "secret/other")
	view := newFakeView(t, map[string]string{"secret/key": "changed\n", "secret/new": "n\n", "open.txt": "changed\n", "secret/other": "x\n"})
	res := runStatus(t, r, repo, view, StatusOptions{Protected: func(p string) bool { return p == "secret" || strings.HasPrefix(p, "secret/") }})
	wantStatus(t, res, "open.txt changed")
	if res.OmittedPaths != 1 {
		t.Fatalf("omitted %d paths, want 1 (the staged one the index shows)", res.OmittedPaths)
	}
	for _, p := range view.log {
		if strings.Contains(p, "secret") {
			t.Fatalf("the view was asked about a protected path: %q", p)
		}
	}
}

func TestStatusUpstreamCountsAndFetchTime(t *testing.T) {
	r, repo, _ := viewFixture(t, map[string]string{"a.txt": "a\n"})
	dir := repo.TopLevel
	remote := t.TempDir()
	rawGit(t, remote, "init", "-q", "--bare", "-b", "main")
	rawGit(t, dir, "remote", "add", "origin", remote)
	rawGit(t, dir, "push", "-q", "origin", "main")
	rawGit(t, dir, "fetch", "-q", "origin")
	rawGit(t, dir, "branch", "-q", "--set-upstream-to=origin/main", "main")
	// One commit only here, then two only on the remote.
	commitFile(t, dir, "local.txt", "l\n")
	rawGit(t, dir, "checkout", "-q", "-b", "scratch", "HEAD~1")
	commitFile(t, dir, "r1.txt", "1\n")
	commitFile(t, dir, "r2.txt", "2\n")
	rawGit(t, dir, "push", "-q", "-f", "origin", "scratch:main")
	rawGit(t, dir, "fetch", "-q", "origin")
	rawGit(t, dir, "checkout", "-q", "main")
	adopt(t, r) // the configuration changed since the fixture adopted it
	fetched := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var asked []string
	res := runStatus(t, r, repo, newFakeView(t, map[string]string{"a.txt": "a\n", "local.txt": "l\n"}), StatusOptions{
		LastFetched: func(remote string) (time.Time, bool) { asked = append(asked, remote); return fetched, true },
	})
	u := res.Upstream
	if u == nil || u.Ref != "refs/remotes/origin/main" || u.Remote != "origin" || u.Gone || u.Ahead != 1 || u.Behind != 2 || !u.Fetched || !u.FetchedAt.Equal(fetched) {
		t.Fatalf("upstream %+v, want origin/main one ahead and two behind, fetched %s", u, fetched)
	}
	if fmt.Sprint(asked) != "[origin]" {
		t.Fatalf("the fetch time was asked for %v, want [origin]", asked)
	}
	// With no time supplied, none is claimed.
	res = runStatus(t, r, repo, newFakeView(t, map[string]string{"a.txt": "a\n", "local.txt": "l\n"}), StatusOptions{})
	if res.Upstream.Fetched {
		t.Fatalf("upstream %+v claims a fetch time nobody supplied", res.Upstream)
	}
}

func TestStatusUpstreamGone(t *testing.T) {
	r, repo, _ := viewFixture(t, map[string]string{"a.txt": "a\n"})
	dir := repo.TopLevel
	rawGit(t, dir, "remote", "add", "origin", t.TempDir()) // never fetched: its tracking ref does not exist
	rawGit(t, dir, "config", "branch.main.remote", "origin")
	rawGit(t, dir, "config", "branch.main.merge", "refs/heads/main")
	adopt(t, r) // the configuration changed since the fixture adopted it
	res := runStatus(t, r, repo, newFakeView(t, map[string]string{"a.txt": "a\n"}), StatusOptions{})
	if u := res.Upstream; u == nil || !u.Gone || u.Ref != "refs/remotes/origin/main" {
		t.Fatalf("upstream %+v, want a gone origin/main", u)
	}
}

func TestStatusDetachedAndUnborn(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a.txt": "a\n"})
	rawGit(t, repo.TopLevel, "checkout", "-q", "--detach")
	res := runStatus(t, r, repo, newFakeView(t, map[string]string{"a.txt": "a\n"}), StatusOptions{})
	if !res.Detached || res.Branch != "" || res.Tip != tip || res.Upstream != nil {
		t.Fatalf("status %+v, want detached at %s", res, tip)
	}

	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	adopt(t, r)
	repo, err := r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	writeWork(t, dir, "new.txt", "n\n")
	rawGit(t, dir, "add", "--", "new.txt")
	res = runStatus(t, r, repo, newFakeView(t, map[string]string{"new.txt": "n\n", "other.txt": "o\n"}), StatusOptions{})
	if !res.Unborn || res.Tip != "" {
		t.Fatalf("status %+v, want an unborn branch", res)
	}
	wantStatus(t, res, "new.txt staged", "other.txt untracked")
}

func TestStatusSubdirectoryWorkspaceRoot(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	commitFile(t, dir, "outside.txt", "o\n")
	commitFile(t, dir, "ws/in.txt", "i\n")
	commitFile(t, dir, "ws/gone.txt", "g\n")
	writeWork(t, dir, "outside.txt", "changed\n")
	writeWork(t, dir, "ws/staged.txt", "s\n")
	rawGit(t, dir, "add", "--", "outside.txt", "ws/staged.txt")
	sub, err := NewRunner(Config{Binary: r.binary, WorkTree: filepath.Join(dir, "ws"), Path: os.Getenv("PATH")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	adopt(t, sub)
	repo, err := sub.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	res := runStatus(t, sub, repo, newFakeView(t, map[string]string{"in.txt": "i\n", "staged.txt": "s\n"}), StatusOptions{})
	wantStatus(t, res, "gone.txt deleted", "staged.txt staged")
}

func TestStatusStopsWhenTheViewIsTooLarge(t *testing.T) {
	r, repo, _ := viewFixture(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	_, err := r.Status(context.Background(), repo, newFakeView(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n"}), StatusOptions{MaxEntries: 1, MaxBytes: 1 << 20}, testTimeout)
	if CodeOf(err) != CodeViewTooLarge {
		t.Fatalf("returned %v, want %s", err, CodeViewTooLarge)
	}
}

func TestStatusDoesNotListAnIgnoredPathTheSnapshotRecordHolds(t *testing.T) {
	r, repo, _ := viewFixture(t, map[string]string{".gitignore": "*.log\nbuild/\n", "a.txt": "a\n"})
	view := newFakeView(t, map[string]string{
		".gitignore": "*.log\nbuild/\n", "a.txt": "a\n", "noise.log": "n\n", "build/out": "o\n", "seen.txt": "s\n",
	})
	view.known = []string{"noise.log", "build/out", "seen.txt"}
	// A known path is compared for git_diff whether or not it is ignored; status does not list it.
	wantStatus(t, runStatus(t, r, repo, view, StatusOptions{}), "seen.txt untracked")
	diff, err := r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: runStatus(t, r, repo, view, StatusOptions{}).Tip, MaxEntries: 100, MaxBytes: 1 << 20}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range diff.Changes {
		got = append(got, c.Path)
	}
	if strings.Join(got, ",") != "build/out,noise.log,seen.txt" {
		t.Fatalf("git_diff changes %v, want the known ignored paths kept", got)
	}
}
