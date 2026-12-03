package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/wire"
	"github.com/google/uuid"
)

// Exit statuses of `syndic run` (docs/features/run.md, Exit status).
const (
	runExitAnswered    = 0
	runExitFailed      = 1
	runExitUsage       = 2
	runExitUnapproved  = 3
	runExitInterrupted = 130
)

const (
	// runConnectTimeout bounds the connection to the engine and the hello.
	runConnectTimeout = 5 * time.Second
	// runFetchTimeout bounds reading the ended turn and its text.
	runFetchTimeout = 30 * time.Second
	// runCancelWait bounds how long an interrupted run waits for its turn to
	// reach a terminal state after asking the engine to cancel it.
	runCancelWait = 5 * time.Second
)

// runOptions is what `syndic run` was asked to do.
type runOptions struct {
	socket        string
	preset        string
	quick         string
	workspace     string
	conversation  string
	unapproved    bool
	args          []string // the positional arguments
	stdinTerminal bool     // standard input is a terminal
}

func cmdRun(fs *flag.FlagSet, args []string) int {
	var opts runOptions
	fs.StringVar(&opts.preset, "preset", "", "the preset to run: solo, review or deliberate (default: the engine's default preset)")
	fs.StringVar(&opts.quick, "quick", "", "a quick profile, by name")
	fs.StringVar(&opts.workspace, "workspace", "", "the turn's workspace directory (default: none)")
	fs.StringVar(&opts.conversation, "conversation", "", "continue a conversation, by id or unambiguous prefix")
	fs.BoolVar(&opts.unapproved, "unapproved", false, "print the candidate when the turn ended without approval")
	if err := fs.Parse(args); err != nil {
		return runExitUsage
	}
	opts.args = fs.Args()
	if fi, err := os.Stdin.Stat(); err == nil {
		opts.stdinTerminal = fi.Mode()&os.ModeCharDevice != 0
	}

	u, err := user.Current()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to get home directory: %v\n", err)
		return runExitFailed
	}
	paths, err := lockfile.Resolve(os.Getenv, u.HomeDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to resolve socket path: %v\n", err)
		return runExitFailed
	}
	opts.socket = paths.Socket

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runTurn(ctx, opts, os.Stdin, os.Stdout, os.Stderr)
}

// runPrompt is the prompt the command line and standard input make.
func runPrompt(opts runOptions, stdin io.Reader) (string, error) {
	var prompt string
	switch {
	case len(opts.args) == 1 && opts.args[0] == "-",
		len(opts.args) == 0 && !opts.stdinTerminal:
		b, err := io.ReadAll(stdin)
		if err != nil {
			return "", fmt.Errorf("failed to read the prompt from standard input: %w", err)
		}
		prompt = string(b)
	default:
		prompt = strings.Join(opts.args, " ")
	}
	if strings.TrimSpace(prompt) == "" {
		return "", errors.New("the prompt is empty")
	}
	return prompt, nil
}

// runWorkspace is the absolute workspace directory, or "" for none.
func runWorkspace(dir string) (string, error) {
	if dir == "" {
		return "", nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("workspace %s: %w", dir, err)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("workspace %s: %w", dir, err)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("workspace %s is not a directory", dir)
	}
	return abs, nil
}

// runTurn submits one turn to the engine at opts.socket, follows it to its
// end, writes the answer to stdout and everything else to stderr, and returns
// the exit status. ctx is cancelled by an interrupt.
func runTurn(ctx context.Context, opts runOptions, stdin io.Reader, stdout, stderr io.Writer) int {
	prompt, err := runPrompt(opts, stdin)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return runExitUsage
	}
	workspace, err := runWorkspace(opts.workspace)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return runExitUsage
	}

	req := wire.SubmitRequest{
		SubmissionID: uuid.NewString(),
		Input:        prompt,
		Workspace:    workspace,
	}
	if opts.preset != "" {
		req.Preset = &opts.preset
	}
	if opts.quick != "" {
		req.QuickProfile = &opts.quick
	}

	dialCtx, cancelDial := context.WithTimeout(ctx, runConnectTimeout)
	cl, err := client.Dial(dialCtx, opts.socket, "syndic-run", "0")
	cancelDial()
	if err != nil {
		if ctx.Err() != nil {
			return runExitInterrupted
		}
		_, _ = fmt.Fprintf(stderr, "error: failed to connect to the engine at %s: %v\n", opts.socket, err)
		return runExitFailed
	}
	defer func() { _ = cl.Close() }()

	// Subscribe before submitting so no event of the turn is missed. Asking
	// for events after the newest possible seq skips the replay: only events
	// committed from now on arrive.
	liveFromSeq, err := cl.Subscribe(ctx, math.MaxInt64)
	if err != nil {
		if ctx.Err() != nil {
			return runExitInterrupted
		}
		_, _ = fmt.Fprintf(stderr, "error: failed to subscribe to events: %v\n", err)
		return runExitFailed
	}

	var reply wire.SubmitReply
	if opts.conversation != "" {
		reply, err = cl.SubmitToConversation(ctx, opts.conversation, req)
	} else {
		reply, err = cl.Submit(ctx, req)
	}
	if err != nil {
		if ctx.Err() != nil {
			return runExitInterrupted
		}
		var we *wire.Error
		if errors.As(err, &we) {
			line := "refused: " + we.Code
			if we.Detail != nil && *we.Detail != "" {
				line += ": " + *we.Detail
			}
			_, _ = fmt.Fprintln(stderr, line)
		} else {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		}
		return runExitFailed
	}
	turnID := reply.TurnID
	_, _ = fmt.Fprintf(stderr, "turn %s  conversation %s  preset %s\n", turnID, reply.ConversationID, reply.Preset)

	state, reason, err := awaitTerminal(ctx, cl, turnID, liveFromSeq)
	if err != nil {
		if ctx.Err() != nil {
			return interrupted(cl, turnID, stderr)
		}
		_, _ = fmt.Fprintf(stderr, "error: lost the connection to the engine; turn %s continues in the engine: %v\n", turnID, err)
		return runExitFailed
	}

	// The turn is over; what follows must not be cut short by an interrupt
	// that arrives late, so the fetches run on their own context.
	fetchCtx, cancelFetch := context.WithTimeout(context.WithoutCancel(ctx), runFetchTimeout)
	defer cancelFetch()
	turn, err := cl.Turn(fetchCtx, turnID)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: failed to read turn %s: %v\n", turnID, err)
		return runExitFailed
	}
	if reason == "" && turn.TerminalReason != nil {
		reason = *turn.TerminalReason
	}
	end := state
	if reason != "" {
		end += "  " + reason
	}
	_, _ = fmt.Fprintln(stderr, end)

	switch state {
	case "approved", "solo_complete":
		ref := answerRef(state, turn)
		if ref == "" {
			_, _ = fmt.Fprintf(stderr, "error: turn %s has no answer to print\n", turnID)
			return runExitFailed
		}
		if state == "solo_complete" {
			_, _ = fmt.Fprintln(stderr, "unreviewed (solo)")
		}
		if err := printContent(fetchCtx, cl, ref, stdout); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: failed to fetch the answer of turn %s: %v\n", turnID, err)
			return runExitFailed
		}
		return runExitAnswered
	}

	for _, b := range turn.OpenBlocks {
		if b.State == "open" {
			_, _ = fmt.Fprintf(stderr, "block %s %s\n", b.ID, b.Severity)
		}
	}
	if opts.unapproved && (state == "incomplete" || state == "cancelled") {
		if ref := answerRef(state, turn); ref != "" {
			if err := printContent(fetchCtx, cl, ref, stdout); err != nil {
				_, _ = fmt.Fprintf(stderr, "error: failed to fetch the candidate of turn %s: %v\n", turnID, err)
				return runExitFailed
			}
		}
	}
	return runExitUnapproved
}

// isTerminalState reports whether a turn in the state has ended.
func isTerminalState(state string) bool {
	switch state {
	case "approved", "solo_complete", "incomplete", "cancelled", "overridden":
		return true
	}
	return false
}

// awaitTerminal reads events until the turn's terminal turn_state and returns
// its state and reason. Events committed before liveFromSeq are not acted on.
func awaitTerminal(ctx context.Context, cl *client.Client, turnID string, liveFromSeq int64) (state, reason string, err error) {
	for {
		f, err := cl.NextEvent(ctx)
		if err != nil {
			return "", "", err
		}
		if f.Kind != wire.EventKindTurnState || f.Seq < liveFromSeq {
			continue
		}
		var ev wire.EvTurnState
		if err := json.Unmarshal(f.Body, &ev); err != nil {
			continue
		}
		if ev.TurnID != turnID || !isTerminalState(ev.State) {
			continue
		}
		if ev.Reason != nil {
			reason = *ev.Reason
		}
		return ev.State, reason, nil
	}
}

// interrupted asks the engine to cancel the turn, waits briefly for it to end,
// and returns the interrupted status.
func interrupted(cl *client.Client, turnID string, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), runCancelWait)
	defer cancel()
	if err := cl.Cancel(ctx, turnID); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: failed to cancel turn %s: %v\n", turnID, err)
		return runExitInterrupted
	}
	if state, _, err := awaitTerminal(ctx, cl, turnID, 0); err == nil {
		_, _ = fmt.Fprintln(stderr, state)
	} else {
		_, _ = fmt.Fprintf(stderr, "turn %s was asked to cancel\n", turnID)
	}
	return runExitInterrupted
}

// answerRef is the content ref of the text a turn in the state shows: the
// candidate where it has one, else, for a solo turn, the latest completed
// author attempt. This restates the rule of internal/tui/answer.go.
func answerRef(state string, turn wire.TurnReply) string {
	switch state {
	case "approved", "incomplete", "overridden", "cancelled":
		if turn.CandidateID != nil && *turn.CandidateID != "" {
			return "candidate:" + *turn.CandidateID
		}
	case "solo_complete":
		best := -1
		for i, a := range turn.Attempts {
			if a.Phase != "author" || a.Status != "complete" {
				continue
			}
			if best < 0 || a.Epoch > turn.Attempts[best].Epoch || (a.Epoch == turn.Attempts[best].Epoch && a.ID > turn.Attempts[best].ID) {
				best = i
			}
		}
		if best >= 0 {
			return "text:" + turn.Attempts[best].ID
		}
	}
	return ""
}

// printContent writes the content behind ref to w, with a final newline.
func printContent(ctx context.Context, cl *client.Client, ref string, w io.Writer) error {
	data, err := cl.Content(ctx, ref)
	if err != nil {
		return err
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	_, err = w.Write(data)
	return err
}
