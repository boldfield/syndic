package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/tui"
	"github.com/boldfield/syndic/internal/wire"
)

// defaultReloadWait is how long syndic reload waits for the confirmation
// (v12 delta, section 6).
const defaultReloadWait = 120 * time.Second

// reloadPollInterval is the pause between two attempts to ask the engine
// whether it carries the reload_id; reloadDialTimeout bounds one attempt.
const (
	reloadPollInterval = 500 * time.Millisecond
	reloadDialTimeout  = 5 * time.Second
)

// reloadExitNotConfirmed is the exit status of a reload that was accepted and
// not confirmed within the wait.
const reloadExitNotConfirmed = 3

// reloadSession is one connection to an engine, as the reload command uses it.
type reloadSession interface {
	Reload(ctx context.Context, force bool) (wire.ReloadAcceptedReply, error)
	Hello() wire.HelloReply
	Close() error
}

// reloadClock is the time the command waits by; tests give it a fake.
type reloadClock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration)
}

type realReloadClock struct{}

func (realReloadClock) Now() time.Time { return time.Now() }

func (realReloadClock) Sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// reloadDialer connects to the engine, or fails when none answers.
type reloadDialer func(ctx context.Context) (reloadSession, error)

func cmdReload(fs *flag.FlagSet, args []string) int {
	force := fs.Bool("force", false, "end an open turn incomplete and a terminal delivery in flight instead of refusing busy")
	wait := fs.Duration("wait", defaultReloadWait, "how long to wait for the new engine to confirm the reload")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 2
		}
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(os.Stderr, "error: reload takes no arguments\n")
		return 2
	}
	if *wait <= 0 {
		fmt.Fprintf(os.Stderr, "error: -wait must be positive\n")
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
	dial := func(ctx context.Context) (reloadSession, error) {
		ctx, cancel := context.WithTimeout(ctx, reloadDialTimeout)
		defer cancel()
		cl, err := client.Dial(ctx, paths.Socket, "syndic-reload", "0")
		if err != nil {
			return nil, err
		}
		return cl, nil
	}
	return runReload(context.Background(), dial, realReloadClock{}, *force, *wait, os.Stdout, os.Stderr)
}

// runReload asks for the reload, then watches for the engine that carries its
// reload_id to answer hello with state started. It returns the exit status.
func runReload(ctx context.Context, dial reloadDialer, clock reloadClock, force bool, wait time.Duration, stdout, stderr io.Writer) int {
	cl, err := dial(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: failed to connect to the engine: %s\n", reloadSafe(err.Error()))
		return 1
	}
	accepted, err := cl.Reload(ctx, force)
	_ = cl.Close()
	if err != nil {
		return reportReloadRefusal(stderr, err)
	}
	// The deadline runs from the acceptance.
	deadline := clock.Now().Add(wait)
	_, _ = fmt.Fprintf(stdout, "reload accepted: reload_id %s\n", reloadSafe(accepted.ReloadID))

	last := reloadNoEngine
	for {
		remaining := deadline.Sub(clock.Now())
		if remaining <= 0 || ctx.Err() != nil {
			break
		}
		// An observation never outlasts the wait.
		obsCtx, cancel := context.WithTimeout(ctx, remaining)
		obs, hello, ok := observeReload(obsCtx, dial, accepted.ReloadID)
		cancel()
		if clock.Now().After(deadline) {
			// A reply that arrives after the wait is not a confirmation.
			break
		}
		switch {
		case !ok:
			last = reloadNoEngine
		case obs == client.ReloadConfirmed:
			_, _ = fmt.Fprintf(stdout, "reloaded: run_id %s\n", reloadSafe(hello.RunID))
			_, _ = fmt.Fprintf(stdout, "roster_hash %s\n", reloadSafe(hello.RosterHash))
			_, _ = fmt.Fprintf(stdout, "roster_file_sha256 %s\n", reloadSafe(hello.RosterFileSHA256))
			if hello.RosterFileSHA256 != accepted.RosterFileSHA256 {
				_, _ = fmt.Fprintf(stdout, "the roster file changed after the check: it was %s when checked\n", reloadSafe(accepted.RosterFileSHA256))
			}
			return 0
		case obs == client.ReloadRestarting:
			last = reloadProbing
		default:
			last = reloadOtherStart
		}
		remaining = deadline.Sub(clock.Now())
		if remaining <= 0 || ctx.Err() != nil {
			break
		}
		clock.Sleep(ctx, min(reloadPollInterval, remaining))
	}
	_, _ = fmt.Fprintf(stderr, "restart not confirmed within %s\n", wait)
	_, _ = fmt.Fprintf(stderr, "last observed: %s\n", last)
	return reloadExitNotConfirmed
}

// What the last attempt to reach the engine saw, in words that claim nothing
// about why.
const (
	reloadNoEngine   = "no engine answering"
	reloadProbing    = "an engine carrying the reload_id is probing"
	reloadOtherStart = "an engine answering without the reload_id (another start, or the run that has not ended)"
)

// observeReload connects and classifies the engine's hello. ok is false when
// no engine answered.
func observeReload(ctx context.Context, dial reloadDialer, reloadID string) (client.ReloadObservation, wire.HelloReply, bool) {
	cl, err := dial(ctx)
	if err != nil {
		return client.ReloadOtherStart, wire.HelloReply{}, false
	}
	defer func() { _ = cl.Close() }()
	h := cl.Hello()
	return client.ClassifyReloadHello(h, reloadID), h, true
}

// reportReloadRefusal prints a refused reload, or the error, and returns 1.
func reportReloadRefusal(stderr io.Writer, err error) int {
	var we *wire.Error
	if !errors.As(err, &we) {
		switch client.OutcomeOf(err) {
		case client.OutcomeNoReply, client.OutcomePossiblySent:
			_, _ = fmt.Fprintf(stderr, "error: the outcome is not known: no reply came, and the reload may still take place (%s)\n", reloadSafe(err.Error()))
		default:
			_, _ = fmt.Fprintf(stderr, "error: %s\n", reloadSafe(err.Error()))
		}
		return 1
	}
	if we.Code == wire.ErrorCodeRosterInvalid && len(we.Refusals) > 0 {
		_, _ = fmt.Fprintf(stderr, "reload refused: the roster is invalid\n")
		for _, l := range we.Refusals {
			_, _ = fmt.Fprintf(stderr, "%s\n", reloadSafe(l))
		}
		return 1
	}
	msg := we.Code
	if d := detailOf(we); d != "" {
		msg += ": " + d
	}
	_, _ = fmt.Fprintf(stderr, "reload refused: %s\n", reloadSafe(msg))
	return 1
}

// reloadSafe is text from the engine made safe for a terminal, on one line.
func reloadSafe(s string) string {
	return strings.ReplaceAll(tui.ToSafeText([]byte(s)), "\n", `\x0a`)
}
