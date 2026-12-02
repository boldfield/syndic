package acceptance

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/wire"
)

const v6FilesPara = "V6Files"

func init() {
	cover(v6FilesPara, "files returns no path outside the workspace, none through a symbolic link, none under or matching a protected pattern, none whose name has a control character, and no content", "TestV6Files_ListsOnlySafeRegularFiles")
	cover(v6FilesPara, "files pages with cursor and every page fits the frame, and the pages together equal the unpaged listing", "TestV6Files_PagesWithCursor")
	cover(v6FilesPara, "files reports truncated when its scan bound stops it", "TestV6Files_ReportsTruncation")
}

func v6fHarness(t *testing.T) *enginetest.Harness {
	t.Helper()
	return v6aSoloHarness(t, v6aToolFree(), enginetest.Reply("unused"))
}

func v6fList(t *testing.T, h *enginetest.Harness, req engine.FilesRequest) engine.FilesPage {
	t.Helper()
	page, err := h.Engine.EnumerateFiles(req, engine.FilesBodyBudget("r1"))
	if err != nil {
		t.Fatalf("files %+v: %v", req, err)
	}
	return page
}

func TestV6Files_ListsOnlySafeRegularFiles(t *testing.T) {
	t.Parallel()
	h := v6fHarness(t)
	outside := v6aWorkspace(t, map[string]string{"secret.txt": "OUTSIDE\n"})
	dir := v6aWorkspace(t, map[string]string{
		"a.txt":           "alpha\n",
		"src/b.go":        "package b\n",
		".env":            "SECRET=1\n",
		"sub/.env.local":  "SECRET=2\n",
		"ctl\x1bname.txt": "escape\n",
		"nl\nname.txt":    "newline\n",
		"bad\xffname.txt": "not utf-8\n",
	})
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "linkdir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	page := v6fList(t, h, engine.FilesRequest{Workspace: dir})
	var got []string
	for _, e := range page.Entries {
		got = append(got, e.Path)
	}
	sort.Strings(got)
	if want := "a.txt src/b.go"; strings.Join(got, " ") != want || page.Truncated || page.NextCursor != nil {
		t.Fatalf("entries %q truncated %v cursor %v, want %q", got, page.Truncated, page.NextCursor, want)
	}
	for _, e := range page.Entries {
		if e.Path == "a.txt" && e.Size != int64(len("alpha\n")) {
			t.Fatalf("size = %d", e.Size)
		}
	}
	// The query is a case-insensitive substring of the path.
	if q := v6fList(t, h, engine.FilesRequest{Workspace: dir, Query: "B.GO"}); len(q.Entries) != 1 || q.Entries[0].Path != "src/b.go" {
		t.Fatalf("query entries = %+v", q.Entries)
	}
}

func TestV6Files_PagesWithCursor(t *testing.T) {
	t.Parallel()
	h := v6fHarness(t)
	files := map[string]string{}
	for i := 0; i < 25; i++ {
		files[fmt.Sprintf("d%d/f%02d.txt", i%3, i)] = "x"
	}
	dir := v6aWorkspace(t, files)
	all := v6fList(t, h, engine.FilesRequest{Workspace: dir})
	if len(all.Entries) != 25 || all.NextCursor != nil {
		t.Fatalf("unpaged: %d entries, cursor %v", len(all.Entries), all.NextCursor)
	}
	limit := 4
	var paged []string
	var cursor *string
	for pages := 0; ; pages++ {
		if pages > 25 {
			t.Fatal("paging does not end")
		}
		page := v6fList(t, h, engine.FilesRequest{Workspace: dir, Cursor: cursor, Limit: &limit})
		if len(page.Entries) > limit {
			t.Fatalf("page of %d entries over limit %d", len(page.Entries), limit)
		}
		for _, e := range page.Entries {
			paged = append(paged, e.Path)
		}
		if page.NextCursor == nil {
			break
		}
		cursor = page.NextCursor
	}
	var want []string
	for _, e := range all.Entries {
		want = append(want, e.Path)
	}
	if strings.Join(paged, " ") != strings.Join(want, " ") {
		t.Fatalf("paged %v\nwant  %v", paged, want)
	}
	// A cursor the engine did not issue is refused.
	bad := "forged"
	_, err := h.Engine.EnumerateFiles(engine.FilesRequest{Workspace: dir, Cursor: &bad}, engine.FilesBodyBudget("r1"))
	if we := v6aWire(t, err); we.Code != wire.ErrorCodeBadRequest {
		t.Fatalf("forged cursor: %+v", we)
	}
}

func TestV6Files_ReportsTruncation(t *testing.T) {
	t.Parallel()
	h := v6fHarness(t)
	dir := t.TempDir()
	// The scan bound is a design constant, so the tree is over it by a few
	// entries at every size, -short included; empty files keep it cheap.
	for d := 0; d < 10; d++ {
		sub := filepath.Join(dir, fmt.Sprintf("d%d", d))
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < engine.MaxFilesScan/10+5; i++ {
			f, err := os.Create(filepath.Join(sub, fmt.Sprintf("f%d", i)))
			if err != nil {
				t.Fatal(err)
			}
			_ = f.Close()
		}
	}
	page := v6fList(t, h, engine.FilesRequest{Workspace: dir, Query: "no-such-name"})
	if !page.Truncated || len(page.Entries) != 0 {
		t.Fatalf("truncated %v with %d entries, want a partial empty result", page.Truncated, len(page.Entries))
	}
	// A bounded tree under the limit is not partial.
	small := v6aWorkspace(t, map[string]string{"one.txt": "1"})
	if p := v6fList(t, h, engine.FilesRequest{Workspace: small}); p.Truncated {
		t.Fatalf("small tree reported truncated")
	}
}

func init() {
	cover(v6FilesPara, "files reads no file content and records no snapshot observation: a listing leaves every journal table the attachment submit writes unchanged, lists a file that cannot be read, and reports the size of the file as it is on disk", "TestV6Files_ReadsNoContentRecordsNoObservation")
}

// A listing is names and sizes. It lists a file whose mode forbids reading (a
// listing that opened it for reading would fail on it when not run as root),
// reports sizes from the directory, not from content, and writes nothing to the
// journal: not an observation, a stored content blob, an event or a turn.
func TestV6Files_ReadsNoContentRecordsNoObservation(t *testing.T) {
	t.Parallel()
	h := v6fHarness(t)
	dir := v6aWorkspace(t, map[string]string{"open.txt": "alpha\n", "sealed.txt": "sealed text\n"})
	if err := os.Chmod(filepath.Join(dir, "sealed.txt"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "sealed.txt"), 0o600) })
	big := filepath.Join(dir, "sparse.bin")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(1 << 30); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	before := v6aCounts(t, h)
	page := v6fList(t, h, engine.FilesRequest{Workspace: dir})
	sizes := map[string]int64{}
	for _, e := range page.Entries {
		sizes[e.Path] = e.Size
	}
	want := map[string]int64{"open.txt": int64(len("alpha\n")), "sealed.txt": int64(len("sealed text\n")), "sparse.bin": 1 << 30}
	if !reflect.DeepEqual(sizes, want) {
		t.Fatalf("listed sizes = %v, want %v", sizes, want)
	}
	v6aWantCounts(t, h, before, "files")

	// An attached turn's observation of a path is untouched by a listing that
	// runs after the live file changed.
	r, err := h.Engine.Submit(v6aReq("s1", "solo", dir, nil, "open.txt"))
	if err != nil {
		t.Fatal(err)
	}
	v6aWaitEnd(t, h, r.TurnID)
	obs, err := h.Store.Observations(r.TurnID)
	if err != nil || len(obs) != 1 {
		t.Fatalf("observations = %+v, %v; want the one attachment base", obs, err)
	}
	snapWrite(t, dir, "open.txt", "changed\n")
	counts := v6aCounts(t, h)
	v6fList(t, h, engine.FilesRequest{Workspace: dir})
	v6aWantCounts(t, h, counts, "files after an attachment turn")
	if again, err := h.Store.Observations(r.TurnID); err != nil || !reflect.DeepEqual(again, obs) {
		t.Fatalf("observations after files = %+v, %v; before %+v", again, err, obs)
	}
}
