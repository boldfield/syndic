package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/wire"
)

// noWorkspace stands for the null workspace of a conversation journaled
// before workspaces existed.
const noWorkspace = "(no workspace)"

func cmdConversations(fs *flag.FlagSet, args []string) int {
	all := fs.Bool("all", false, "list every conversation with its workspace, not only those of the current directory")
	hidden := fs.Bool("hidden", false, "also list hidden conversations, marking each one")
	if err := fs.Parse(args); err != nil {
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

	var workspace *string
	if !*all {
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: failed to get working directory: %v\n", err)
			return 1
		}
		workspace = &wd
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cl, err := client.Dial(ctx, paths.Socket, "syndic-conversations", "0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to connect to the engine: %v\n", err)
		return 1
	}
	defer func() { _ = cl.Close() }()

	return runConversations(ctx, cl, workspace, *hidden, os.Stdout, os.Stderr)
}

// conversationListAPI is the part of the engine client that listing
// conversations uses; the hidden read and the feature are for --hidden.
type conversationListAPI interface {
	conversationAPI
	ConversationHidden(ctx context.Context, id string) (wire.ConversationHiddenReply, error)
	HelloHasFeature(name string) bool
}

// runConversations lists the conversations and returns the command's exit
// code: 2 for --hidden against an engine without hiding, 1 for a failure.
func runConversations(ctx context.Context, api conversationListAPI, workspace *string, includeHidden bool, stdout, stderr io.Writer) int {
	if includeHidden && !api.HelloHasFeature(wire.FeatureConversationHidden) {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", errHidingUnsupported)
		return 2
	}
	if err := listConversations(ctx, api, workspace, includeHidden, stdout); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

// listConversations prints one line per conversation, latest activity first,
// following every page: id, last activity, turn count, workspace, name in quotes
// when it has one, preview. A conversation with the sandbox opt-out is marked
// no-sandbox beside its other marks. With includeHidden the listing is the inclusive
// one and a hidden conversation is marked; a row the engine sent without
// `hidden` is read with conversation_hidden, and if that read fails the
// listing fails and the row is not printed as not hidden.
func listConversations(ctx context.Context, api conversationListAPI, workspace *string, includeHidden bool, w io.Writer) error {
	var readErr error
	err := eachConversation(ctx, api, workspace, includeHidden, func(c wire.ConversationSummary) bool {
		hidden := ""
		if includeHidden {
			isHidden := false
			if c.Hidden != nil {
				isHidden = *c.Hidden
			} else {
				reply, err := api.ConversationHidden(ctx, c.ID)
				if err != nil {
					readErr = fmt.Errorf("list conversations: read whether %s is hidden: %w", c.ID, err)
					return false
				}
				isHidden = reply.Hidden
			}
			if isHidden {
				hidden = " hidden"
			}
		}
		ws := noWorkspace
		if c.Workspace != nil {
			ws = *c.Workspace
		}
		running := ""
		if c.Running {
			running = " running"
		}
		optOut := ""
		if c.SandboxOptOut {
			optOut = " no-sandbox"
		}
		text := c.Preview
		if c.Name.Text != nil {
			text = quotedName(*c.Name.Text) + " " + text
		}
		last := "-"
		if c.LastSubmittedAt != nil {
			last = *c.LastSubmittedAt
		}
		_, _ = fmt.Fprintf(w, "%s  %s  %d turns%s%s%s  %s  %s\n", c.ID, last, c.TurnCount, running, hidden, optOut, ws, text)
		return true
	})
	if readErr != nil {
		return readErr
	}
	return err
}

// quotedName writes a name in double quotes, a `"` as `\"` and a `\` as `\\`.
func quotedName(name string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name) + `"`
}
