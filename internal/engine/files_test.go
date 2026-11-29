package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	"github.com/boldfield/syndic/internal/workspace"
)

func filesTree(t *testing.T, files ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, f := range files {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("12345"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func filesConfined(t *testing.T, root string, patterns ...string) *workspace.Confined {
	t.Helper()
	c, err := workspace.OpenConfined(root, patterns)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func paths(r FilesReply) []string {
	var out []string
	for _, e := range r.Entries {
		out = append(out, e.Path)
	}
	return out
}

func pageAll(t *testing.T, c *workspace.Confined, req FilesRequest, scan, size int) ([]string, int) {
	t.Helper()
	var all []string
	pages := 0
	for {
		r, err := listFiles(c, req, scan, size)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		all = append(all, paths(r)...)
		if r.NextCursor == nil {
			return all, pages
		}
		if pages > 100000 {
			t.Fatal("paging does not end")
		}
		req.Cursor = *r.NextCursor
	}
}

func TestFilesPagesNestedInWalkOrder(t *testing.T) {
	root := filesTree(t, "a/b", "a/c", "a/d/e", "a-x", "a.txt", "z")
	c := filesConfined(t, root)
	want := []string{"a/b", "a/c", "a/d/e", "a-x", "a.txt", "z"}
	for _, limit := range []int{1, 2, 3, 200} {
		got, pages := pageAll(t, c, FilesRequest{Limit: limit}, MaxFilesExamined, 1<<20)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("limit %d: got %v, want %v", limit, got, want)
		}
		if limit == 200 {
			if pages != 1 {
				t.Fatalf("limit %d: %d pages, want 1", limit, pages)
			}
		}
	}
	r, _ := listFiles(c, FilesRequest{Limit: 1}, MaxFilesExamined, 1<<20)
	if len(r.Entries) != 1 || r.Entries[0].Size != 5 || r.NextCursor == nil {
		t.Fatalf("first page = %+v", r)
	}
}

func TestFilesExactLastPageHasNoCursor(t *testing.T) {
	c := filesConfined(t, filesTree(t, "a", "b"))
	r, _ := listFiles(c, FilesRequest{Limit: 2}, MaxFilesExamined, 1<<20)
	if len(r.Entries) != 2 || r.NextCursor != nil || r.Truncated {
		t.Fatalf("reply = %+v", r)
	}
}

func TestFilesQueryCaseInsensitiveSubstring(t *testing.T) {
	c := filesConfined(t, filesTree(t, "Src/Main.go", "src/x.txt", "readme"))
	r, _ := listFiles(c, FilesRequest{Query: "MAIN"}, MaxFilesExamined, 1<<20)
	if fmt.Sprint(paths(r)) != "[Src/Main.go]" {
		t.Fatalf("got %v", paths(r))
	}
}

func TestFilesOmitsSymlinksProtectedAndBadNames(t *testing.T) {
	root := filesTree(t, "ok.txt", "sub/.env", "sub/fine", "secret/k", "bad\nname")
	outside := filesTree(t, "out.txt")
	for _, l := range [][2]string{{outside, "dirlink"}, {filepath.Join(outside, "out.txt"), "filelink"}} {
		if err := os.Symlink(l[0], filepath.Join(root, l[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "bad\xffname"), nil, 0o644); err != nil {
		t.Skip("filesystem refuses non-UTF8 names")
	}
	c := filesConfined(t, root, "secret/", "**/.env")
	r, _ := listFiles(c, FilesRequest{}, MaxFilesExamined, 1<<20)
	if fmt.Sprint(paths(r)) != "[ok.txt sub/fine]" {
		t.Fatalf("got %v", paths(r))
	}
}

func TestFilesScanBoundTruncatesAndResumes(t *testing.T) {
	n := 205
	if testing.Short() {
		n = 25
	}
	var names []string
	for i := 0; i < n; i++ {
		names = append(names, fmt.Sprintf("f%05d", i))
	}
	c := filesConfined(t, filesTree(t, names...))
	scan := n / 5
	r, _ := listFiles(c, FilesRequest{Query: fmt.Sprintf("f%05d", n-1)}, scan, 1<<20)
	if !r.Truncated || len(r.Entries) != 0 || r.NextCursor == nil {
		t.Fatalf("first page = %+v", r)
	}
	got, _ := pageAll(t, c, FilesRequest{Query: fmt.Sprintf("f%05d", n-1)}, scan, 1<<20)
	if len(got) != 1 {
		t.Fatalf("got %v", got)
	}
	all, _ := pageAll(t, c, FilesRequest{}, scan, 1<<20)
	if len(all) != n {
		t.Fatalf("got %d files, want %d", len(all), n)
	}
}

func TestFilesFrameCapCutsWithCursor(t *testing.T) {
	var names []string
	for i := 0; i < 40; i++ {
		names = append(names, fmt.Sprintf("file%03d", i))
	}
	c := filesConfined(t, filesTree(t, names...))
	r, _ := listFiles(c, FilesRequest{}, MaxFilesExamined, 600)
	if len(r.Entries) == 0 || len(r.Entries) >= 40 || r.NextCursor == nil {
		t.Fatalf("reply = %d entries, cursor %v", len(r.Entries), r.NextCursor)
	}
	all, pages := pageAll(t, c, FilesRequest{}, MaxFilesExamined, 600)
	if len(all) != 40 || pages < 2 {
		t.Fatalf("got %d files in %d pages", len(all), pages)
	}
}

func TestEnumerateFilesWorkspaceIsExplicitAndConfined(t *testing.T) {
	e := &Engine{}
	root := filesTree(t, "only.txt")
	r, werr, err := e.EnumerateFiles(FilesRequest{Workspace: root})
	if err != nil || werr != nil || fmt.Sprint(paths(r)) != "[only.txt]" {
		t.Fatalf("got %v %v %v", paths(r), werr, err)
	}
	for _, req := range []FilesRequest{
		{Workspace: ""},
		{Workspace: "relative"},
		{Workspace: filepath.Join(root, "missing")},
		{Workspace: root, Limit: -1},
		{Workspace: root, Limit: MaxFilesLimit + 1},
	} {
		if _, werr, _ := e.EnumerateFiles(req); werr == nil || werr.Code != wire.ErrorCodeBadRequest {
			t.Fatalf("%+v: want bad_request, got %v", req, werr)
		}
	}
}

func TestFilesEncodedReplyFitsCap(t *testing.T) {
	var names []string
	for i := 0; i < 30; i++ {
		names = append(names, fmt.Sprintf("<&>\"%03d", i))
	}
	c := filesConfined(t, filesTree(t, names...))
	const cap = 700
	req := FilesRequest{}
	var all int
	for {
		r, err := listFiles(c, req, MaxFilesExamined, cap)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(r)
		if len(b) > cap {
			t.Fatalf("encoded reply %d bytes, cap %d", len(b), cap)
		}
		all += len(r.Entries)
		if r.NextCursor == nil {
			break
		}
		req.Cursor = *r.NextCursor
	}
	if all != 30 {
		t.Fatalf("got %d files, want 30", all)
	}
}

func TestFilesOversizedFirstPathSkipped(t *testing.T) {
	c := filesConfined(t, filesTree(t, strings.Repeat("x", 200)))
	r, err := listFiles(c, FilesRequest{}, MaxFilesExamined, 100)
	if err != nil || len(r.Entries) != 0 {
		t.Fatalf("got %+v %v", r, err)
	}
}

func TestFilesScanBoundCountsProtectedEntries(t *testing.T) {
	root := filesTree(t, "p1", "p2", "p3", "p4", "p5", "z.txt")
	c := filesConfined(t, root, "p*")
	r, _ := listFiles(c, FilesRequest{}, 3, 1<<20)
	if !r.Truncated || len(r.Entries) != 0 || r.NextCursor == nil {
		t.Fatalf("reply = %+v", r)
	}
	got, _ := pageAll(t, c, FilesRequest{}, 3, 1<<20)
	if fmt.Sprint(got) != "[z.txt]" {
		t.Fatalf("got %v", got)
	}
}

func TestFilesBadNameRunDoesNotStrandRest(t *testing.T) {
	root := filesTree(t, "\x01a", "\x01b", "\x01c", "\x01d", "z")
	c := filesConfined(t, root)
	got, pages := pageAll(t, c, FilesRequest{}, 3, 1<<20)
	if len(got) != 1 || got[0] != "z" || pages < 2 {
		t.Fatalf("got %v in %d pages", got, pages)
	}
}

func TestFilesCursorRoundTripsAnyName(t *testing.T) {
	for _, p := range []string{"a/b", "x%y", "bad\nname/c", "\xff\xfe"} {
		back, ok := decodeFilesCursor(encodeFilesCursor(p))
		if !ok || back != p {
			t.Fatalf("%q -> %q (%v)", p, back, ok)
		}
	}
	if _, ok := decodeFilesCursor("%Z"); ok {
		t.Fatal("malformed cursor accepted")
	}
}

func TestFilesScanStopCursorFitsFrame(t *testing.T) {
	long := "x" + strings.Repeat("<", 200)
	c := filesConfined(t, filesTree(t, "e1", long, "zz"))
	const maxSize = 76
	r, err := listFiles(c, FilesRequest{Query: "e1"}, 2, maxSize)
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := json.Marshal(r)
	if len(enc) > maxSize+40 { // envelope slack in the size estimate
		t.Fatalf("encoded reply %d bytes: %s", len(enc), enc)
	}
}

func TestFilesOversizedDirectoryIsPartial(t *testing.T) {
	var names []string
	for i := 0; i <= 3*filesReadFactor; i++ {
		names = append(names, fmt.Sprintf("big/%03d", i))
	}
	c := filesConfined(t, filesTree(t, append(names, "top")...))
	r, err := listFiles(c, FilesRequest{}, 3, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Truncated || len(r.Entries) != 1 || r.Entries[0].Path != "top" {
		t.Fatalf("got %+v", r)
	}
}
