package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/observation"
	"github.com/boldfield/syndic/internal/workspace"
)

type readFixture struct {
	t     *testing.T
	j     *journal.Store
	root  string
	turn  string
	att   string
	tools *ReadTools
	lim   CallLimit
	calls int
}

// newReadFixture opens a journal with one turn and attempt over a temporary
// workspace holding files, and read tools with the given result limit.
func newReadFixture(t *testing.T, files map[string]string, limit int) *readFixture {
	t.Helper()
	db, err := journal.Open(filepath.Join(t.TempDir(), "j.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &readFixture{t: t, j: journal.NewStore(db), root: t.TempDir()}
	for name, body := range files {
		f.write(name, body)
	}
	err = f.j.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun([]byte(`{}`))
		if err != nil {
			return err
		}
		if f.turn, err = tx.CreateTurn(run, "review", nil); err != nil {
			return err
		}
		f.att, err = tx.BeginAttempt(f.turn, "author", "author", 1, nil, "")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	c, err := workspace.OpenConfined(f.root, []string{".git/", ".env*"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	f.tools = NewReadTools(f.j, c, f.turn, f.att)
	f.lim = CallLimit{Bytes: limit}
	return f
}

func (f *readFixture) write(name, body string) {
	f.t.Helper()
	p := filepath.Join(f.root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// call accepts a call of tool with args and runs it through exec, returning
// its result and the journaled call.
func (f *readFixture) call(tool string, args any, exec func(string, CallLimit, json.RawMessage) (Result, error)) (Result, journal.ToolCall) {
	f.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		f.t.Fatal(err)
	}
	var id string
	err = f.j.Tx(func(tx *journal.Tx) error {
		c, err := tx.RecordToolCall(f.att, f.calls, fmt.Sprintf("p%d", f.calls), tool, "read", raw)
		id = c.ID
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	f.calls++
	res, err := exec(id, f.lim, raw)
	if err != nil {
		f.t.Fatal(err)
	}
	var tc journal.ToolCall
	if err := f.j.Tx(func(tx *journal.Tx) (err error) { tc, err = tx.GetToolCall(id); return err }); err != nil {
		f.t.Fatal(err)
	}
	return res, tc
}

func (f *readFixture) read(args map[string]any) (Result, journal.ToolCall) {
	return f.call(NameReadFile, args, f.tools.ReadFile)
}
func (f *readFixture) list(path string) (Result, journal.ToolCall) {
	return f.call(NameListDir, map[string]any{"path": path}, f.tools.ListDir)
}
func (f *readFixture) search(args map[string]any) (Result, journal.ToolCall) {
	return f.call(NameSearchFiles, args, f.tools.SearchFiles)
}

// journaled asserts the call's one result is the returned bytes, status and
// code exactly, as stored in the journal.
func (f *readFixture) journaled(res Result, tc journal.ToolCall) {
	f.t.Helper()
	if tc.Result == nil {
		f.t.Fatal("call has no journaled result")
	}
	wantStatus := journal.ToolCallExecuted
	if res.ErrorCode != "" {
		wantStatus = journal.ToolCallError
	}
	if tc.Result.Status != wantStatus || tc.Result.ErrorCode != res.ErrorCode {
		f.t.Fatalf("journaled status %q code %q, returned code %q", tc.Result.Status, tc.Result.ErrorCode, res.ErrorCode)
	}
	var body []byte
	if err := f.j.Tx(func(tx *journal.Tx) (err error) { body, err = tx.Content(tc.Result.ResultSHA256); return err }); err != nil {
		f.t.Fatal(err)
	}
	if string(body) != string(res.Content) || tc.Result.ResultByteLen != int64(len(res.Content)) {
		f.t.Fatalf("journaled %q (%d bytes), returned %q", body, tc.Result.ResultByteLen, res.Content)
	}
}

// stage records a staged write of content at path, observing it first as the
// write tools do.
func (f *readFixture) stage(path, content string) {
	f.t.Helper()
	if _, err := observation.NewStore(f.j).ObserveWithMode(f.turn, f.att, path, f.tools.liveReader(path)); err != nil {
		f.t.Fatal(err)
	}
	if err := f.j.Tx(func(tx *journal.Tx) error {
		_, err := tx.StageWrite(f.turn, path, []byte(content))
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
}

func TestReadFileWholeAndJournaled(t *testing.T) {
	f := newReadFixture(t, map[string]string{"a.txt": "hello\nworld\n"}, 0)
	res, tc := f.read(map[string]any{"path": "a.txt"})
	if res.ErrorCode != "" || string(res.Content) != "hello\nworld\n" {
		t.Fatalf("got %q (%s)", res.Content, res.ErrorCode)
	}
	f.journaled(res, tc)
}

func TestReadFileRangeJournalsExactBytes(t *testing.T) {
	f := newReadFixture(t, map[string]string{"a.txt": "0123456789"}, 0)
	res, tc := f.read(map[string]any{"path": "a.txt", "offset": 2, "limit": 4})
	if string(res.Content) != "2345" {
		t.Fatalf("got %q", res.Content)
	}
	f.journaled(res, tc)

	// Offset alone reads to the end; a limit past the end is clamped.
	res, tc = f.read(map[string]any{"path": "a.txt", "offset": 7})
	if string(res.Content) != "789" {
		t.Fatalf("got %q", res.Content)
	}
	f.journaled(res, tc)
	res, _ = f.read(map[string]any{"path": "a.txt", "offset": 1, "limit": int64(1<<63 - 1)})
	if string(res.Content) != "123456789" {
		t.Fatalf("huge limit: got %q (%s)", res.Content, res.ErrorCode)
	}
	res, _ = f.read(map[string]any{"path": "a.txt", "offset": 10})
	if res.ErrorCode != "" || len(res.Content) != 0 {
		t.Fatalf("offset at end: got %q (%s)", res.Content, res.ErrorCode)
	}
}

func TestReadFileErrorsJournalExactText(t *testing.T) {
	f := newReadFixture(t, map[string]string{"a.txt": "x", "d/b.txt": "y", ".env": "SECRET=1", ".git/config": "c"}, 0)
	for _, tc := range []struct {
		name string
		args map[string]any
		code string
	}{
		{"missing", map[string]any{"path": "nope.txt"}, ErrCodeNotFound},
		{"directory", map[string]any{"path": "d"}, ErrCodeIsDirectory},
		{"root", map[string]any{"path": "."}, ErrCodeIsDirectory},
		{"escape", map[string]any{"path": "../a.txt"}, ErrCodeBadArguments},
		{"absolute", map[string]any{"path": "/etc/passwd"}, ErrCodeBadArguments},
		{"protected file", map[string]any{"path": ".env"}, ErrCodeProtected},
		{"protected dir", map[string]any{"path": ".git/config"}, ErrCodeProtected},
		{"below a file", map[string]any{"path": "a.txt/x"}, ErrCodeNotFound},
		{"offset past end", map[string]any{"path": "a.txt", "offset": 5}, ErrCodeOutOfRange},
		{"negative offset", map[string]any{"path": "a.txt", "offset": -1}, ErrCodeBadArguments},
		{"zero limit", map[string]any{"path": "a.txt", "limit": 0}, ErrCodeBadArguments},
		{"unknown field", map[string]any{"path": "a.txt", "bogus": 1}, ErrCodeBadArguments},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, call := f.read(tc.args)
			if res.ErrorCode != tc.code || len(res.Content) == 0 {
				t.Fatalf("got code %q text %q, want %q", res.ErrorCode, res.Content, tc.code)
			}
			f.journaled(res, call)
		})
	}
}

func TestReadFileDotDotInsideNameIsAllowed(t *testing.T) {
	f := newReadFixture(t, map[string]string{"a..b": "ok"}, 0)
	if res, _ := f.read(map[string]any{"path": "a..b"}); string(res.Content) != "ok" {
		t.Fatalf("got %q (%s)", res.Content, res.ErrorCode)
	}
}

func TestReadFileOversizeIsSizeErrorNotTruncation(t *testing.T) {
	f := newReadFixture(t, map[string]string{"big.txt": strings.Repeat("0123456789", 30), "ok.txt": "0123"}, 200)
	res, tc := f.read(map[string]any{"path": "big.txt"})
	if res.ErrorCode != ErrCodeTooLarge || !strings.Contains(string(res.Content), "300 bytes") || strings.Contains(string(res.Content), "0123456789") {
		t.Fatalf("got %q (%s)", res.Content, res.ErrorCode)
	}
	f.journaled(res, tc)

	// The model may then ask for a range.
	res, tc = f.read(map[string]any{"path": "big.txt", "offset": 2, "limit": 200})
	if res.ErrorCode != "" || len(res.Content) != 200 {
		t.Fatalf("range: got %q (%s)", res.Content, res.ErrorCode)
	}
	f.journaled(res, tc)

	// An explicit range is a range even when its limit equals the cap or is
	// larger than the file; a range over the cap is an error, not a cut.
	res, _ = f.read(map[string]any{"path": "ok.txt", "limit": 200})
	if string(res.Content) != "0123" {
		t.Fatalf("got %q (%s)", res.Content, res.ErrorCode)
	}
	res, _ = f.read(map[string]any{"path": "big.txt", "limit": 201})
	if res.ErrorCode != ErrCodeTooLarge {
		t.Fatalf("over-cap range: got %q (%s)", res.Content, res.ErrorCode)
	}
}

func TestReadFileServedFromRecordNotLiveTree(t *testing.T) {
	f := newReadFixture(t, map[string]string{"a.txt": "first"}, 0)
	f.read(map[string]any{"path": "a.txt"})
	f.write("a.txt", "second")
	if res, _ := f.read(map[string]any{"path": "a.txt"}); string(res.Content) != "first" {
		t.Fatalf("got %q", res.Content)
	}
	// A name the recorded listing lacks stays absent though the live tree gained it.
	f.list(".")
	f.write("late.txt", "x")
	if res, _ := f.read(map[string]any{"path": "late.txt"}); res.ErrorCode != ErrCodeNotFound {
		t.Fatalf("got %q (%s)", res.Content, res.ErrorCode)
	}
}

func TestReadFileSnapshotConflictWhenListedFileVanishes(t *testing.T) {
	f := newReadFixture(t, map[string]string{"a.txt": "x"}, 0)
	f.list(".")
	if err := os.Remove(filepath.Join(f.root, "a.txt")); err != nil {
		t.Fatal(err)
	}
	res, tc := f.read(map[string]any{"path": "a.txt"})
	if res.ErrorCode != ErrCodeSnapshotConflict || !strings.Contains(string(res.Content), "a.txt") {
		t.Fatalf("got %q (%s)", res.Content, res.ErrorCode)
	}
	f.journaled(res, tc)
}

func TestReadFileSymlinkRefused(t *testing.T) {
	f := newReadFixture(t, map[string]string{"a.txt": "x"}, 0)
	if err := os.Symlink("a.txt", filepath.Join(f.root, "link")); err != nil {
		t.Fatal(err)
	}
	res, _ := f.read(map[string]any{"path": "link"})
	if res.ErrorCode != ErrCodeNotRegular {
		t.Fatalf("got %q (%s)", res.Content, res.ErrorCode)
	}
}

func TestReadFileStagedEditAndCreation(t *testing.T) {
	f := newReadFixture(t, map[string]string{"a.txt": "base"}, 0)
	f.stage("a.txt", "edited")
	f.stage("new/n.txt", "created")
	if res, _ := f.read(map[string]any{"path": "a.txt"}); string(res.Content) != "edited" {
		t.Fatalf("got %q", res.Content)
	}
	if res, _ := f.read(map[string]any{"path": "new/n.txt", "offset": 3}); string(res.Content) != "ated" {
		t.Fatalf("got %q (%s)", res.Content, res.ErrorCode)
	}
}

func TestListDir(t *testing.T) {
	f := newReadFixture(t, map[string]string{"b.txt": "1", "a.txt": "2", "sub/c.txt": "3", ".env": "s", ".git/HEAD": "h"}, 0)
	if err := os.Symlink("a.txt", filepath.Join(f.root, "link")); err != nil {
		t.Fatal(err)
	}
	res, tc := f.list(".")
	if want := "a.txt\nb.txt\nlink@\nsub/\n"; string(res.Content) != want {
		t.Fatalf("got %q, want %q", res.Content, want)
	}
	f.journaled(res, tc)

	// The listing is the record: later live files do not appear, and a staged
	// creation does, along with a directory it implies.
	f.write("late.txt", "x")
	f.stage("sub/d.txt", "s")
	f.stage("fresh/x.txt", "s")
	res, _ = f.list(".")
	if want := "a.txt\nb.txt\nfresh/\nlink@\nsub/\n"; string(res.Content) != want {
		t.Fatalf("got %q, want %q", res.Content, want)
	}
	res, _ = f.list("sub")
	if want := "c.txt\nd.txt\n"; string(res.Content) != want {
		t.Fatalf("got %q, want %q", res.Content, want)
	}
	res, _ = f.list("fresh")
	if want := "x.txt\n"; string(res.Content) != want {
		t.Fatalf("got %q, want %q", res.Content, want)
	}
}

func TestListDirErrors(t *testing.T) {
	f := newReadFixture(t, map[string]string{"a.txt": "x", ".git/HEAD": "h"}, 0)
	for path, code := range map[string]string{"a.txt": ErrCodeNotDirectory, "nope": ErrCodeNotFound, ".git": ErrCodeProtected, "..": ErrCodeBadArguments} {
		res, tc := f.list(path)
		if res.ErrorCode != code {
			t.Errorf("%s: got %q (%s), want %s", path, res.Content, res.ErrorCode, code)
		}
		f.journaled(res, tc)
	}
}

func TestReadFileTypeChangeOfRecordedSymlinkOrFileIsConflict(t *testing.T) {
	f := newReadFixture(t, map[string]string{"target": "t", "plain": "p"}, 0)
	if err := os.Symlink("target", filepath.Join(f.root, "link")); err != nil {
		t.Fatal(err)
	}
	f.list(".")
	// A listed symlink replaced by a regular file.
	if err := os.Remove(filepath.Join(f.root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, "link"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, tc := f.read(map[string]any{"path": "link"})
	if res.ErrorCode != ErrCodeSnapshotConflict {
		t.Fatalf("symlink->file: got %q (%s)", res.Content, res.ErrorCode)
	}
	f.journaled(res, tc)
	// A listed regular file replaced by a symlink.
	if err := os.Remove(filepath.Join(f.root, "plain")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", filepath.Join(f.root, "plain")); err != nil {
		t.Fatal(err)
	}
	res, tc = f.read(map[string]any{"path": "plain"})
	if res.ErrorCode != ErrCodeSnapshotConflict {
		t.Fatalf("file->symlink: got %q (%s)", res.Content, res.ErrorCode)
	}
	f.journaled(res, tc)
}

func TestReadFileRecordedSymlinkStillSymlinkIsNotRegular(t *testing.T) {
	f := newReadFixture(t, map[string]string{"target": "t"}, 0)
	if err := os.Symlink("target", filepath.Join(f.root, "link")); err != nil {
		t.Fatal(err)
	}
	f.list(".")
	if res, _ := f.read(map[string]any{"path": "link"}); res.ErrorCode != ErrCodeNotRegular {
		t.Fatalf("got %q (%s)", res.Content, res.ErrorCode)
	}
}

func TestReadFileTypeChangeBetweenRecordedSpecialTypesIsConflict(t *testing.T) {
	f := newReadFixture(t, map[string]string{"target": "t"}, 0)
	link, fifo := filepath.Join(f.root, "link"), filepath.Join(f.root, "fifo")
	if err := os.Symlink("target", link); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}
	f.list(".") // records link as "l" and fifo as "o"
	// A listed symlink replaced by a FIFO.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(link, 0o644); err != nil {
		t.Fatal(err)
	}
	res, tc := f.read(map[string]any{"path": "link"})
	if res.ErrorCode != ErrCodeSnapshotConflict {
		t.Fatalf("symlink->fifo: got %q (%s)", res.Content, res.ErrorCode)
	}
	f.journaled(res, tc)
	// A listed FIFO replaced by a symlink.
	if err := os.Remove(fifo); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", fifo); err != nil {
		t.Fatal(err)
	}
	res, tc = f.read(map[string]any{"path": "fifo"})
	if res.ErrorCode != ErrCodeSnapshotConflict {
		t.Fatalf("fifo->symlink: got %q (%s)", res.Content, res.ErrorCode)
	}
	f.journaled(res, tc)
}

func TestReadFileRecordedFIFOStillFIFOIsNotRegular(t *testing.T) {
	f := newReadFixture(t, nil, 0)
	if err := unix.Mkfifo(filepath.Join(f.root, "fifo"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.list(".")
	res, tc := f.read(map[string]any{"path": "fifo"})
	if res.ErrorCode != ErrCodeNotRegular {
		t.Fatalf("got %q (%s)", res.Content, res.ErrorCode)
	}
	f.journaled(res, tc)
}

// observed returns the paths recorded in the turn's snapshot.
func (f *readFixture) observed() map[string]string {
	f.t.Helper()
	obs, err := f.j.Observations(f.turn)
	if err != nil {
		f.t.Fatal(err)
	}
	got := map[string]string{}
	for _, o := range obs {
		got[o.Path] = o.Kind
	}
	return got
}

func TestListDirQuotesNameEndingInSymlinkMarker(t *testing.T) {
	f := newReadFixture(t, map[string]string{"a@": "x"}, 0)
	if res, _ := f.list("."); string(res.Content) != "\"a@\"\n" {
		t.Fatalf("got %q", res.Content)
	}
}

// A path through a symbolic link is refused and journaled, never answered
// not_found: nothing is recorded for it, so no false absence enters the
// snapshot, whether or not the link's parent was listed first.
func TestPathThroughSymlinkedDirectoryIsRefusedNotAbsent(t *testing.T) {
	for _, listFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("listFirst=%v", listFirst), func(t *testing.T) {
			f := newReadFixture(t, map[string]string{"real/x.txt": "hello\n", "a.txt": "a"}, 0)
			if err := os.Symlink("real", filepath.Join(f.root, "linkdir")); err != nil {
				t.Fatal(err)
			}
			if listFirst {
				if res, _ := f.list("."); string(res.Content) != "a.txt\nlinkdir@\nreal/\n" {
					t.Fatalf("got %q", res.Content)
				}
			}
			calls := []struct {
				name string
				run  func() (Result, journal.ToolCall)
			}{
				{"read_file", func() (Result, journal.ToolCall) { return f.read(map[string]any{"path": "linkdir/x.txt"}) }},
				{"list_dir", func() (Result, journal.ToolCall) { return f.list("linkdir/x.txt") }},
				{"search_files", func() (Result, journal.ToolCall) {
					return f.search(map[string]any{"pattern": "hello", "path": "linkdir/x.txt"})
				}},
			}
			for _, c := range calls {
				res, tc := c.run()
				if res.ErrorCode != ErrCodeNotRegular || !strings.Contains(string(res.Content), "symbolic link") {
					t.Errorf("%s: got %q (%s), want a symbolic-link refusal", c.name, res.Content, res.ErrorCode)
				}
				f.journaled(res, tc)
			}
			for p := range f.observed() {
				if strings.HasPrefix(p, "linkdir") {
					t.Errorf("recorded %q through a symbolic link", p)
				}
			}
			// A regular-file ancestor still has nothing beneath it.
			if res, _ := f.read(map[string]any{"path": "a.txt/x"}); res.ErrorCode != ErrCodeNotFound {
				t.Errorf("a.txt/x: got %q (%s), want not_found", res.Content, res.ErrorCode)
			}
			// The real directory is still read normally.
			if res, _ := f.read(map[string]any{"path": "real/x.txt"}); string(res.Content) != "hello\n" {
				t.Errorf("real/x.txt: got %q (%s)", res.Content, res.ErrorCode)
			}
		})
	}
}

// The owner-execute bit is taken from the live file with its content when
// read_file first observes it, and a later chmod does not change the record.
func TestReadRecordsOwnerExecBit(t *testing.T) {
	f := newReadFixture(t, map[string]string{"run.sh": "#!/bin/sh\n", "plain.txt": "x"}, 1<<20)
	if err := os.Chmod(filepath.Join(f.root, "run.sh"), 0o4755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(f.root, "plain.txt"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"run.sh", "plain.txt"} {
		if res, _ := f.read(map[string]any{"path": p}); res.ErrorCode != "" {
			t.Fatalf("read %s: %s", p, res.ErrorCode)
		}
	}
	// Flip both bits in the live tree after the first observation.
	if err := os.Chmod(filepath.Join(f.root, "run.sh"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(f.root, "plain.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := observation.NewStore(f.j)
	for p, want := range map[string]bool{"run.sh": true, "plain.txt": false} {
		if got, err := s.OwnerExec(f.turn, p); err != nil || got != want {
			t.Errorf("OwnerExec(%s) = %v, %v; want %v, nil", p, got, err, want)
		}
	}
}

// The limit belongs to the call: one ReadTools, with nothing rebuilt between
// calls, reads a file at one limit and refuses the same read at a smaller one,
// and each result records the limit it ran under.
func TestReadToolsUseTheLimitOfEachCall(t *testing.T) {
	f := newReadFixture(t, map[string]string{"a.txt": strings.Repeat("x\n", 200)}, 0)
	f.lim = CallLimit{Bytes: 1000}
	res, tc := f.read(map[string]any{"path": "a.txt"})
	if res.ErrorCode != "" {
		t.Fatalf("at 1000: %s %s", res.ErrorCode, res.Content)
	}
	checkLimitMembers(t, tc, 1000, journal.LimitSourceConfigured)

	f.lim = CallLimit{Bytes: 100}
	res, tc = f.read(map[string]any{"path": "a.txt"})
	if res.ErrorCode != ErrCodeTooLarge {
		t.Fatalf("at 100: got %q %s, want too_large", res.ErrorCode, res.Content)
	}
	checkLimitMembers(t, tc, 100, journal.LimitSourceConfigured)

	f.lim = CallLimit{Bytes: 1000}
	if res, _ = f.read(map[string]any{"path": "a.txt"}); res.ErrorCode != "" {
		t.Fatalf("at 1000 again: %s", res.ErrorCode)
	}
}

func TestSearchFilesUsesTheLimitOfEachCall(t *testing.T) {
	f := newReadFixture(t, map[string]string{"a.txt": strings.Repeat("hit\n", 50)}, 0)
	f.lim = CallLimit{Bytes: 1000}
	if res, _ := f.search(map[string]any{"pattern": "hit"}); res.ErrorCode != "" {
		t.Fatalf("at 1000: %s %s", res.ErrorCode, res.Content)
	}
	f.lim = CallLimit{Bytes: 100, FromAllowance: true}
	res, tc := f.search(map[string]any{"pattern": "hit"})
	if res.ErrorCode != ErrCodeContextLimit || !strings.HasPrefix(string(res.Content), "the result is at least ") || !strings.HasSuffix(string(res.Content), " bytes and the allowance is 100 bytes") {
		t.Fatalf("at 100: got %q %s, want context_limit", res.ErrorCode, res.Content)
	}
	checkLimitMembers(t, tc, 100, journal.LimitSourceAllowance)
}

// Under an allowance a tool's own too_large error is replaced by
// context_limit with the size the tool can state.
func TestAllowanceOversizeStatesTheSizeEachToolCanState(t *testing.T) {
	f := newReadFixture(t, map[string]string{"a.txt": strings.Repeat("x", 300), "d/f.txt": "x"}, 0)
	f.lim = CallLimit{Bytes: 100, FromAllowance: true}
	res, _ := f.read(map[string]any{"path": "a.txt"})
	if res.ErrorCode != ErrCodeContextLimit || string(res.Content) != "the result is 300 bytes and the allowance is 100 bytes" {
		t.Fatalf("read: %q %s", res.ErrorCode, res.Content)
	}
	f.lim = CallLimit{Bytes: 3, FromAllowance: true}
	res, _ = f.list(".")
	if res.ErrorCode != ErrCodeContextLimit || !strings.HasPrefix(string(res.Content), "the result is ") || !strings.HasSuffix(string(res.Content), " bytes and the allowance is 3 bytes") {
		t.Fatalf("list: %q %s", res.ErrorCode, res.Content)
	}
	// The forms of the web tools: the error a tool made carries its size.
	for _, size := range []string{"more than 100 bytes", "12 bytes"} {
		got := FitResult(CallLimit{Bytes: 100, FromAllowance: true}, Result{Content: []byte("result too large"), ErrorCode: ErrCodeTooLarge, Oversize: size}, "")
		if got.ErrorCode != ErrCodeContextLimit || string(got.Content) != "the result is "+size+" and the allowance is 100 bytes" {
			t.Fatalf("%s: %q %s", size, got.ErrorCode, got.Content)
		}
	}
	// A configured limit keeps the tool's own error.
	got := FitResult(CallLimit{Bytes: 100}, Result{Content: []byte("result too large"), ErrorCode: ErrCodeTooLarge, Oversize: "more than 100 bytes"}, "")
	if got.ErrorCode != ErrCodeTooLarge || string(got.Content) != "result too large" {
		t.Fatalf("configured: %q %s", got.ErrorCode, got.Content)
	}
}

func checkLimitMembers(t *testing.T, tc journal.ToolCall, limit int64, source string) {
	t.Helper()
	r := tc.Result
	if r == nil || r.Entered == nil || !*r.Entered || r.ResultLimit == nil || *r.ResultLimit != limit || r.LimitSource == nil || *r.LimitSource != source {
		t.Fatalf("result members = %+v, want entered, limit %d, source %s", r, limit, source)
	}
}
