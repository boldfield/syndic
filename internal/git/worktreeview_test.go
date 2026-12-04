package git

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// fakeView is a WorkTreeView over a map: the content of each file the view holds. A path in
// known with no content is a recorded absence. Every call is logged, so that a test can say what
// was listed, statted and read.
type fakeView struct {
	files map[string]string
	// dirs are empty directories, which files alone cannot make.
	dirs   []string
	known  []string
	staged []string
	log    []string
	// onList and onRead run before a listing and before each piece read; a test cancels there.
	onList func(dir string)
	onRead func(path string)
	// pieces is the size of the pieces Open serves; 0 means a piece is as big as asked.
	pieces int
	// refuseOpen names a path whose Open fails the test.
	refuseOpen map[string]bool
	t          *testing.T
}

func newFakeView(t *testing.T, files map[string]string) *fakeView {
	return &fakeView{files: files, t: t}
}

func (f *fakeView) isDir(p string) bool {
	for _, d := range f.dirs {
		if d == p {
			return true
		}
	}
	for name := range f.files {
		if p == "" || strings.HasPrefix(name, p+"/") {
			return true
		}
	}
	return false
}

func (f *fakeView) Stat(_ context.Context, p string) (ViewKind, int64, error) {
	f.log = append(f.log, "stat "+p)
	if c, ok := f.files[p]; ok {
		return ViewFile, int64(len(c)), nil
	}
	if f.isDir(p) {
		return ViewDir, 0, nil
	}
	return ViewAbsent, 0, nil
}

type fakeReader struct {
	f    *fakeView
	path string
	r    *bytes.Reader
}

func (r *fakeReader) Read(b []byte) (int, error) {
	if r.f.onRead != nil {
		r.f.onRead(r.path)
	}
	if r.f.pieces > 0 && len(b) > r.f.pieces {
		b = b[:r.f.pieces]
	}
	return r.r.Read(b)
}
func (r *fakeReader) Close() error { return nil }

func (f *fakeView) Open(_ context.Context, p string) (io.ReadCloser, error) {
	f.log = append(f.log, "open "+p)
	if f.refuseOpen[p] {
		f.t.Errorf("%s was read", p)
	}
	c, ok := f.files[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return &fakeReader{f: f, path: p, r: bytes.NewReader([]byte(c))}, nil
}

func (f *fakeView) List(_ context.Context, dir string) ([]ViewEntry, error) {
	f.log = append(f.log, "list "+dir)
	if f.onList != nil {
		f.onList(dir)
	}
	seen := map[string]ViewKind{}
	for name := range f.files {
		rest := name
		if dir != "" {
			var ok bool
			if rest, ok = strings.CutPrefix(name, dir+"/"); !ok {
				continue
			}
		}
		first, more, nested := strings.Cut(rest, "/")
		_ = more
		if nested {
			seen[first] = ViewDir
		} else {
			seen[first] = ViewFile
		}
	}
	for _, d := range f.dirs {
		if parent, name, ok := cutLast(d); parent == dir && ok {
			seen[name] = ViewDir
		}
	}
	var out []ViewEntry
	for n, k := range seen {
		out = append(out, ViewEntry{Name: n, Kind: k})
	}
	return out, nil
}

func (f *fakeView) StagedPaths() []string { return f.staged }
func (f *fakeView) KnownPaths() []string  { return f.known }

func (f *fakeView) touched(prefix string) bool {
	for _, l := range f.log {
		if _, p, _ := strings.Cut(l, " "); p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

func changesOf(res ViewDiffResult) []string {
	var out []string
	for _, c := range res.Changes {
		out = append(out, string(c.Kind)+" "+c.Path)
	}
	sort.Strings(out)
	return out
}

func wantChanges(t *testing.T, res ViewDiffResult, want ...string) {
	t.Helper()
	sort.Strings(want)
	got := changesOf(res)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("changes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// viewFixture is a repository with one commit holding the files, adopted by its runner.
func viewFixture(t *testing.T, files map[string]string) (*Runner, *Repository, string) {
	t.Helper()
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	tip := commitAs(t, dir, "one", "T", "t@example.com", files)
	adopt(t, r)
	repo, err := r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	return r, repo, tip
}

func bigBounds(o ViewDiffOptions) ViewDiffOptions {
	if o.MaxEntries == 0 {
		o.MaxEntries = 1000
	}
	if o.MaxBytes == 0 {
		o.MaxBytes = 1 << 20
	}
	return o
}

func TestViewDiffReportsChangedDeletedAndUntracked(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"same.txt": "s\n", "edit.txt": "old\n", "gone.txt": "g\n", "sub/keep.txt": "k\n"})
	view := newFakeView(t, map[string]string{
		"same.txt": "s\n", "edit.txt": "new\n", "sub/keep.txt": "k\n",
		"fresh.txt": "f\n", "newdir/deep/file.txt": "n\n", "empty.txt": "",
	})
	res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "changed edit.txt", "deleted gone.txt", "added fresh.txt", "added newdir/deep/file.txt", "added empty.txt")
}

func TestViewDiffLineEndingsAloneAreAChange(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"crlf.txt": "a\nb\n", "lf.txt": "a\nb\n"})
	view := newFakeView(t, map[string]string{"crlf.txt": "a\r\nb\r\n", "lf.txt": "a\nb\n"})
	res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "changed crlf.txt")
	// The same length, one byte different.
	view = newFakeView(t, map[string]string{"crlf.txt": "a\nb\n", "lf.txt": "a\nc\n"})
	res, err = r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "changed lf.txt")
}

func TestViewDiffNeitherEntersNorReadsAnIgnoredDirectory(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{".gitignore": "build/\n*.log\n", "a.txt": "a\n"})
	view := newFakeView(t, map[string]string{
		".gitignore": "build/\n*.log\n", "a.txt": "a\n",
		"build/out.o": "o", "build/deep/x": "x", "run.log": "log", "src/new.go": "n", "src/debug.log": "d",
	})
	view.refuseOpen = map[string]bool{"build/out.o": true, "run.log": true}
	res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "added src/new.go")
	if view.touched("build") || view.touched("run.log") || view.touched("src/debug.log") {
		t.Fatalf("an ignored path was entered or read: %v", view.log)
	}
}

func TestViewDiffAStagedGitignoreGovernsForTheCaller(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a.txt": "a\n"})
	with := newFakeView(t, map[string]string{"a.txt": "a\n", ".gitignore": "gen/\n", "gen/out": "o", "other": "x"})
	with.staged = []string{".gitignore"}
	res, err := r.DiffView(context.Background(), repo, with, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "added .gitignore", "added other")
	if with.touched("gen") {
		t.Fatalf("the ignored directory was entered: %v", with.log)
	}
	if len(res.IgnoreSources) != 1 || res.IgnoreSources[0].Origin != OriginView {
		t.Fatalf("ignore sources = %+v", res.IgnoreSources)
	}
	// A caller whose view holds no such file sees gen/out.
	without := newFakeView(t, map[string]string{"a.txt": "a\n", "gen/out": "o", "other": "x"})
	res, err = r.DiffView(context.Background(), repo, without, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "added gen/out", "added other")
}

func TestViewDiffComparesATrackedFileThatIsNowIgnoredByContent(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	older := commitAs(t, dir, "one", "T", "t@example.com", map[string]string{"x.log": "log\n", "keep.txt": "k\n", "ign/y": "y\n"})
	rawGit(t, dir, "rm", "-q", "--cached", "x.log", "ign/y")
	commitAs(t, dir, "two", "T", "t@example.com", map[string]string{".gitignore": "*.log\nign/\n"})
	adopt(t, r)
	repo, err := r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	same := newFakeView(t, map[string]string{"x.log": "log\n", "keep.txt": "k\n", "ign/y": "y\n", ".gitignore": "*.log\nign/\n"})
	res, err := r.DiffView(context.Background(), repo, same, bigBounds(ViewDiffOptions{From: older}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	// The ignored files are in the older commit's tree, so they are required and compared by
	// content: neither deleted nor changed. .gitignore is new against the older commit.
	wantChanges(t, res, "added .gitignore")
	edited := newFakeView(t, map[string]string{"x.log": "LOG\n", "keep.txt": "k\n", "ign/y": "y\n", ".gitignore": "*.log\nign/\n"})
	res, err = r.DiffView(context.Background(), repo, edited, bigBounds(ViewDiffOptions{From: older}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "added .gitignore", "changed x.log")
}

func TestViewDiffARecordedAbsenceOfATrackedFileIsADeletion(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	view := newFakeView(t, map[string]string{"a.txt": "a\n"})
	view.known = []string{"b.txt", "unrelated/never"}
	res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "deleted b.txt")
}

func TestViewDiffRequiredPathsComeFromTheIndexTheRecordAndTheOverlay(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	tip := commitAs(t, dir, "one", "T", "t@example.com", map[string]string{"a.txt": "a\n", ".gitignore": "cache/\n"})
	// Staged in git's index, not in the commit; ignored, so a walk would not find it.
	if err := os.MkdirAll(filepath.Join(dir, "cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cache", "idx"), []byte("i"), 0o644); err != nil {
		t.Fatal(err)
	}
	rawGit(t, dir, "add", "-f", "cache/idx")
	adopt(t, r)
	repo, err := r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	view := newFakeView(t, map[string]string{
		"a.txt": "a\n", ".gitignore": "cache/\n", "cache/idx": "i", "cache/rec": "r", "cache/ovl": "o", "cache/skipped": "s",
	})
	view.known = []string{"cache/rec"}
	view.staged = []string{"cache/ovl"}
	res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "added cache/idx", "added cache/rec", "added cache/ovl")
	if view.touched("cache/skipped") {
		t.Fatal("a path that is ignored and not required was read")
	}
}

func TestViewDiffLeavesOutProtectedPathsAndGitDirectory(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a.txt": "a\n", "secret.env": "s\n"})
	view := newFakeView(t, map[string]string{"a.txt": "a\n", "secret.env": "changed", "new.env": "n", ".git/config": "c", "ok.txt": "o"})
	view.known = []string{".git/config"}
	protected := func(p string) bool { return strings.HasSuffix(p, ".env") }
	res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip, Protected: protected}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "added ok.txt")
	if view.touched(".git") || view.touched("secret.env") || view.touched("new.env") {
		t.Fatalf("a protected path was looked at: %v", view.log)
	}
}

func TestViewDiffUnderAPath(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"in/a.txt": "a\n", "in/b.txt": "b\n", "out/c.txt": "c\n"})
	view := newFakeView(t, map[string]string{"in/a.txt": "A\n", "in/b.txt": "b\n", "in/n.txt": "n", "out/c.txt": "C\n", "out/n": "n"})
	res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip, Path: "in"}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "changed in/a.txt", "added in/n.txt")
	if view.touched("out") {
		t.Fatalf("a path outside the subtree was looked at: %v", view.log)
	}
	// A path that is one file.
	res, err = r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip, Path: "in/n.txt"}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "added in/n.txt")
}

func TestViewDiffUnderAPathObeysGitignoresAbove(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a.txt": "a\n"})
	view := newFakeView(t, map[string]string{"a.txt": "a\n", ".gitignore": "sub/deep/\n", "sub/.gitignore": "*.tmp\n", "sub/x.tmp": "t", "sub/y.txt": "y", "sub/deep/z": "z"})
	res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip, Path: "sub"}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "added sub/.gitignore", "added sub/y.txt")
	res, err = r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip, Path: "sub/deep"}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res)
}

func TestViewDiffUnderAPathInAnIgnoredDirectoryReadsNothingInIt(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a.txt": "a\n"})
	// The rules inside the ignored directory are larger than the byte bound: reading them would
	// also be view_too_large.
	rules := strings.Repeat("#", 4096) + "\n!deep/\n"
	view := newFakeView(t, map[string]string{"a.txt": "a\n", ".gitignore": "sub/\n", "sub/.gitignore": rules, "sub/deep/new.txt": "n"})
	view.refuseOpen = map[string]bool{"sub/.gitignore": true, "sub/deep/new.txt": true}
	for _, path := range []string{"sub/deep", "sub/deep/new.txt"} {
		view.log = nil
		res, err := r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, Path: path, MaxEntries: 1000, MaxBytes: 1024}, testTimeout)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		wantChanges(t, res)
		if view.touched("sub") {
			t.Fatalf("%s: the ignored directory was entered or read: %v", path, view.log)
		}
	}
}

func TestViewDiffInASubdirectoryWorkspaceUsesTheRulesAboveIt(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	tip := commitAs(t, dir, "one", "T", "t@example.com", map[string]string{".gitignore": "*.out\n", "top.txt": "t\n", "ws/in.txt": "i\n", "ws/.keep": ""})
	ws, err := NewRunner(Config{Binary: r.binary, WorkTree: filepath.Join(r.workTree, "ws"), Path: r.path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	captured, err := r.Capture(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Adopt(captured); err != nil {
		t.Fatal(err)
	}
	repo, err := ws.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	above, err := ws.ReadAboveIgnores(context.Background(), repo, tip, nil, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	view := newFakeView(t, map[string]string{"in.txt": "I\n", ".keep": "", "a.out": "o", "b.txt": "b"})
	res, err := ws.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip, Outer: above.Sources}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "changed in.txt", "added b.txt")
	if view.touched("a.out") {
		t.Fatalf("a path the rule above the workspace root ignores was read: %v", view.log)
	}
	if len(res.IgnoreSources) != 1 || res.IgnoreSources[0].Origin != OriginIndex {
		t.Fatalf("ignore sources = %+v", res.IgnoreSources)
	}
}

func isTooLarge(err error) bool { return CodeOf(err) == CodeViewTooLarge }

func TestViewTooLargeByEntries(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a": "1", "b": "2"})
	view := newFakeView(t, map[string]string{"a": "1", "b": "2", "c": "3", "d/e": "4"})
	// a, b, c, d and d/e: five entries, of which a and b are required.
	res, err := r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, MaxEntries: 5, MaxBytes: 1 << 20}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if res.Entries != 5 {
		t.Fatalf("entries = %d, want 5 (a path counts once)", res.Entries)
	}
	res, err = r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, MaxEntries: 4, MaxBytes: 1 << 20}, testTimeout)
	if !isTooLarge(err) || len(res.Changes) != 0 {
		t.Fatalf("err = %v, result = %+v: want view_too_large and nothing", err, res)
	}
	// The required set alone passes the bound, before any walk.
	view.refuseOpen = map[string]bool{"a": true}
	_, err = r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, MaxEntries: 1, MaxBytes: 1 << 20}, testTimeout)
	if !isTooLarge(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestViewTooLargeCountsAnEmptyFile(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a": "1"})
	view := newFakeView(t, map[string]string{"a": "1", "empty": ""})
	if _, err := r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, MaxEntries: 1, MaxBytes: 1 << 20}, testTimeout); !isTooLarge(err) {
		t.Fatalf("an empty file did not count: %v", err)
	}
}

func TestViewTooLargeByBytes(t *testing.T) {
	big := strings.Repeat("x", 100)
	r, repo, tip := viewFixture(t, map[string]string{"a": big})
	view := newFakeView(t, map[string]string{"a": big})
	// The commit's side and the view's side alike: 200 bytes.
	res, err := r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, MaxEntries: 10, MaxBytes: 200}, testTimeout)
	if err != nil || res.Bytes != 200 {
		t.Fatalf("bytes = %d, err = %v", res.Bytes, err)
	}
	view.refuseOpen = map[string]bool{"a": true}
	res, err = r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, MaxEntries: 10, MaxBytes: 199}, testTimeout)
	if !isTooLarge(err) || len(res.Changes) != 0 {
		t.Fatalf("err = %v, result = %+v", err, res)
	}
}

func TestViewTooLargeChecksSizeBeforeReading(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a": "small"})
	huge := strings.Repeat("h", 4096)
	// A required file whose view side alone passes the bound, and an untracked one.
	for name, files := range map[string]map[string]string{
		"required":  {"a": huge},
		"untracked": {"a": "small", "huge": huge},
	} {
		view := newFakeView(t, files)
		view.refuseOpen = map[string]bool{"huge": true, "a": name == "required"}
		_, err := r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, MaxEntries: 10, MaxBytes: 1000}, testTimeout)
		if !isTooLarge(err) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}

func TestViewTooLargeByIgnoreRules(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a": "1"})
	rules := strings.Repeat("*.zzz\n", 20) // 120 bytes
	view := newFakeView(t, map[string]string{"a": "1", ".gitignore": rules, "sub/.gitignore": rules})
	// a: 2 bytes; .gitignore is 120 as rules and, being untracked, 120 as a file; sub's is 120 as
	// rules and 120 as a file.
	_, err := r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, MaxEntries: 20, MaxBytes: 2 + 4*120}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, MaxEntries: 20, MaxBytes: 2 + 4*120 - 1}, testTimeout); !isTooLarge(err) {
		t.Fatalf("ignore rules were not counted: %v", err)
	}
	// Outer rules count, once, unless already counted.
	outer := []IgnoreSource{{Data: []byte(rules), Origin: OriginExclude}}
	plain := newFakeView(t, map[string]string{"a": "1"})
	res, err := r.DiffView(context.Background(), repo, plain, ViewDiffOptions{From: tip, MaxEntries: 20, MaxBytes: 2 + 120, Outer: outer}, testTimeout)
	if err != nil || res.Bytes != 2+120 {
		t.Fatalf("bytes = %d, err = %v", res.Bytes, err)
	}
	if _, err = r.DiffView(context.Background(), repo, plain, ViewDiffOptions{From: tip, MaxEntries: 20, MaxBytes: 2 + 119, Outer: outer}, testTimeout); !isTooLarge(err) {
		t.Fatalf("err = %v", err)
	}
	outer[0].Counted = true
	if res, err = r.DiffView(context.Background(), repo, plain, ViewDiffOptions{From: tip, MaxEntries: 20, MaxBytes: 2, Outer: outer}, testTimeout); err != nil || res.Bytes != 2 {
		t.Fatalf("bytes = %d, err = %v", res.Bytes, err)
	}
}

func TestViewDiffCancelledDuringTheWalk(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a": "1"})
	view := newFakeView(t, map[string]string{"a": "1", "d1/x": "x", "d2/y": "y", "d3/z": "z"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lists := 0
	view.onList = func(string) {
		if lists++; lists == 2 {
			cancel()
		}
	}
	res, err := r.DiffView(ctx, repo, view, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if !errors.Is(err, context.Canceled) || len(res.Changes) != 0 {
		t.Fatalf("err = %v, result = %+v", err, res)
	}
	if lists > 2 {
		t.Fatalf("the walk went on after the cancellation: %d listings", lists)
	}
}

func TestViewDiffCancelledDuringAComparison(t *testing.T) {
	body := strings.Repeat("0123456789abcdef", 4096) // 64 KiB: more than one piece
	r, repo, tip := viewFixture(t, map[string]string{"big": body})
	view := newFakeView(t, map[string]string{"big": body})
	view.pieces = 1000
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reads := 0
	view.onRead = func(string) {
		if reads++; reads == 3 {
			cancel()
		}
	}
	_, err := r.DiffView(ctx, repo, view, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if reads != 3 {
		t.Fatalf("the comparison went on after the cancellation: %d reads", reads)
	}
}

func TestViewDiffCancelledBetweenEntries(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a": "1", "b": "2", "c": "3"})
	view := newFakeView(t, map[string]string{"a": "1", "b": "2", "c": "3"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n := 0
	view.onRead = func(string) {}
	counting := &cancelOnStat{fakeView: view, after: 1, cancel: cancel, n: &n}
	_, err := r.DiffView(ctx, repo, counting, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if n != 1 {
		t.Fatalf("%d entries were looked at after the cancellation", n)
	}
}

type cancelOnStat struct {
	*fakeView
	after  int
	cancel func()
	n      *int
}

func (c *cancelOnStat) Stat(ctx context.Context, p string) (ViewKind, int64, error) {
	*c.n++
	if *c.n == c.after {
		c.cancel()
	}
	return c.fakeView.Stat(ctx, p)
}

func TestViewDiffBinaryContentIsRawBytes(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"bin": "a\x00b\x00c"})
	view := newFakeView(t, map[string]string{"bin": "a\x00b\x00d"})
	res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "changed bin")
}

// cutLast splits "a/b/c" into "a/b" and "c"; a lone name has the root, "", as its parent.
func cutLast(p string) (parent, name string, ok bool) {
	i := strings.LastIndex(p, "/")
	if i < 0 {
		return "", p, true
	}
	return p[:i], p[i+1:], true
}

func TestViewTooLargeByEntriesInATreeOfEmptyDirectories(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a": "1"})
	view := newFakeView(t, map[string]string{"a": "1"})
	view.dirs = []string{"d1", "d2", "d3"}
	// a, d1, d2 and d3: four entries, three of them directories with nothing in them.
	res, err := r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, MaxEntries: 4, MaxBytes: 1 << 20}, testTimeout)
	if err != nil || res.Entries != 4 {
		t.Fatalf("entries = %d, err = %v", res.Entries, err)
	}
	res, err = r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, MaxEntries: 3, MaxBytes: 1 << 20}, testTimeout)
	if !isTooLarge(err) || len(res.Changes) != 0 {
		t.Fatalf("err = %v, result = %+v: want view_too_large and nothing", err, res)
	}
}

func TestViewTooLargeForACommitOfManyEmptyFiles(t *testing.T) {
	files := map[string]string{}
	view := newFakeView(t, map[string]string{})
	view.refuseOpen = map[string]bool{}
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		files[n] = ""
		view.refuseOpen[n] = true
	}
	r, repo, tip := viewFixture(t, files)
	res, err := r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, MaxEntries: 4, MaxBytes: 1 << 20}, testTimeout)
	if !isTooLarge(err) || len(res.Changes) != 0 {
		t.Fatalf("err = %v, result = %+v: want view_too_large and nothing", err, res)
	}
	for _, l := range view.log {
		if strings.HasPrefix(l, "open ") {
			t.Fatalf("%s: nothing is opened when the required set passes the bound", l)
		}
	}
}

func TestViewDiffObtainsTheContentOfEveryRequiredFile(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"same-size": "abc", "longer": "abcdef", "empty": ""})
	view := newFakeView(t, map[string]string{"same-size": "abd", "longer": "ab", "empty": "", "recorded": "new", "staged": "new"})
	view.known = []string{"recorded"}
	view.staged = []string{"staged"}
	res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "changed same-size", "changed longer", "added recorded", "added staged")
	for _, p := range []string{"same-size", "longer", "empty", "recorded", "staged"} {
		if !slicesContains(view.log, "open "+p) {
			t.Errorf("the content of the required path %s was not obtained", p)
		}
	}
}

func slicesContains(list []string, s string) bool {
	for _, l := range list {
		if l == s {
			return true
		}
	}
	return false
}

// streamProbe is a starter that records what the commit's blob is delivered as.
type streamProbe struct {
	writes, largest int
	cancel          func()
}

func (p *streamProbe) Start(ctx context.Context, pr Process) (Outcome, error) {
	return ExecStarter{}.Start(ctx, pr)
}

func (p *streamProbe) StartStream(ctx context.Context, pr Process, w io.Writer) (Outcome, error) {
	if !slicesContains(pr.Args, "cat-file") {
		return ExecStarter{}.StartStream(ctx, pr, w)
	}
	return ExecStarter{}.StartStream(ctx, pr, writerFunc(func(b []byte) (int, error) {
		p.writes++
		p.largest = max(p.largest, len(b))
		if p.cancel != nil && p.writes == 2 {
			p.cancel()
		}
		return w.Write(b)
	}))
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

func TestViewDiffReadsTheCommitsSideInPieces(t *testing.T) {
	body := strings.Repeat("0123456789abcdef", 1<<16) // 1 MiB
	r, repo, tip := viewFixture(t, map[string]string{"big": body})
	probe := &streamProbe{}
	r.starter = probe
	view := newFakeView(t, map[string]string{"big": body})
	res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip, MaxBytes: 4 << 20}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res)
	if probe.writes < 2 || probe.largest >= len(body) {
		t.Fatalf("the commit's blob came in %d writes, the largest of %d bytes: it was held whole", probe.writes, probe.largest)
	}
}

func TestViewDiffCancelledBetweenThePiecesOfTheCommitsSide(t *testing.T) {
	body := strings.Repeat("0123456789abcdef", 1<<16)
	r, repo, tip := viewFixture(t, map[string]string{"big": body})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	probe := &streamProbe{cancel: cancel}
	r.starter = probe
	view := newFakeView(t, map[string]string{"big": body})
	reads := 0
	view.onRead = func(string) { reads++ }
	_, err := r.DiffView(ctx, repo, view, bigBounds(ViewDiffOptions{From: tip, MaxBytes: 4 << 20}), testTimeout)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if probe.writes != 2 || reads > 2*(probe.largest/comparePiece+1) {
		t.Fatalf("the comparison went on after the cancellation: %d writes, %d reads", probe.writes, reads)
	}
}

func TestViewDiffAMismatchStopsTheCommitsStream(t *testing.T) {
	body := strings.Repeat("0123456789abcdef", 1<<16)
	r, repo, tip := viewFixture(t, map[string]string{"big": body})
	probe := &streamProbe{}
	r.starter = probe
	view := newFakeView(t, map[string]string{"big": "X" + body[1:]})
	res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip, MaxBytes: 4 << 20}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "changed big")
	if probe.writes != 1 {
		t.Fatalf("%d writes after the first piece differed", probe.writes)
	}
}

func TestViewDiffRefusesAStarterThatCannotStream(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a": "one"})
	r.starter = struct{ Starter }{ExecStarter{}}
	view := newFakeView(t, map[string]string{"a": "one"})
	_, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if !errors.Is(err, ErrNotStreaming) {
		t.Fatalf("err = %v, want ErrNotStreaming", err)
	}
}

func TestViewDiffAPathTheRulesIgnoreIsNotLookedAt(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a.txt": "a\n"})
	for _, rules := range []string{"sub/\nskip.txt\n", "sub\nskip.txt\n"} {
		view := newFakeView(t, map[string]string{"a.txt": "a\n", ".gitignore": rules, "sub/new.txt": "n", "skip.txt": "s"})
		view.refuseOpen = map[string]bool{"sub/new.txt": true, "skip.txt": true}
		for _, path := range []string{"sub", "skip.txt"} {
			view.log = nil
			res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip, Path: path}), testTimeout)
			if err != nil {
				t.Fatalf("%q, %s: %v", rules, path, err)
			}
			wantChanges(t, res)
			if view.touched(path) {
				t.Fatalf("%q, %s: the ignored path was looked at: %v", rules, path, view.log)
			}
		}
	}
}

func TestViewDiffAFileNamedByAPatternForDirectoriesIsDiscovered(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a.txt": "a\n"})
	view := newFakeView(t, map[string]string{"a.txt": "a\n", ".gitignore": "f/\n", "f": "x"})
	res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip, Path: "f"}), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "added f")
}

func TestViewTooLargeCountsTheListingThatJudgesAPathsKind(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a.txt": "a\n"})
	view := newFakeView(t, map[string]string{"a.txt": "a\n", ".gitignore": "f/\n", "f": "x", "sibling": "s"})
	// Listing the workspace root to learn that f is a file enumerates four entries.
	_, err := r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, Path: "f", MaxEntries: 3, MaxBytes: 1 << 20}, testTimeout)
	if !isTooLarge(err) {
		t.Fatalf("err = %v", err)
	}
	if view.touched("f") {
		t.Fatalf("f was looked at past the entry bound: %v", view.log)
	}
	// At the listing's size the call succeeds: f, counted in the listing, is not counted again.
	res, err := r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, Path: "f", MaxEntries: 4, MaxBytes: 1 << 20}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, res, "added f")
}

func TestViewDiffCancelledAfterTheListingThatJudgesAPathsKind(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a.txt": "a\n"})
	view := newFakeView(t, map[string]string{"a.txt": "a\n", ".gitignore": "f/\n", "f": "x"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	view.onList = func(string) { cancel() }
	_, err := r.DiffView(ctx, repo, view, bigBounds(ViewDiffOptions{From: tip, Path: "f"}), testTimeout)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if view.touched("f") {
		t.Fatalf("f was looked at after the cancellation: %v", view.log)
	}
}

func TestViewTooLargeBeforeAGitignoreIsLookedAt(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a": "1"})
	view := newFakeView(t, map[string]string{"a": "1", ".gitignore": "x\n"})
	view.refuseOpen = map[string]bool{".gitignore": true}
	// The required a fills the bound; the .gitignore entry would pass it.
	_, err := r.DiffView(context.Background(), repo, view, ViewDiffOptions{From: tip, MaxEntries: 1, MaxBytes: 1 << 20}, testTimeout)
	if !isTooLarge(err) {
		t.Fatalf("err = %v", err)
	}
	if view.touched(".gitignore") {
		t.Fatalf("the .gitignore was looked at past the entry bound: %v", view.log)
	}
}

func TestViewDiffCancelledAfterAListingLooksAtNoGitignore(t *testing.T) {
	r, repo, tip := viewFixture(t, map[string]string{"a": "1"})
	view := newFakeView(t, map[string]string{"a": "1", ".gitignore": "x\n"})
	view.refuseOpen = map[string]bool{".gitignore": true}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	view.onList = func(string) { cancel() }
	_, err := r.DiffView(ctx, repo, view, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if view.touched(".gitignore") {
		t.Fatalf("the .gitignore was looked at after the cancellation: %v", view.log)
	}
}

func TestViewDiffAMissingBlobInAPartialCloneIsObjectUnavailable(t *testing.T) {
	// v14 section 8, "Reads are inert": an object missing from a partial clone is not fetched, and
	// the read that needs it is object_unavailable. ls-tree --long prints BAD in the size column
	// of such a blob and exits zero, so the tree's listing itself has to say so.
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	tip := commitAs(t, dir, "one", "T", "t@example.com", map[string]string{"a.txt": "hello\n", "b.txt": "x"})
	blob := rawGit(t, dir, "rev-parse", tip+":a.txt")
	// A promisor remote at a path that does not exist: nothing can be fetched from it, and the
	// runner's reads allow no transport in any case.
	rawGit(t, dir, "config", "remote.origin.url", filepath.Join(t.TempDir(), "nowhere"))
	rawGit(t, dir, "config", "remote.origin.promisor", "true")
	rawGit(t, dir, "config", "remote.origin.partialclonefilter", "blob:none")
	rawGit(t, dir, "config", "extensions.partialClone", "origin")
	if err := os.Remove(filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])); err != nil {
		t.Fatal(err)
	}
	adopt(t, r)
	repo, err := r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	view := newFakeView(t, map[string]string{"a.txt": "hello\n", "b.txt": "x"})
	res, err := r.DiffView(context.Background(), repo, view, bigBounds(ViewDiffOptions{From: tip}), testTimeout)
	if CodeOf(err) != CodeObjectUnavailable || len(res.Changes) != 0 {
		t.Fatalf("err = %v, result = %+v: want %s and nothing", err, res, CodeObjectUnavailable)
	}
	for _, l := range view.log {
		if strings.HasPrefix(l, "open ") {
			t.Fatalf("%s: nothing is read when the commit's tree cannot be", l)
		}
	}
	// The object is missing, not merely unread: git's own presence check says so without fetching.
	if _, err := exec.Command("git", "-C", dir, "cat-file", "-e", blob).Output(); err == nil {
		t.Fatal("the blob is still present; the fixture did not remove it")
	}
}
