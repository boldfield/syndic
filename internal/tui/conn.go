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

// connectedMsg reports a finished connect, hello, status and subscribe. gen
// says which connection attempt it belongs to; Update drops stale ones.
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
	sub            submission
	turnID         string
	conversationID string
	state          string // wire.StateSelecting for the reply to a selected submit
	err            error
}

// tickMsg is sent every second for elapsed time updates.
type tickMsg struct{}

// helloOnlyMsg reports a connection attempt in which the engine answered
// hello and then status or subscribe failed. The attempt is over; Update
// records what the hello said (a reload is confirmed or seen probing by the
// hello alone, v12 delta, section 6) and starts the next attempt.
type helloOnlyMsg struct {
	gen   int
	hello wire.HelloReply
	err   error
}

// connectCmd waits delay, then dials until it succeeds, then fetches status
// and subscribes after the seq the kind of connection calls for: for
// connectResume, lastSeq. An attempt in which hello was answered but a later
// request failed ends the command with helloOnlyMsg; Update starts the next.
// It touches no shared state; everything it learns travels in the returned
// message.
func connectCmd(ctx context.Context, gen int, socket string, kind connectKind, lastSeq int64, delay time.Duration) tea.Cmd {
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
			cl, status, liveFromSeq, sinceSeq, hello, err := connectOnce(ctx, socket, kind, lastSeq)
			if err == nil {
				return connectedMsg{gen: gen, cl: cl, status: status, liveFromSeq: liveFromSeq, sinceSeq: sinceSeq}
			}
			if hello != nil {
				return helloOnlyMsg{gen: gen, hello: *hello, err: err}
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

// connectOnce is one attempt. When the dial and hello succeeded and a later
// request failed, hello is what the engine answered, beside the error.
func connectOnce(ctx context.Context, socket string, kind connectKind, lastSeq int64) (*client.Client, wire.StatusReply, int64, int64, *wire.HelloReply, error) {
	cl, err := client.Dial(ctx, socket, "syndic-tui", "0")
	if err != nil {
		return nil, wire.StatusReply{}, 0, 0, nil, err
	}
	hello := cl.Hello()
	sinceSeq := lastSeq
	if kind == connectFirst && firstSubscriptionAtCurrentRun {
		sinceSeq = max(0, hello.RunFirstSeq-1)
	}
	status, err := cl.Status(ctx)
	var liveFromSeq int64
	if err == nil {
		liveFromSeq, err = cl.Subscribe(ctx, sinceSeq)
	}
	if err != nil {
		_ = cl.Close()
		return nil, wire.StatusReply{}, 0, 0, &hello, err
	}
	return cl, status, liveFromSeq, sinceSeq, nil, nil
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
		return submitMsg{sub: sub, turnID: reply.TurnID, conversationID: reply.ConversationID, state: reply.State}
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
