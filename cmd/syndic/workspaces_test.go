package main

import (
	"bytes"
	"context"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

type fakeWorkspacesAPI struct {
	feature bool
	pages   []wire.WorkspacesReply
	calls   int
}

func (f *fakeWorkspacesAPI) HelloHasFeature(name string) bool {
	return f.feature && (name == wire.FeatureWorkspaces || name == wire.FeatureConversationHidden)
}

func (f *fakeWorkspacesAPI) Workspaces(_ context.Context, _ string, _ int, _ bool) (wire.WorkspacesReply, error) {
	f.calls++
	return f.pages[f.calls-1], nil
}

func str(s string) *string { return &s }

func TestWorkspacesCommandSortsAndEscapes(t *testing.T) {
	api := &fakeWorkspacesAPI{feature: true, pages: []wire.WorkspacesReply{
		{Items: []wire.WorkspaceItem{
			{Workspace: nil, Conversations: 1, LastSubmittedAt: str("2026-12-01T10:00:00Z")},
			{Workspace: str("/a"), Conversations: 2, LastSubmittedAt: str("2026-12-01T10:00:00.5Z"), Running: true},
			{Workspace: str("/none"), Conversations: 1},
		}, NextCursor: str("c")},
		{Items: []wire.WorkspaceItem{
			{Workspace: str("/z"), Conversations: 1, LastSubmittedAt: str("2026-12-01T10:00:00.7Z")},
			{Workspace: str("/b"), Conversations: 1, LastSubmittedAt: str("2026-12-01T10:00:00Z")},
			{Workspace: str("a\nb"), Conversations: 1},
			{Workspace: str(`a\nb`), Conversations: 1},
			{Workspace: str("e\x1b\"\\"), Conversations: 1},
		}},
	}}
	var out, errOut bytes.Buffer
	if code := runWorkspaces(context.Background(), api, false, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	want := strings.Join([]string{
		`2026-12-01T10:00:00.7Z  1 conversation  "/z"`,
		`2026-12-01T10:00:00.5Z  2 conversations, running  "/a"`,
		`2026-12-01T10:00:00Z  1 conversation  "/b"`,
		`2026-12-01T10:00:00Z  1 conversation  (no workspace)`,
		`-  1 conversation  "/none"`,
		`-  1 conversation  "a\u000Ab"`,
		`-  1 conversation  "a\\nb"`,
		`-  1 conversation  "e\u001B\"\\"`,
	}, "\n") + "\n"
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestWorkspacesCommandWithoutFeatureExits2(t *testing.T) {
	api := &fakeWorkspacesAPI{}
	var out, errOut bytes.Buffer
	if code := runWorkspaces(context.Background(), api, false, &out, &errOut); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
	if api.calls != 0 {
		t.Errorf("sent %d requests, want none", api.calls)
	}
	if !strings.Contains(errOut.String(), "does not support") {
		t.Errorf("stderr %q", errOut.String())
	}
}

func TestWorkspacesRoutes(t *testing.T) {
	sub, _, ok := routeArgs([]string{"workspaces"})
	if !ok || sub != "workspaces" {
		t.Errorf("routeArgs = %q %v", sub, ok)
	}
}

// runWorkspacesEntry runs the command's own entry against the engine socket,
// from a directory with no conversation, and returns its exit code and what it
// wrote to stdout and stderr.
func runWorkspacesEntry(t *testing.T, socket string, args ...string) (int, string, string) {
	t.Helper()
	// The command finds the engine by the runtime directory.
	runtimeDir, err := os.MkdirTemp("", "ws") // a socket path has a length limit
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
	t.Chdir(t.TempDir())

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
	code := cmdWorkspaces(flag.NewFlagSet("workspaces", flag.ContinueOnError), args)
	os.Stdout, os.Stderr = savedOut, savedErr
	_ = wOut.Close()
	_ = wErr.Close()
	return code, <-outCh, <-errCh
}

// workspaceTurn writes a turn of a new conversation of the workspace, with the
// submission time at.
func workspaceTurn(t *testing.T, h *enginetest.Harness, workspace *string, at string, open bool) {
	t.Helper()
	var conv, turn string
	err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		if conv, err = tx.CreateConversation(workspace); err != nil {
			return err
		}
		run, _, err := tx.CreateRun([]byte(`{}`))
		if err != nil {
			return err
		}
		if turn, err = tx.CreateTurnWithConversation(run, "solo", nil, conv); err != nil {
			return err
		}
		if !open {
			return tx.EndTurn(turn, engine.StateIncomplete, "cancelled")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.DB.Conn().Exec(`UPDATE turns SET submitted_at = ? WHERE id = ?`, at, turn); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspacesEntryAgainstEngine(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	workspaceTurn(t, h, str("/a"), "2026-03-01T10:00:00.1Z", false)
	workspaceTurn(t, h, str("/z"), "2026-03-01T10:00:00.25Z", true)
	workspaceTurn(t, h, str("/b"), "2026-03-01T09:00:00Z", false)
	workspaceTurn(t, h, str("/b"), "2026-03-01T08:00:00Z", false)
	workspaceTurn(t, h, nil, "2026-03-01T09:00:00Z", false)
	workspaceTurn(t, h, str("a\nb"), "2026-02-01T00:00:00Z", false)
	workspaceTurn(t, h, str(`a\nb`), "2026-02-01T00:00:00Z", false)
	workspaceTurn(t, h, str("e\x1b\"\\"), "2026-01-01T00:00:00Z", false)
	// A conversation with no turn has no time.
	err := h.Store.Tx(func(tx *journal.Tx) error {
		_, err := tx.CreateConversation(str("/none"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runWorkspacesEntry(t, sock)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	want := strings.Join([]string{
		`2026-03-01T10:00:00.25Z  1 conversation, running  "/z"`,
		`2026-03-01T10:00:00.1Z  1 conversation  "/a"`,
		`2026-03-01T09:00:00Z  2 conversations  "/b"`,
		`2026-03-01T09:00:00Z  1 conversation  (no workspace)`,
		`2026-02-01T00:00:00Z  1 conversation  "a\u000Ab"`,
		`2026-02-01T00:00:00Z  1 conversation  "a\\nb"`,
		`2026-01-01T00:00:00Z  1 conversation  "e\u001B\"\\"`,
		`-  1 conversation  "/none"`,
	}, "\n") + "\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
	if n := log.Count(0, wire.RequestWorkspaces); n == 0 {
		t.Errorf("no workspaces request was sent")
	}
}

func TestWorkspacesEntryAgainstEngineWithoutFeatureExits2(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, false)
	workspaceTurn(t, h, str("/a"), "2026-03-01T10:00:00Z", false)

	code, out, errOut := runWorkspacesEntry(t, sock)
	if code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
	if out != "" {
		t.Errorf("stdout %q", out)
	}
	if !strings.Contains(errOut, "does not support") {
		t.Errorf("stderr %q", errOut)
	}
	if n := log.Count(0, wire.RequestWorkspaces); n != 0 {
		t.Errorf("sent %d workspaces requests, want none", n)
	}
}
