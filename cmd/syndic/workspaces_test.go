package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

type fakeWorkspacesAPI struct {
	feature bool
	pages   []wire.WorkspacesReply
	calls   int
}

func (f *fakeWorkspacesAPI) HelloHasFeature(name string) bool {
	return f.feature && name == wire.FeatureWorkspaces
}

func (f *fakeWorkspacesAPI) Workspaces(_ context.Context, _ string, _ int) (wire.WorkspacesReply, error) {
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
	if code := runWorkspaces(context.Background(), api, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	want := strings.Join([]string{
		`2026-12-01T10:00:00.7Z  1 conversations  "/z"`,
		`2026-12-01T10:00:00.5Z  2 conversations, running  "/a"`,
		`2026-12-01T10:00:00Z  1 conversations  "/b"`,
		`2026-12-01T10:00:00Z  1 conversations  (no workspace)`,
		`-  1 conversations  "/none"`,
		`-  1 conversations  "a\u000Ab"`,
		`-  1 conversations  "a\\nb"`,
		`-  1 conversations  "e\u001B\"\\"`,
	}, "\n") + "\n"
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestWorkspacesCommandWithoutFeatureExits2(t *testing.T) {
	api := &fakeWorkspacesAPI{}
	var out, errOut bytes.Buffer
	if code := runWorkspaces(context.Background(), api, &out, &errOut); code != 2 {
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
