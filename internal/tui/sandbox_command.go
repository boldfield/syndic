package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// /sandbox, /sandbox off and /sandbox on (v26 delta, section 7, "/sandbox in
// the TUI" and "Before a conversation exists"). /sandbox alone reads the open
// conversation's state and shows it; /sandbox off asks first, then sets the
// opt-out, making the conversation first where none exists; /sandbox on
// removes it with no question. A reply to any of the three is a snapshot by
// the rule of seq (conversation_sandbox.go, takeSandboxReply), and what the
// notice says of the state is withdrawn with the snapshot it describes.
//
// What a reply or an error handled after its connection ended does rests on
// section 7's discard rule, "What the TUI's state rests on": "a reply or an
// event of conversation_sandbox or conversation_sandbox_changed that was
// received on an earlier connection is discarded when it is handled after
// that connection ended, whatever its seq: it is no snapshot, and it changes
// nothing held and nothing drawn. This rule is of that request and that
// event and of no other." Three cases follow from it:
//
//  1. A conversation_sandbox reply of an ended connection, the read's or the
//     set's, a success or a refusal the engine sent, is dropped whole: no
//     panel, no notice, no message-line text, nothing held changed, no
//     request sent. The screen is the same before and after it is handled.
//  2. A conversation_create reply of an ended connection is not under the
//     rule. The conversation exists: it is opened with no turn, the notice
//     says that it was created and that this request did not set its
//     opt-out, no set is sent for it on the present connection, and no
//     sandbox state is drawn from the old connection; what the status line
//     shows of it comes from the opening's read on the present connection.
//     A refusal of the create
//     is shown as it would have been, with its reason.
//  3. client.ErrNoReply is no reply of an earlier connection: none came. For a
//     set, and for a create, the notice says the outcome is not known, named
//     for that request, whichever of the reconnect and the error the TUI
//     handles first; it names no state, so the rule does not forbid it.

const (
	sandboxUsage       = "usage: /sandbox [on|off]"
	sandboxUnsupported = "the engine does not support a conversation's sandbox opt-out (no conversation_sandbox feature); nothing sent"
	// sandboxOffWord and sandboxOnWord name the request in a notice; the
	// bare word is the read's.
	sandboxWord    = "/sandbox"
	sandboxOffWord = "/sandbox off"
	sandboxOnWord  = "/sandbox on"
)

// The words of the question /sandbox off asks (section 7, with section 3,
// "No model sets it; any client can", and v7's consequences in v7's words).
const (
	// sandboxOffConsequences is v7's line for a turn recorded none: the two
	// consequences, filesystem and network confinement, in v7's words.
	sandboxOffConsequences = "Its next turns run with sandbox none: filesystem and network confinement are unenforced."
	// sandboxOffOthers is section 3's consequence for other conversations.
	sandboxOffOthers = "Any program of this user that can open the engine's socket, a command or a local server of an unsandboxed turn included, can then send the same request for any other conversation that has no open turn."
	sandboxOffKeys   = "y sends opt_out: true; any other key sends nothing."
)

// sandboxCmdMsg carries the reply to a conversation_sandbox request a command
// sent, a read's or a set's, or the error. It names the client that sent it:
// a reply of the engine's is handled only when that client is the connection
// present when it is handled, and is dropped whole otherwise (case 1 above);
// client.ErrNoReply is shown whichever connection is present (case 3).
type sandboxCmdMsg struct {
	cl      *client.Client
	word    string // the command as typed: /sandbox, /sandbox on or /sandbox off
	conv    string
	set     *bool // nil for a read
	created bool  // the set followed the conversation_create of conv in this command
	reply   wire.ConversationSandboxReply
	err     error
}

// sandboxCreatedMsg carries the reply to the conversation_create /sandbox off
// sends when no conversation is open, or the failure. It names the client
// that sent it: the set that follows the create goes only on that
// connection, while it is the present one (case 2 above).
type sandboxCreatedMsg struct {
	cl    *client.Client
	reply wire.ConversationCreateReply
	err   error
}

// sandboxSaid is the notice a command showed of a snapshot it took: the
// notice states the conversation's state and leaves with that snapshot.
type sandboxSaid struct {
	conv string
	snap sandboxSnapshot
	line string
}

// sandboxRequestCmd sends one conversation_sandbox request for conv on cl: a
// read with set nil, else the set, and carries the reply back as the
// command's.
func sandboxRequestCmd(ctx context.Context, cl *client.Client, word, conv string, set *bool, created bool) tea.Cmd {
	return func() tea.Msg {
		var (
			reply wire.ConversationSandboxReply
			err   error
		)
		if set == nil {
			reply, err = cl.ConversationSandbox(ctx, conv)
		} else {
			reply, err = cl.SetConversationSandbox(ctx, conv, *set)
		}
		return sandboxCmdMsg{cl: cl, word: word, conv: conv, set: set, created: created, reply: reply, err: err}
	}
}

// sandboxCreateCmd makes a conversation in workspace, the one the next submit
// would carry, under a creation id of this request alone.
func sandboxCreateCmd(ctx context.Context, cl *client.Client, workspace string) tea.Cmd {
	return func() tea.Msg {
		ws := workspace
		reply, err := cl.CreateConversation(ctx, wire.ConversationCreateRequest{CreationID: uuid.NewString(), Workspace: &ws})
		return sandboxCreatedMsg{cl: cl, reply: reply, err: err}
	}
}

// cmdSandbox is /sandbox with its words. The hello of the present connection
// decides whether the engine has the request; without it, every form shows
// the notice and sends nothing. Anything but no word, on or off is refused
// and sends nothing.
func cmdSandbox(a *App, args []string) tea.Cmd {
	if a.cl == nil {
		a.refusal = "engine: not connected"
		return nil
	}
	if !a.sandboxFeature() {
		a.say(sandboxWord + ": " + sandboxUnsupported)
		return nil
	}
	switch {
	case len(args) == 0:
		return a.sandboxRead()
	case len(args) == 1 && args[0] == "on":
		return a.sandboxOn()
	case len(args) == 1 && args[0] == "off":
		return a.sandboxOff()
	}
	a.refusal = sandboxUsage
	return nil
}

// sandboxNoConversation says there is no conversation to read or set, and
// what makes one on this connection: /sandbox off where the engine has
// forks, else the first submit.
func (a *App) sandboxNoConversation(word string) {
	how := "the first submit creates one"
	if a.cl.HelloHasFeature(wire.FeatureForks) {
		how = "/sandbox off makes one, or the first submit does"
	}
	a.say(word + ": there is no conversation yet; " + how + "; nothing sent")
}

// sandboxRead is /sandbox alone: one read of the open conversation, sent at
// once and dropping nothing; its reply is shown.
func (a *App) sandboxRead() tea.Cmd {
	if a.conversationID == "" {
		a.sandboxNoConversation(sandboxWord)
		return nil
	}
	return sandboxRequestCmd(a.ctx, a.cl, sandboxWord, a.conversationID, nil, false)
}

// sandboxOn is /sandbox on: opt_out false, sent at once with no question.
func (a *App) sandboxOn() tea.Cmd {
	if a.conversationID == "" {
		a.sandboxNoConversation(sandboxOnWord)
		return nil
	}
	off := false
	return sandboxRequestCmd(a.ctx, a.cl, sandboxOnWord, a.conversationID, &off, false)
}

// sandboxOff is /sandbox off: the question first, and nothing sent before y.
// With no conversation open the question is asked only where the engine can
// make one (forks); without that the TUI says a conversation must have a turn
// first and sends nothing.
func (a *App) sandboxOff() tea.Cmd {
	conv := a.conversationID
	if conv == "" && !a.cl.HelloHasFeature(wire.FeatureForks) {
		a.say(sandboxOffWord + ": a conversation must have a turn first; the first submit creates one; nothing sent")
		return nil
	}
	// The question is of the connection it is asked on: its words of the
	// roster are from that connection's status reply, and a y answers for
	// that engine. When the connection ends the question is withdrawn
	// (withdrawConnectionQuestions), and the operator asks again for a
	// question of the present connection.
	cl := a.cl
	a.ask(&question{
		conn:  cl,
		lines: a.sandboxOffQuestion(conv),
		yes:   func(a *App) tea.Cmd { return a.sandboxOffConfirmed(cl, conv) },
		no:    func(a *App) tea.Cmd { a.say(sandboxOffWord + ": nothing sent"); return nil },
	})
	return nil
}

// sandboxQuestionWithdrawn is the notice shown when a /sandbox off question
// is withdrawn because the connection it was asked on ended.
const sandboxQuestionWithdrawn = sandboxOffWord + ": the question was withdrawn: the connection it was asked on ended; nothing sent; enter /sandbox off again for a question of the present connection"

// withdrawConnectionQuestions closes every question that is of a connection,
// open or waiting, when the connection ends: the words it shows of the roster
// are those of the connection it was asked on, and they are not carried to
// another connection or rebuilt from the new status reply. Nothing is sent,
// and a confirming key pressed after this answers no question. One notice
// says so when any question was withdrawn.
func (a *App) withdrawConnectionQuestions() {
	withdrawn := false
	a.questions = slices.DeleteFunc(a.questions, func(q *question) bool {
		if q.conn == nil {
			return false
		}
		withdrawn = true
		return true
	})
	if a.question != nil && a.question.conn != nil {
		withdrawn = true
		a.closeQuestion("")
		a.nextQuestion()
	}
	if withdrawn {
		a.say(sandboxQuestionWithdrawn)
	}
}

// sandboxOffQuestion is the question's lines for conv, or for the
// conversation to be made when conv is "". What it says of the roster's
// servers is from the status reply of the present connection and not from a
// snapshot, so it is the same while the status line says sandbox: checking.
func (a *App) sandboxOffQuestion(conv string) []string {
	head := fmt.Sprintf("Take conversation %s out of the sandbox?", shortID(conv))
	if conv == "" {
		head = "Make a conversation and take it out of the sandbox? It is created first, with workspace " + safeLine(a.workDir) + ", and opened with no turn."
	}
	lines := []string{head, sandboxOffConsequences, sandboxOffOthers}
	lines = append(lines, a.runInstanceLines()...)
	return append(lines, sandboxOffKeys)
}

// runInstanceLines says, for each local server of the roster whose instance
// is "run", that the opt-out does not change it, and what it runs as: the
// one confined process under a roster with sandbox = "required", unconfined
// already under one with "none" (section 7). The roster's setting is read
// from the status reply of the present connection: v9's unconfined line on
// the server, which the engine carries under sandbox = "none" whatever any
// preset grants, or v7's line in the account of exec.
func (a *App) runInstanceLines() []string {
	st := a.state.Status
	if st == nil {
		return nil
	}
	rosterNone := st.Exec != nil && st.Exec.OptOut != ""
	var lines []string
	for _, s := range st.MCPServers {
		if s.Instance != "run" {
			continue
		}
		if rosterNone || s.UnconfinedLine != "" {
			lines = append(lines, fmt.Sprintf("mcp server %q (instance = \"run\") is not changed by the opt-out: the roster has sandbox = \"none\", so it is unconfined already.", s.Name))
		} else {
			lines = append(lines, fmt.Sprintf("mcp server %q (instance = \"run\") is not changed by the opt-out: the roster has sandbox = \"required\", so it runs confined, for this conversation's turns as for every other's.", s.Name))
		}
	}
	return lines
}

// sandboxOffConfirmed is y to the question asked for conv on cl: the set,
// sent on that connection; or, for a conversation to be made, the create
// first. The question is of the conversation it was asked for and of the
// connection it was asked on: a y after the operator moved to another
// conversation sends nothing, and so does one after the connection changed,
// though the question is withdrawn when its connection ends and a y then
// answers no question.
func (a *App) sandboxOffConfirmed(cl *client.Client, conv string) tea.Cmd {
	switch {
	case a.cl == nil:
		a.say(sandboxOffWord + ": not connected; nothing sent")
		return nil
	case a.cl != cl:
		a.say(sandboxQuestionWithdrawn)
		return nil
	case !a.sandboxFeature():
		a.say(sandboxOffWord + ": " + sandboxUnsupported)
		return nil
	case a.conversationID != conv:
		a.say(sandboxOffWord + ": the conversation changed while the question was open; nothing sent")
		return nil
	case conv == "":
		if !a.cl.HelloHasFeature(wire.FeatureForks) {
			a.say(sandboxOffWord + ": a conversation must have a turn first; the first submit creates one; nothing sent")
			return nil
		}
		return sandboxCreateCmd(a.ctx, a.cl, a.workDir)
	}
	on := true
	return sandboxRequestCmd(a.ctx, a.cl, sandboxOffWord, conv, &on, false)
}

// onSandboxCreated handles the reply to the conversation_create /sandbox off
// sent. The conversation is opened in the TUI with no turn, which sends the
// opening's read, and then the set is sent on the same connection. The reply
// is of conversation_create and not under section 7's discard rule (case 2):
// when the connection the create was sent on has ended, the conversation
// still exists and is opened as well, with the opening's read on the present
// connection where there is one, else at the connection made; no set is sent
// for it, and the notice says that it was created and that this request did
// not set its opt-out. A conversation made while the operator opened another
// is left as it is: it exists, and the notice says so. Each notice of this
// function says the outcome of this request and nothing of the stored state:
// the create's reply does not establish the stored opt-out, since another
// client can have set it since, and the stored state is said by the status
// line alone, from the present connection's snapshot. A create the
// connection ended before answering is shown as not known (case 3), on
// whichever connection.
func (a *App) onSandboxCreated(msg sandboxCreatedMsg) tea.Cmd {
	ended := msg.cl == nil || msg.cl != a.cl
	if msg.err != nil {
		if errors.Is(msg.err, client.ErrNoReply) {
			a.say(sandboxOffWord + ": the connection ended with no reply to conversation_create, so whether a conversation was made is not known; this request set no opt-out; /conversations lists the conversations")
		} else {
			a.say(sandboxOffWord + ": the conversation was not created: " + formatRefusal(msg.err) + "; this request set no opt-out")
		}
		return nil
	}
	id := msg.reply.ConversationID
	who := "conversation " + shortID(id)
	if a.conversationID != "" {
		a.say(sandboxOffWord + ": " + who + " was created, but another conversation was opened meanwhile; it is not opened, and this request did not set its opt-out; /switch " + id + " opens it")
		return nil
	}
	a.openConversation(id, nil)
	if ended {
		a.say(sandboxOffWord + ": " + who + " was created, but the connection it was made on ended before the set was sent; it is opened with no turn, and this request did not set its opt-out; enter /sandbox off again to set it")
		return a.readSandboxNow() // the opening's read, on the present connection; none while none is held, and the connection made sends it
	}
	a.say(sandboxOffWord + ": " + who + " created; setting its opt-out")
	on := true
	return tea.Batch(a.readSandboxNow(), sandboxRequestCmd(a.ctx, a.cl, sandboxOffWord, id, &on, true))
}

// onSandboxCmd handles the reply to a command's request. A reply of the
// engine's, a success or a refusal, that belongs to a connection that has
// ended is dropped whole, whatever it says (case 1). A request the connection
// ended before answering is shown as not known, whichever connection is
// present (case 3). A reply of the present connection is taken or ignored as
// a snapshot by the rule of seq, and the notice says which: the state, when
// the reply became the snapshot; that it was superseded, when a newer change
// was handled first; that the conversation is not open now, when the
// operator left it. A refusal is shown with its reason.
func (a *App) onSandboxCmd(msg sandboxCmdMsg) tea.Cmd {
	prefix := msg.word + ": conversation " + shortID(msg.conv) + ": "
	ended := msg.cl == nil || msg.cl != a.cl
	if msg.err != nil {
		if ended && !errors.Is(msg.err, client.ErrNoReply) {
			return nil // a refusal the engine sent on a connection that has ended: dropped whole
		}
		return a.onSandboxCmdFailed(msg, prefix)
	}
	if ended {
		return nil // a reply of a connection that has ended: dropped whole
	}
	reply := msg.reply
	result := describeSandboxReply(msg.set, reply)
	floor, seen := a.sandboxFloor[reply.ConversationID]
	superseded := seen && reply.Seq < floor
	took := a.takeSandboxReply(msg.cl, reply)
	switch {
	case took:
		// The notice of the earlier accepted reply goes before this one is
		// shown, whatever its snapshot: the two may give the same values
		// and still stand in different places (the panel and the message
		// line), and only the one tracked is withdrawn with the snapshot.
		a.withdrawSandboxSaid()
		line := prefix + result
		a.say(line)
		a.sandboxSaid = &sandboxSaid{conv: reply.ConversationID, snap: *a.sandbox, line: line}
	case superseded:
		a.say(prefix + fmt.Sprintf("the reply (seq %d) was superseded by a newer change handled before it", reply.Seq) + a.sandboxPresentHint())
	case reply.ConversationID != a.conversationID:
		a.say(prefix + result + "; the conversation is not open now")
	default:
		a.say(prefix + result + "; not taken as the state the TUI holds")
	}
	return nil
}

// onSandboxCmdFailed shows why a command's request has no reply it can use.
// It is reached for an error of the present connection, and for a request
// the connection ended before answering whichever connection is present
// (onSandboxCmd). A request with no reply names no state: the set is not
// known to have changed anything, and the state is read at the moments of
// section 7, the connection made among them; it is not read here. After the
// set of a conversation this command made is refused, one more read is sent,
// and the status line shows what its answer gives (section 7, "Before a
// conversation exists"); no other refusal sends a read.
func (a *App) onSandboxCmdFailed(msg sandboxCmdMsg, prefix string) tea.Cmd {
	var we *wire.Error
	switch {
	case errors.Is(msg.err, client.ErrNoReply):
		switch {
		case msg.set == nil:
			a.say(prefix + "the connection ended with no reply to the read")
		case msg.created:
			a.say(prefix + "the conversation was created, and the connection ended with no reply to the set, so whether this request set the opt-out is not known; the state is read when a connection is made")
		default:
			a.say(prefix + "the connection ended with no reply, so whether the opt-out was changed is not known; the state is read when a connection is made")
		}
		return nil
	case errors.As(msg.err, &we):
		reason := sandboxRefusalReason(we)
		switch {
		case msg.set == nil:
			a.say(prefix + "the read was refused: " + reason)
			return nil
		case msg.created:
			a.say(prefix + "the conversation was created, and this request did not set the opt-out: " + reason)
			if msg.conv == a.conversationID {
				return a.readSandboxNow()
			}
			return nil
		}
		a.say(prefix + "refused, and nothing was changed: " + reason)
		return nil
	}
	a.say(prefix + formatRefusal(msg.err))
	return nil
}

// sandboxRefusalReason is the refusal's reason in words, with its code.
func sandboxRefusalReason(we *wire.Error) string {
	code := formatRefusal(we)
	switch we.Code {
	case wire.ErrorCodeSandboxOptOutNotPermitted:
		return "the roster does not permit a conversation's sandbox opt-out (tools.exec.conversation_opt_out is not true) [" + code + "]"
	case wire.ErrorCodeBusy:
		turn := ""
		if we.TurnID != nil && *we.TurnID != "" {
			turn = " " + shortID(*we.TurnID)
		}
		return "a turn" + turn + " is open in the conversation; the opt-out changes only between turns [" + code + "]"
	case wire.ErrorCodeStopping:
		return "the engine is stopping [" + code + "]"
	case wire.ErrorCodeNotFound:
		return "the conversation was not found [" + code + "]"
	}
	return code
}

// describeSandboxReply is what a reply says: the stored state after the
// request, named as the set's outcome when it is one, and what the next turn
// would be recorded as under the roster of the engine that answered.
func describeSandboxReply(set *bool, reply wire.ConversationSandboxReply) string {
	var state string
	switch {
	case set != nil && *set && reply.OptOut:
		state = "the opt-out is set"
	case set != nil && !*set && !reply.OptOut:
		state = "the opt-out is removed"
	case !reply.OptOut:
		state = "no opt-out is stored"
	default:
		state = "the opt-out is stored"
	}
	switch {
	case reply.OptOut && reply.NextTurn == "required":
		state += ", and the roster does not permit it"
	case reply.OptOut && reply.NextTurn == "none":
		state += " and in force"
	}
	return fmt.Sprintf("%s; the next turn would be recorded %s (roster sandbox = %q, seq %d)", state, reply.NextTurn, reply.RosterSandbox, reply.Seq)
}

// sandboxPresentHint says, after a notice that is not of the present state,
// where the present state is: the status line when a snapshot is held and no
// turn is open; the open turn while one is; nowhere yet while none is held.
func (a *App) sandboxPresentHint() string {
	switch {
	case a.conversationID == "":
		return "; no conversation is open now"
	case a.sandboxHeld() == nil:
		return "; the TUI holds no state of the present connection yet"
	}
	if _, open := a.openTurnOfConversation(); open {
		return "; the status line follows the open turn"
	}
	return "; the status line shows the present state"
}

// syncSandboxSaid withdraws the notice a command showed of a snapshot once
// that snapshot is no longer the one held: dropped at a moment, replaced by
// a reply of another seq or of other values, or of a conversation no longer
// open. The notice is of the state and is not history; the message line and
// the panel keep it only while the snapshot says it, so the screen never
// shows a state notice beside a status line that rests on another snapshot.
// A notice the operator has already replaced or dismissed is left alone.
func (a *App) syncSandboxSaid() {
	s := a.sandboxSaid
	if s == nil {
		return
	}
	if held := a.sandboxHeld(); held != nil && *held == s.snap && a.conversationID == s.conv {
		return
	}
	a.withdrawSandboxSaid()
}

// withdrawSandboxSaid takes the notice a command showed of a snapshot off
// the screen, whatever the snapshot held now: from the panel when the panel
// holds that line alone, and from the message line when it carries the line
// or the first word the panel left there. Another accepted reply withdraws
// the notice before it is shown, so two notices of the state never stand
// together, one in each place, with only the later one tracked.
func (a *App) withdrawSandboxSaid() {
	s := a.sandboxSaid
	if s == nil {
		return
	}
	a.sandboxSaid = nil
	inPanel := len(a.panel) == 1 && a.panel[0] == s.line
	if inPanel {
		a.panel, a.panelRow = nil, 0
	}
	if a.refusal == s.line || inPanel && a.refusal == strings.TrimSuffix(strings.Fields(s.line)[0], ":") {
		a.refusal = ""
	}
}
