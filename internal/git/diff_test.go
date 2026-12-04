package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiffBetweenTwoCommits(t *testing.T) {
	h := newHistory(t)
	d, err := h.r.Diff(context.Background(), h.c3, DiffOptions{From: h.c1}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"diff --git a/b.txt b/b.txt", "+2", "diff --git a/f.txt b/f.txt", "+f", "diff --git a/c.txt b/c.txt", "+3"} {
		if !strings.Contains(d.Patch, want) {
			t.Errorf("patch lacks %q:\n%s", want, d.Patch)
		}
	}
	if d.OmittedPaths != 0 || strings.Contains(d.Patch, "protected") {
		t.Fatalf("nothing is protected: %+v", d)
	}
}

func TestDiffDefaultsToTheFirstParent(t *testing.T) {
	h := newHistory(t)
	d, err := h.r.Diff(context.Background(), h.c3, DiffOptions{}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d.Patch, "c.txt") || strings.Contains(d.Patch, "b.txt") {
		t.Fatalf("diff of c3 against its parent:\n%s", d.Patch)
	}
	// A merge is compared with its first parent: the file the feature branch brought.
	d, err = h.r.Diff(context.Background(), h.m, DiffOptions{}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d.Patch, "f.txt") || strings.Contains(d.Patch, "b.txt") {
		t.Fatalf("diff of the merge against its first parent:\n%s", d.Patch)
	}
	// A root commit is compared with nothing.
	d, err = h.r.Diff(context.Background(), h.c1, DiffOptions{}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d.Patch, "new file mode") || !strings.Contains(d.Patch, "+1") {
		t.Fatalf("diff of the root commit:\n%s", d.Patch)
	}
}

func TestDiffUnderAPathIsLiteral(t *testing.T) {
	h := newHistory(t)
	d, err := h.r.Diff(context.Background(), h.c3, DiffOptions{From: h.c1, Path: "./b.txt"}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d.Patch, "b.txt") || strings.Contains(d.Patch, "c.txt") {
		t.Fatalf("diff under b.txt:\n%s", d.Patch)
	}
	for _, p := range []string{"*.txt", ":(glob)**"} {
		d, err = h.r.Diff(context.Background(), h.c3, DiffOptions{From: h.c1, Path: p}, testTimeout)
		if err != nil || d.Patch != "" {
			t.Fatalf("path %q matched: %q, %v", p, d.Patch, err)
		}
	}
	if _, err := h.r.Diff(context.Background(), h.c3, DiffOptions{Path: "../x"}, testTimeout); CodeOf(err) != CodeBadPath {
		t.Fatalf("path leaving the workspace: %v", err)
	}
	if _, err := h.r.Diff(context.Background(), "HEAD", DiffOptions{}, testTimeout); err == nil {
		t.Fatal("a revision that is not an id was accepted")
	}
}

func TestDiffRenamesAreNotDetectedAndBinaryIsNamed(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	body := strings.Repeat("some line of text\n", 20)
	c1 := commitAs(t, dir, "one", "T", "t@example.com", map[string]string{"old.txt": body, "img.bin": "a\x00b"})
	rawGit(t, dir, "mv", "old.txt", "new.txt")
	if err := os.WriteFile(filepath.Join(dir, "img.bin"), []byte("a\x00c"), 0o644); err != nil {
		t.Fatal(err)
	}
	rawGit(t, dir, "add", "-A")
	rawGit(t, dir, "commit", "-q", "-m", "rename")
	c2 := rawGit(t, dir, "rev-parse", "HEAD")
	adopt(t, r)
	d, err := r.Diff(context.Background(), c2, DiffOptions{From: c1}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(d.Patch, "rename") || !strings.Contains(d.Patch, "deleted file mode") || !strings.Contains(d.Patch, "new file mode") {
		t.Fatalf("a rename was detected:\n%s", d.Patch)
	}
	if !strings.Contains(d.Patch, "binary img.bin\n") || strings.Contains(d.Patch, "Binary files") {
		t.Fatalf("binary file not reported by name:\n%s", d.Patch)
	}
}

func TestDiffLeavesOutProtectedPathsOnBothSidesWithTheCount(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	c1 := commitAs(t, dir, "one", "T", "t@example.com", map[string]string{"secret.env": "TOKEN=abc\nTOKEN=abc\nTOKEN=abc\n", "keep.txt": "keep\n"})
	// The protected file is changed, and renamed to a path that is protected too and to one that is not.
	rawGit(t, dir, "mv", "secret.env", "secret2.env")
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rawGit(t, dir, "add", "-A")
	rawGit(t, dir, "commit", "-q", "-m", "rename and change")
	c2 := rawGit(t, dir, "rev-parse", "HEAD")
	adopt(t, r)
	protected := func(p string) bool { return strings.HasSuffix(p, ".env") }
	d, err := r.Diff(context.Background(), c2, DiffOptions{From: c1, Protected: protected}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(d.Patch, "secret") || strings.Contains(d.Patch, "TOKEN") {
		t.Fatalf("a protected path is in the result:\n%s", d.Patch)
	}
	if !strings.Contains(d.Patch, "+kept") || d.OmittedPaths != 2 {
		t.Fatalf("result %+v", d)
	}
	if !strings.HasSuffix(d.Patch, "\n"+OmittedLine(2)+"\n") {
		t.Fatalf("the result does not end with the count line:\n%s", d.Patch)
	}
	// Under a protected path argument: not_found.
	if _, err := r.Diff(context.Background(), c2, DiffOptions{From: c1, Path: "secret.env", Protected: protected}, testTimeout); CodeOf(err) != CodeNotFound {
		t.Fatalf("a protected path argument: %v", err)
	}
	// A directory argument does not bring a protected file under it back.
	rawGit(t, dir, "checkout", "-q", "-b", "dirs", c1)
	if err := os.MkdirAll(filepath.Join(dir, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	c3 := commitAs(t, dir, "dirs", "T", "t@example.com", map[string]string{"d/x.txt": "x\n", "d/y.env": "y\n"})
	d, err = r.Diff(context.Background(), c3, DiffOptions{From: c1, Path: "d", Protected: protected}, testTimeout)
	if err != nil || strings.Contains(d.Patch, "y.env") || !strings.Contains(d.Patch, "d/x.txt") || d.OmittedPaths != 1 {
		t.Fatalf("%+v, %v", d, err)
	}
}

func TestDiffOfAWorkspaceBelowTheRepositoryRootReturnsNoPathOutsideIt(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	c1 := commitAs(t, dir, "one", "T", "t@example.com", map[string]string{"top.txt": "t\n", "sub/in.txt": "i\n", "sub/deep/d.txt": "d\n"})
	c2 := commitAs(t, dir, "two", "T", "t@example.com", map[string]string{"top.txt": "T\n", "sub/in.txt": "I\n", "sub/deep/d.txt": "D\n", "sub/p.env": "p\n"})
	sub, err := NewRunner(Config{Binary: r.binary, WorkTree: filepath.Join(r.workTree, "sub"), Path: r.path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	// The configuration is captured from the repository's top and adopted by the runner below it.
	captured, err := r.Capture(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if err := sub.Adopt(captured); err != nil {
		t.Fatal(err)
	}
	d, err := sub.Diff(context.Background(), c2, DiffOptions{From: c1, Protected: func(p string) bool { return p == "p.env" }}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"diff --git a/in.txt b/in.txt", "diff --git a/deep/d.txt b/deep/d.txt"} {
		if !strings.Contains(d.Patch, want) {
			t.Errorf("patch lacks %q:\n%s", want, d.Patch)
		}
	}
	if strings.Contains(d.Patch, "top.txt") || strings.Contains(d.Patch, "sub/") || strings.Contains(d.Patch, "p.env") || d.OmittedPaths != 1 {
		t.Fatalf("a path outside the workspace root, or a protected one, is in the result:\n%s", d.Patch)
	}
}
