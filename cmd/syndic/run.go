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
	"time"

	"github.com/google/uuid"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/wire"
)

// Exit statuses of syndic run (docs/features/run.md, Exit status).
const (
	runExitAnswer      = 0
	runExitFailed      = 1
	runExitUsage       = 2
	runExitNoAnswer    = 3
	runExitInterrupted = 130
)

const (
	// runDialTimeout bounds connecting to the engine.
	runDialTimeout = 5 * time.Second
	// runCancelWait bounds the wait for a cancelled turn's terminal state.
	runCancelWait = 5 * time.Second
	// runFetchTimeout bounds reading the turn and its answer once it has ended.
	runFetchTimeout = 30 * time.Second
)

// runOptions is the command line of syndic run.
type runOptions struct {
	preset       string
	quick        string
	workspace    string
	conversation string
	unapproved   bool
	// rounds is --rounds; unset when the flag was not given.
	rounds roundsFlag
	quiet  bool
	// patch is the file --patch writes the change set to, or "".
	patch string
	// json prints one JSON object in place of the answer text.
	json bool
	// args are the positional arguments: the prompt, or "-".
	args []string
	// stdinTerminal is whether standard input is a terminal; a prompt is
	// read from it only when it is not, or when the argument is "-".
	stdinTerminal bool
}

func cmdRun(fs *flag.FlagSet, args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		// After the first interrupt a second one ends the process at once.
		<-ctx.Done()
		stop()
	}()
	socket := func() (string, bool) {
		u, err := user.Current()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: failed to get home directory: %v\n", err)
			return "", false
		}
		paths, err := lockfile.Resolve(os.Getenv, u.HomeDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: failed to resolve socket path: %v\n", err)
			return "", false
		}
		return paths.Socket, true
	}
	return runArgs(ctx, fs, args, socket, os.Stdin, isTerminal(os.Stdin), os.Stdout, os.Stderr)
}

// runArgs parses the command line args with fs and runs the turn on the
// engine at the socket resolveSocket gives. It returns the exit status.
func runArgs(ctx context.Context, fs *flag.FlagSet, args []string, resolveSocket func() (string, bool), stdin io.Reader, stdinTerminal bool, stdout, stderr io.Writer) int {
	var o runOptions
	fs.StringVar(&o.preset, "preset", "", "the preset to run; without it, the engine's default preset")
	fs.StringVar(&o.quick, "quick", "", "a quick profile, by name")
	fs.StringVar(&o.workspace, "workspace", "", "the turn's workspace; without it the turn has none")
	fs.StringVar(&o.conversation, "conversation", "", "continue a conversation, by id, unambiguous prefix or name")
	fs.Var(&o.rounds, "rounds", "revisions allowed for this turn, 0 to 5; without it, the roster's limit")
	fs.BoolVar(&o.unapproved, "unapproved", false, "print the candidate when the turn ended without approval")
	fs.BoolVar(&o.quiet, "quiet", false, "print no progress; errors and the reason a turn gave no answer are still printed")
	fs.StringVar(&o.patch, "patch", "", "write the turn's change set to this file as a unified diff, without applying it")
	fs.BoolVar(&o.json, "json", false, "print one JSON object on standard output in place of the answer text")
	if err := fs.Parse(args); err != nil {
		return runExitUsage
	}
	o.args = fs.Args()
	o.stdinTerminal = stdinTerminal
	socket, ok := resolveSocket()
	if !ok {
		return runExitFailed
	}
	code := runCommand(ctx, socket, o, stdin, stdout, stderr)
	if code == runExitUsage {
		fs.Usage()
	}
	return code
}

// isTerminal reports whether f is a character device, as a terminal is.
func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// runCommand runs one turn on the engine at socket and reports it: the answer
// on stdout, everything else on stderr. The end of ctx is an interrupt. It
// returns the exit status.
func runCommand(ctx context.Context, socket string, o runOptions, stdin io.Reader, stdout, stderr io.Writer) int {
	prompt, err := runPrompt(o, stdin)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return runExitUsage
	}
	if strings.TrimSpace(prompt) == "" {
		_, _ = fmt.Fprintln(stderr, "error: empty prompt")
		return runExitUsage
	}
	workspace, err := runWorkspace(o.workspace)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return runExitUsage
	}

	dialCtx, cancelDial := context.WithTimeout(ctx, runDialTimeout)
	cl, err := client.Dial(dialCtx, socket, "syndic-run", "0")
	cancelDial()
	if err != nil {
		if ctx.Err() != nil {
			return runExitInterrupted
		}
		_, _ = fmt.Fprintf(stderr, "error: cannot connect to the engine at %s: %v\n", socket, err)
		return runExitFailed
	}
	defer func() { _ = cl.Close() }()

	// Subscribe before submitting so that no event of the turn is missed. A
	// since_seq past every event skips the replay: only events journaled
	// after the subscription arrive.
	if _, err := cl.Subscribe(ctx, math.MaxInt64); err != nil {
		if ctx.Err() != nil {
			return runExitInterrupted
		}
		_, _ = fmt.Fprintf(stderr, "error: subscribe: %v\n", err)
		return runExitFailed
	}

	req := wire.SubmitRequest{SubmissionID: uuid.NewString(), Input: prompt, Workspace: workspace}
	if o.preset != "" {
		req.Preset = &o.preset
	}
	if o.quick != "" {
		req.QuickProfile = &o.quick
	}
	if o.rounds.set {
		n := o.rounds.value
		req.MaxRounds = &n
	}
	var reply wire.SubmitReply
	if o.conversation != "" {
		selector := o.conversation
		if dir := runLookupDirectory(o.workspace, workspace); dir != "" && cl.HelloHasFeature(wire.FeatureConversationSelect) {
			id, lerr := lookUp(ctx, cl, selector, dir)
			if lerr != nil {
				if ctx.Err() != nil {
					return runExitInterrupted
				}
				// not_found and ambiguous are reported as the read's are.
				var refusal *lookupRefusal
				if errors.As(lerr, &refusal) {
					_, _ = fmt.Fprintf(stderr, "refused: %s%s\n", refusal.wire.Code, detailOf(refusal.wire))
				} else {
					_, _ = fmt.Fprintf(stderr, "error: %v\n", lerr)
				}
				return runExitFailed
			}
			selector = id
		}
		reply, err = cl.SubmitToConversation(ctx, selector, req)
	} else {
		reply, err = cl.Submit(ctx, req)
	}
	if err != nil {
		if ctx.Err() != nil {
			return runExitInterrupted
		}
		var we *wire.Error
		if errors.As(err, &we) {
			_, _ = fmt.Fprintf(stderr, "refused: %s%s\n", we.Code, detailOf(we))
		} else {
			_, _ = fmt.Fprintf(stderr, "error: submit: %v\n", err)
		}
		return runExitFailed
	}
	// What the reply says of the admitted turn is a warning, not progress, so
	// --quiet does not silence it (v26 delta, section 7, Command line).
	if line := sandboxNotice(reply); line != "" {
		_, _ = fmt.Fprintln(stderr, line)
	}
	var progress *progressWriter
	if !o.quiet {
		_, _ = fmt.Fprintf(stderr, "turn %s  conversation %s  preset %s\n", reply.TurnID, reply.ConversationID, reply.Preset)
		progress = newProgressWriter(stderr, reply.TurnID, time.Now())
	}

	interrupted := false
	if err := awaitTerminal(ctx, cl, reply.TurnID, progress.frame); err != nil {
		if ctx.Err() == nil {
			_, _ = fmt.Fprintf(stderr, "error: lost the connection to the engine: %v; turn %s goes on in the engine\n", err, reply.TurnID)
			return runExitFailed
		}
		if !interruptTurn(cl, reply.TurnID, stderr, progress.frame) {
			return runExitInterrupted
		}
		interrupted = true
	}

	// The turn has ended, so an interrupt from here on has nothing to cancel.
	fetchCtx, cancelFetch := context.WithTimeout(context.WithoutCancel(ctx), runFetchTimeout)
	defer cancelFetch()
	turn, err := cl.Turn(fetchCtx, reply.TurnID)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: read turn %s: %v\n", reply.TurnID, err)
		if interrupted {
			return runExitInterrupted
		}
		return runExitFailed
	}
	answered := turn.State == "approved" || turn.State == "solo_complete"
	if !o.quiet || !answered {
		_, _ = fmt.Fprintln(stderr, outcomeLine(turn))
	}
	if !answered {
		for _, b := range turn.OpenBlocks {
			if b.State == "open" {
				_, _ = fmt.Fprintf(stderr, "block %s %s\n", b.ID, b.Severity)
			}
		}
	}

	code := runExitNoAnswer
	show := false
	switch turn.State {
	case "approved", "solo_complete":
		code, show = runExitAnswer, true
	case "incomplete", "cancelled":
		show = o.unapproved && turn.CandidateID != nil
	}
	if interrupted {
		code = runExitInterrupted
	}
	var answer, patchFile *string
	if show {
		ref := answerRef(turn)
		if ref == "" {
			_, _ = fmt.Fprintf(stderr, "error: turn %s has no answer to print\n", reply.TurnID)
			return runExitFailed
		}
		data, err := cl.Content(fetchCtx, ref)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: read the answer of turn %s: %v\n", reply.TurnID, err)
			return runExitFailed
		}
		if len(data) == 0 || data[len(data)-1] != '\n' {
			data = append(data, '\n')
		}
		text := string(data)
		answer = &text
		if !o.json {
			if _, err := stdout.Write(data); err != nil {
				_, _ = fmt.Fprintf(stderr, "error: write the answer: %v\n", err)
				return runExitFailed
			}
		}
		if o.patch != "" {
			written, err := writeRunPatch(fetchCtx, cl, turn, o.patch, stderr)
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
				return runExitFailed
			}
			if written {
				patchFile = &o.patch
			}
		}
	}
	if o.json {
		if err := writeRunJSON(stdout, reply, turn, answer, patchFile); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: write the result: %v\n", err)
			return runExitFailed
		}
	}
	return code
}

// runJSONResult is the object --json prints (docs/features/run.md, --json).
type runJSONResult struct {
	TurnID         string            `json:"turn_id"`
	ConversationID string            `json:"conversation_id"`
	State          string            `json:"state"`
	Reason         *string           `json:"reason"`
	Preset         string            `json:"preset"`
	Answer         *string           `json:"answer"`
	ChangeSet      *runJSONChangeSet `json:"change_set"`
	Patch          *string           `json:"patch"`
	// Sandbox and OptOutNotApplied are the submit reply's members, omitted
	// where the reply omits them (v26 delta, section 7).
	Sandbox          string `json:"sandbox,omitempty"`
	OptOutNotApplied bool   `json:"opt_out_not_applied,omitempty"`
}

// sandboxNotice is the line standard error carries before anything of the
// turn, decided by the reply to the submit alone: "" when the reply has
// neither sandbox member. The opt-out not applied takes the place of the
// line for an unconfined turn.
func sandboxNotice(reply wire.SubmitReply) string {
	if reply.OptOutNotApplied {
		return "sandbox opt-out not permitted by the roster; this turn runs sandboxed"
	}
	if reply.Sandbox == "none" {
		return "no sandbox"
	}
	return ""
}

type runJSONChangeSet struct {
	ID    string        `json:"id"`
	State string        `json:"state"`
	Paths []runJSONPath `json:"paths"`
}

type runJSONPath struct {
	Path string `json:"path"`
	Op   string `json:"op"`
}

// writeRunJSON writes the --json object for an ended turn: answer is the text
// printed without --json, patch the file written, each nil where there is none.
func writeRunJSON(w io.Writer, reply wire.SubmitReply, turn wire.TurnReply, answer, patch *string) error {
	res := runJSONResult{
		TurnID:         reply.TurnID,
		ConversationID: reply.ConversationID,
		State:          turn.State,
		Preset:         reply.Preset,
		Answer:         answer,
		Patch:          patch,

		Sandbox:          reply.Sandbox,
		OptOutNotApplied: reply.OptOutNotApplied,
	}
	if turn.TerminalReason != nil && *turn.TerminalReason != "" {
		res.Reason = turn.TerminalReason
	}
	if cs := turn.ChangeSet; cs != nil {
		res.ChangeSet = &runJSONChangeSet{ID: cs.ID, State: cs.State, Paths: make([]runJSONPath, 0, len(cs.Paths))}
		for _, p := range cs.Paths {
			res.ChangeSet.Paths = append(res.ChangeSet.Paths, runJSONPath{Path: p.Path, Op: p.Op})
		}
	}
	return json.NewEncoder(w).Encode(res)
}

// runPrompt is the prompt: the positional arguments joined with one space,
// or all of stdin for the single argument "-", or for no argument when stdin
// is not a terminal.
func runPrompt(o runOptions, stdin io.Reader) (string, error) {
	if (len(o.args) == 1 && o.args[0] == "-") || (len(o.args) == 0 && !o.stdinTerminal) {
		data, err := io.ReadAll(stdin)
		if err != nil {
			return "", fmt.Errorf("read the prompt from standard input: %w", err)
		}
		return string(data), nil
	}
	return strings.Join(o.args, " "), nil
}

// runWorkspace is the workspace to submit: empty without --workspace, else
// the directory made absolute, which must exist and be a directory.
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
		return "", fmt.Errorf("workspace: %w", err)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("workspace %s is not a directory", abs)
	}
	return abs, nil
}

// runLookupDirectory is the directory a conversation name is looked up in: the
// workspace the submit carries when --workspace was given with a value, else
// the current directory as the process reports it, which is used for the
// lookup alone. It is "" where there is neither, because the current directory
// has been removed: the text is then read as an id, as without the feature.
func runLookupDirectory(flag, workspace string) string {
	if flag != "" {
		return workspace
	}
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return wd
}

// detailOf is what follows a refusal's code: its detail, and the preset and,
// for solo_local_server_unsandboxed, the server it names (v26 delta, sections
// 5 and 6).
func detailOf(we *wire.Error) string {
	var parts []string
	if we.Detail != nil && *we.Detail != "" {
		parts = append(parts, *we.Detail)
	}
	if we.Preset != nil && *we.Preset != "" {
		parts = append(parts, "preset "+*we.Preset)
	}
	if we.Server != nil && *we.Server != "" {
		parts = append(parts, "server "+*we.Server)
	}
	if len(parts) == 0 {
		return ""
	}
	return ": " + strings.Join(parts, ", ")
}

// terminalStates are the states a turn ends in.
var terminalStates = map[string]bool{
	"approved":      true,
	"solo_complete": true,
	"incomplete":    true,
	"cancelled":     true,
	"overridden":    true,
}

// awaitTerminal follows the event stream until the turn's terminal
// turn_state event.
func awaitTerminal(ctx context.Context, cl *client.Client, turnID string, onFrame func(wire.Frame)) error {
	for {
		frame, err := cl.NextEvent(ctx)
		if err != nil {
			return err
		}
		onFrame(frame)
		if frame.Kind != wire.EventKindTurnState {
			continue
		}
		var ev wire.EvTurnState
		if err := json.Unmarshal(frame.Body, &ev); err != nil {
			return fmt.Errorf("decode turn_state event: %w", err)
		}
		if ev.TurnID == turnID && terminalStates[ev.State] {
			return nil
		}
	}
}

// interruptTurn cancels the turn after an interrupt and waits a short while
// for it to end. It reports whether the turn reached its terminal state, so
// that the caller reports the outcome as for any other ended turn.
func interruptTurn(cl *client.Client, turnID string, stderr io.Writer, onFrame func(wire.Frame)) bool {
	ctx, cancel := context.WithTimeout(context.Background(), runCancelWait)
	defer cancel()
	if err := cl.Cancel(ctx, turnID); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: cancel turn %s: %v\n", turnID, err)
		return false
	}
	if err := awaitTerminal(ctx, cl, turnID, onFrame); err != nil {
		_, _ = fmt.Fprintf(stderr, "interrupted; turn %s was asked to cancel and has not yet ended\n", turnID)
		return false
	}
	return true
}

// outcomeLine is the last progress line: the state, the terminal reason where
// there is one, and for a solo turn that its answer is unreviewed.
func outcomeLine(turn wire.TurnReply) string {
	line := turn.State
	if turn.TerminalReason != nil && *turn.TerminalReason != "" {
		line += "  " + *turn.TerminalReason
	}
	if turn.State == "solo_complete" {
		line += "  unreviewed (solo)"
	}
	return line
}

// answerRef is the content ref of the text a turn ended with, or "". It
// restates the TUI's rule (internal/tui/answer.go, answerRefs): an approved
// turn, and an incomplete, cancelled or overridden turn with a candidate,
// has the candidate's text; a solo turn has the text of its latest complete
// author attempt.
func answerRef(turn wire.TurnReply) string {
	switch turn.State {
	case "approved", "incomplete", "cancelled", "overridden":
		if turn.CandidateID != nil && *turn.CandidateID != "" {
			return "candidate:" + *turn.CandidateID
		}
	case "solo_complete":
		var best *wire.AttemptRecord
		for i := range turn.Attempts {
			a := &turn.Attempts[i]
			if a.Phase != "author" || a.Status != "complete" {
				continue
			}
			if best == nil || a.Epoch > best.Epoch || (a.Epoch == best.Epoch && a.ID > best.ID) {
				best = a
			}
		}
		if best != nil {
			return "text:" + best.ID
		}
	}
	return ""
}
