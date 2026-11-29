package engine

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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

type filesPaging struct {
	paths     []string
	pages     int
	truncated int
}

// pageFiles pages the whole list, checking each page's bounds, and returns
// every path in the order listed.
func pageFiles(t *testing.T, c *workspace.Confined, query string, limit, maxScan, maxBody int) filesPaging {
	t.Helper()
	var out filesPaging
	var resume []filesLevel
	var prev string
	for {
		page, err := listFiles(c, query, resume, limit, maxScan, maxBody)
		if err != nil {
			t.Fatalf("page %d: %v", out.pages, err)
		}
		out.pages++
		if out.pages > 100000 {
			t.Fatal("paging does not end")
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
		maxScan := 1 + rng.Intn(12)
		maxBody := 400 + rng.Intn(400)
		got := pageFiles(t, c, "", limit, maxScan, maxBody)
		if len(got.paths) != len(files) {
			t.Fatalf("tree %d (limit %d, scan %d, body %d): listed %d of %d files: %q",
				i, limit, maxScan, maxBody, len(got.paths), len(files), sortedCopy(got.paths))
		}
		wantPaths(t, got.paths, files...)
	}
}

// A request examines at most maxScan entries. When the bound stops it, the
// page is truncated and its cursor goes on, also through one directory
// larger than the bound, so every file stays reachable.
func TestFilesScanBoundIsResumable(t *testing.T) {
	n, maxScan := MaxFilesScan+5, MaxFilesScan
	if testing.Short() {
		n, maxScan = 31, 3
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

	page, err := listFiles(c, "f", nil, MaxFilesLimit, maxScan, wire.MaxFrameBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != min(MaxFilesLimit, maxScan) || page.Truncated != (maxScan < MaxFilesLimit) {
		t.Fatalf("first page: %d entries, truncated %v", len(page.Entries), page.Truncated)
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
				got := pageFiles(t, c, "", MaxFilesLimit, maxScan, wire.MaxFrameBytes)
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
// page that is cut by the cap goes on with a cursor.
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

	// A file whose entry alone cannot fit is left out; the rest are listed.
	writeTree(t, dir, strings.Repeat("<", 200))
	got := pageFiles(t, c, "", MaxFilesLimit, MaxFilesScan, 600)
	wantPaths(t, got.paths, files...)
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
// opens them again on the way back, listing everything.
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
