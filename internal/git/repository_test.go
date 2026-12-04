package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testTimeout = 30 * time.Second

// rawGit runs the developer's git directly in dir, under the isolated environment, to build the
// repository a test looks at.
func rawGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z", "GIT_LITERAL_PATHSPECS=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commitFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	rawGit(t, dir, "add", "--", name)
	rawGit(t, dir, "commit", "-q", "-m", "add "+name)
	return rawGit(t, dir, "rev-parse", "HEAD")
}

// historyRunner makes a repository with a main branch of three commits (c1, c2, c3), a feature
// branch of one commit on c1 merged into main (m), a tag and a remote-tracking branch.
type history struct {
	r                 *Runner
	dir               string
	c1, c2, c3, f1, m string
}

func newHistory(t *testing.T) history {
	t.Helper()
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	h := history{r: r, dir: dir}
	h.c1 = commitFile(t, dir, "a.txt", "1")
	rawGit(t, dir, "checkout", "-q", "-b", "feature/x")
	h.f1 = commitFile(t, dir, "f.txt", "f")
	rawGit(t, dir, "checkout", "-q", "main")
	h.c2 = commitFile(t, dir, "b.txt", "2")
	rawGit(t, dir, "merge", "-q", "--no-ff", "-m", "merge", "feature/x")
	h.m = rawGit(t, dir, "rev-parse", "HEAD")
	h.c3 = commitFile(t, dir, "c.txt", "3")
	adopt(t, r)
	return h
}

func (h history) resolve(t *testing.T, rev string) (string, error) {
	t.Helper()
	return h.r.ResolveRevision(context.Background(), rev, testTimeout)
}

func TestResolveRevisionGrammar(t *testing.T) {
	h := newHistory(t)
	rawGit(t, h.dir, "tag", "v1", h.c2)
	rawGit(t, h.dir, "tag", "-a", "-m", "annotated", "rel/1", h.c1)
	rawGit(t, h.dir, "update-ref", "refs/remotes/origin/main", h.c2)
	for _, tc := range []struct{ rev, want string }{
		{"HEAD", h.c3},
		{"HEAD~", h.m},
		{"HEAD^", h.m},
		{"HEAD~0", h.c3},
		{"HEAD^0", h.c3},
		{"HEAD~1", h.m},
		{"HEAD^2", ""},
		{"HEAD~1^2", h.f1},
		{"HEAD~1^1", h.c2},
		{"HEAD~2", h.c2},
		{"HEAD~3", h.c1}, // m's first parent is c2, whose parent is c1
		{"HEAD~~~", h.c1},
		{"HEAD^^^", h.c1},
		{"main", h.c3},
		{"main~3", h.c1},
		{"feature/x", h.f1},
		{"feature/x^", h.c1},
		{"origin/main", h.c2},
		{"v1", h.c2},
		{"rel/1", h.c1}, // an annotated tag peels to its commit
		{h.c2, h.c2},
		{strings.ToUpper(h.c2), h.c2},
		{h.c2[:7], h.c2},
		{h.c2[:7] + "^", h.c1},
	} {
		got, err := h.resolve(t, tc.rev)
		if tc.want == "" {
			if CodeOf(err) != CodeBadRevision {
				t.Errorf("%q = %q, %v; want bad_revision", tc.rev, got, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%q = %q, %v; want %s", tc.rev, got, err, tc.want)
		}
	}
}

func TestResolveRevisionHexBeforeNames(t *testing.T) {
	// A branch whose name is hexadecimal is not reachable by name: a hexadecimal base is an id.
	h := newHistory(t)
	rawGit(t, h.dir, "branch", "cafe", h.c1)
	if _, err := h.resolve(t, "cafe"); CodeOf(err) != CodeBadRevision {
		t.Errorf("err = %v, want bad_revision", err)
	}
}

func TestResolveRevisionNameOrder(t *testing.T) {
	h := newHistory(t)
	// The same name as a branch, a remote-tracking branch and a tag: the branch wins, then the
	// remote-tracking branch.
	rawGit(t, h.dir, "branch", "same", h.c1)
	rawGit(t, h.dir, "update-ref", "refs/remotes/same", h.c2)
	rawGit(t, h.dir, "tag", "same", h.c3)
	if got, _ := h.resolve(t, "same"); got != h.c1 {
		t.Errorf("same = %s, want the branch %s", got, h.c1)
	}
	rawGit(t, h.dir, "branch", "-D", "same")
	if got, _ := h.resolve(t, "same"); got != h.c2 {
		t.Errorf("same = %s, want the remote-tracking branch %s", got, h.c2)
	}
	rawGit(t, h.dir, "update-ref", "-d", "refs/remotes/same")
	if got, _ := h.resolve(t, "same"); got != h.c3 {
		t.Errorf("same = %s, want the tag %s", got, h.c3)
	}
}

func TestResolveRevisionRefusedForms(t *testing.T) {
	h := newHistory(t)
	rawGit(t, h.dir, "tag", "v1", h.c2)
	// A stash, whose id and name both must be refused.
	if err := os.WriteFile(filepath.Join(h.dir, "a.txt"), []byte("dirty"), 0o644); err != nil {
		t.Fatal(err)
	}
	rawGit(t, h.dir, "stash", "push", "-q", "-m", "s")
	stash := rawGit(t, h.dir, "rev-parse", "refs/stash")
	// An unreachable commit: made, then every ref to it removed. The reflog still holds it.
	rawGit(t, h.dir, "checkout", "-q", "-b", "gone")
	lost := commitFile(t, h.dir, "lost.txt", "x")
	rawGit(t, h.dir, "checkout", "-q", "main")
	rawGit(t, h.dir, "branch", "-D", "gone")
	// A detached commit is as unreachable.
	rawGit(t, h.dir, "checkout", "-q", "--detach")
	detached := commitFile(t, h.dir, "d.txt", "x")
	rawGit(t, h.dir, "checkout", "-q", "main")

	refused := []string{
		h.c1 + ".." + h.c3, "main..HEAD", "v1..main", // a range with two dots
		h.c1 + "..." + h.c3, "main...feature/x", // and with three
		"HEAD^-1", "HEAD^-", "HEAD^!", "HEAD^@", "HEAD@{1}", "HEAD@{0}", "main@{upstream}", "@{1}", "@",
		"HEAD:a.txt", "main:a.txt", h.c1 + ":a.txt", ":/add", ":0:a.txt",
		"refs/stash", "refs/heads/main", "refs/tags/v1", "stash", "stash@{0}",
		"-main", "--all", "-" + h.c1, "--output=x",
		stash, stash[:8], lost, detached, lost[:10],
		"", " HEAD", "HEAD ", "HEAD\n", "main\n", "a b", "HEAD~x", "HEAD~-1", "HEAD^{commit}", "HEAD^{tree}", "nosuch",
		"HEAD~99", "HEAD^3", "HEAD~99999999999999999999", "abc", "g123456", strings.Repeat("a", 65),
		"a..b", "main..", "../x", "feature/..x", "FETCH_HEAD", "ORIG_HEAD", "MERGE_HEAD", "head", "HEAD*", "ma?n", "ma[i]n", "main\x00",
		"HEAD" + strings.Repeat("^", 200),
	}
	for _, rev := range refused {
		if got, err := h.resolve(t, rev); CodeOf(err) != CodeBadRevision {
			t.Errorf("%q = %q, %v; want bad_revision", rev, got, err)
		}
	}
	// 200 bytes is allowed, 201 is not.
	long := "HEAD" + strings.Repeat("^0", 98)
	if len(long) != 200 {
		t.Fatalf("len = %d", len(long))
	}
	if got, err := h.resolve(t, long); err != nil || got != h.c3 {
		t.Errorf("200 bytes = %q, %v", got, err)
	}
	if _, err := h.resolve(t, long+"^"); CodeOf(err) != CodeBadRevision {
		t.Errorf("201 bytes: err = %v", err)
	}
}

func TestResolveRevisionNeverReachesAStashFromABranchName(t *testing.T) {
	// A name beginning with "refs/" is refused before git is asked; the stash ref holds a commit
	// and a branch called "stash" does not exist.
	h := newHistory(t)
	if err := os.WriteFile(filepath.Join(h.dir, "a.txt"), []byte("dirty"), 0o644); err != nil {
		t.Fatal(err)
	}
	rawGit(t, h.dir, "stash", "push", "-q")
	for _, rev := range []string{"stash", "refs/stash", "stash^", "stash~1"} {
		if _, err := h.resolve(t, rev); CodeOf(err) != CodeBadRevision {
			t.Errorf("%q: err = %v", rev, err)
		}
	}
}

func TestResolveRevisionReplacementObjectsAreOff(t *testing.T) {
	h := newHistory(t)
	// Replace c2 by f1: with replacement objects honored c2's text would show f1's commit.
	rawGit(t, h.dir, "replace", "-f", h.c2, h.f1)
	rawGit(t, h.dir, "tag", "v1", h.c2)
	if got, err := h.resolve(t, "v1"); err != nil || got != h.c2 {
		t.Errorf("v1 = %q, %v; want %s", got, err, h.c2)
	}
	if got, err := h.resolve(t, h.c2); err != nil || got != h.c2 {
		t.Errorf("c2 = %q, %v; want %s", got, err, h.c2)
	}
	// The parents are the real ones: c2's parent is c1, f1's is also c1, so use the merge's.
	rawGit(t, h.dir, "replace", "-f", h.m, h.c1)
	if got, err := h.resolve(t, "HEAD~"); err != nil || got != h.m {
		t.Errorf("HEAD~ = %q, %v; want %s", got, err, h.m)
	}
	if got, err := h.resolve(t, "HEAD~^2"); err != nil || got != h.f1 {
		t.Errorf("HEAD~^2 = %q, %v; want the merge's real second parent %s", got, err, h.f1)
	}
}

func TestResolveRevisionGraftsAreOff(t *testing.T) {
	h := newHistory(t)
	// Graft the tip onto c1: with grafts honored HEAD~ would be c1, not the merge.
	graft := filepath.Join(h.dir, ".git", "info", "grafts")
	if err := os.MkdirAll(filepath.Dir(graft), 0o755); err != nil {
		t.Fatal(err)
	}
	tip := rawGit(t, h.dir, "rev-parse", "HEAD")
	if err := os.WriteFile(graft, []byte(tip+" "+h.c1+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := h.resolve(t, "HEAD~"); err != nil || got != h.m {
		t.Errorf("HEAD~ = %q, %v; want %s", got, err, h.m)
	}
	if got, err := h.resolve(t, "HEAD~^2"); err != nil || got != h.f1 {
		t.Errorf("HEAD~^2 = %q, %v; want %s", got, err, h.f1)
	}
	// An unreachable commit stays unreachable when a branch tip is grafted onto it.
	rawGit(t, h.dir, "checkout", "-q", "--detach", h.c1)
	rawGit(t, h.dir, "commit", "-q", "--allow-empty", "-m", "orphan")
	orphan := rawGit(t, h.dir, "rev-parse", "HEAD")
	rawGit(t, h.dir, "checkout", "-q", "-")
	if err := os.WriteFile(graft, []byte(tip+" "+orphan+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.resolve(t, orphan); CodeOf(err) != CodeBadRevision {
		t.Errorf("grafted-in unreachable commit: err = %v, want bad_revision", err)
	}
}

func TestResolveRevisionUnborn(t *testing.T) {
	r, _ := realRunner(t)
	adopt(t, r)
	if _, err := r.ResolveRevision(context.Background(), "HEAD", testTimeout); CodeOf(err) != CodeBadRevision {
		t.Errorf("err = %v, want bad_revision", err)
	}
}

func TestResolveRevisionTagToATree(t *testing.T) {
	h := newHistory(t)
	tree := rawGit(t, h.dir, "rev-parse", "HEAD^{tree}")
	rawGit(t, h.dir, "tag", "treetag", tree)
	if _, err := h.resolve(t, "treetag"); CodeOf(err) != CodeBadRevision {
		t.Errorf("err = %v, want bad_revision", err)
	}
	if _, err := h.resolve(t, tree); CodeOf(err) != CodeBadRevision {
		t.Errorf("tree id: err = %v, want bad_revision", err)
	}
}

func TestResolvedRevisionIsAnId(t *testing.T) {
	// The id, not the text, goes to later commands: a name that git might read differently once a
	// work-tree file has that name still gives the same id.
	h := newHistory(t)
	if err := os.WriteFile(filepath.Join(h.dir, "main"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := h.resolve(t, "main")
	if err != nil || got != h.c3 || !objectIDPattern.MatchString(got) {
		t.Errorf("main = %q, %v", got, err)
	}
}

func TestParseRevision(t *testing.T) {
	p, err := ParseRevision("main~2^^3~")
	if err != nil {
		t.Fatal(err)
	}
	want := []RevisionStep{{true, 2}, {false, 1}, {false, 3}, {true, 1}}
	if p.Base != "main" || len(p.Steps) != len(want) {
		t.Fatalf("parsed %+v", p)
	}
	for i, s := range want {
		if p.Steps[i] != s {
			t.Errorf("step %d = %+v, want %+v", i, p.Steps[i], s)
		}
	}
}

func TestLocate(t *testing.T) {
	h := newHistory(t)
	repo, err := h.r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(h.dir)
	if repo.TopLevel != real || repo.GitDir != filepath.Join(real, ".git") || repo.Prefix != "" {
		t.Errorf("repo = %+v, want top %s", repo, real)
	}
}

func TestLocateSubdirectoryWorkspaceRoot(t *testing.T) {
	h := newHistory(t)
	sub := filepath.Join(h.dir, "pkg", "inner")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := NewRunner(Config{Binary: h.r.binary, WorkTree: sub, Path: os.Getenv("PATH")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	repo, err := r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(h.dir)
	if repo.Prefix != "pkg/inner" || repo.TopLevel != real {
		t.Errorf("repo = %+v", repo)
	}
}

func TestLocateNoRepository(t *testing.T) {
	isolate(t)
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	bin, _ = filepath.Abs(bin)
	dir := t.TempDir()
	r, err := NewRunner(Config{Binary: bin, WorkTree: dir, Path: os.Getenv("PATH")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if _, err := r.Locate(context.Background(), testTimeout); CodeOf(err) != CodeNoRepository {
		t.Errorf("err = %v, want no_repository", err)
	}
	// Inside a git directory there is no work tree either.
	h := newHistory(t)
	inGit, err := NewRunner(Config{Binary: bin, WorkTree: filepath.Join(h.dir, ".git"), Path: os.Getenv("PATH")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inGit.Close() })
	if _, err := inGit.Locate(context.Background(), testTimeout); CodeOf(err) != CodeNoRepository {
		t.Errorf("inside .git: err = %v, want no_repository", err)
	}
}

func TestReadState(t *testing.T) {
	h := newHistory(t)
	ctx := context.Background()
	repo, err := h.r.Locate(ctx, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	s, err := h.r.ReadState(ctx, repo, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if s != (State{Branch: "refs/heads/main", Tip: h.c3}) {
		t.Errorf("state = %+v", s)
	}
	rawGit(t, h.dir, "checkout", "-q", "--detach", h.c2)
	if s, _ = h.r.ReadState(ctx, repo, testTimeout); s != (State{Detached: true, Tip: h.c2}) {
		t.Errorf("detached state = %+v", s)
	}
}

func TestReadStateUnborn(t *testing.T) {
	r, _ := realRunner(t)
	adopt(t, r)
	ctx := context.Background()
	repo, err := r.Locate(ctx, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.ReadState(ctx, repo, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if !s.UnbornBranch || s.Tip != "" || s.Detached || !strings.HasPrefix(s.Branch, "refs/heads/") {
		t.Errorf("state = %+v", s)
	}
}

func TestReadStateOperationInProgress(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		make       func(t *testing.T, h history)
	}{
		{"merge", "merge", func(t *testing.T, h history) {
			rawGit(t, h.dir, "checkout", "-q", "-b", "left", h.c1)
			commitFile(t, h.dir, "x.txt", "left")
			rawGit(t, h.dir, "checkout", "-q", "-b", "right", h.c1)
			commitFile(t, h.dir, "x.txt", "right")
			failing(t, h.dir, "merge", "left")
		}},
		{"cherry-pick", "cherry-pick", func(t *testing.T, h history) {
			rawGit(t, h.dir, "checkout", "-q", "-b", "left", h.c1)
			commitFile(t, h.dir, "x.txt", "left")
			left := rawGit(t, h.dir, "rev-parse", "HEAD")
			rawGit(t, h.dir, "checkout", "-q", "-b", "right", h.c1)
			commitFile(t, h.dir, "x.txt", "right")
			failing(t, h.dir, "cherry-pick", left)
		}},
		{"revert", "revert", func(t *testing.T, h history) {
			commitFile(t, h.dir, "x.txt", "one")
			commitFile(t, h.dir, "x.txt", "two")
			first := rawGit(t, h.dir, "rev-parse", "HEAD~")
			failing(t, h.dir, "revert", first)
		}},
		{"rebase", "rebase", func(t *testing.T, h history) {
			rawGit(t, h.dir, "checkout", "-q", "-b", "left", h.c1)
			commitFile(t, h.dir, "x.txt", "left")
			rawGit(t, h.dir, "checkout", "-q", "-b", "right", h.c1)
			commitFile(t, h.dir, "x.txt", "right")
			failing(t, h.dir, "rebase", "left")
		}},
		{"bisect", "bisect", func(t *testing.T, h history) {
			rawGit(t, h.dir, "bisect", "start")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHistory(t)
			tc.make(t, h)
			ctx := context.Background()
			repo, err := h.r.Locate(ctx, testTimeout)
			if err != nil {
				t.Fatal(err)
			}
			s, err := h.r.ReadState(ctx, repo, testTimeout)
			if err != nil {
				t.Fatal(err)
			}
			if s.Operation != tc.want {
				t.Errorf("operation = %q, want %q", s.Operation, tc.want)
			}
		})
	}
}

// failing runs a git command that is expected to stop on a conflict.
func failing(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("git %v succeeded: %s", args, out)
	}
}

func TestNormalizePath(t *testing.T) {
	for in, want := range map[string]string{
		"a/b": "a/b", "./a//b/": "a/b", "a/./b": "a/b", ".": ".", "./": ".", "a/..b": "a/..b",
		":(top)x": ":(top)x", "*.txt": "*.txt",
	} {
		if got, err := NormalizePath(in); err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "/abs", "..", "a/../b", "../x", "a/..", "a\x00b"} {
		if _, err := NormalizePath(in); CodeOf(err) != CodeBadPath {
			t.Errorf("%q: err = %v, want bad_path", in, err)
		}
	}
}

func TestPathIsLiteral(t *testing.T) {
	h := newHistory(t)
	// Files named like pathspec magic and like a wildcard, beside ones the wildcard would match.
	commitFile(t, h.dir, "star*.txt", "s")
	starID := rawGit(t, h.dir, "rev-parse", "HEAD")
	commitFile(t, h.dir, "starX.txt", "x")
	commitFile(t, h.dir, ":(exclude)a.txt", "m")
	magicID := rawGit(t, h.dir, "rev-parse", "HEAD")
	commitFile(t, h.dir, ":(top)b.txt", "m")
	topID := rawGit(t, h.dir, "rev-parse", "HEAD")
	head, err := h.resolve(t, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	touching := func(path string) []string {
		t.Helper()
		ids, err := h.r.CommitsTouching(context.Background(), head, path, 100, testTimeout)
		if err != nil {
			t.Fatalf("%q: %v", path, err)
		}
		return ids
	}
	if got := touching("star*.txt"); len(got) != 1 || got[0] != starID {
		t.Errorf("wildcard path matched %v, want only %s", got, starID)
	}
	if got := touching("star?.txt"); len(got) != 0 {
		t.Errorf("? matched %v, want nothing", got)
	}
	if got := touching(":(exclude)a.txt"); len(got) != 1 || got[0] != magicID {
		t.Errorf("exclude magic = %v, want only %s", got, magicID)
	}
	if got := touching(":(top)b.txt"); len(got) != 1 || got[0] != topID {
		t.Errorf("top magic = %v, want only %s", got, topID)
	}
	// ":(top)" is not read as magic: a file that exists at the top by that spelling is not found.
	if got := touching(":(top)c.txt"); len(got) != 0 {
		t.Errorf("magic top found %v", got)
	}
	if got := touching("."); len(got) < 4 {
		t.Errorf("root path = %v", got)
	}
	if _, err := h.r.CommitsTouching(context.Background(), head, "../x", 10, testTimeout); CodeOf(err) != CodeBadPath {
		t.Errorf("err = %v, want bad_path", err)
	}
	if _, err := h.r.CommitsTouching(context.Background(), "main", "a.txt", 10, testTimeout); err == nil {
		t.Error("a revision text was accepted in place of an id")
	}
}
