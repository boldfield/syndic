package server_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of the files request and the admitted attachment display data
// (v6 sections 3 and 4) through the real socket.

const filesRoster = enginetest.RosterTOML + `
[tools]
protected_paths = [".env*", "secret_dir"]
max_calls_per_turn = 5
`

func filesServer(t *testing.T) (*serving, *client.Client) {
	t.Helper()
	h := enginetest.New(t, filesRoster, map[string][]fake.Step{})
	s := serve(t, h.Engine, h.Store, h.Hub)
	return s, s.dial()
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func paths(entries []wire.FileEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Path
	}
	sort.Strings(out)
	return out
}

func wantPaths(t *testing.T, got []wire.FileEntry, want ...string) {
	t.Helper()
	sort.Strings(want)
	if g := paths(got); strings.Join(g, "\n") != strings.Join(want, "\n") {
		t.Fatalf("paths = %q, want %q", g, want)
	}
}

func intp(n int) *int { return &n }

// A cursor and limit sent through the socket page the list to its end: the
// last page has no cursor, no page is over the limit, every file is seen
// once, and a complete list says truncated false.
func TestFilesCursorLimitRoundtrip(t *testing.T) {
	_, c := filesServer(t)
	dir := t.TempDir()
	n := 130
	if testing.Short() {
		n = 25
	}
	want := make([]string, n)
	for i := range want {
		want[i] = fmt.Sprintf("d%d/f%03d.txt", i%3, i)
		writeTree(t, dir, map[string]string{want[i]: "x"})
	}
	var got []wire.FileEntry
	var cursor *string
	pages := 0
	for {
		page, err := c.Files(ctxT(t), dir, "", cursor, intp(10))
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Entries) > 10 {
			t.Fatalf("page of %d entries over limit 10", len(page.Entries))
		}
		if page.Truncated {
			t.Fatalf("complete list reports truncated")
		}
		got = append(got, page.Entries...)
		pages++
		if page.NextCursor == nil {
			break
		}
		cursor = page.NextCursor
		if pages > n {
			t.Fatal("paging did not end")
		}
	}
	wantPaths(t, got, want...)
	if pages != (n+9)/10 {
		t.Fatalf("pages = %d, want %d", pages, (n+9)/10)
	}
	for _, e := range got {
		if e.Size != 1 {
			t.Fatalf("%s size = %d, want 1", e.Path, e.Size)
		}
	}
	all, truncated, err := c.AllFilesPaged(ctxT(t), dir, "", 7)
	if err != nil || truncated {
		t.Fatalf("AllFilesPaged: %v truncated=%v", err, truncated)
	}
	wantPaths(t, all, want...)
}

// The scan bound stops a request that matches nothing in a directory larger
// than the bound: the list is partial and says so, over the socket.
func TestFilesTruncatedAtScanBound(t *testing.T) {
	_, c := filesServer(t)
	dir := t.TempDir()
	for i := 0; i < engine.MaxFilesScan+50; i++ {
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("f%05d", i)))
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
	page, err := c.Files(ctxT(t), dir, "zzz-no-match", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !page.Truncated {
		t.Fatalf("scan bound did not report truncated: %d entries, cursor %v", len(page.Entries), page.NextCursor)
	}
	if len(page.Entries) != 0 {
		t.Fatalf("entries = %d for a query that matches nothing", len(page.Entries))
	}
	entries, truncated, err := c.AllFiles(ctxT(t), dir, "zzz-no-match")
	if err != nil || !truncated || len(entries) != 0 {
		t.Fatalf("AllFiles = %d entries, truncated=%v, err=%v", len(entries), truncated, err)
	}
}

// A page that would exceed one frame is cut: with paths that encode to
// thousands of bytes each, every frame the server writes stays within
// MaxFrameBytes, more pages are needed than the limit alone implies, and
// paging still returns every file.
func TestFilesFrameCapCutsPages(t *testing.T) {
	s, c := filesServer(t)
	dir := t.TempDir()
	// '"' encodes to two bytes in JSON, so a path of about 3.7 KB takes
	// about 7 KB in a frame, and 200 of them are far over one. The tree is
	// built with openat so the absolute path never has to fit PATH_MAX.
	comp := strings.Repeat(`"`, 255)
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		t.Fatal(err)
	}
	var rel []string
	for i := 0; i < 14; i++ {
		if err := unix.Mkdirat(fd, comp, 0o755); err != nil {
			t.Fatal(err)
		}
		next, err := unix.Openat(fd, comp, unix.O_RDONLY|unix.O_DIRECTORY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_ = unix.Close(fd)
		fd = next
		rel = append(rel, comp)
	}
	n := 300 // an uncut list takes two limit-200 pages; the frame cap forces three
	var want []string
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("%s%03d", strings.Repeat(`"`, 200), i)
		f, err := unix.Openat(fd, name, unix.O_CREAT|unix.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		_ = unix.Close(f)
		want = append(want, strings.Join(append(append([]string{}, rel...), name), "/"))
	}
	_ = unix.Close(fd)

	s.resetFrames()
	var got []wire.FileEntry
	var cursor *string
	pages := 0
	for {
		page, err := c.Files(ctxT(t), dir, "", cursor, intp(200))
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, page.Entries...)
		pages++
		if page.NextCursor == nil {
			if page.Truncated {
				t.Fatal("final page reports truncated: a match was skipped")
			}
			break
		}
		cursor = page.NextCursor
		if pages > n {
			t.Fatal("paging did not end")
		}
	}
	if m := s.maxFrame(); m > wire.MaxFrameBytes {
		t.Fatalf("largest frame written = %d, over MaxFrameBytes %d", m, wire.MaxFrameBytes)
	} else if m < wire.MaxFrameBytes/2 {
		t.Fatalf("largest frame written = %d: the test never pressed the frame cap", m)
	}
	if pages <= (n+199)/200 {
		t.Fatalf("pages = %d: the frame budget never cut a page of limit 200", pages)
	}
	wantPaths(t, got, want...)
}

// The exclusions of v6 section 3 hold through the socket: symlinks (file and
// directory, inside or outside the workspace), protected paths, names with a
// control character or invalid UTF-8, and nothing outside the workspace. The
// ordinary files around them are present.
func TestFilesExclusions(t *testing.T) {
	_, c := filesServer(t)
	dir := t.TempDir()
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"leak.txt": "outside"})
	writeTree(t, dir, map[string]string{
		"keep.txt":                "k",
		"sub/inner.go":            "i",
		".env":                    "S=1",
		"sub/.env.local":          "S=2",
		"secret_dir/hidden.txt":   "s",
		"sub/secret_dir/deep.txt": "s",
		"real/target.txt":         "t",
	})
	for link, target := range map[string]string{
		"link-file":   filepath.Join(dir, "keep.txt"),
		"link-dir":    filepath.Join(dir, "real"),
		"out-dir":     outside,
		"out-file":    filepath.Join(outside, "leak.txt"),
		"sub/relfile": "../keep.txt",
	} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatalf("symlink %s: %v", link, err)
		}
	}
	for _, name := range []string{"bad\x01ctl.txt", "bad\nline.txt", "bad\xffutf8.txt", "bad\x7fdel.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Skipf("filesystem refuses the name %q: %v", name, err)
		}
	}
	got, truncated, err := c.AllFiles(ctxT(t), dir, "")
	if err != nil || truncated {
		t.Fatalf("AllFiles: %v truncated=%v", err, truncated)
	}
	wantPaths(t, got, "keep.txt", "sub/inner.go", "real/target.txt")
	// A query only narrows the list; it cannot reach an excluded path.
	for _, q := range []string{"leak", "env", "secret", "hidden", "bad", "link"} {
		got, _, err := c.AllFiles(ctxT(t), dir, q)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("query %q returned %q", q, paths(got))
		}
	}
}

// The query is a case-insensitive substring of the whole path, and a path
// that does not contain it is not returned.
func TestFilesQueryMatching(t *testing.T) {
	_, c := filesServer(t)
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"README.md":      "a",
		"docs/Readme.rs": "b",
		"src/ReadMe/x.c": "c",
		"src/main.go":    "d",
		"notes.txt":      "e",
	})
	got, _, err := c.AllFiles(ctxT(t), dir, "rEaDmE")
	if err != nil {
		t.Fatal(err)
	}
	wantPaths(t, got, "README.md", "docs/Readme.rs", "src/ReadMe/x.c")
	got, _, err = c.AllFiles(ctxT(t), dir, "src/m")
	if err != nil {
		t.Fatal(err)
	}
	wantPaths(t, got, "src/main.go")
}

// A request the engine refuses comes back as the engine's error code.
func TestFilesRefusals(t *testing.T) {
	_, c := filesServer(t)
	for _, tc := range []struct{ ws, code string }{
		{"relative/dir", wire.ErrorCodeBadRequest},
		{filepath.Join(t.TempDir(), "missing"), wire.ErrorCodeWorkspaceMissing},
	} {
		_, err := c.Files(ctxT(t), tc.ws, "", nil, nil)
		if err == nil || !strings.Contains(err.Error(), tc.code) {
			t.Errorf("workspace %q: err = %v, want %s", tc.ws, err, tc.code)
		}
	}
	bad := "garbage"
	_, err := c.Files(ctxT(t), t.TempDir(), "", &bad, nil)
	if err == nil || !strings.Contains(err.Error(), wire.ErrorCodeBadRequest) {
		t.Errorf("bad cursor: err = %v", err)
	}
}

// The admitted attachment's size, hash and ref are the stored record, read
// again after a reconnect and after the live file changed or went; the ref
// pages to the exact admitted bytes, whatever they hold.
func TestAttachmentDisplayAfterReconnect(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": {approve()},
	})
	s := serve(t, h.Engine, h.Store, h.Hub)
	dir := t.TempDir()
	// CR/LF, multi-byte text, and a NUL-free but control-laden body: exact
	// bytes, not display text.
	admitted := []byte("line one\r\nline two é世界\n\ttab \x1b[31mred\x1b[0m\r\n")
	other := []byte("second file")
	writeTree(t, dir, map[string]string{"a.txt": string(admitted), "b.txt": string(other)})
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what?", Workspace: dir, Attachments: []string{"b.txt", "a.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, reply.TurnID)

	first := s.dial()
	before, err := first.Turn(ctxT(t), reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Close()

	// The live files change and go.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("mutated"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "b.txt")); err != nil {
		t.Fatal(err)
	}

	c := s.dial() // a new connection
	after, err := c.Turn(ctxT(t), reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	sum := func(b []byte) string { d := sha256.Sum256(b); return hex.EncodeToString(d[:]) }
	want := []wire.AttachmentRecord{
		{Path: "a.txt", SHA256: sum(admitted), ByteLen: int64(len(admitted)), Ref: "content:" + sum(admitted)},
		{Path: "b.txt", SHA256: sum(other), ByteLen: int64(len(other)), Ref: "content:" + sum(other)},
	}
	for name, got := range map[string][]wire.AttachmentRecord{"before": before.Attachments, "after": after.Attachments} {
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s reconnect: attachments = %+v, want %+v", name, got, want)
		}
	}
	for i, rec := range after.Attachments {
		data, err := c.Content(ctxT(t), rec.Ref)
		if err != nil {
			t.Fatal(err)
		}
		exp := [][]byte{admitted, other}[i]
		if !bytes.Equal(data, exp) {
			t.Fatalf("%s content = %q, want %q", rec.Path, data, exp)
		}
	}
}

// A turn without attachments carries none.
func TestTurnWithoutAttachmentsHasNone(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": {approve()},
	})
	s := serve(t, h.Engine, h.Store, h.Hub)
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what?", Workspace: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, reply.TurnID)
	turn, err := s.dial().Turn(ctxT(t), reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if len(turn.Attachments) != 0 {
		t.Fatalf("attachments = %+v", turn.Attachments)
	}
}

// The turn record states whether web and file content were combined, from the
// admission: a web-only preset with an attachment records it, a reconnect
// reads it again, and a later submit without attachments does not.
func TestTurnRecordStatesWebFileCombination(t *testing.T) {
	roster := strings.Replace(enginetest.RosterTOML, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1) + `
[presets.webonly]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["web"]
allow_web_with_read = true
`
	h := enginetest.New(t, roster, map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), enginetest.Reply(authorText), enginetest.Reply(authorText)},
	},
		enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes))
	s := serve(t, h.Engine, h.Store, h.Hub)
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"a.txt": "hello"})
	submit := func(id, preset string, atts ...string) string {
		t.Helper()
		p := preset
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: id, Input: "what?", Workspace: dir, Attachments: atts, Preset: &p})
		if err != nil {
			t.Fatal(err)
		}
		waitTerminal(t, h, reply.TurnID)
		return reply.TurnID
	}
	webTurn := submit("s1", "webonly", "a.txt")
	plainTurn := submit("s2", "solo", "a.txt")
	bareTurn := submit("s3", "webonly")
	for turn, want := range map[string]bool{webTurn: true, plainTurn: false, bareTurn: false} {
		for range 2 { // and again on a new connection
			got, err := s.dial().Turn(ctxT(t), turn)
			if err != nil {
				t.Fatal(err)
			}
			if got.WebFileAllowed != want {
				t.Fatalf("turn %s web_file_allowed = %v, want %v", turn, got.WebFileAllowed, want)
			}
		}
	}
}
