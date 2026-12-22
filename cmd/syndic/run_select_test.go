package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"github.com/boldfield/syndic/internal/client"
	"github.com/google/uuid"
	"math"
	"os"
	"path/filepath"
	"strconv"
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
	if r.code != 1 || !strings.HasPrefix(r.stderr, "refused: ambiguous") || strings.Count(r.stderr, "\n") != 1 {
		t.Errorf("two fix: code %d, stderr %q; want 1 and the one line refused: ambiguous", r.code, r.stderr)
	}
	wantTypes(t, "two fix", got, wire.RequestConversationSelect)

	r, got = selectRun(t, sock, log, runOptions{conversation: "nothing"})
	if r.code != 1 || !strings.HasPrefix(r.stderr, "refused: not_found") || strings.Count(r.stderr, "\n") != 1 {
		t.Errorf("unknown: code %d, stderr %q; want 1 and the one line refused: not_found", r.code, r.stderr)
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
	if r.code != 1 || !strings.HasPrefix(r.stderr, "refused: not_found") {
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
	// sel[1:] must be exactly at the bound, so that sel is one byte over.
	mk := log.Mark()
	selectRun(t, sock, log, runOptions{conversation: sel[1:]})
	var atBound int
	for _, q := range log.Since(mk) {
		if q.Type == wire.RequestConversationSelect {
			atBound = q.Size
		}
	}
	if atBound != wire.MaxFrameBytes {
		t.Fatalf("lookup at sel[1:] is %d bytes, want the bound %d", atBound, wire.MaxFrameBytes)
	}
	r, got := selectRun(t, sock, log, runOptions{conversation: sel})
	if r.code != 1 || !strings.Contains(r.stderr, "too long to send") || strings.Contains(r.stderr, "yyyy") {
		t.Errorf("one byte over: code %d, stderr %.200q", r.code, r.stderr)
	}
	wantTypes(t, "one byte over", got)
	// At the bound it is sent and answered.
	r, got = selectRun(t, sock, log, runOptions{conversation: sel[1:]})
	if r.code != 1 || !strings.HasPrefix(r.stderr, "refused: not_found") {
		t.Errorf("at the bound: code %d, stderr %.200q", r.code, r.stderr)
	}
	wantTypes(t, "at the bound", got, wire.RequestConversationSelect)
}

// submitWorkspaces is the workspace field of each submit in the log after mark.
func submitWorkspaces(t *testing.T, log *enginetest.RequestLog, mark int) []string {
	t.Helper()
	var got []string
	for _, q := range log.Since(mark) {
		if q.Type != wire.RequestSubmit {
			continue
		}
		var env struct {
			Body map[string]json.RawMessage `json:"body"`
		}
		if err := json.Unmarshal(q.Line, &env); err != nil {
			t.Fatal(err)
		}
		raw, ok := env.Body["workspace"]
		if !ok {
			t.Fatalf("submit has no workspace field: %s", q.Line)
		}
		got = append(got, string(raw))
	}
	return got
}

// runFlags runs the command line through the command's own entry, runArgs,
// from cmdRun's flag set, and returns the result.
func runFlags(t *testing.T, sock string, args ...string) runResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(&stderr)
	code := runArgs(context.Background(), fs, args, func() (string, bool) { return sock, true }, strings.NewReader(""), false, &stdout, &stderr)
	return runResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// An empty --workspace, as --workspace= or --workspace "", is as the flag
// absent for the lookup and claims no workspace in the submit.
func TestRunEmptyWorkspaceFlagClaimsNone(t *testing.T) {
	h, sock, log := runSelectHarness(t, true)
	a := realDir(t)
	t.Chdir(a)
	fix := namedConv(t, h, a, "fix")
	for _, args := range [][]string{
		{"--workspace=", "--conversation", "fix"},
		{"--workspace", "", "--conversation", "fix"},
		{"--workspace=", "--conversation", fix},
		{"--workspace", "", "--conversation", fix},
	} {
		m := log.Mark()
		r := runFlags(t, sock, append([]string{"--preset", "readsolo"}, append(args, "p")...)...)
		if c := submittedTo(t, r); c != fix {
			t.Errorf("%v went to %s", args, c)
		}
		if got := submitWorkspaces(t, log, m); len(got) != 1 || got[0] != `""` {
			t.Errorf("%v: submit workspaces %v, want [\"\"]", args, got)
		}
	}
	// A flag with a value is what the submit claims.
	m := log.Mark()
	r := runFlags(t, sock, "--preset", "readsolo", "--workspace", a, "--conversation", "fix", "p")
	submittedTo(t, r)
	if got := submitWorkspaces(t, log, m); len(got) != 1 || got[0] != strconv.Quote(a) {
		t.Errorf("submit workspaces %v, want %q", got, a)
	}
}

// A conversation with no workspace adopts one between the run's lookup and its
// submit: the run goes on with the id the lookup returned and the engine judges
// the submit as it judges any.
func TestRunConversationSelectorAdoptsBetweenLookupAndSubmit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		claim    func(a, b string) string
		admitted bool
	}{
		{"same directory", func(a, b string) string { return b }, true},
		{"no claim", func(a, b string) string { return "" }, true},
		{"different directory", func(a, b string) string { return a }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, sock, log := runSelectHarness(t, true)
			a, b := realDir(t), realDir(t)
			t.Chdir(a)
			id := unplacedConv(t, h, "late")
			adopted := false
			log.Before(func(q enginetest.SentRequest) {
				// The read that follows the lookup: another client's submit
				// has adopted /b by now.
				if q.Type == wire.RequestConversation && !adopted {
					adopted = true
					adoptBySubmit(t, sock, id, b)
				}
			})
			o := runOptions{conversation: "late"}
			if claim := tc.claim(a, b); claim != "" {
				o.workspace = claim
			}
			r, got := selectRun(t, sock, log, o)
			wantTypes(t, "run", got, wire.RequestConversationSelect, wire.RequestConversation, wire.RequestSubmit)
			if tc.admitted {
				if c := submittedTo(t, r); c != id {
					t.Errorf("went to %s, want %s", c, id)
				}
			} else if r.code != 1 || !strings.Contains(r.stderr, "workspace_mismatch") {
				t.Errorf("code %d, stderr %q; want 1 and workspace_mismatch", r.code, r.stderr)
			}
		})
	}
}

// adoptBySubmit is another client's submit to the conversation id, claiming
// dir, admitted and run to its end: the conversation adopts dir.
func adoptBySubmit(t *testing.T, proxy, id, dir string) {
	t.Helper()
	direct, ok := directSockets.Load(proxy)
	if !ok {
		t.Error("no direct socket")
		return
	}
	ctx := context.Background()
	cl, err := client.Dial(ctx, direct.(string), "syndic-other", "0")
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = cl.Close() }()
	if _, err := cl.Subscribe(ctx, math.MaxInt64); err != nil {
		t.Error(err)
		return
	}
	preset := "readsolo"
	reply, err := cl.Submit(ctx, wire.SubmitRequest{SubmissionID: uuid.NewString(), Input: "other", Workspace: dir, Preset: &preset, ConversationID: &id})
	if err != nil {
		t.Errorf("the other client's submit: %v", err)
		return
	}
	if err := awaitTerminal(ctx, cl, reply.TurnID, func(wire.Frame) {}); err != nil {
		t.Error(err)
		return
	}
	list, err := cl.Conversations(ctx, &dir, "", 0, false)
	if err != nil {
		t.Error(err)
		return
	}
	for _, c := range list.Items {
		if c.ID == id {
			return
		}
	}
	t.Errorf("conversation %s did not adopt %q by the other submit", id, dir)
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

// syndic run never sends require_tip (v28 delta, section 6 is out of scope):
// the submit's own bytes carry no such member.
func TestRunSubmitCarriesNoRequireTip(t *testing.T) {
	_, sock, log := runSelectHarness(t, true)
	t.Chdir(realDir(t))
	m := log.Mark()
	r := runWith(t, sock, runOptions{preset: "readsolo", args: []string{"p"}}, "")
	if r.code != 0 {
		t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
	}
	var submits int
	for _, q := range log.Since(m) {
		if q.Type != wire.RequestSubmit {
			continue
		}
		submits++
		if strings.Contains(strings.ToLower(string(q.Line)), "require_tip") {
			t.Fatalf("the submit carries require_tip: %s", q.Line)
		}
	}
	if submits != 1 {
		t.Fatalf("%d submits, want 1", submits)
	}
}
