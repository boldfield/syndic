package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

const (
	minBackoff = 100 * time.Millisecond
	maxBackoff = 2 * time.Second
)

// connectedMsg reports a finished connection: the dial's hello, then status
// and subscribe. gen says which connection attempt it belongs to; Update drops
// stale ones. It follows the dialedMsg that reported the same client.
type connectedMsg struct {
	gen         int
	cl          *client.Client
	status      wire.StatusReply
	liveFromSeq int64
	sinceSeq    int64 // the since_seq the subscription used
}

// firstSubscriptionAtCurrentRun makes a process's first subscription start at
// the current run (hello's run_first_seq - 1) instead of at the start of the
// journal. It is off: state that only event frames fill (a turn's submit time
// and seq, which order the answer and changes tabs; TurnConversation, which
// names the owner of a busy refusal) has no other source for a turn submitted
// before that start. See the pull request for FX-42.
const firstSubscriptionAtCurrentRun = false

// connectKind says which subscription a connection asks for.
type connectKind int

const (
	// connectFirst is the process's first connection: it starts at the current
	// run, not at the start of the journal.
	connectFirst connectKind = iota
	// connectResume is a reconnection: it resumes after the last seq the
	// process has.
	connectResume
)

// eventMsg carries the next frame of a connection's event stream, or the
// error that ended it.
type eventMsg struct {
	gen   int
	frame wire.Frame
	err   error
}

// submitMsg is the outcome of a submit: the accepted turn, or the refusal.
// It carries the submission so a provisional refusal can be resent as it was.
type submitMsg struct {
	sub              submission
	turnID           string
	conversationID   string
	state            string // wire.StateSelecting for the reply to a selected submit
	sandbox          string // the admitted turn's sandbox from the reply: "none", or empty for a turn recorded required (v26 delta, section 4)
	optOutNotApplied bool   // the reply says the roster did not permit the conversation's stored opt-out at this admission
	err              error
}

// tickMsg is sent every second for elapsed time updates.
type tickMsg struct{}

// dialedMsg reports a dial the engine answered hello to. The connection is
// not yet in use: status and subscribe follow, by subscribeCmd. Update
// records what the hello said at once, since a reload is confirmed or seen
// probing by the hello alone (v12 delta, section 6), whatever the requests
// after it do.
type dialedMsg struct {
	gen int
	cl  *client.Client
}

// subscribeFailedMsg reports that status or subscribe failed on a dialed
// connection. err is the engine's refusal, or the transport's error when the
// connection itself is gone. The attempt is over; Update closes the
// connection and starts the next attempt.
type subscribeFailedMsg struct {
	gen int
	cl  *client.Client
	err error
}

// dialCmd waits delay, then dials until an engine answers hello, and reports
// the connection as dialedMsg. It touches no shared state; everything it
// learns travels in the returned message.
func dialCmd(ctx context.Context, gen int, socket string, delay time.Duration) tea.Cmd {
	return func() tea.Msg {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(delay):
			}
		}
		backoff := minBackoff
		for {
			cl, err := client.Dial(ctx, socket, "syndic-tui", "0")
			if err == nil {
				return dialedMsg{gen: gen, cl: cl}
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, maxBackoff)
		}
	}
}

// subscribeCmd fetches status on a dialed connection and subscribes after the
// seq the kind of connection calls for: for connectResume, lastSeq. It ends
// with connectedMsg, or subscribeFailedMsg when either request failed.
func subscribeCmd(ctx context.Context, gen int, cl *client.Client, kind connectKind, lastSeq int64) tea.Cmd {
	return func() tea.Msg {
		sinceSeq := lastSeq
		if kind == connectFirst && firstSubscriptionAtCurrentRun {
			sinceSeq = max(0, cl.Hello().RunFirstSeq-1)
		}
		status, err := cl.Status(ctx)
		var liveFromSeq int64
		if err == nil {
			liveFromSeq, err = cl.Subscribe(ctx, sinceSeq)
		}
		if err != nil {
			return subscribeFailedMsg{gen: gen, cl: cl, err: err}
		}
		return connectedMsg{gen: gen, cl: cl, status: status, liveFromSeq: liveFromSeq, sinceSeq: sinceSeq}
	}
}

// readCmd waits for the connection's next event.
func readCmd(ctx context.Context, gen int, cl *client.Client) tea.Cmd {
	return func() tea.Msg {
		f, err := cl.NextEvent(ctx)
		return eventMsg{gen: gen, frame: f, err: err}
	}
}

// sandboxReplyMsg carries the reply to a read of the open conversation's
// sandbox state, or the refusal. It names the client that sent the request,
// since a reply is handled against the connection that is present when it is
// handled.
type sandboxReplyMsg struct {
	cl    *client.Client
	reply wire.ConversationSandboxReply
	err   error
}

// sandboxReadCmd reads the sandbox state of conversation conv on cl.
func sandboxReadCmd(ctx context.Context, cl *client.Client, conv string) tea.Cmd {
	return func() tea.Msg {
		reply, err := cl.ConversationSandbox(ctx, conv)
		return sandboxReplyMsg{cl: cl, reply: reply, err: err}
	}
}

// submission is a submit as the user made it: the input, with the preset, quick profile and provisional flag, if any.
type submission struct {
	id               string
	input            string
	preset           string
	quickProfile     *string
	allowProvisional bool
	workspace        string
	conversationID   *string
	maxRounds        *int
	contextFromTurn  *string
	attachments      []string // workspace-relative paths the engine reads at accept
	opening          int      // the opening of the chat the submit was made in, when openingSet
	openingSet       bool
	retryOf          string // the turn a retry submit retries; empty for any other
	selected         bool   // the selector chooses the preset (v11 delta, section 3)
}

// submitCmd sends the submission, first showing the request to observe if it is set.
func submitCmd(ctx context.Context, cl *client.Client, sub submission, observe func(wire.SubmitRequest)) tea.Cmd {
	return func() tea.Msg {
		req := wire.SubmitRequest{SubmissionID: sub.id, Input: sub.input, QuickProfile: sub.quickProfile, Workspace: sub.workspace, ConversationID: sub.conversationID, MaxRounds: sub.maxRounds, ContextFromTurn: sub.contextFromTurn, Attachments: sub.attachments, RetryOf: sub.retryOf, Select: sub.selected}
		if sub.preset != "" {
			req.Preset = &sub.preset
		}
		if sub.allowProvisional {
			allow := true
			req.AllowProvisional = &allow
		}
		if observe != nil {
			observe(req)
		}
		reply, err := cl.Submit(ctx, req)
		if err != nil {
			return submitMsg{sub: sub, err: err}
		}
		return submitMsg{sub: sub, turnID: reply.TurnID, conversationID: reply.ConversationID, state: reply.State, sandbox: reply.Sandbox, optOutNotApplied: reply.OptOutNotApplied}
	}
}

// statusMsg carries a refreshed status reply or the error that occurred.
type statusMsg struct {
	gen    int
	status wire.StatusReply
	err    error
}

// statusCmd requests an updated status from the engine.
func statusCmd(ctx context.Context, gen int, cl *client.Client) tea.Cmd {
	return func() tea.Msg {
		status, err := cl.Status(ctx)
		return statusMsg{gen: gen, status: status, err: err}
	}
}

// turnMsg carries a fetched turn reply or the error that occurred.
type turnMsg struct {
	gen  int
	turn *wire.TurnReply
	id   string
	err  error
	seq  int // the read's place in the order reads of the turn began; 0 for one not tracked
}

// tickCmd sends a tick message every second.
func tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg {
		return tickMsg{}
	})
}

// formatRefusal renders a refusal as its code and detail, then every member
// the engine sent with it, on one line.
func formatRefusal(err error) string {
	return safeLine(formatRefusalRaw(err))
}

func formatRefusalRaw(err error) string {
	var we *wire.Error
	if !errors.As(err, &we) {
		return err.Error()
	}
	line := we.Code
	if we.Detail != nil && *we.Detail != "" {
		line += ": " + *we.Detail
	}
	var members []string
	str := func(k string, v *string) {
		if v != nil {
			members = append(members, k+"="+*v)
		}
	}
	num := func(k string, v *int64) {
		if v != nil {
			members = append(members, fmt.Sprintf("%s=%d", k, *v))
		}
	}
	str("turn_id", we.TurnID)
	str("participant", we.Participant)
	str("quick_profile", we.QuickProfile)
	str("budget", we.Budget)
	num("admission", we.Admission)
	num("estimated", we.Estimated)
	num("limit", we.Limit)
	str("missing", we.Missing)
	str("pool", we.Pool)
	str("attempt_id", we.AttemptID)
	if len(we.Holds) > 0 {
		var ids []string
		if json.Unmarshal(we.Holds, &ids) == nil {
			members = append(members, "holds=["+strings.Join(ids, " ")+"]")
		} else {
			members = append(members, "holds="+string(we.Holds))
		}
	}
	num("last_seq", we.LastSeq)
	if len(members) > 0 {
		line += " [" + strings.Join(members, " ") + "]"
	}
	return line
}

// transcriptPageSize is the page size asked of the engine, its maximum.
const transcriptPageSize = 200

// transcriptMsg carries every item of a turn's transcript, or the error that
// stopped the load.
type transcriptMsg struct {
	gen   int
	turn  string
	items []wire.TranscriptItem
	err   error
}

// transcriptCmd loads a turn's transcript, following next_cursor until there
// is none. It returns the whole list at once, so a reload never leaves a
// half-loaded transcript on screen.
func transcriptCmd(ctx context.Context, gen int, cl *client.Client, turnID string) tea.Cmd {
	return func() tea.Msg {
		var items []wire.TranscriptItem
		cursor := ""
		for {
			reply, err := cl.Transcript(ctx, turnID, cursor, transcriptPageSize)
			if err != nil {
				return transcriptMsg{gen: gen, turn: turnID, err: err}
			}
			items = append(items, reply.Items...)
			if reply.NextCursor == nil || *reply.NextCursor == "" {
				return transcriptMsg{gen: gen, turn: turnID, items: items}
			}
			cursor = *reply.NextCursor
		}
	}
}
