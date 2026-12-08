package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

func runSelectHarness(t *testing.T, features bool) (*enginetest.Harness, string, *enginetest.RequestLog) {
	t.Helper()
	steps := make([]fake.Step, 8)
	for i := range steps {
		steps[i] = enginetest.Reply(runAnswer)
	}
	h := enginetest.New(t, runToolRoster, map[string][]fake.Step{"author": steps})
	sock, log := serveRecorded(t, h, features)
	return h, sock, log
}

func realDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// selectRun runs syndic run --conversation selector from cwd and returns the
// result, the types of the lookup, read and submit requests it sent, and the
// conversation the turn went to.
func selectRun(t *testing.T, sock string, log *enginetest.RequestLog, o runOptions) (runResult, []string) {
	t.Helper()
	o.preset = "readsolo"
	o.args = []string{"p"}
	m := log.Mark()
	r := runWith(t, sock, o, "")
	var got []string
	for _, q := range log.Since(m) {
		switch q.Type {
		case wire.RequestConversationSelect, wire.RequestConversation, wire.RequestSubmit:
			got = append(got, q.Type)
		}
	}
	return r, got
}

func submittedTo(t *testing.T, r runResult) string {
	t.Helper()
	if r.code != 0 {
		t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
	}
	_, _, conv := stderrLines(t, r, "readsolo")
	return conv
}

func TestRunConversationSelector(t *testing.T) {
	h, sock, log := runSelectHarness(t, true)
	a, b := realDir(t), realDir(t)
	t.Chdir(a)
	fixA := namedConv(t, h, a, "fix")
	fixB := namedConv(t, h, b, "fix")
	nw := unplacedConv(t, h, "nw")
	full := []string{wire.RequestConversationSelect, wire.RequestConversation, wire.RequestSubmit}

	r, got := selectRun(t, sock, log, runOptions{conversation: "fix"})
	if c := submittedTo(t, r); c != fixA {
		t.Errorf("fix from /a went to %s, want %s", c, fixA)
	}
	wantTypes(t, "fix from /a", got, full...)

	r, got = selectRun(t, sock, log, runOptions{conversation: "fix", workspace: b})
	if c := submittedTo(t, r); c != fixB {
		t.Errorf("fix with --workspace /b went to %s, want %s", c, fixB)
	}
	wantTypes(t, "fix with workspace", got, full...)

	r, got = selectRun(t, sock, log, runOptions{conversation: "nw"})
	if c := submittedTo(t, r); c != nw {
		t.Errorf("nw went to %s", c)
	}
	wantTypes(t, "nw", got, full...)
	if ws := conversationWorkspace(t, sock, nw); ws != nil && *ws != "" {
		t.Errorf("nw adopted %q without a flag", *ws)
	}

	r, _ = selectRun(t, sock, log, runOptions{conversation: "nw", workspace: b})
	if c := submittedTo(t, r); c != nw {
		t.Errorf("nw with workspace went to %s", c)
	}
	if ws := conversationWorkspace(t, sock, nw); ws == nil || *ws != b {
		t.Errorf("nw did not adopt %s: %v", b, ws)
	}

	// The full id of /b's, from /a: looked up in /a, which does not hold it by that name,
	// but a full id is matched first.
	r, got = selectRun(t, sock, log, runOptions{conversation: fixB})
	if c := submittedTo(t, r); c != fixB {
		t.Errorf("full id went to %s", c)
	}
	wantTypes(t, "full id", got, full...)
	r, _ = selectRun(t, sock, log, runOptions{conversation: fixB, workspace: a})
	if r.code != 1 || !strings.Contains(r.stderr, "workspace_mismatch") {
		t.Errorf("full id with /a: code %d, stderr %q; want 1 and workspace_mismatch", r.code, r.stderr)
	}

	// An empty --workspace is the flag absent: the lookup is in the current directory.
	r, _ = selectRun(t, sock, log, runOptions{conversation: "fix", workspace: ""})
	if c := submittedTo(t, r); c != fixA {
		t.Errorf("empty workspace went to %s", c)
	}

	// Two named fix in /a.
	namedConv(t, h, a, "fix")
	r, got = selectRun(t, sock, log, runOptions{conversation: "fix"})
	if r.code != 1 || !strings.Contains(r.stderr, "ambiguous") {
		t.Errorf("two fix: code %d, stderr %q; want 1 and ambiguous", r.code, r.stderr)
	}
	wantTypes(t, "two fix", got, wire.RequestConversationSelect)

	r, got = selectRun(t, sock, log, runOptions{conversation: "nothing"})
	if r.code != 1 || !strings.Contains(r.stderr, "not_found") {
		t.Errorf("unknown: code %d, stderr %q", r.code, r.stderr)
	}
	wantTypes(t, "unknown", got, wire.RequestConversationSelect)
}

func TestRunConversationSelectorRepairedText(t *testing.T) {
	h, sock, log := runSelectHarness(t, true)
	a := realDir(t)
	t.Chdir(a)
	id := namedConv(t, h, a, "x�")
	for _, sel := range []string{"x\xff", "x�"} {
		r, _ := selectRun(t, sock, log, runOptions{conversation: sel})
		if c := submittedTo(t, r); c != id {
			t.Errorf("selector %q went to %s", sel, c)
		}
	}
	_, sock2, log2 := runSelectHarness(t, false)
	r, got := selectRun(t, sock2, log2, runOptions{conversation: "x\xff"})
	if r.code != 1 || !strings.Contains(r.stderr, "not_found") {
		t.Errorf("without the feature: code %d, stderr %q", r.code, r.stderr)
	}
	wantTypes(t, "without the feature", got, wire.RequestConversation)
}

func TestRunConversationSelectorFromRemovedDirectory(t *testing.T) {
	for _, features := range []bool{true, false} {
		h, sock, log := runSelectHarness(t, features)
		id := namedConv(t, h, "/w/there", "fix")
		gone := filepath.Join(realDir(t), "gone")
		if err := os.Mkdir(gone, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(gone)
		if err := os.Remove(gone); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Getwd(); err == nil {
			t.Skip("the removed directory is still reported")
		}
		r, got := selectRun(t, sock, log, runOptions{conversation: id[:10]})
		if c := submittedTo(t, r); c != id {
			t.Errorf("features %v: prefix went to %s", features, c)
		}
		wantTypes(t, "prefix", got, wire.RequestConversation, wire.RequestSubmit)
		r, got = selectRun(t, sock, log, runOptions{conversation: "fix"})
		if r.code != 1 || !strings.Contains(r.stderr, "not_found") {
			t.Errorf("features %v: name: code %d, stderr %q", features, r.code, r.stderr)
		}
		wantTypes(t, "name", got, wire.RequestConversation)
	}
}

// A conversation with no workspace adopts one at a submit that claims it; a
// run that then went on with the id its lookup returned is judged by the engine
// as any submit is: a different claimed directory is workspace_mismatch.
func TestRunConversationSelectorAdoptedBeforeSubmit(t *testing.T) {
	h, sock, log := runSelectHarness(t, true)
	a, b := realDir(t), realDir(t)
	t.Chdir(a)
	id := unplacedConv(t, h, "late")
	r, got := selectRun(t, sock, log, runOptions{conversation: "late", workspace: b})
	if c := submittedTo(t, r); c != id {
		t.Fatalf("went to %s", c)
	}
	wantTypes(t, "adopting run", got, wire.RequestConversationSelect, wire.RequestConversation, wire.RequestSubmit)
	r, got = selectRun(t, sock, log, runOptions{conversation: id, workspace: a})
	if r.code != 1 || !strings.Contains(r.stderr, "workspace_mismatch") {
		t.Errorf("claiming /a after /b adopted: code %d, %q", r.code, r.stderr)
	}
	wantTypes(t, "claiming /a", got, wire.RequestConversationSelect, wire.RequestConversation, wire.RequestSubmit)
	r, got = selectRun(t, sock, log, runOptions{conversation: "late"})
	if r.code != 1 || !strings.Contains(r.stderr, "not_found") {
		t.Errorf("name from /a after adoption: code %d, %q", r.code, r.stderr)
	}
	wantTypes(t, "name from /a", got, wire.RequestConversationSelect)
}

func TestRunConversationSelectorTooLong(t *testing.T) {
	h, sock, log := runSelectHarness(t, true)
	a := realDir(t)
	t.Chdir(a)
	namedConv(t, h, a, "fix")
	_, got := selectRun(t, sock, log, runOptions{conversation: "x"})
	m := log.Mark()
	selectRun(t, sock, log, runOptions{conversation: "x"})
	var size int
	for _, q := range log.Since(m) {
		if q.Type == wire.RequestConversationSelect {
			size = q.Size
		}
	}
	if size == 0 || len(got) == 0 {
		t.Fatalf("no lookup recorded: %v", got)
	}
	sel := strings.Repeat("y", wire.MaxFrameBytes-size+2)
	r, got := selectRun(t, sock, log, runOptions{conversation: sel})
	if r.code != 1 || !strings.Contains(r.stderr, "too long to send") || strings.Contains(r.stderr, "yyyy") {
		t.Errorf("one byte over: code %d, stderr %.200q", r.code, r.stderr)
	}
	wantTypes(t, "one byte over", got)
	// At the bound it is sent and answered.
	r, got = selectRun(t, sock, log, runOptions{conversation: sel[1:]})
	if r.code != 1 || !strings.Contains(r.stderr, "not_found") {
		t.Errorf("at the bound: code %d, stderr %.200q", r.code, r.stderr)
	}
	wantTypes(t, "at the bound", got, wire.RequestConversationSelect)
}

func TestRunEmptyWorkspaceWithIDClaimsNone(t *testing.T) {
	h, sock, log := runSelectHarness(t, true)
	a := realDir(t)
	id := namedConv(t, h, a, "")
	r, _ := selectRun(t, sock, log, runOptions{conversation: id, workspace: ""})
	if c := submittedTo(t, r); c != id {
		t.Errorf("went to %s", c)
	}
	if ws := conversationWorkspace(t, sock, id); ws == nil || *ws != a {
		t.Errorf("workspace changed to %v", ws)
	}
}

// unplacedConv is a conversation with no workspace, named name.
func unplacedConv(t *testing.T, h *enginetest.Harness, name string) string {
	t.Helper()
	var id string
	err := h.Store.Tx(func(tx *journal.Tx) (err error) {
		id, err = tx.CreateConversation(nil)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Store.ChangeConversationName(id, &name, func(int64) bool { return true }); err != nil {
		t.Fatal(err)
	}
	return id
}
