package tui

import (
	"context"
	"encoding/json"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// sandboxSnapshot is the five values of one reply to a conversation_sandbox
// request for the open conversation, a read's or a set's (v26 delta, section
// 7). The values of one reply are never joined to those of another or of an
// event.
type sandboxSnapshot struct {
	OptOut        bool
	Seq           int64
	Permitted     bool
	RosterSandbox string
	NextTurn      string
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

// sandboxHeld is the snapshot of the open conversation, or nil when the TUI
// holds none: at a moment that dropped it before a reply was taken, after a
// refusal, with no connection, and on a connection whose hello lacks the
// feature. What is drawn of the sandbox rests on this alone.
func (a *App) sandboxHeld() *sandboxSnapshot {
	if a.cl == nil || !a.sandboxFeature() {
		return nil
	}
	return a.sandbox
}

// sandboxFeature says whether the present connection's hello has the feature
// conversation_sandbox. The hello of the present connection decides each time.
func (a *App) sandboxFeature() bool {
	return a.cl != nil && a.cl.HelloHasFeature(wire.FeatureConversationSandbox)
}

// readSandboxNow sends one read of the open conversation's state on the
// present connection and drops nothing. It sends nothing, and returns nil,
// with no conversation open or without the feature.
func (a *App) readSandboxNow() tea.Cmd {
	if a.conversationID == "" || !a.sandboxFeature() {
		return nil
	}
	a.sandboxReads++
	return sandboxReadCmd(a.ctx, a.cl, a.conversationID)
}

func sandboxReadCmd(ctx context.Context, cl *client.Client, conv string) tea.Cmd {
	return func() tea.Msg { return readSandbox(ctx, cl, conv) }
}

func readSandbox(ctx context.Context, cl *client.Client, conv string) tea.Msg {
	reply, err := cl.ConversationSandbox(ctx, conv)
	return sandboxReplyMsg{cl: cl, reply: reply, err: err}
}

// dropSandboxAndRead forgets the snapshot, then reads: a moment of section 7. The
// read goes whatever other request is unanswered.
func (a *App) dropSandboxAndRead() tea.Cmd {
	a.sandbox = nil
	return a.readSandboxNow()
}

// sandboxAtConnect is the moment of a connection made: what an earlier
// connection held or learned is gone, and the open conversation is read.
func (a *App) sandboxAtConnect() tea.Cmd {
	a.sandboxFloor = nil
	return a.dropSandboxAndRead()
}

// raiseSandboxFloor keeps the greatest seq handled for conv on this
// connection, in a reply or an event.
func (a *App) raiseSandboxFloor(conv string, seq int64) {
	if held, seen := a.sandboxFloor[conv]; seen && held >= seq {
		return
	}
	if a.sandboxFloor == nil {
		a.sandboxFloor = map[string]int64{}
	}
	a.sandboxFloor[conv] = seq
}

// takeSandboxReply takes a reply to a conversation_sandbox request, a read's
// or a set's, sent on cl, as the snapshot of the open conversation. It is
// taken when its seq is not less than the greatest handled for the
// conversation on the present connection, and ignored otherwise; one from a
// connection that is not the present one is discarded whatever its seq. It
// says whether the reply became the snapshot, and sends nothing.
func (a *App) takeSandboxReply(cl *client.Client, reply wire.ConversationSandboxReply) bool {
	if cl == nil || cl != a.cl || !a.sandboxFeature() {
		return false
	}
	conv := reply.ConversationID
	if floor, seen := a.sandboxFloor[conv]; seen && reply.Seq < floor {
		return false
	}
	a.raiseSandboxFloor(conv, reply.Seq)
	if conv == "" || conv != a.conversationID {
		return false
	}
	a.sandbox = &sandboxSnapshot{OptOut: reply.OptOut, Seq: reply.Seq, Permitted: reply.Permitted, RosterSandbox: reply.RosterSandbox, NextTurn: reply.NextTurn}
	return true
}

// onSandboxReply handles the reply of a read. A refusal, or an error of a
// connection that ended, gives no snapshot, changes nothing held, and is not
// sent again. A reply calls for no read.
func (a *App) onSandboxReply(msg sandboxReplyMsg) (tea.Model, tea.Cmd) {
	if msg.err == nil {
		a.takeSandboxReply(msg.cl, msg.reply)
	}
	return a, nil
}

// onSandboxChanged handles a conversation_sandbox_changed event of the
// present connection. An event counts toward the floor of its conversation
// whether or not that conversation is open. For the open conversation with an
// event whose seq is greater than the snapshot's, or with no snapshot held, it
// is a moment: the snapshot is dropped and one read is sent. An event whose
// seq is not greater changes nothing and sends nothing.
func (a *App) onSandboxChanged(f wire.Frame) tea.Cmd {
	var ev wire.EvConversationSandboxChanged
	if !a.sandboxFeature() || json.Unmarshal(f.Body, &ev) != nil {
		return nil
	}
	moment := ev.ConversationID != "" && ev.ConversationID == a.conversationID &&
		(a.sandbox == nil || ev.Seq > a.sandbox.Seq)
	a.raiseSandboxFloor(ev.ConversationID, ev.Seq)
	if !moment {
		return nil
	}
	return a.dropSandboxAndRead()
}
