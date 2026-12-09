package wire

import (
	"strings"
	"testing"
)

func TestSortWorkspaces(t *testing.T) {
	s := func(v string) *string { return &v }
	items := []WorkspaceItem{
		{Workspace: nil, Conversations: 1},
		{Workspace: s("/a"), LastSubmittedAt: s("2026-12-01T10:00:00.100Z")},
		{Workspace: s("/z"), LastSubmittedAt: s("2026-12-01T10:00:00.900Z")},
		{Workspace: s("/m")},
		{Workspace: s("/same-b"), LastSubmittedAt: s("2026-12-01T09:00:00Z")},
		{Workspace: nil, Conversations: 2, LastSubmittedAt: s("2026-12-01T09:00:00Z")},
		{Workspace: s("/same-a"), LastSubmittedAt: s("2026-12-01T09:00:00+00:00")},
	}
	SortWorkspaces(items)
	var got []string
	for _, it := range items {
		if it.Workspace == nil {
			got = append(got, "<nil>")
		} else {
			got = append(got, *it.Workspace)
		}
	}
	if want := "/z /a /same-a /same-b <nil> /m <nil>"; strings.Join(got, " ") != want {
		t.Fatalf("order %q, want %q", strings.Join(got, " "), want)
	}
}
