package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/wire"
)

// workspacesAPI is the part of the engine client that listing workspaces uses.
type workspacesAPI interface {
	Workspaces(ctx context.Context, cursor string, limit int) (wire.WorkspacesReply, error)
	HelloHasFeature(name string) bool
}

// errWorkspacesUnsupported is returned when the engine's hello lacks the
// workspaces feature.
var errWorkspacesUnsupported = errors.New("the engine does not support workspaces")

func cmdWorkspaces(fs *flag.FlagSet, args []string) int {
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "error: unexpected argument: %s\n", fs.Arg(0))
		return 2
	}

	u, err := user.Current()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to get home directory: %v\n", err)
		return 1
	}
	paths, err := lockfile.Resolve(os.Getenv, u.HomeDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to resolve socket path: %v\n", err)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cl, err := client.Dial(ctx, paths.Socket, "syndic-workspaces", "0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to connect to the engine: %v\n", err)
		return 1
	}
	defer func() { _ = cl.Close() }()

	return runWorkspaces(ctx, cl, os.Stdout, os.Stderr)
}

// runWorkspaces lists the workspaces and returns the command's exit code.
func runWorkspaces(ctx context.Context, api workspacesAPI, stdout, stderr io.Writer) int {
	if err := listWorkspaces(ctx, api, stdout); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		if errors.Is(err, errWorkspacesUnsupported) {
			return 2
		}
		return 1
	}
	return 0
}

// listWorkspaces reads every page, sorts, and prints one line per workspace.
func listWorkspaces(ctx context.Context, api workspacesAPI, w io.Writer) error {
	if !api.HelloHasFeature(wire.FeatureWorkspaces) {
		return errWorkspacesUnsupported
	}
	var items []wire.WorkspaceItem
	cursor := ""
	for {
		reply, err := api.Workspaces(ctx, cursor, wire.MaxConversationListSize)
		if err != nil {
			return err
		}
		items = append(items, reply.Items...)
		if reply.NextCursor == nil {
			break
		}
		cursor = *reply.NextCursor
	}
	sortWorkspaces(items)
	for _, item := range items {
		running := ""
		if item.Running {
			running = ", running"
		}
		when := "-"
		if item.LastSubmittedAt != nil {
			when = *item.LastSubmittedAt
		}
		name := noWorkspace
		if item.Workspace != nil {
			name = quotedWorkspace(*item.Workspace)
		}
		noun := "conversations"
		if item.Conversations == 1 {
			noun = "conversation"
		}
		_, _ = fmt.Fprintf(w, "%s  %d %s%s  %s\n", when, item.Conversations, noun, running, name)
	}
	return nil
}

// workspaceInstant parses an item's time; ok is false when it has none.
func workspaceInstant(item wire.WorkspaceItem) (time.Time, bool) {
	if item.LastSubmittedAt == nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, *item.LastSubmittedAt)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// sortWorkspaces orders by last submission as an instant, latest first;
// entries with no time last; among equals by workspace as bytes, the null
// entry last.
func sortWorkspaces(items []wire.WorkspaceItem) {
	sort.SliceStable(items, func(i, j int) bool {
		ti, oki := workspaceInstant(items[i])
		tj, okj := workspaceInstant(items[j])
		if oki != okj {
			return oki
		}
		if oki && !ti.Equal(tj) {
			return ti.After(tj)
		}
		wi, wj := items[i].Workspace, items[j].Workspace
		if (wi == nil) != (wj == nil) {
			return wj == nil
		}
		if wi == nil {
			return false
		}
		return *wi < *wj
	})
}

// quotedWorkspace writes a workspace in double quotes for display: `"` as
// `\"`, `\` as `\\`, a control character as `\uXXXX` and a byte that is not
// valid UTF-8 as `\xXX`, so each workspace is one terminal-safe line and two
// different workspaces never print alike.
func quotedWorkspace(workspace string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(workspace); {
		r, size := utf8.DecodeRuneInString(workspace[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02X`, workspace[i])
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case wire.IsNameControl(r):
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteString(workspace[i : i+size])
		}
		i += size
	}
	b.WriteByte('"')
	return b.String()
}
