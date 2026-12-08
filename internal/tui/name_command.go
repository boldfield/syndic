package tui

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

const nameCommandWord = "/name"

// nameClearArg is the argument that removes a name.
const nameClearArg = "--clear"

// nameAction is what a /name asks of the engine.
type nameAction int

const (
	nameShow nameAction = iota
	nameSet
	nameClear
)

// nameArgument recognises the command: the input is "/name" alone or
// "/name" and a U+0020 space. The argument is what follows the run of spaces,
// taken from the input as it stands. Anything else that begins with the word,
// a line break straight after it included, is not this command.
func nameArgument(line string) (arg string, ok bool) {
	rest, found := strings.CutPrefix(line, nameCommandWord)
	if !found || (rest != "" && rest[0] != ' ') {
		return "", false
	}
	return strings.TrimLeft(rest, " "), true
}

// cmdNameUnrecognised is the table's entry for /name, which keeps it in the
// command list and /help. dispatch hands the recognised forms to cmdName
// before the table is looked at, so a form that reaches this is not the
// command.
func cmdNameUnrecognised(a *App, _ []string) tea.Cmd {
	a.refusal = "unknown command: " + nameCommandWord + " (try /help)"
	return nil
}

// nameReplyMsg carries what became of a /name request for one conversation.
// A reply is judged by its id and seq alone, whichever opening sent it.
type nameReplyMsg struct {
	conv     string
	action   nameAction
	reply    wire.ConversationNameReply
	err      error
	tooLarge bool           // the request was not sent: it does not fit a frame
	cl       *client.Client // the connection the request was sent on
}

// cmdName shows, sets or removes the open conversation's name. arg is the
// argument as the input holds it, after the spaces that follow the word.
func cmdName(a *App, arg string) tea.Cmd {
	switch {
	case a.cl == nil:
		a.refusal = "engine: not connected"
		return nil
	case a.conversationID == "":
		a.say("/name: there is no conversation yet; the first submit creates it")
		return nil
	case !a.cl.HelloHasFeature(wire.FeatureConversationNames):
		a.say("/name: the engine does not support conversation names")
		return nil
	}
	action := nameSet
	switch {
	case arg == "":
		action = nameShow
	case strings.TrimRight(arg, " ") == nameClearArg:
		action, arg = nameClear, ""
	}
	cl, ctx, conv := a.cl, a.ctx, a.conversationID
	return func() tea.Msg {
		return sendNameRequest(ctx, cl, conv, action, arg)
	}
}

// sendNameRequest sends the request for action and reports what became of it.
// A name is sent exactly as given; the request is sized as it will be written,
// with the id it will carry, and one that does not fit is not sent.
func sendNameRequest(ctx context.Context, cl *client.Client, conv string, action nameAction, name string) tea.Msg {
	msg := nameReplyMsg{conv: conv, action: action, cl: cl}
	if action == nameShow {
		msg.reply, msg.err = cl.ConversationName(ctx, conv)
		return msg
	}
	prepared, err := cl.Prepare(wire.RequestConversationName, wire.ConversationNameRequest{ID: conv, Name: &name})
	if err != nil {
		msg.err = err
		return msg
	}
	if !prepared.Fits() {
		prepared.Drop()
		msg.tooLarge = true
		return msg
	}
	body, err := prepared.Send(ctx)
	if err != nil {
		msg.err = err
		return msg
	}
	if err := json.Unmarshal(body, &msg.reply); err != nil {
		msg.err = err
	}
	return msg
}

// onNameReply applies a reply by the rule for which name the TUI shows and
// says what happened. A reply for a conversation that is not open shows no
// notice; a refusal is shown wherever the operator is.
func (a *App) onNameReply(msg nameReplyMsg) (tea.Model, tea.Cmd) {
	who := "conversation " + shortID(msg.conv)
	switch {
	case msg.tooLarge:
		a.say("/name: the name is too long to send; nothing was changed")
		return a, nil
	case msg.err != nil:
		switch client.OutcomeOf(msg.err) {
		case client.OutcomeReply:
			a.say("/name: " + who + ": " + formatRefusal(msg.err))
		case client.OutcomeNeverSent:
			a.say("/name: " + who + ": the request was not sent; nothing was changed")
		default:
			if msg.action != nameShow {
				return a, a.onNameUnknown(msg)
			} else {
				a.say("/name: " + who + ": the name could not be read")
			}
		}
		return a, nil
	}
	reply := msg.reply
	held := a.nameSeqs[reply.ID]
	_, seen := a.nameSeqs[reply.ID]
	a.applyConversationName(reply)
	if reply.ID == "" || reply.ID != a.conversationID {
		return a, nil
	}
	who = "conversation " + shortID(reply.ID)
	switch {
	case seen && reply.Seq < held && !a.convNameKnown:
		a.say("/name: " + who + ": the name has changed since")
	case a.convName == nil || *a.convName == "":
		if msg.action == nameShow {
			a.say("/name: " + who + " has no name")
		} else {
			a.say("/name: " + who + " has no name now")
		}
	case msg.action == nameShow:
		a.say("/name: " + who + " is named " + safeLine(*a.convName))
	default:
		a.say("/name: " + who + " is now named " + safeLine(*a.convName))
	}
	return a, nil
}

// onNameUnknown handles a change that had no reply of its own: the
// connection ended with none, or the TUI gave it up and it may have been
// sent. It is never sent again. The name is read once the TUI is connected
// again, by the hello of that connection.
func (a *App) onNameUnknown(msg nameReplyMsg) tea.Cmd {
	who := "conversation " + shortID(msg.conv)
	if a.cl == nil || a.cl == msg.cl {
		a.nameUnknown = append(a.nameUnknown, msg.conv)
		a.say("/name: " + who + ": not known whether the name was changed; the change may still take effect")
		return nil
	}
	if !a.cl.HelloHasFeature(wire.FeatureConversationNames) {
		a.say("/name: " + who + ": not known whether the name was changed; could not read the name")
		return nil
	}
	a.say("/name: " + who + ": not known whether the name was changed; the change may still take effect")
	return readNameCmd(a.ctx, a.cl, msg.conv)
}

// afterReconnectNames is what a new connection owes the names: the read for
// each change left with no answer on an earlier connection, and the notice
// for what the connection's engine cannot do. The reopening's own read is
// made by the caller, so the open conversation is not read twice.
func (a *App) afterReconnectNames() []tea.Cmd {
	pending := a.nameUnknown
	a.nameUnknown = nil
	if a.cl.HelloHasFeature(wire.FeatureConversationNames) {
		var cmds []tea.Cmd
		for i, conv := range pending {
			if conv != a.conversationID && !slices.Contains(pending[:i], conv) {
				cmds = append(cmds, readNameCmd(a.ctx, a.cl, conv))
			}
		}
		return cmds
	}
	var lines []string
	if len(pending) > 0 {
		lines = append(lines, "could not read the name; it is still not known whether it was changed")
	}
	if a.convNameKnown && a.convName != nil && *a.convName != "" {
		lines = append(lines, "the name on screen could not be refreshed")
	}
	if len(lines) > 0 {
		a.say("/name: " + strings.Join(lines, "; "))
	}
	return nil
}
