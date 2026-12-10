package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/wire"
)

// runConversationsEntry runs `syndic conversations` through its own entry
// against the engine socket, from cwd, and returns the exit code, stdout and
// stderr.
func runConversationsEntry(t *testing.T, socket, cwd string, args ...string) (int, string, string) {
	t.Helper()
	runtimeDir, err := os.MkdirTemp("", "cv") // a socket path has a length limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtimeDir) })
	if err := os.MkdirAll(filepath.Join(runtimeDir, "syndic"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(socket, filepath.Join(runtimeDir, "syndic", "engine.sock")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	t.Chdir(cwd)

	capture := func(f **os.File) (*os.File, chan string) {
		rd, wr, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		out := make(chan string, 1)
		go func() {
			b, _ := io.ReadAll(rd)
			_ = rd.Close()
			out <- string(b)
		}()
		*f = wr
		return wr, out
	}
	savedOut, savedErr := os.Stdout, os.Stderr
	wOut, outCh := capture(&os.Stdout)
	wErr, errCh := capture(&os.Stderr)
	code := cmdConversations(flag.NewFlagSet("conversations", flag.ContinueOnError), args)
	os.Stdout, os.Stderr = savedOut, savedErr
	_ = wOut.Close()
	_ = wErr.Close()
	return code, <-outCh, <-errCh
}

// rowOf is the line of out that starts with id, or "".
func rowOf(out, id string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, id+"  ") {
			return line
		}
	}
	return ""
}

func isMarkedHidden(row string) bool {
	return strings.Contains(strings.SplitN(row, "  ", 4)[2], " hidden")
}

// "syndic conversations --hidden with and without --all": the scope is the
// command's own without the flag, hidden rows are marked, and without the flag
// no hidden conversation is printed.
func TestConversationsHiddenFlagWithAndWithoutAll(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	here := t.TempDir()
	shown := namedConv(t, h, here, "")
	hiddenHere := namedConv(t, h, here, "")
	hiddenAway := namedConv(t, h, "/elsewhere", "")
	shownAway := namedConv(t, h, "/elsewhere", "")
	hideConv(t, h, hiddenHere)
	hideConv(t, h, hiddenAway)

	// Without the flag neither hidden conversation is printed, with or without --all.
	for _, args := range [][]string{nil, {"--all"}} {
		code, out, errOut := runConversationsEntry(t, sock, here, args...)
		if code != 0 {
			t.Fatalf("%v: exit %d: %s", args, code, errOut)
		}
		if rowOf(out, hiddenHere) != "" || rowOf(out, hiddenAway) != "" {
			t.Errorf("%v: a hidden conversation is printed:\n%s", args, out)
		}
		if strings.Contains(out, " hidden") {
			t.Errorf("%v: output marks hidden:\n%s", args, out)
		}
	}

	// --hidden lists the current directory's conversations, hidden ones marked.
	mark := log.Mark()
	code, out, errOut := runConversationsEntry(t, sock, here, "--hidden")
	if code != 0 {
		t.Fatalf("--hidden: exit %d: %s", code, errOut)
	}
	if rowOf(out, shown) == "" || isMarkedHidden(rowOf(out, shown)) {
		t.Errorf("shown row missing or marked:\n%s", out)
	}
	if row := rowOf(out, hiddenHere); row == "" || !isMarkedHidden(row) {
		t.Errorf("hidden row missing or not marked:\n%s", out)
	}
	if rowOf(out, hiddenAway) != "" || rowOf(out, shownAway) != "" {
		t.Errorf("--hidden left the current directory:\n%s", out)
	}
	for _, kind := range listKinds(t, log, mark) {
		if !kind {
			t.Errorf("a page was requested without include_hidden")
		}
	}

	// --hidden --all lists every conversation.
	code, out, errOut = runConversationsEntry(t, sock, here, "--hidden", "--all")
	if code != 0 {
		t.Fatalf("--hidden --all: exit %d: %s", code, errOut)
	}
	for id, want := range map[string]bool{shown: false, hiddenHere: true, hiddenAway: true, shownAway: false} {
		row := rowOf(out, id)
		if row == "" || isMarkedHidden(row) != want {
			t.Errorf("%s: row %q, want hidden=%v", id, row, want)
		}
	}
}

// A row sent without `hidden` is read with conversation_hidden and marked from
// the answer; with no state sent the read is made for that row only.
func TestConversationsHiddenReadsRowsSentWithoutHidden(t *testing.T) {
	api := &fakeAPI{
		convs:  []wire.ConversationSummary{conv("c1", ws("/a")), conv("c2", ws("/a")), conv("c3", ws("/a"))},
		hidden: map[string]bool{"c2": true, "c3": true},
		unsaid: map[string]bool{"c1": true, "c3": true},
	}
	var out bytes.Buffer
	if err := listConversations(context.Background(), api, nil, true, &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(api.hiddenReads, ","); got != "c1,c3" {
		t.Errorf("read %q, want the rows sent without hidden, c1 and c3", got)
	}
	for id, want := range map[string]bool{"c1": false, "c2": true, "c3": true} {
		if row := rowOf(out.String(), id); row == "" || isMarkedHidden(row) != want {
			t.Errorf("%s: row %q, want hidden=%v", id, row, want)
		}
	}
}

// A failed read is a failure of the listing, exit 1, and the row is not
// printed as not hidden.
func TestConversationsHiddenReadFailureFailsTheListing(t *testing.T) {
	api := &fakeAPI{
		convs:     []wire.ConversationSummary{conv("c1", ws("/a"))},
		unsaid:    map[string]bool{"c1": true},
		hiddenErr: errors.New("boom"),
	}
	var out, errOut bytes.Buffer
	code := runConversations(context.Background(), api, nil, true, &out, &errOut)
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if rowOf(out.String(), "c1") != "" {
		t.Errorf("the row is printed: %q", out.String())
	}
	if !strings.Contains(errOut.String(), "boom") {
		t.Errorf("stderr %q", errOut.String())
	}
}

// Without the feature, --hidden says hiding is not supported, exit 2, and
// sends nothing; the command without it works.
func TestConversationsHiddenAgainstEngineWithoutFeature(t *testing.T) {
	api := &fakeAPI{noHiding: true, convs: []wire.ConversationSummary{conv("c1", ws("/a"))}}
	var out, errOut bytes.Buffer
	if code := runConversations(context.Background(), api, nil, true, &out, &errOut); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
	if len(api.calls) != 0 || out.Len() != 0 || !strings.Contains(errOut.String(), "does not support hiding") {
		t.Errorf("calls %d out %q err %q", len(api.calls), out.String(), errOut.String())
	}
	out.Reset()
	if code := runConversations(context.Background(), api, nil, false, &out, &errOut); code != 0 || rowOf(out.String(), "c1") == "" {
		t.Errorf("without the flag: exit %d out %q", code, out.String())
	}
}

func TestConversationsHiddenEntryAgainstEngineWithoutFeature(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecordedWithholding(t, h, true, []string{wire.FeatureConversationHidden})
	here := t.TempDir()
	id := namedConv(t, h, here, "")

	mark := log.Mark()
	code, out, errOut := runConversationsEntry(t, sock, here, "--hidden")
	if code != 2 || out != "" || !strings.Contains(errOut, "does not support hiding") {
		t.Errorf("exit %d out %q err %q", code, out, errOut)
	}
	if n := log.Count(mark, wire.RequestConversations) + hiddenRequests(log, mark); n != 0 {
		t.Errorf("sent %d requests, want none", n)
	}
	if code, out, _ := runConversationsEntry(t, sock, here); code != 0 || rowOf(out, id) == "" {
		t.Errorf("without the flag: exit %d out %q", code, out)
	}
}

// "syndic workspaces --hidden with a zero and a non-zero count": the count
// follows the number of conversations where it is not zero; without the flag
// the line is v21's and a workspace of hidden conversations only is not listed.
func TestWorkspacesHiddenCounts(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	a1 := namedConv(t, h, "/a", "")
	namedConv(t, h, "/a", "")
	b1 := namedConv(t, h, "/b", "")
	namedConv(t, h, "/c", "")
	hideConv(t, h, a1)
	hideConv(t, h, b1)

	code, out, errOut := runWorkspacesEntry(t, sock)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if strings.Contains(out, "hidden") || strings.Contains(out, `"/b"`) || !strings.Contains(out, `1 conversation  "/a"`) {
		t.Errorf("default listing:\n%s", out)
	}

	mark := log.Mark()
	code, out, errOut = runWorkspacesEntry(t, sock, "--hidden")
	if code != 0 {
		t.Fatalf("--hidden: exit %d: %s", code, errOut)
	}
	lines := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		i := strings.Index(line, `  "/`)
		lines[line[i+2:]] = line[:i]
	}
	for ws, want := range map[string]string{
		`"/a"`: "-  2 conversations, 1 hidden",
		`"/b"`: "-  1 conversation, 1 hidden",
		`"/c"`: "-  1 conversation",
	} {
		if got := lines[ws]; !strings.HasSuffix(got, strings.TrimPrefix(want, "-  ")) {
			t.Errorf("%s: line %q, want it to end %q", ws, got, want)
		}
	}
	if strings.Contains(lines[`"/c"`], "hidden") {
		t.Errorf("a zero count is printed: %q", lines[`"/c"`])
	}
	if n := log.Count(mark, wire.RequestWorkspaces); n == 0 {
		t.Errorf("no workspaces request")
	}
}

func TestWorkspacesHiddenCountPrintedAfterConversations(t *testing.T) {
	two, zero := 2, 0
	api := &fakeWorkspacesAPI{feature: true, pages: []wire.WorkspacesReply{{Items: []wire.WorkspaceItem{
		{Workspace: str("/a"), Conversations: 3, HiddenConversations: &two, Running: true},
		{Workspace: str("/b"), Conversations: 1, HiddenConversations: &zero},
	}}}}
	var out, errOut bytes.Buffer
	if code := runWorkspaces(context.Background(), api, true, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	want := "-  3 conversations, 2 hidden, running  \"/a\"\n-  1 conversation  \"/b\"\n"
	if out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

func TestWorkspacesHiddenAgainstEngineWithoutFeature(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecordedWithholding(t, h, true, []string{wire.FeatureConversationHidden})
	namedConv(t, h, "/a", "")

	mark := log.Mark()
	code, out, errOut := runWorkspacesEntry(t, sock, "--hidden")
	if code != 2 || out != "" || !strings.Contains(errOut, "does not support hiding") {
		t.Errorf("exit %d out %q err %q", code, out, errOut)
	}
	if n := log.Count(mark, wire.RequestWorkspaces); n != 0 {
		t.Errorf("sent %d workspaces requests, want none", n)
	}
	if code, _, _ := runWorkspacesEntry(t, sock); code != 0 {
		t.Errorf("without the flag: exit %d", code)
	}
}
