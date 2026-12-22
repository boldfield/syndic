package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// The notices and questions of /sandbox (v26 delta, section 7).
const (
	sandboxUsage          = "usage: /sandbox [on|off]"
	sandboxUnsupported    = "/sandbox: the engine does not support it"
	sandboxNoConversation = "/sandbox: there is no conversation"
	sandboxNeedsTurn      = "/sandbox: a conversation must have a turn first; nothing sent"
	// sandboxNoneConsequences is v7's line, in v7's words (section 3, "The
	// opt-out"): the two consequences of a turn that runs without the sandbox.
	sandboxNoneConsequences   = "exec: sandbox none; filesystem and network confinement are unenforced"
	sandboxOtherConversations = "any program of yours that can open the control socket can now do the same for other conversations, and a command of an unsandboxed turn is such a program"
)

// sandboxKind is what a /sandbox request does.
type sandboxKind int

const (
	sandboxRead sandboxKind = iota
	sandboxSet
)

// sandboxCmdMsg carries the reply to a request /sandbox sent: a read, or a
// set. It names the connection that sent the request, the conversation it
// was of and the opening of the chat that sent it, since the reply is judged
// against the present connection when it is handled.
type sandboxCmdMsg struct {
	kind        sandboxKind
	cl          *client.Client
	conv        string
	optOut      bool // of a set: what it asked for
	afterCreate bool // the set follows a conversation_create of this command
	reply       wire.ConversationSandboxReply
	err         error
}

// sandboxCreatedMsg carries the reply to the conversation_create that
// /sandbox off sends where no conversation is open.
type sandboxCreatedMsg struct {
	cl      *client.Client
	opening int // the opening of the chat that asked
	reply   wire.ConversationCreateReply
	err     error
}

// cmdSandbox is /sandbox, /sandbox on and /sandbox off.
func cmdSandbox(a *App, args []string) tea.Cmd {
	switch {
	case a.cl == nil:
		a.refusal = "engine: not connected"
		return nil
	case !a.sandboxFeature():
		a.say(sandboxUnsupported)
		return nil
	case len(args) > 1 || len(args) == 1 && args[0] != "on" && args[0] != "off":
		a.say(sandboxUsage + "; nothing sent")
		return nil
	}
	if len(args) == 1 && args[0] == "off" {
		return a.sandboxOff()
	}
	if a.conversationID == "" {
		a.say(a.sandboxNoConversationNotice())
		return nil
	}
	if len(args) == 0 {
		return sandboxReadForCommand(a.ctx, a.cl, a.conversationID)
	}
	return sandboxSetCmd(a.ctx, a.cl, a.conversationID, false, false)
}

// sandboxNoConversationNotice is the notice of /sandbox and /sandbox on with
// no conversation open. It names /sandbox off as a way to make one only where
// the engine has the feature forks, without which /sandbox off makes none.
func (a *App) sandboxNoConversationNotice() string {
	if a.cl.HelloHasFeature(wire.FeatureForks) {
		return sandboxNoConversation + "; /sandbox off makes one, and a submit does too; nothing sent"
	}
	return sandboxNoConversation + "; a submit makes one; nothing sent"
}

// sandboxReadForCommand reads the open conversation's state for /sandbox.
func sandboxReadForCommand(ctx context.Context, cl *client.Client, conv string) tea.Cmd {
	return func() tea.Msg {
		reply, err := cl.ConversationSandbox(ctx, conv)
		return sandboxCmdMsg{kind: sandboxRead, cl: cl, conv: conv, reply: reply, err: err}
	}
}

// sandboxSetCmd sets, or removes, the opt-out of conv.
func sandboxSetCmd(ctx context.Context, cl *client.Client, conv string, optOut, afterCreate bool) tea.Cmd {
	return func() tea.Msg {
		reply, err := cl.SetConversationSandbox(ctx, conv, optOut)
		return sandboxCmdMsg{kind: sandboxSet, cl: cl, conv: conv, optOut: optOut, afterCreate: afterCreate, reply: reply, err: err}
	}
}

// sandboxOff asks before it sends anything. With no conversation open it
// makes one on y, if the engine can, and then sets the opt-out.
func (a *App) sandboxOff() tea.Cmd {
	conv := a.conversationID
	if conv == "" && !a.cl.HelloHasFeature(wire.FeatureForks) {
		a.say(sandboxNeedsTurn)
		return nil
	}
	cl, opening := a.cl, a.opening
	a.ask(&question{
		lines: a.sandboxOffQuestion(conv == ""),
		yes: func(a *App) tea.Cmd {
			if a.cl != cl || a.opening != opening || a.conversationID != conv || !a.sandboxFeature() {
				a.say("/sandbox off: the conversation or the connection changed since the question; nothing sent")
				return nil
			}
			if conv != "" {
				return sandboxSetCmd(a.ctx, cl, conv, true, false)
			}
			return a.sandboxCreateCmd()
		},
		no: func(a *App) tea.Cmd {
			a.say("/sandbox off: nothing sent")
			return nil
		},
	})
	return nil
}

// sandboxOffQuestion is the question of /sandbox off. What it says of the
// roster it takes from the status reply of the present connection and from no
// snapshot, so it is the same while the status line carries sandbox: checking.
func (a *App) sandboxOffQuestion(creating bool) []string {
	lines := []string{"Take this conversation out of the sandbox?"}
	if creating {
		lines = append(lines, "There is no conversation yet: one is made first, then given the opt-out.")
	}
	lines = append(lines,
		"Its next turn runs unconfined: "+sandboxNoneConsequences,
		"Also: "+sandboxOtherConversations+".",
	)
	if line := a.runInstanceLine(); line != "" {
		lines = append(lines, line)
	}
	return append(lines, "y: set the opt-out · n or Esc: send nothing")
}

// runInstanceLine says what a server whose instance is "run" runs as, which
// the opt-out does not change, or is empty where the roster has none.
func (a *App) runInstanceLine() string {
	st := a.state.Status
	if st == nil {
		return ""
	}
	var names []string
	none := false
	for _, srv := range st.MCPServers {
		if srv.Instance == "run" {
			names = append(names, srv.Name)
			none = none || srv.UnconfinedLine != ""
		}
	}
	if len(names) == 0 {
		return ""
	}
	list := strings.Join(names, ", ")
	if none {
		return fmt.Sprintf("The opt-out does not change the shared server %s: the roster has sandbox = \"none\", so it is unconfined already.", list)
	}
	return fmt.Sprintf("The opt-out does not change the shared server %s: the roster has sandbox = \"required\", so it runs confined.", list)
}

// sandboxCreateCmd sends the conversation_create of /sandbox off, with the
// workspace the next submit would carry.
func (a *App) sandboxCreateCmd() tea.Cmd {
	cl, ctx, opening, ws := a.cl, a.ctx, a.opening, a.workDir
	return func() tea.Msg {
		req := wire.ConversationCreateRequest{CreationID: uuid.NewString(), Workspace: &ws}
		reply, err := cl.CreateConversation(ctx, req)
		return sandboxCreatedMsg{cl: cl, opening: opening, reply: reply, err: err}
	}
}

// onSandboxCreated opens the conversation /sandbox off made, with no turn,
// and sets the opt-out. The opening sends its ordinary read.
func (a *App) onSandboxCreated(msg sandboxCreatedMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		switch client.OutcomeOf(msg.err) {
		case client.OutcomeReply:
			a.say("/sandbox off: no conversation made: " + formatRefusal(msg.err) + "; nothing set")
		case client.OutcomeNeverSent:
			a.say("/sandbox off: the request to make a conversation was not sent; nothing made, nothing set")
		default:
			// The create may or may not have made one; it is not opened
			// here, and the opt-out is not set.
			a.say("/sandbox off: whether a conversation was made is not known: " + formatRefusal(msg.err) + "; the opt-out is not set; /conversations lists what exists")
		}
		return a, nil
	}
	if msg.cl != a.cl {
		a.say(fmt.Sprintf("/sandbox off: conversation %s was made, but the connection changed since; the opt-out is not set; /switch %s opens it", shortID(msg.reply.ConversationID), msg.reply.ConversationID))
		return a, nil
	}
	conv := msg.reply.ConversationID
	if a.opening != msg.opening || a.conversationID != "" {
		a.say(fmt.Sprintf("/sandbox off: conversation %s was made, but another is open now; the opt-out is not set; /switch %s opens it", shortID(conv), conv))
		return a, nil
	}
	a.openConversation(conv, nil)
	cmds := []tea.Cmd{a.beginScopeReadsCmd(), readNameCmd(a.ctx, a.cl, conv), a.readSandboxNow(), sandboxSetCmd(a.ctx, a.cl, conv, true, true)}
	return a, tea.Batch(cmds...)
}

// beginScopeReadsCmd reads the records of the open conversation's scope.
func (a *App) beginScopeReadsCmd() tea.Cmd {
	return tea.Batch(a.beginScopeReads()...)
}

// onSandboxCmd shows what a /sandbox request came to. The reply of a request
// is taken as a snapshot by the rule of seq, and what is shown is what that
// reply says. A refusal gives no snapshot and changes nothing held; where the
// set followed the opening of a conversation this command made, one more read
// is sent.
func (a *App) onSandboxCmd(msg sandboxCmdMsg) (tea.Model, tea.Cmd) {
	if msg.kind == sandboxSet && msg.err != nil && client.OutcomeOf(msg.err) != client.OutcomeReply {
		// What became of a set with no reply of its own is said whichever
		// connection is present now: the operator asked for it.
		a.say(sandboxSetUnanswered(msg))
		return a, nil
	}
	if msg.cl != a.cl {
		return a, nil
	}
	if msg.err != nil {
		reason := formatRefusal(msg.err)
		if msg.kind == sandboxRead {
			a.say("/sandbox: " + reason)
			return a, nil
		}
		verb := sandboxVerb(msg.optOut)
		if !msg.afterCreate {
			a.say(fmt.Sprintf("/sandbox %s: %s; the opt-out is as it was", verb, reason))
			return a, nil
		}
		a.say(fmt.Sprintf("conversation %s was made; this request did not set the opt-out: %s", shortID(msg.conv), reason))
		if msg.conv == a.conversationID {
			return a, a.readSandboxNow()
		}
		return a, nil
	}
	conv := msg.reply.ConversationID
	floor, seen := a.sandboxFloor[conv]
	stale := seen && msg.reply.Seq < floor
	if a.takeSandboxReply(msg.cl, msg.reply) {
		a.saySandboxState(describeSandbox(msg.kind, msg.optOut, msg.reply))
		return a, nil
	}
	if stale {
		a.saySuperseded(conv)
		return a, nil
	}
	// The reply is the newest seen of its conversation, which is not open
	// now: it is said of that conversation, and the status line, which is of
	// the open one, is not its.
	a.say(describeSandbox(msg.kind, msg.optOut, msg.reply) + "; that conversation is not open now")
	return a, nil
}

// saySuperseded is the notice of a reply that the rule of seq does not take,
// a newer state of conv having been handled. The reply is not shown as the
// state. What the notice says of the newer state is only what the TUI knows
// of it now: that conv is not open, that its state has not been read since,
// or the snapshot held, which it then describes.
func (a *App) saySuperseded(conv string) {
	head := fmt.Sprintf("/sandbox: the reply for conversation %s was superseded by a newer state and is not shown", shortID(conv))
	held := a.sandboxHeld()
	switch {
	case conv != a.conversationID:
		a.say(head + "; that conversation is not open now")
	case held == nil:
		a.say(head + "; the newer state has not been read yet")
	default:
		a.saySandboxState(head + "; the state held now: " + describeState(conv, held.OptOut, held.NextTurn, held.Permitted))
	}
}

// sandboxStateNotice is a /sandbox notice that describes the snapshot held
// when it was shown: its words, and that snapshot.
type sandboxStateNotice struct {
	line string
	conv string
	snap sandboxSnapshot
}

// saySandboxState shows line, which describes the snapshot held now, and
// keeps it as the notice that rests on that snapshot.
func (a *App) saySandboxState(line string) {
	a.say(line)
	a.sandboxShown = nil
	if held := a.sandboxHeld(); held != nil {
		a.sandboxShown = &sandboxStateNotice{line: line, conv: a.conversationID, snap: *held}
	}
}

// withdrawStaleSandboxNotice takes a /sandbox notice of the state off the
// screen once the snapshot it describes is no longer the one held (v26 delta,
// section 7: what the TUI draws of the state rests on the snapshot held). A
// snapshot dropped at a moment, one of other values, another conversation
// opened and a connection lost all withdraw it, so the screen never shows a
// command's account of a state beside a status line of another. A notice
// already replaced by another message is only forgotten.
func (a *App) withdrawStaleSandboxNotice() {
	n := a.sandboxShown
	if n == nil {
		return
	}
	if held := a.sandboxHeld(); held != nil && a.conversationID == n.conv && *held == n.snap {
		return
	}
	a.sandboxShown = nil
	switch {
	case a.refusal == n.line:
		a.refusal = ""
	case len(a.panel) == 1 && a.panel[0] == n.line:
		a.panel, a.panelRow = nil, 0
		if strings.HasPrefix(n.line, a.refusal) {
			a.refusal = ""
		}
	}
}

// sandboxVerb is the word after /sandbox of a set that asked for optOut.
func sandboxVerb(optOut bool) string {
	if optOut {
		return "off"
	}
	return "on"
}

// sandboxSetUnanswered is the notice of a set that got no reply of its own. A
// set never sent stored nothing. One that may have been sent may or may not
// have been stored (v26 delta, section 3), so the notice says neither; the
// state is read again by the ordinary moments, a connection made among them,
// and the status line shows what that read gives.
func sandboxSetUnanswered(msg sandboxCmdMsg) string {
	head := "/sandbox " + sandboxVerb(msg.optOut)
	if msg.afterCreate {
		head = fmt.Sprintf("conversation %s was made; %s", shortID(msg.conv), head)
	}
	if client.OutcomeOf(msg.err) == client.OutcomeNeverSent {
		return head + ": the request was not sent; the opt-out is as it was"
	}
	return head + ": no reply (" + formatRefusal(msg.err) + "); whether this request changed the opt-out is not known; the status line shows the state once it is read"
}

// describeSandbox is the notice of a reply: the stored opt-out, what the next
// turn would be recorded as, and what the roster permits.
func describeSandbox(kind sandboxKind, asked bool, r wire.ConversationSandboxReply) string {
	head := "/sandbox"
	if kind == sandboxSet {
		head += " " + sandboxVerb(asked)
	}
	return head + ": " + describeState(r.ConversationID, r.OptOut, r.NextTurn, r.Permitted)
}

// describeState says a conversation's stored opt-out, what its next turn
// would be recorded as, and what the roster permits.
func describeState(conv string, optOut bool, nextTurn string, permitted bool) string {
	state := "no opt-out stored"
	if optOut {
		state = "opt-out stored"
	}
	line := fmt.Sprintf("conversation %s: %s; the next turn would be recorded %s", shortID(conv), state, nextTurn)
	switch {
	case optOut && nextTurn == "required":
		line += "; the roster does not permit the opt-out, so its turns run sandboxed"
	case permitted:
		line += "; the roster permits opt-outs"
	default:
		line += "; the roster does not permit opt-outs"
	}
	return line
}
