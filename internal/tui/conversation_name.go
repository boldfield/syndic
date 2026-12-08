package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// conversationNameMsg carries the reply to a read of a conversation's name.
// A reply that failed is dropped: nothing in the TUI depends on it yet.
type conversationNameMsg struct {
	reply wire.ConversationNameReply
	err   error
}

// readNameCmd reads the name of the conversation id when the connection's
// hello has the feature, and sends nothing otherwise.
func readNameCmd(ctx context.Context, cl *client.Client, id string) tea.Cmd {
	if id == "" || cl == nil || !cl.HelloHasFeature(wire.FeatureConversationNames) {
		return nil
	}
	return func() tea.Msg {
		reply, err := cl.ConversationName(ctx, id)
		return conversationNameMsg{reply: reply, err: err}
	}
}

// applyConversationName keeps the highest seq seen for the reply's
// conversation, and shows the name only when that conversation is the open
// one and the seq is not lower than the one held before this reply.
func (a *App) applyConversationName(reply wire.ConversationNameReply) {
	held, seen := a.nameSeqs[reply.ID]
	if seen && reply.Seq < held {
		return
	}
	if a.nameSeqs == nil {
		a.nameSeqs = map[string]int64{}
	}
	a.nameSeqs[reply.ID] = reply.Seq
	if reply.ID != "" && reply.ID == a.conversationID {
		a.convName = reply.Name
		a.convNameKnown = true
	}
}

func (a *App) onConversationName(msg conversationNameMsg) (tea.Model, tea.Cmd) {
	if msg.err == nil {
		a.applyConversationName(msg.reply)
	}
	return a, nil
}

// conversationLine is the chat's first line: the conversation header with
// the name after the id, and info flush at the right. The room the header
// without a name leaves for info is set aside before the name is fitted.
func (a *App) conversationLine(w int, info string) string {
	base := a.conversationHeader()
	if a.conversationID == "" || a.convName == nil || *a.convName == "" {
		return withScrollInfo(base, w, info)
	}
	name := safeLine(*a.convName)
	id := shortID(a.conversationID)
	prefix := "conversation " + id
	rest := strings.TrimPrefix(base, prefix)
	room := w - ansi.StringWidth(base)
	if gap := room - ansi.StringWidth(info); gap >= 1 {
		room = gap - 1 // the right-hand part keeps its place, with one cell between
	}
	room-- // the space before the name
	switch {
	case room >= ansi.StringWidth(name):
	case room >= 1:
		name = ansi.Truncate(name, room, "…")
	default:
		return withScrollInfo(base, w, info)
	}
	return withScrollInfo(fmt.Sprintf("%s %s%s", prefix, name, rest), w, info)
}
