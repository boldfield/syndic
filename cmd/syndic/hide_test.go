package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// runHideEntry runs the command's own entry (hide or unhide) against the
// engine socket, from directory cwd, and returns its exit code and what it
// wrote to stdout and stderr.
func runHideEntry(t *testing.T, socket, cwd string, hidden bool, args ...string) (int, string, string) {
	t.Helper()
	runtimeDir, err := os.MkdirTemp("", "hd") // a socket path has a length limit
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
	if cwd != "" {
		t.Chdir(cwd)
	}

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
	name := "unhide"
	cmd := cmdUnhide
	if hidden {
		name, cmd = "hide", cmdHide
	}
	code := cmd(flag.NewFlagSet(name, flag.ContinueOnError), args)
	os.Stdout, os.Stderr = savedOut, savedErr
	_ = wOut.Close()
	_ = wErr.Close()
	return code, <-outCh, <-errCh
}

func hiddenRequests(log *enginetest.RequestLog, mark int) int {
	return log.Count(mark, wire.RequestConversationHidden) + log.Count(mark, wire.RequestWorkspaceHidden)
}

func TestHideRoutes(t *testing.T) {
	for _, name := range []string{"hide", "unhide"} {
		if sub, _, ok := routeArgs([]string{name}); !ok || sub != name {
			t.Errorf("routeArgs(%s) = %q %v", name, sub, ok)
		}
	}
}

func TestHideByNameIdAndPrefixOfAnotherWorkspace(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	here := t.TempDir()
	byName := namedConv(t, h, here, "alpha")
	other := namedConv(t, h, "/elsewhere", "beta")
	third := namedConv(t, h, "/elsewhere", "")

	mark := log.Mark()
	code, out, errOut := runHideEntry(t, sock, here, true, "alpha")
	if code != 0 || !strings.Contains(out, byName) {
		t.Fatalf("by name: exit %d out %q err %q", code, out, errOut)
	}
	if !isHiddenConv(t, h, byName) {
		t.Errorf("named conversation not hidden")
	}
	// It reads no conversation and walks no list.
	if n := log.Count(mark, wire.RequestConversation) + log.Count(mark, wire.RequestConversations); n != 0 {
		t.Errorf("sent %d reads", n)
	}
	if n := log.Count(mark, wire.RequestConversationSelect); n != 1 {
		t.Errorf("sent %d lookups", n)
	}

	if code, _, errOut = runHideEntry(t, sock, here, true, other); code != 0 || !isHiddenConv(t, h, other) {
		t.Errorf("by full id of another workspace: exit %d %q", code, errOut)
	}
	if code, _, errOut = runHideEntry(t, sock, here, true, third[:12]); code != 0 || !isHiddenConv(t, h, third) {
		t.Errorf("by prefix of another workspace: exit %d %q", code, errOut)
	}
	if code, _, _ = runHideEntry(t, sock, here, true, "nonesuch"); code != 2 {
		t.Errorf("unknown name: exit %d, want 2", code)
	}
}

func TestHideWithCurrentDirectoryRemovedSendsNothing(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	id := namedConv(t, h, gone, "alpha")
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	mark := log.Mark()
	code, _, errOut := runHideEntry(t, sock, "", true, "alpha")
	if code != 1 || !strings.Contains(errOut, "current directory") {
		t.Errorf("exit %d err %q", code, errOut)
	}
	if n := log.Count(mark, wire.RequestConversationSelect) + hiddenRequests(log, mark); n != 0 {
		t.Errorf("sent %d requests", n)
	}
	if isHiddenConv(t, h, id) {
		t.Errorf("hidden")
	}
}

func TestHideInDirectoryThatIsNotUTF8(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	base := t.TempDir()
	bad := filepath.Join(base, "d\xff")
	if err := os.Mkdir(bad, 0o700); err != nil {
		t.Skipf("cannot make a directory with a byte that is not UTF-8: %v", err)
	}
	// The conversation of the directory whose path has U+FFFD in the byte's place.
	id := namedConv(t, h, filepath.Join(base, "d�"), "alpha")
	mark := log.Mark()
	code, out, errOut := runHideEntry(t, sock, bad, true, "alpha")
	if code != 1 || out != "" || !strings.Contains(errOut, "UTF-8") {
		t.Errorf("exit %d out %q err %q", code, out, errOut)
	}
	if n := log.Count(mark, wire.RequestConversationSelect) + hiddenRequests(log, mark); n != 0 {
		t.Errorf("sent %d requests", n)
	}
	if isHiddenConv(t, h, id) {
		t.Errorf("hidden")
	}
}

func TestUnhideByIdAndPrefix(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	dir := t.TempDir()
	a := namedConv(t, h, dir, "")
	b := namedConv(t, h, dir, "")
	hideConv(t, h, a)
	hideConv(t, h, b)

	mark := log.Mark()
	if code, _, errOut := runHideEntry(t, sock, dir, false, a); code != 0 || isHiddenConv(t, h, a) {
		t.Errorf("by full id: exit %d %q", code, errOut)
	}
	if n := log.Count(mark, wire.RequestConversationSelect); n != 0 {
		t.Errorf("unhide looked up a name")
	}
	if code, _, errOut := runHideEntry(t, sock, dir, false, b[:12]); code != 0 || isHiddenConv(t, h, b) {
		t.Errorf("by prefix: exit %d %q", code, errOut)
	}
}

func TestUnhideTextThatIsOnlyANameExits2(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	dir := t.TempDir()
	id := namedConv(t, h, dir, "alpha")
	hideConv(t, h, id)
	mark := log.Mark()
	code, _, _ := runHideEntry(t, sock, dir, false, "alpha")
	if code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
	if n := hiddenRequests(log, mark); n != 0 {
		t.Errorf("sent %d changes", n)
	}
	if !isHiddenConv(t, h, id) {
		t.Errorf("shown")
	}
}

func TestUnhidePrefixThatIsAlsoAnotherName(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, _ := serveRecorded(t, h, true)
	dir := t.TempDir()
	target := namedConv(t, h, dir, "")
	hideConv(t, h, target)
	// Another conversation whose name is the prefix of the target's id.
	prefix := target[:10]
	decoy := namedConv(t, h, dir, prefix)
	hideConv(t, h, decoy)
	code, _, errOut := runHideEntry(t, sock, dir, false, prefix)
	if code != 0 || isHiddenConv(t, h, target) || !isHiddenConv(t, h, decoy) {
		t.Errorf("exit %d %q; target hidden %v, decoy hidden %v", code, errOut, isHiddenConv(t, h, target), isHiddenConv(t, h, decoy))
	}
}

func TestUnhideReadThatFailsSendsNoChange(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	dir := t.TempDir()
	id := namedConv(t, h, dir, "")
	hideConv(t, h, id)
	log.FailWith(wire.ErrorCodeFrame, func(r enginetest.SentRequest) bool { return r.Type == wire.RequestConversation })
	mark := log.Mark()
	code, _, errOut := runHideEntry(t, sock, dir, false, id)
	if strings.Contains(errOut, "may still take effect") {
		t.Errorf("a failed read reported as a change: %q", errOut)
	}
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if n := hiddenRequests(log, mark); n != 0 {
		t.Errorf("sent %d changes", n)
	}
	if !isHiddenConv(t, h, id) {
		t.Errorf("shown")
	}
}

func TestHideWorkspaceTextAsGiven(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	dir := t.TempDir()
	// A workspace recorded by its absolute path, and one whose directory is gone.
	abs := namedConv(t, h, "/abs/dir", "")
	gone := namedConv(t, h, "/no/such/dir", "")
	repaired := namedConv(t, h, "a�b", "")
	var none string
	if err := h.Store.Tx(func(tx *journal.Tx) (err error) { none, err = tx.CreateConversation(nil); return err }); err != nil {
		t.Fatal(err)
	}

	for _, hidden := range []bool{true, false} {
		want := map[bool]string{true: "hidden", false: "shown"}[hidden]
		code, out, errOut := runHideEntry(t, sock, dir, hidden, "--workspace", "/no/such/dir")
		if code != 0 || out != "1 conversations "+want+"\n" {
			t.Errorf("%s directory that does not exist: exit %d out %q err %q", want, code, out, errOut)
		}
		if isHiddenConv(t, h, gone) != hidden {
			t.Errorf("%s: state of the conversation of the missing directory", want)
		}
		// `.` matches only a workspace recorded as `.`.
		code, out, _ = runHideEntry(t, sock, dir, hidden, "--workspace", ".")
		if code != 0 || out != "0 conversations "+want+"\n" {
			t.Errorf("%s .: exit %d out %q", want, code, out)
		}
		if isHiddenConv(t, h, abs) {
			t.Errorf("%s . changed a workspace recorded by its absolute path", want)
		}
		code, out, _ = runHideEntry(t, sock, dir, hidden, "--no-workspace")
		if code != 0 || out != "1 conversations "+want+"\n" || isHiddenConv(t, h, none) != hidden {
			t.Errorf("%s --no-workspace: exit %d out %q", want, code, out)
		}
		// A value with a literal U+FFFD matches that workspace.
		code, out, _ = runHideEntry(t, sock, dir, hidden, "--workspace", "a�b")
		if code != 0 || out != "1 conversations "+want+"\n" || isHiddenConv(t, h, repaired) != hidden {
			t.Errorf("%s literal U+FFFD: exit %d out %q", want, code, out)
		}
	}
	_ = log
}

func TestHideWorkspaceNotUTF8IsUsageError(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	dir := t.TempDir()
	id := namedConv(t, h, "a�b", "")
	for _, hidden := range []bool{true, false} {
		if !hidden {
			hideConv(t, h, id)
		}
		mark := log.Mark()
		code, _, _ := runHideEntry(t, sock, dir, hidden, "--workspace", "a\xffb")
		if code != 2 {
			t.Errorf("hide=%v: exit %d, want 2", hidden, code)
		}
		if n := hiddenRequests(log, mark); n != 0 {
			t.Errorf("hide=%v: sent %d requests", hidden, n)
		}
		if isHiddenConv(t, h, id) != !hidden {
			t.Errorf("hide=%v: state changed", hidden)
		}
	}
}

func TestHideUsageErrorsSendNothing(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	dir := t.TempDir()
	cases := [][]string{
		nil,
		{"a", "b"},
		{"a", "--no-workspace"},
		{"--workspace", "/x", "--no-workspace"},
		{"--workspace", "/x", "a"},
		{"--workspace", ""},
		{""},
	}
	for _, hidden := range []bool{true, false} {
		for _, args := range cases {
			mark := log.Mark()
			code, _, _ := runHideEntry(t, sock, dir, hidden, args...)
			if code != 2 {
				t.Errorf("hide=%v %q: exit %d, want 2", hidden, args, code)
			}
			if n := len(log.Since(mark)); n != 0 {
				t.Errorf("hide=%v %q: sent %d requests", hidden, args, n)
			}
		}
	}
}

func TestHideRefusalAnsweringTheRequestIsReported(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, _ := serveRecorded(t, h, true)
	dir := t.TempDir()
	code, _, errOut := runHideEntry(t, sock, dir, false, "ffffffffffffffffffff")
	if code != 2 || !strings.Contains(errOut, wire.ErrorCodeNotFound) {
		t.Errorf("exit %d err %q", code, errOut)
	}
}

func TestHideAgainstEngineWithoutFeatureExits2(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecordedWithholding(t, h, true, []string{wire.FeatureConversationHidden})
	dir := t.TempDir()
	id := namedConv(t, h, dir, "alpha")
	for _, hidden := range []bool{true, false} {
		for _, args := range [][]string{{"alpha"}, {"--workspace", dir}, {"--no-workspace"}} {
			mark := log.Mark()
			code, out, errOut := runHideEntry(t, sock, dir, hidden, args...)
			if code != 2 || out != "" || !strings.Contains(errOut, "does not support hiding") {
				t.Errorf("hide=%v %q: exit %d out %q err %q", hidden, args, code, out, errOut)
			}
			if n := log.Count(mark, wire.RequestConversationSelect) + log.Count(mark, wire.RequestConversation) + hiddenRequests(log, mark); n != 0 {
				t.Errorf("hide=%v %q: sent %d requests", hidden, args, n)
			}
		}
	}
	if isHiddenConv(t, h, id) {
		t.Errorf("hidden")
	}
	// The listings without the flag still work.
	if code, _, _ := runWorkspacesEntry(t, sock); code != 0 {
		t.Errorf("workspaces exit %d", code)
	}
}

// lostReplyAPI is a client whose change gets no reply of its own.
type lostReplyAPI struct {
	sets int
}

func (f *lostReplyAPI) HelloHasFeature(string) bool { return true }
func (f *lostReplyAPI) PrepareConversationSelect(string, string) (*client.PreparedRequest, error) {
	return nil, errors.New("not used")
}
func (f *lostReplyAPI) Conversation(_ context.Context, id string) (wire.ConversationReply, error) {
	return wire.ConversationReply{ID: id}, nil
}
func (f *lostReplyAPI) SetConversationHidden(context.Context, string, bool) (wire.ConversationHiddenReply, error) {
	f.sets++
	return wire.ConversationHiddenReply{}, client.ErrNoReply
}
func (f *lostReplyAPI) SetWorkspaceHidden(context.Context, *string, bool) (wire.WorkspaceHiddenReply, error) {
	f.sets++
	return wire.WorkspaceHiddenReply{Changed: 7}, client.ErrPossiblySent
}

func TestHideChangeWithLostReplyIsNotKnown(t *testing.T) {
	api := &lostReplyAPI{}
	for _, target := range []hideTarget{{operand: "abc"}, {noWorkspace: true}, {workspace: "/w", hasWS: true}} {
		for _, hidden := range []bool{true, false} {
			if target.operand != "" && hidden {
				continue // a name needs a lookup; the unhide path reads by id
			}
			var out, errOut strings.Builder
			before := api.sets
			code := runHide(context.Background(), api, target, hidden, os.Getwd, &out, &errOut)
			if code != 1 || out.String() != "" {
				t.Errorf("%+v: exit %d out %q", target, code, out.String())
			}
			if !strings.Contains(errOut.String(), "not known") || !strings.Contains(errOut.String(), "may still take effect") {
				t.Errorf("%+v: stderr %q", target, errOut.String())
			}
			if api.sets-before != 1 {
				t.Errorf("%+v: sent %d times, want once", target, api.sets-before)
			}
		}
	}
}

func TestHideSelectorTooLongToSendExits1(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	dir := t.TempDir()
	id := namedConv(t, h, dir, "alpha")
	mark := log.Mark()
	code, _, errOut := runHideEntry(t, sock, dir, true, strings.Repeat("a", wire.MaxFrameBytes))
	if code != 1 {
		t.Errorf("exit %d, want 1 (%q)", code, errOut)
	}
	if n := log.Count(mark, wire.RequestConversationSelect) + hiddenRequests(log, mark); n != 0 {
		t.Errorf("sent %d requests", n)
	}
	if isHiddenConv(t, h, id) {
		t.Errorf("hidden")
	}
}

func TestHideChangeWithLostReplyThroughTheEntry(t *testing.T) {
	for _, tc := range []struct {
		name   string
		hidden bool
		args   func(id string) []string
		typ    string
	}{
		{"hide by name", true, func(string) []string { return []string{"alpha"} }, wire.RequestConversationHidden},
		{"unhide by id", false, func(id string) []string { return []string{id} }, wire.RequestConversationHidden},
		{"hide workspace", true, func(string) []string { return []string{"--workspace", "/w"} }, wire.RequestWorkspaceHidden},
		{"unhide no workspace", false, func(string) []string { return []string{"--no-workspace"} }, wire.RequestWorkspaceHidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, enginetest.RosterTOML, nil)
			sock, log := serveRecorded(t, h, true)
			dir := t.TempDir()
			id := namedConv(t, h, dir, "alpha")
			if !tc.hidden {
				hideConv(t, h, id)
			}
			log.LoseReply(func(r enginetest.SentRequest) bool { return r.Type == tc.typ })
			mark, conns := log.Mark(), log.Connections()
			code, out, errOut := runHideEntry(t, sock, dir, tc.hidden, tc.args(id)...)
			if code != 1 || out != "" {
				t.Errorf("exit %d out %q err %q", code, out, errOut)
			}
			if !strings.Contains(errOut, "not known") || !strings.Contains(errOut, "may still take effect") {
				t.Errorf("stderr %q", errOut)
			}
			if n := log.Count(mark, tc.typ); n != 1 {
				t.Errorf("sent the change %d times, want once", n)
			}
			if n := log.Connections() - conns; n != 1 {
				t.Errorf("opened %d connections, want 1", n)
			}
		})
	}
}

func TestHideLookupWithLostReplyIsAPlainFailure(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	dir := t.TempDir()
	namedConv(t, h, dir, "alpha")
	log.LoseReply(func(r enginetest.SentRequest) bool { return r.Type == wire.RequestConversationSelect })
	mark := log.Mark()
	code, _, errOut := runHideEntry(t, sock, dir, true, "alpha")
	if code != 1 || strings.Contains(errOut, "may still take effect") {
		t.Errorf("exit %d err %q", code, errOut)
	}
	if n := hiddenRequests(log, mark); n != 0 {
		t.Errorf("sent %d changes", n)
	}
}
