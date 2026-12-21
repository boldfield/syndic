package tui

import (
	"context"
	"fmt"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// forkMark is what the TUI keeps of the open conversation being a child
// (v24 delta, section 3): where it was forked, how many turns it inherits,
// and the parent's name once it has been read.
type forkMark struct {
	parent    wire.ConversationParent
	inherited int
	name      *string // the parent's name, when it has one
	nameSeq   int64   // the seq of the reply name came from
	nameSeen  bool
}

// setFork keeps the fork point of the conversation just opened, or nothing
// for a root.
func (a *App) setFork(parent *wire.ConversationParent, inherited *int) {
	a.fork = nil
	if parent == nil || a.conversationID == "" {
		return
	}
	f := &forkMark{parent: *parent}
	if inherited != nil {
		f.inherited = *inherited
	}
	a.fork = f
}

// WithFork records, for the conversation WithConversation opens, that it is a
// child: the parent and fork point and the count of inherited turns, as the
// conversation reply gave them. It is applied after WithConversation.
func WithFork(parent *wire.ConversationParent, inherited *int) Option {
	return func(a *App) { a.setFork(parent, inherited) }
}

// forkParentNameMsg carries the reply to a read of the parent's name.
type forkParentNameMsg struct {
	opening int
	reply   wire.ConversationNameReply
	err     error
}

// readForkParentNameCmd reads the open child's parent's name, when the
// connection's hello has the feature.
func (a *App) readForkParentNameCmd() tea.Cmd {
	if a.fork == nil || a.cl == nil || !a.cl.HelloHasFeature(wire.FeatureConversationNames) {
		return nil
	}
	return readParentName(a.ctx, a.cl, a.opening, a.fork.parent.ConversationID)
}

func readParentName(ctx context.Context, cl *client.Client, opening int, id string) tea.Cmd {
	return func() tea.Msg {
		reply, err := cl.ConversationName(ctx, id)
		return forkParentNameMsg{opening: opening, reply: reply, err: err}
	}
}

func (a *App) onForkParentName(msg forkParentNameMsg) (tea.Model, tea.Cmd) {
	f := a.fork
	if msg.err != nil || f == nil || msg.opening != a.opening || msg.reply.ID != f.parent.ConversationID {
		return a, nil
	}
	if f.nameSeen && msg.reply.Seq < f.nameSeq {
		return a, nil
	}
	f.name, f.nameSeq, f.nameSeen = msg.reply.Name, msg.reply.Seq, true
	return a, nil
}

// forkRow is the chat's fork row, as the chat is given it.
type forkRow struct {
	text  string // raw engine text, escaped where it is drawn
	plain bool   // drawn without the dim role
}

// forkRowIn is the fork row of the open conversation, or nil for a root.
func (a *App) forkRowIn() *forkRow {
	f := a.fork
	if f == nil {
		return nil
	}
	who := shortID(f.parent.ConversationID)
	if f.name != nil && *f.name != "" {
		who = safeLine(*f.name)
	}
	return &forkRow{
		text: fmt.Sprintf("forked from %s at turn %s · %d earlier turns are part of this conversation and are not shown here",
			who, shortID(f.parent.TurnID), f.inherited),
		plain: a.plainMode(),
	}
}

// forkItem is the item id of the fork row's rows.
const forkItem = "fork"

// forkRows is the fork row wrapped to width, one item of the chat.
func forkRows(fr *forkRow, width int) ([]string, []FollowRow) {
	lines := SafeTextWithPrefix(fr.text, width)
	rows := make([]FollowRow, 0, len(lines))
	char := 0
	for i, l := range lines {
		n := max(rowChars(l), 1)
		rows = append(rows, FollowRow{Item: forkItem, Char: char, End: char + n})
		char += n
		if !fr.plain {
			lines[i] = dimmed.Render(l)
		}
	}
	return lines, rows
}
