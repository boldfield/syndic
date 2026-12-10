package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// hideReplyMsg carries what became of a /hide or /unhide request for one
// conversation. It says which opening of the chat and which connection sent
// the request, since the reply is judged against both when it is handled.
type hideReplyMsg struct {
	conv    string
	hide    bool // the request hid; false: it showed
	opening int  // the opening of the chat that sent it
	cl      *client.Client
	reply   wire.ConversationHiddenReply
	err     error
}

const hideUnsupported = "the engine does not support hiding"

func cmdHide(a *App, args []string) tea.Cmd   { return a.hideCommand("/hide", true, args) }
func cmdUnhide(a *App, args []string) tea.Cmd { return a.hideCommand("/unhide", false, args) }

// hideCommand hides or shows the open conversation. Before the first submit
// there is no conversation, and nothing is sent; so too when the connection's
// hello lacks the feature.
func (a *App) hideCommand(word string, hide bool, args []string) tea.Cmd {
	switch {
	case len(args) > 0:
		a.refusal = "usage: " + word
		return nil
	case a.cl == nil:
		a.refusal = "engine: not connected"
		return nil
	case !a.cl.HelloHasFeature(wire.FeatureConversationHidden):
		a.say(word + ": " + hideUnsupported)
		return nil
	case a.conversationID == "":
		verb := "hide"
		if !hide {
			verb = "show"
		}
		a.say(word + ": there is nothing to " + verb + " yet; the first submit creates a conversation")
		return nil
	}
	cl, ctx, conv, opening := a.cl, a.ctx, a.conversationID, a.opening
	return func() tea.Msg {
		return sendHidden(ctx, cl, conv, hide, opening)
	}
}

func sendHidden(ctx context.Context, cl *client.Client, conv string, hide bool, opening int) tea.Msg {
	reply, err := cl.SetConversationHidden(ctx, conv, hide)
	return hideReplyMsg{conv: conv, hide: hide, opening: opening, cl: cl, reply: reply, err: err}
}

// leaveInputs are what the decision to leave the open conversation after a
// /hide depends on.
type leaveInputs struct {
	hidden         bool // the reply says the conversation is hidden
	sameOpening    bool // the opening on screen is the one that sent the request
	sameConnection bool // the connection now is the one that sent it
	stale          bool // the reply's seq is lower than the highest seen: a state replaced
}

// leavesConversation says whether the reply to /hide takes the chat off the
// conversation, to an empty one that the next submit creates.
func leavesConversation(in leaveInputs) bool {
	return in.hidden && in.sameOpening && in.sameConnection && !in.stale
}

// noteHiddenSeq keeps the highest seq seen for the reply's conversation and
// says whether the reply is of a state already replaced. An answer from a
// connection other than the current one is neither counted nor judged: the
// numbers of two journals say nothing of each other.
func (a *App) noteHiddenSeq(cl *client.Client, reply wire.ConversationHiddenReply) (stale bool) {
	if cl == nil || cl != a.cl {
		return false
	}
	held, seen := a.hiddenSeqs[reply.ID]
	if seen && reply.Seq < held {
		return true
	}
	if a.hiddenSeqs == nil {
		a.hiddenSeqs = map[string]int64{}
	}
	a.hiddenSeqs[reply.ID] = reply.Seq
	return false
}

// runsOn says what is still running in the open conversation, to be named in
// the notice of leaving it: a turn and an apply each run on.
func (a *App) runsOn() string {
	var parts []string
	if turn := a.state.CurrentTurn; turn != "" && a.state.inScope(turn) && !isTerminalState(a.state.TurnState[turn]) {
		parts = append(parts, "turn "+shortID(turn))
	}
	for key, n := range a.commandsOut {
		turn, _, _ := strings.Cut(key, "\x00")
		if n > a.discardsOut[key] && a.state.inScope(turn) {
			parts = append(parts, "an apply of turn "+shortID(turn))
			break
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "; " + strings.Join(parts, " and ") + " there runs on"
}

// discardStarted counts a discard among the commands sent, so that an apply
// outstanding can be told from it.
func (a *App) discardStarted(turn, changeSet string) {
	if a.discardsOut == nil {
		a.discardsOut = map[string]int{}
	}
	a.discardsOut[commandKey(turn, changeSet)]++
}

// discardFinished uncounts one.
func (a *App) discardFinished(turn, changeSet string) {
	k := commandKey(turn, changeSet)
	if a.discardsOut[k] > 0 {
		a.discardsOut[k]--
	}
	if a.discardsOut[k] == 0 {
		delete(a.discardsOut, k)
	}
}

func (a *App) onHideReply(msg hideReplyMsg) (tea.Model, tea.Cmd) {
	word := "/unhide"
	if msg.hide {
		word = "/hide"
	}
	who := "conversation " + msg.conv
	if msg.err != nil {
		switch client.OutcomeOf(msg.err) {
		case client.OutcomeReply:
			a.say(word + ": " + who + ": " + formatRefusal(msg.err) + "; the conversation stays open")
		case client.OutcomeNeverSent:
			a.say(word + ": " + who + ": the request was not sent; nothing was changed")
		default:
			a.say(word + ": " + who + ": not known whether the conversation was changed; the change may still take effect, and it is not sent again")
		}
		return a, nil
	}
	reply := msg.reply
	sameConnection := msg.cl != nil && msg.cl == a.cl
	stale := a.noteHiddenSeq(msg.cl, reply)
	who = "conversation " + reply.ID
	if !msg.hide {
		switch {
		case stale:
			a.say(word + ": " + who + ": the state has changed since")
		case reply.Hidden:
			a.say(word + ": " + who + " is hidden")
		default:
			a.say(word + ": " + who + " is shown")
		}
		return a, nil
	}
	leave := leavesConversation(leaveInputs{
		hidden:         reply.Hidden,
		sameOpening:    msg.opening == a.opening && reply.ID == a.conversationID,
		sameConnection: sameConnection,
		stale:          stale,
	})
	switch {
	case leave:
		running := a.runsOn()
		a.openConversation("", nil)
		a.say(fmt.Sprintf("/hide: %s is hidden; open it again with /switch %s%s", who, reply.ID, running))
	case stale:
		a.say(word + ": " + who + ": the state has changed since; the screen stays")
	case reply.Hidden:
		a.say(word + ": " + who + " is hidden; open it again with /switch " + reply.ID)
	default:
		a.say(word + ": " + who + " is not hidden")
	}
	return a, nil
}
