package engine

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/boldfield/syndic/internal/wire"
	"github.com/boldfield/syndic/internal/workspace"
)

// writeTree creates each file under dir with content of len(path) bytes.
func writeTree(t *testing.T, dir string, files ...string) {
	t.Helper()
	for _, f := range files {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f), 0o644); err != nil {
			// A filesystem that only stores UTF-8 names (APFS) refuses the
			// others; such a name cannot exist there, so there is nothing
			// to leave out.
			if errors.Is(err, syscall.EILSEQ) && !utf8.ValidString(f) {
				t.Logf("filesystem refuses non-UTF-8 name %q", f)
				continue
			}
			t.Fatal(err)
		}
	}
}

func openFilesWorkspace(t *testing.T, dir string, patterns ...string) *workspace.Confined {
	t.Helper()
	c, err := workspace.OpenConfined(dir, patterns)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// smallScan is maxScan for a test that pages with a tiny scan bound. A
// request must examine more entries than reopening its cursor's directory
// reads again, or it could not progress; where that reread may be larger
// than the bound (macOS reads one buffer again), the test is skipped.
func smallScan(t *testing.T, maxScan int) int {
	t.Helper()
	if workspace.MaxSeekReread < 0 || workspace.MaxSeekReread >= maxScan {
		t.Skipf("a scan bound of %d cannot resume a cursor on this platform (reread up to %d)", maxScan, workspace.MaxSeekReread)
	}
	return maxScan
}

// scanAtLeast raises maxScan to the least bound that can resume a cursor on
// this platform.
func scanAtLeast(maxScan int) int {
	return max(maxScan, workspace.MaxSeekReread+1)
}

type filesPaging struct {
	paths     []string
	pages     int
	truncated int
}

// listCounted runs one request and returns its page with the number of
// directory entries it read, including entries read again to resume.
func listCounted(t *testing.T, c *workspace.Confined, query string, resume []filesLevel, limit, maxScan, maxBody int) (FilesPage, int) {
	t.Helper()
	reads := 0
	c.SetDirEntryObserver(func() { reads++ })
	defer c.SetDirEntryObserver(nil)
	page, err := listFiles(c, query, resume, limit, maxScan, maxBody)
	if err != nil {
		t.Fatal(err)
	}
	return page, reads
}

// pageFiles pages the whole list and returns every path in the order
// listed. Each page is checked against its bounds: at most limit entries,
// at most maxScan directory entries read (resumes included), an encoding of
// at most maxBody bytes, a cursor whenever the page is truncated, and a
// cursor that differs from the one it resumed from.
func pageFiles(t *testing.T, c *workspace.Confined, query string, limit, maxScan, maxBody int) filesPaging {
	t.Helper()
	var out filesPaging
	var resume []filesLevel
	var prev string
	for {
		page, reads := listCounted(t, c, query, resume, limit, maxScan, maxBody)
		out.pages++
		if out.pages > 100000 {
			t.Fatal("paging does not end")
		}
		if reads > maxScan {
			t.Fatalf("page %d read %d directory entries, bound %d", out.pages, reads, maxScan)
		}
		if len(page.Entries) > limit {
			t.Fatalf("page %d has %d entries, limit %d", out.pages, len(page.Entries), limit)
		}
		b, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) > maxBody {
			t.Fatalf("page %d encodes to %d bytes, cap %d", out.pages, len(b), maxBody)
		}
		for _, e := range page.Entries {
			out.paths = append(out.paths, e.Path)
		}
		if page.Truncated {
			out.truncated++
			if page.NextCursor == nil {
				t.Fatalf("page %d is truncated with no cursor", out.pages)
			}
		}
		if page.NextCursor == nil {
			return out
		}
		if *page.NextCursor == prev {
			t.Fatalf("page %d makes no progress: cursor %q again", out.pages, prev)
		}
		prev = *page.NextCursor
		if resume, err = decodeFilesCursor(prev); err != nil {
			t.Fatal(err)
		}
	}
}

func sortedCopy(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

func wantPaths(t *testing.T, got []string, want ...string) {
	t.Helper()
	g, w := sortedCopy(got), sortedCopy(want)
	if strings.Join(g, "\n") != strings.Join(w, "\n") {
		t.Fatalf("paths = %q, want %q", g, w)
	}
}

// Only regular files are listed: no symbolic link to a file or a directory,
// nothing through one, no FIFO, nothing under or matching a protected
// pattern (also in a subdirectory), and no name with a control character or
// that is not UTF-8. Sizes are reported, paths use "/".
func TestFilesListsOnlyRegularFiles(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	writeTree(t, outside, "secret.txt", "inner/deep.txt")
	writeTree(t, dir,
		"main.go", "src/util.go", "src/deep/x.go",
		".env", ".env.local", ".git/config", "src/server.key", "keys/a/id_rsa",
		"bad\x01.txt", "bad\xff.txt", "ctl\x1bdir/inside.go", "tab\tname.go")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "src", "linkdir")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(dir, "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := openFilesWorkspace(t, dir, ".git/", ".env*", "**/*.key", "**/id_rsa")

	page, err := listFiles(c, "", nil, MaxFilesLimit, MaxFilesScan, wire.MaxFrameBytes)
	if err != nil {
		t.Fatal(err)
	}
	if page.Truncated || page.NextCursor != nil {
		t.Fatalf("page = %+v, want complete", page)
	}
	var got []string
	for _, e := range page.Entries {
		got = append(got, e.Path)
		if e.Size != int64(len(e.Path)) {
			t.Errorf("%s size = %d, want %d", e.Path, e.Size, len(e.Path))
		}
	}
	wantPaths(t, got, "main.go", "src/util.go", "src/deep/x.go")
}

// The query matches as a case-insensitive substring of the whole path,
// directories included.
func TestFilesQueryIsCaseInsensitiveSubstring(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, "Src/Main.go", "src2/readme.md", "docs/MAIN.txt", "other.txt")
	c := openFilesWorkspace(t, dir)
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"main", []string{"Src/Main.go", "docs/MAIN.txt"}},
		{"SRC", []string{"Src/Main.go", "src2/readme.md"}},
		{"c/m", []string{"Src/Main.go"}},
		{"nothing", nil},
	} {
		got := pageFiles(t, c, tc.query, MaxFilesLimit, MaxFilesScan, wire.MaxFrameBytes)
		wantPaths(t, got.paths, tc.want...)
	}
}

// At most limit entries are returned; a page that ends the list exactly at
// the limit carries no cursor.
func TestFilesLimitAndExactLastPage(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, "a/b", "a/c", "a/d/e", "z")
	c := openFilesWorkspace(t, dir)
	page, err := listFiles(c, "", nil, 4, MaxFilesScan, wire.MaxFrameBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 4 || page.NextCursor != nil || page.Truncated {
		t.Fatalf("exact page = %+v, want 4 entries and no cursor", page)
	}
	for limit := 1; limit <= 4; limit++ {
		got := pageFiles(t, c, "", limit, MaxFilesScan, wire.MaxFrameBytes)
		wantPaths(t, got.paths, "a/b", "a/c", "a/d/e", "z")
		if len(got.paths) != 4 {
			t.Fatalf("limit %d listed %q", limit, got.paths)
		}
		if want := (4 + limit - 1) / limit; got.pages != want {
			t.Fatalf("limit %d took %d pages, want %d", limit, got.pages, want)
		}
	}
}

// A page boundary inside one subdirectory does not lose files in the
// subdirectories after it, nor files beside them.
func TestFilesPagesSiblingSubtrees(t *testing.T) {
	dir := t.TempDir()
	files := []string{"src/main.go", "src/util.go", "src/a.txt", "src.go",
		"tests/api_test.go", "tests/z_test.go", "tests/deep/one", "tests/deep/two", "a-x", "a/z", "a.txt"}
	writeTree(t, dir, files...)
	c := openFilesWorkspace(t, dir)
	for limit := 1; limit <= 4; limit++ {
		got := pageFiles(t, c, "", limit, MaxFilesScan, wire.MaxFrameBytes)
		wantPaths(t, got.paths, files...)
	}
}

// randomTree builds a nested tree of files and directories with names that
// sort around "/" ("-", ".", "+", " ") and returns the files.
func randomTree(t *testing.T, rng *rand.Rand, dir string, nfiles int) []string {
	t.Helper()
	parts := []string{"a", "a-x", "a.txt", "b", "src", "src.go", "tests", "z", "+p", "sp ace", "m"}
	seen := map[string]bool{}
	isDir := map[string]bool{}
	var files []string
	for len(files) < nfiles {
		depth := 1 + rng.Intn(4)
		var comps []string
		for i := 0; i < depth; i++ {
			comps = append(comps, parts[rng.Intn(len(parts))])
		}
		p := strings.Join(comps, "/")
		ok := !seen[p] && !isDir[p]
		for i := 1; i < depth && ok; i++ {
			if seen[strings.Join(comps[:i], "/")] {
				ok = false
			}
		}
		if !ok {
			continue
		}
		seen[p] = true
		for i := 1; i < depth; i++ {
			isDir[strings.Join(comps[:i], "/")] = true
		}
		files = append(files, p)
	}
	writeTree(t, dir, files...)
	return files
}

// Paging random nested trees at small limits, scan bounds and frame caps
// lists every file exactly once, each page within its bounds.
func TestFilesPagingMatchesFullListing(t *testing.T) {
	trees, nfiles := 30, 40
	if testing.Short() {
		trees, nfiles = 8, 25
	}
	for i := 0; i < trees; i++ {
		rng := rand.New(rand.NewSource(int64(i)))
		dir := t.TempDir()
		files := randomTree(t, rng, dir, nfiles)
		c := openFilesWorkspace(t, dir)
		limit := 1 + rng.Intn(5)
		maxScan := scanAtLeast(1 + rng.Intn(12))
		maxBody := 400 + rng.Intn(400)
		got := pageFiles(t, c, "", limit, maxScan, maxBody)
		if len(got.paths) != len(files) {
			t.Fatalf("tree %d (limit %d, scan %d, body %d): listed %d of %d files: %q",
				i, limit, maxScan, maxBody, len(got.paths), len(files), sortedCopy(got.paths))
		}
		wantPaths(t, got.paths, files...)
	}
}

// A request reads at most maxScan directory entries, counted by the
// workspace as they are read: the bound stops the request before the entry
// after it is read, the page is truncated and its cursor goes on, also
// through one directory larger than the bound, so every file stays
// reachable. At full size the directory holds more than MaxFilesScan files.
func TestFilesScanBoundIsResumable(t *testing.T) {
	maxScan := MaxFilesScan
	if testing.Short() {
		maxScan = scanAtLeast(3)
	}
	n := 10*maxScan + 5
	if maxScan == MaxFilesScan {
		n = MaxFilesScan + 5
	}
	dir := t.TempDir()
	var files []string
	for i := 0; i < n; i++ {
		files = append(files, fmt.Sprintf("f%05d", i))
	}
	// Files are created directly: writeTree's MkdirAll per file is slow at
	// the full size.
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c := openFilesWorkspace(t, dir)

	page, reads := listCounted(t, c, "f", nil, MaxFilesLimit, maxScan, wire.MaxFrameBytes)
	if len(page.Entries) != min(MaxFilesLimit, maxScan) || page.Truncated != (maxScan < MaxFilesLimit) || reads > maxScan {
		t.Fatalf("first page: %d entries, truncated %v, read %d entries (bound %d)", len(page.Entries), page.Truncated, reads, maxScan)
	}
	if page.NextCursor == nil {
		t.Fatal("first page has no cursor")
	}

	// A query nothing matches: the request consumes exactly its bound and
	// not the entry after it.
	page, reads = listCounted(t, c, "no such file", nil, MaxFilesLimit, maxScan, wire.MaxFrameBytes)
	if len(page.Entries) != 0 || !page.Truncated || page.NextCursor == nil || reads != maxScan {
		t.Fatalf("bounded page: %d entries, truncated %v, cursor %v, read %d entries, want %d",
			len(page.Entries), page.Truncated, page.NextCursor != nil, reads, maxScan)
	}
	// The next page resumes without reading the first page's entries again
	// beyond what its platform's position needs, and ends the directory.
	resume, err := decodeFilesCursor(*page.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	page, reads = listCounted(t, c, "no such file", resume, MaxFilesLimit, maxScan, wire.MaxFrameBytes)
	if reads > maxScan {
		t.Fatalf("second page read %d entries, bound %d", reads, maxScan)
	}
	if maxScan == MaxFilesScan && (page.Truncated || page.NextCursor != nil || reads != 5) {
		t.Fatalf("second page: truncated %v, cursor %v, read %d entries, want the last 5", page.Truncated, page.NextCursor != nil, reads)
	}

	// A query that only the last-created file matches: the pages before it
	// are truncated and empty, and the cursor still reaches it.
	last := files[n-1]
	got := pageFiles(t, c, last, MaxFilesLimit, maxScan, wire.MaxFrameBytes)
	wantPaths(t, got.paths, last)
	if got.truncated == 0 {
		t.Fatal("no page reported the scan bound")
	}
	if want := (n + maxScan - 1) / maxScan; got.pages < want {
		t.Fatalf("listed in %d pages, want at least %d: the bound was not applied", got.pages, want)
	}

	got = pageFiles(t, c, "", 1+maxScan, maxScan, wire.MaxFrameBytes)
	if len(got.paths) != n {
		t.Fatalf("listed %d of %d files", len(got.paths), n)
	}
}

// Entries that are left out still count toward the bound and move the
// cursor: a run of bad names, protected names or a directory chain longer
// than the bound does not strand what follows.
func TestFilesSkippedEntriesMakeProgress(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
		want  []string
	}{
		{"bad names", []string{"\x01a", "\x01b", "\x01c", "\x01d", "\xffe", "z"}, []string{"z"}},
		{"protected", []string{".env1", ".env2", ".env3", ".env4", "z"}, []string{"z"}},
		{"deep chain", []string{"a/b/c/d/e/f/g.txt", "z"}, []string{"a/b/c/d/e/f/g.txt", "z"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTree(t, dir, tc.files...)
			c := openFilesWorkspace(t, dir, ".env*")
			for maxScan := 1; maxScan <= 3; maxScan++ {
				got := pageFiles(t, c, "", MaxFilesLimit, smallScan(t, maxScan), wire.MaxFrameBytes)
				wantPaths(t, got.paths, tc.want...)
				if got.truncated == 0 {
					t.Fatalf("scan %d: no page reported the bound", maxScan)
				}
			}
		})
	}
}

// Paths whose JSON encoding is longer than their bytes (escaped "<", "&",
// quote, backslash) are measured as encoded: no page exceeds the cap, and a
// page that is cut by the cap goes on with a cursor. A file whose entry
// alone cannot fit, first in its directory or not, is left out.
func TestFilesFrameCapCountsEncodedBytes(t *testing.T) {
	dir := t.TempDir()
	var files []string
	for i := 0; i < 30; i++ {
		files = append(files, fmt.Sprintf("%s/%s%02d", strings.Repeat("<", 40), strings.Repeat(`&"\`, 10), i))
	}
	files = append(files, "plain.txt")
	writeTree(t, dir, files...)
	c := openFilesWorkspace(t, dir)
	for _, maxBody := range []int{600, 1000, 3000} {
		got := pageFiles(t, c, "", MaxFilesLimit, MaxFilesScan, maxBody)
		wantPaths(t, got.paths, files...)
		if got.pages < 2 {
			t.Fatalf("cap %d: %d pages, want the cap to cut", maxBody, got.pages)
		}
	}

	writeTree(t, dir, strings.Repeat("<", 200))
	got := pageFiles(t, c, "", MaxFilesLimit, MaxFilesScan, 600)
	wantPaths(t, got.paths, files...)

	// Alone in its workspace, the oversized file is left out of a complete
	// empty page rather than returned over the cap.
	alone := t.TempDir()
	writeTree(t, alone, strings.Repeat("<", 200))
	page, err := listFiles(openFilesWorkspace(t, alone), "", nil, MaxFilesLimit, MaxFilesScan, 100)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(page); len(page.Entries) != 0 || page.NextCursor != nil || len(b) > 100 {
		t.Fatalf("page = %s", b)
	}
}

// A match that fits a complete page but not one that continues is not left
// out for the cursor it might have needed. Alone in its workspace, it is
// returned in a complete page of exactly the cap: with the single file "a"
// of size 1, the reply {"entries":[{"path":"a","size":1}],"truncated":false}
// is 53 bytes. One byte less leaves it out, as an entry that fits no page.
func TestFilesLastEntryNeedsNoCursor(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, "a")
	c := openFilesWorkspace(t, dir)
	want, err := json.Marshal(FilesPage{Entries: []FileEntry{{Path: "a", Size: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(want) != 53 {
		t.Fatalf("complete page is %d bytes: %s", len(want), want)
	}
	page, err := listFiles(c, "", nil, MaxFilesLimit, MaxFilesScan, len(want))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(page); string(got) != string(want) {
		t.Fatalf("page at cap %d = %s, want %s", len(want), got, want)
	}
	page, err = listFiles(c, "", nil, MaxFilesLimit, MaxFilesScan, len(want)-1)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(page); len(page.Entries) != 0 || page.NextCursor != nil || page.Truncated || len(got) >= len(want) {
		t.Fatalf("page at cap %d = %s", len(want)-1, got)
	}
}

// When the list goes on past an entry that fits only a complete page, the
// page is cut after the last entry whose cursor fits, and the next page
// begins with the entry held back. Three files of one size at a cap that
// holds exactly two entries and no cursor: the first page carries one entry
// and its cursor, the second the other two, complete, at exactly the cap.
func TestFilesEntryWithoutCursorWaitsForNextPage(t *testing.T) {
	dir := t.TempDir()
	files := []string{strings.Repeat("a", 100), strings.Repeat("b", 100), strings.Repeat("c", 100)}
	writeTree(t, dir, files...)
	c := openFilesWorkspace(t, dir)
	two, err := json.Marshal(FilesPage{Entries: []FileEntry{{Path: files[0], Size: 100}, {Path: files[1], Size: 100}}})
	if err != nil {
		t.Fatal(err)
	}
	cap := len(two)

	first, err := listFiles(c, "", nil, MaxFilesLimit, MaxFilesScan, cap)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(first); len(first.Entries) != 1 || first.NextCursor == nil || first.Truncated || len(b) > cap {
		t.Fatalf("first page = %s (%d bytes, cap %d)", b, len(b), cap)
	}
	resume, err := decodeFilesCursor(*first.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	second, err := listFiles(c, "", resume, MaxFilesLimit, MaxFilesScan, cap)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(second); len(second.Entries) != 2 || second.NextCursor != nil || second.Truncated || len(b) != cap {
		t.Fatalf("second page = %s (%d bytes, cap %d)", b, len(b), cap)
	}
	wantPaths(t, []string{first.Entries[0].Path, second.Entries[0].Path, second.Entries[1].Path}, files...)

	got := pageFiles(t, c, "", MaxFilesLimit, MaxFilesScan, cap)
	if got.pages != 2 {
		t.Fatalf("%d pages, want 2", got.pages)
	}
	wantPaths(t, got.paths, files...)
}

// A page the scan bound stops still fits its cap: at the smallest cap that
// holds one entry with any cursor of its directory, the stop after a long
// escaped path that does not match returns e1, truncated, within the cap
// (pageFiles measures each page), wherever in the directory the bound
// falls.
func TestFilesScanStopCursorFitsFrame(t *testing.T) {
	dir := t.TempDir()
	long := "x" + strings.Repeat("<", 200)
	writeTree(t, dir, "e1", long, "zz")
	c := openFilesWorkspace(t, dir)
	entry := len(`{"entries":[{"path":"e1","size":2}],"truncated":false}`)
	root := []filesLevel{{path: "."}}
	cap := entry + len(`,"next_cursor":""`) + len(encodeFilesCursor(root, workspace.Pos{}))
	for _, ent := range dirOrder(t, c, ".") {
		cap = max(cap, entry+len(`,"next_cursor":""`)+len(encodeFilesCursor(root, ent.Pos)))
	}
	for maxScan := 1; maxScan <= 3; maxScan++ {
		got := pageFiles(t, c, "e1", MaxFilesLimit, smallScan(t, maxScan), cap)
		wantPaths(t, got.paths, "e1")
		if got.truncated == 0 {
			t.Fatalf("scan %d: no page reported the bound", maxScan)
		}
	}
}

// A match that the scan bound leaves with no room for the cursor a stopped
// page needs is not consumed: the page continues from before it, and the
// next page lists it, complete. Five files of one size; the match is the
// third in walk order, so a bound of four stops the first page after it,
// and the rest of the directory fits the next request's bound. The caps are
// those that hold an empty page with the cursor before the match but not
// the match with the cursor after the stop (with "e1" third and cursors of
// 14 bytes, 63 to 84). Before the fix, the first page emptied itself and
// continued past the match, and the second listed nothing.
func TestFilesScanStopKeepsMatchForNextPage(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, "p1", "p2", "p3", "e1", "x1")
	c := openFilesWorkspace(t, dir)
	order := dirOrder(t, c, ".")
	if len(order) != 5 {
		t.Fatalf("directory has %d entries", len(order))
	}
	match := order[2].Name
	root := []filesLevel{{path: "."}}
	before := encodeFilesCursor(root, order[1].Pos)
	after := encodeFilesCursor(root, order[2].Pos)
	stop := encodeFilesCursor(root, order[3].Pos)
	const cursor = len(`,"next_cursor":""`)
	entry := len(`{"entries":[{"path":"p1","size":2}],"truncated":false}`)
	lo := len(`{"entries":[],"truncated":false}`) + cursor + len(before)
	hi := entry + cursor + min(len(after), len(stop)) - 1
	if lo > hi {
		t.Fatalf("no cap holds the cursor %q alone but not %q or %q with the entry", before, after, stop)
	}
	maxScan := smallScan(t, 4)
	for cap := lo; cap <= hi; cap++ {
		first, reads := listCounted(t, c, match, nil, MaxFilesLimit, maxScan, cap)
		b, _ := json.Marshal(first)
		if len(first.Entries) != 0 || !first.Truncated || first.NextCursor == nil || *first.NextCursor != before || len(b) > cap || reads > maxScan {
			t.Fatalf("cap %d: first page = %s (%d bytes, read %d), want empty, truncated, cursor %q", cap, b, len(b), reads, before)
		}
		resume, err := decodeFilesCursor(*first.NextCursor)
		if err != nil {
			t.Fatal(err)
		}
		second, reads := listCounted(t, c, match, resume, MaxFilesLimit, maxScan, cap)
		b, _ = json.Marshal(second)
		if len(second.Entries) != 1 || second.Entries[0].Path != match || second.NextCursor != nil || second.Truncated || len(b) > cap || reads > maxScan {
			t.Fatalf("cap %d: second page = %s (%d bytes, read %d), want %s complete", cap, b, len(b), reads, match)
		}
		got := pageFiles(t, c, match, MaxFilesLimit, maxScan, cap)
		wantPaths(t, got.paths, match)
	}
}

// At the real budget, a path deep enough that its entry fits a page alone
// but not with the cursor the list needs to go on, with two matches at its
// end. No page can carry the first match and continue to the second. The
// first page continues from before the first match without consuming it;
// the request that begins there cannot end the list with it, so it skips
// the match, continues past it and reports Truncated; the last page lists
// the other match, complete. Paging to the end lists both files or reports
// Truncated on the page that skipped one: no match vanishes silently. Under
// -short the tree is shallower and the cap has the same shape.
func TestFilesDeepPathSkipIsReported(t *testing.T) {
	depth := 1800
	if testing.Short() {
		depth = 20
	}
	name := strings.Repeat("d", 255)
	dir := t.TempDir()
	parent, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	for range depth {
		if err := parent.Mkdir(name, 0o755); err != nil {
			t.Fatal(err)
		}
		child, err := parent.OpenRoot(name)
		if err != nil {
			t.Fatal(err)
		}
		_ = parent.Close()
		parent = child
	}
	for _, f := range []string{"a", "b"} {
		if err := parent.WriteFile(f, []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = parent.Close()
	c := openFilesWorkspace(t, dir)

	// The shape of the cap: the first match's entry fits alone, so does the
	// cursor after it, but not the two together.
	probe, err := listFiles(c, "", nil, 1, MaxFilesScan, 16*wire.MaxFrameBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(probe.Entries) != 1 || probe.NextCursor == nil {
		t.Fatalf("probe page = %d entries, cursor %v", len(probe.Entries), probe.NextCursor != nil)
	}
	entryPage, err := json.Marshal(FilesPage{Entries: probe.Entries})
	if err != nil {
		t.Fatal(err)
	}
	cursor := len(`,"next_cursor":""`) + len(*probe.NextCursor)
	empty := len(`{"entries":[],"truncated":false}`)
	budget := FilesBodyBudget("r1")
	if testing.Short() {
		budget = max(len(entryPage), empty+cursor)
	}
	if len(entryPage) > budget || empty+cursor > budget || len(entryPage)+cursor <= budget {
		t.Fatalf("depth %d: entry page %d bytes, cursor %d bytes, cap %d: want the entry alone and the cursor alone to fit, not both",
			depth, len(entryPage), cursor, budget)
	}

	files := []string{probe.Entries[0].Path, strings.TrimSuffix(probe.Entries[0].Path, "a") + "b"}
	if strings.HasSuffix(files[0], "b") {
		files[1] = strings.TrimSuffix(files[0], "b") + "a"
	}
	got := pageFiles(t, c, "", MaxFilesLimit, MaxFilesScan, budget)
	switch {
	case len(got.paths) == 2:
		wantPaths(t, got.paths, files...)
	case len(got.paths) == 1 && got.truncated > 0:
		if got.paths[0] != files[0] && got.paths[0] != files[1] {
			t.Fatalf("listed %q", got.paths)
		}
	default:
		t.Fatalf("listed %d of 2 files in %d pages, %d truncated: a match was lost without report", len(got.paths), got.pages, got.truncated)
	}
}

// The real budget keeps a full page of long escaped paths inside one wire
// frame: the reply is cut before wire.MaxFrameBytes and continues.
func TestFilesReplyFitsOneFrame(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("<", 250)
	// The tree is built one directory at a time, relative to its parent:
	// its full paths are longer than PATH_MAX on macOS (1,024 bytes).
	parent, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := parent.Mkdir(long, 0o755); err != nil {
			t.Fatal(err)
		}
		child, err := parent.OpenRoot(long)
		if err != nil {
			t.Fatal(err)
		}
		_ = parent.Close()
		parent = child
	}
	for i := 0; i < MaxFilesLimit; i++ {
		if err := parent.WriteFile(fmt.Sprintf("%s%03d", strings.Repeat("<", 240), i), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = parent.Close()
	c := openFilesWorkspace(t, dir)
	const id = "req-1"
	budget := FilesBodyBudget(id)
	var resume []filesLevel
	total, pages := 0, 0
	for {
		page, err := listFiles(c, "", resume, MaxFilesLimit, MaxFilesScan, budget)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		f, err := wire.NewReply(id, page)
		if err != nil {
			t.Fatal(err)
		}
		f.V = wire.ProtocolVersion
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		if len(b)+1 > wire.MaxFrameBytes {
			t.Fatalf("page %d frame is %d bytes", pages, len(b)+1)
		}
		total += len(page.Entries)
		if page.NextCursor == nil {
			break
		}
		if resume, err = decodeFilesCursor(*page.NextCursor); err != nil {
			t.Fatal(err)
		}
	}
	if total != MaxFilesLimit || pages < 2 {
		t.Fatalf("listed %d files in %d pages, want %d cut by the frame", total, pages, MaxFilesLimit)
	}
}

// A walk deeper than the directories it keeps open closes its ancestors and
// opens them again on the way back, listing everything. With a small scan
// bound the way back out of the deepest directory crosses pages: each
// request still reads at most the bound (pageFiles counts), and the cursor
// shortens as exhausted ancestors are left.
func TestFilesDeepTreeReopensAncestors(t *testing.T) {
	depth := 3 * maxOpenFileDirs
	var files []string
	p := ""
	for i := 0; i < depth; i++ {
		p += fmt.Sprintf("d%02d/", i)
		files = append(files, p+"f.txt", fmt.Sprintf("%s../g%02d.txt", p, i))
	}
	for i := range files {
		files[i] = filepath.ToSlash(filepath.Clean(files[i]))
	}
	dir := t.TempDir()
	writeTree(t, dir, files...)
	c := openFilesWorkspace(t, dir)
	for _, limit := range []int{1, 7, MaxFilesLimit} {
		got := pageFiles(t, c, "", limit, MaxFilesScan, wire.MaxFrameBytes)
		if len(got.paths) != len(files) {
			t.Fatalf("limit %d: listed %d of %d", limit, len(got.paths), len(files))
		}
		wantPaths(t, got.paths, files...)
	}
	for _, maxScan := range []int{2, 5} {
		got := pageFiles(t, c, "", MaxFilesLimit, scanAtLeast(maxScan), wire.MaxFrameBytes)
		wantPaths(t, got.paths, files...)
	}
	// A cursor at the end of the deepest directory with every ancestor at
	// its end: the request opens each closed, exhausted ancestor in turn on
	// the way back to the root, reading at most the bound, and ends the
	// list. With the deepest directory at its start instead, only its file
	// is left to list.
	maxScan := smallScan(t, 3)
	exhausted := exhaustedStack(t, c, depth)
	page, reads := listCounted(t, c, "", exhausted, MaxFilesLimit, maxScan, wire.MaxFrameBytes)
	if len(page.Entries) != 0 || page.NextCursor != nil || page.Truncated || reads > maxScan {
		t.Fatalf("unwinding page = %+v, read %d entries (bound %d)", page, reads, maxScan)
	}
	exhausted[len(exhausted)-1].pos = workspace.Pos{}
	page, reads = listCounted(t, c, "", exhausted, MaxFilesLimit, maxScan, wire.MaxFrameBytes)
	if len(page.Entries) != 1 || page.Entries[0].Path != strings.TrimSuffix(p, "/")+"/f.txt" || page.NextCursor != nil || reads > maxScan {
		t.Fatalf("deepest page = %+v, read %d entries (bound %d)", page, reads, maxScan)
	}
}

// exhaustedStack is the walk's stack for the chain d00/d01/.../d<depth-1>,
// each directory at the position after its last entry.
func exhaustedStack(t *testing.T, c *workspace.Confined, depth int) []filesLevel {
	t.Helper()
	stack := []filesLevel{{path: "."}}
	path := "."
	for i := 0; i <= depth; i++ {
		d, err := c.OpenDir(path)
		if err != nil {
			t.Fatal(err)
		}
		var last workspace.Pos
		for {
			e, err := d.Next()
			if err != nil {
				break
			}
			last = e.Pos
		}
		_ = d.Close()
		stack[len(stack)-1].pos = last
		if i == depth {
			break
		}
		name := fmt.Sprintf("d%02d", i)
		if path == "." {
			path = name
		} else {
			path += "/" + name
		}
		stack = append(stack, filesLevel{name: name, path: path})
	}
	return stack
}

// A cursor is checked as it is decoded, and one that names a protected
// directory or a symbolic link lists nothing from it.
func TestFilesCursorIsConfined(t *testing.T) {
	for _, bad := range []string{"!!", "e30", encodeRaw(`[]`), encodeRaw(`[{"n":"x","p":0}]`),
		encodeRaw(`[{"p":0},{"n":"..","p":0}]`), encodeRaw(`[{"p":0},{"n":"a/b","p":0}]`),
		encodeRaw(`[{"p":-1}]`), encodeRaw(`[{"p":0,"s":-1}]`), encodeRaw(`[{"p":0,"s":100000}]`), encodeRaw(`[{"p":0},{"n":"a\u0001","p":0}]`)} {
		if _, err := decodeFilesCursor(bad); err == nil {
			t.Errorf("cursor %q decoded", bad)
		}
	}

	dir := t.TempDir()
	outside := t.TempDir()
	writeTree(t, outside, "secret.txt")
	writeTree(t, dir, ".git/config", "z.txt")
	if err := os.Symlink(outside, filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	c := openFilesWorkspace(t, dir, ".git/")
	for _, name := range []string{".git", "out"} {
		resume, err := decodeFilesCursor(encodeRaw(fmt.Sprintf(`[{"p":0},{"n":%q,"p":0}]`, name)))
		if err != nil {
			t.Fatal(err)
		}
		page, err := listFiles(c, "", resume, MaxFilesLimit, MaxFilesScan, wire.MaxFrameBytes)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page.Entries {
			if strings.Contains(e.Path, "config") || strings.Contains(e.Path, "secret") {
				t.Fatalf("cursor into %s listed %s", name, e.Path)
			}
		}
	}
}

func encodeRaw(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

// dirOrder reads the directory at path as the walk does: its entries in
// order, each with the position after it.
func dirOrder(t *testing.T, c *workspace.Confined, path string) []workspace.Dirent {
	t.Helper()
	d, err := c.OpenDir(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	var out []workspace.Dirent
	for {
		e, err := d.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
}
