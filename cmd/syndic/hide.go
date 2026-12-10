package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"time"
	"unicode/utf8"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/wire"
)

// hideAPI is the part of the engine client that hiding and showing use.
type hideAPI interface {
	selectorAPI
	Conversation(ctx context.Context, idPrefix string) (wire.ConversationReply, error)
	SetConversationHidden(ctx context.Context, id string, hidden bool) (wire.ConversationHiddenReply, error)
	SetWorkspaceHidden(ctx context.Context, workspace *string, hidden bool) (wire.WorkspaceHiddenReply, error)
}

// errHidingUnsupported is returned when the engine's hello lacks the
// conversation_hidden feature.
var errHidingUnsupported = errors.New("the engine does not support hiding conversations")

// hideTarget is the one target of a hide or unhide: exactly one of an operand,
// a workspace directory as given, or no workspace.
type hideTarget struct {
	operand     string
	workspace   string
	hasWS       bool
	noWorkspace bool
}

// stringSetFlag is a string flag that records whether it was given, so that an
// empty value is told apart from an absent flag.
type stringSetFlag struct {
	set   bool
	value string
}

func (s *stringSetFlag) String() string {
	if s == nil {
		return ""
	}
	return s.value
}

func (s *stringSetFlag) Set(v string) error {
	s.set, s.value = true, v
	return nil
}

// parseHideTarget parses the arguments of hide or unhide. A returned error is
// a usage error: the command exits 2 before it connects to anything.
func parseHideTarget(fs *flag.FlagSet, args []string) (hideTarget, error) {
	var ws stringSetFlag
	var none bool
	fs.Var(&ws, "workspace", "every conversation whose recorded workspace is exactly this text")
	fs.BoolVar(&none, "no-workspace", false, "every conversation that has no workspace")
	if err := fs.Parse(args); err != nil {
		return hideTarget{}, err
	}
	targets := fs.NArg()
	if ws.set {
		targets++
	}
	if none {
		targets++
	}
	if targets != 1 {
		return hideTarget{}, fmt.Errorf("give exactly one target: an id or name, --workspace <dir> or --no-workspace")
	}
	switch {
	case ws.set:
		if ws.value == "" {
			return hideTarget{}, fmt.Errorf("--workspace needs a value that is not empty")
		}
		if !utf8.ValidString(ws.value) {
			return hideTarget{}, fmt.Errorf("--workspace is not valid UTF-8 and cannot be sent as given")
		}
		return hideTarget{workspace: ws.value, hasWS: true}, nil
	case none:
		return hideTarget{noWorkspace: true}, nil
	}
	if fs.Arg(0) == "" {
		return hideTarget{}, fmt.Errorf("the target must not be empty")
	}
	return hideTarget{operand: fs.Arg(0)}, nil
}

func cmdHide(fs *flag.FlagSet, args []string) int   { return cmdHideOrUnhide(fs, args, true) }
func cmdUnhide(fs *flag.FlagSet, args []string) int { return cmdHideOrUnhide(fs, args, false) }

func cmdHideOrUnhide(fs *flag.FlagSet, args []string, hidden bool) int {
	target, err := parseHideTarget(fs, args)
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
		}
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
	cl, err := client.Dial(ctx, paths.Socket, "syndic-hide", "0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to connect to the engine: %v\n", err)
		return 1
	}
	defer func() { _ = cl.Close() }()
	return runHide(ctx, cl, target, hidden, os.Getwd, os.Stdout, os.Stderr)
}

// runHide hides or shows the target and returns the command's exit code.
func runHide(ctx context.Context, api hideAPI, target hideTarget, hidden bool, getwd func() (string, error), stdout, stderr io.Writer) int {
	if !api.HelloHasFeature(wire.FeatureConversationHidden) {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", errHidingUnsupported)
		return 2
	}
	verb := map[bool]string{true: "hidden", false: "shown"}[hidden]
	switch {
	case target.hasWS || target.noWorkspace:
		var ws *string
		if target.hasWS {
			ws = &target.workspace
		}
		reply, err := api.SetWorkspaceHidden(ctx, ws, hidden)
		if err != nil {
			return reportHideFailure(stderr, err, true)
		}
		_, _ = fmt.Fprintf(stdout, "%d conversations %s\n", reply.Changed, verb)
		return 0
	}

	var id string
	if hidden {
		wd, err := getwd()
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: cannot get the current directory: %v\n", err)
			return 1
		}
		if !utf8.ValidString(wd) {
			_, _ = fmt.Fprintf(stderr, "error: the current directory's path is not valid UTF-8, so a lookup from it could name another directory; nothing was sent\n")
			return 1
		}
		if id, err = lookUp(ctx, api, target.operand, wd); err != nil {
			return reportHideFailure(stderr, err, false)
		}
	} else {
		conv, err := api.Conversation(ctx, target.operand)
		if err != nil {
			return reportHideFailure(stderr, err, false)
		}
		id = conv.ID
	}
	if _, err := api.SetConversationHidden(ctx, id, hidden); err != nil {
		return reportHideFailure(stderr, err, true)
	}
	_, _ = fmt.Fprintf(stdout, "%s %s\n", id, verb)
	return 0
}

// reportHideFailure writes err and returns the exit code: 2 for not_found and
// ambiguous, 1 for anything else, an outcome that is not known included.
// isChange is true only for the request that changes something: a read that
// gets no reply is a plain failure, since nothing it sent can take effect.
func reportHideFailure(stderr io.Writer, err error, isChange bool) int {
	if isChange {
		switch client.OutcomeOf(err) {
		case client.OutcomeNoReply, client.OutcomePossiblySent:
			_, _ = fmt.Fprintf(stderr, "error: the outcome is not known: no reply came, and the change may still take effect (%v)\n", err)
			return 1
		}
	}
	_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
	var we *wire.Error
	if errors.As(err, &we) && (we.Code == wire.ErrorCodeNotFound || we.Code == wire.ErrorCodeAmbiguous) {
		return 2
	}
	return 1
}
