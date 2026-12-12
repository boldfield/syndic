package tui

import (
	"fmt"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// workspaceList is the state of the open /workspaces list, held in the
// conversation chooser's place so every rule about what a key does while the
// chooser has the keyboard holds for it too.
type workspaceList struct {
	items  []wire.WorkspaceItem
	scroll int // index of the first row drawn
	page   int // rows the last drawing had room for
}

// workspacesMsg carries the list /workspaces asked for.
type workspacesMsg struct {
	gen   int
	epoch int // the number of the reading that asked
	items []wire.WorkspaceItem
	err   error
}

// cmdWorkspaces opens the list of workspaces and reads every page of it.
func cmdWorkspaces(a *App, _ []string) tea.Cmd {
	switch {
	case a.cl == nil:
		a.refusal = "engine: not connected"
		return nil
	case !a.cl.HelloHasFeature(wire.FeatureWorkspaces):
		a.say("/workspaces: the engine does not support workspaces")
		return nil
	}
	a.cancelSearch()
	a.conv = &convChooser{sel: -1, workspaces: &workspaceList{}}
	return a.readWorkspaces()
}

// readWorkspaces starts a new reading of the open list, in the kind it has,
// from the first page. Every reading has its own number, so a reply of an
// earlier one is not drawn.
func (a *App) readWorkspaces() tea.Cmd {
	a.convEpoch++
	c := a.conv
	c.epoch = a.convEpoch
	c.loaded, c.err, c.workspaces.items, c.workspaces.scroll = false, nil, nil, 0
	gen, epoch, cl, ctx, inclusive := a.gen, a.convEpoch, a.cl, a.ctx, c.inclusive
	return func() tea.Msg {
		var items []wire.WorkspaceItem
		cursor := ""
		for {
			reply, err := cl.Workspaces(ctx, cursor, wire.MaxConversationListSize, inclusive)
			if err != nil {
				return workspacesMsg{gen: gen, epoch: epoch, err: err}
			}
			items = append(items, reply.Items...)
			if reply.NextCursor == nil || *reply.NextCursor == "" {
				break
			}
			cursor = *reply.NextCursor
		}
		return workspacesMsg{gen: gen, epoch: epoch, items: items}
	}
}

// onWorkspaces fills the list once. A list closed meanwhile stays closed, and a
// reply to an earlier opening is dropped.
func (a *App) onWorkspaces(msg workspacesMsg) (tea.Model, tea.Cmd) {
	if msg.gen != a.gen || a.conv == nil || a.conv.workspaces == nil || a.conv.loaded || msg.epoch != a.conv.epoch {
		return a, nil
	}
	wire.SortWorkspaces(msg.items)
	a.conv.loaded, a.conv.err, a.conv.workspaces.items = true, msg.err, msg.items
	return a, nil
}

// workspaceKey handles a key while the list of workspaces is open. It is
// read-only: there is nothing to choose, filter or start; h is its one key
// besides scrolling. Ctrl+C and Ctrl+D
// are not the list's.
func (a *App) workspaceKey(msg tea.KeyMsg) (tea.Model, tea.Cmd, bool) {
	w := a.conv.workspaces
	step := max(w.page, 1)
	switch msg.String() {
	case "ctrl+c", "ctrl+d":
		return nil, nil, false
	case "esc", "enter":
		a.closeConversations()
	case "h":
		if msg.Type != tea.KeyRunes || msg.Paste {
			return a, nil, true
		}
		if a.cl == nil || !a.cl.HelloHasFeature(wire.FeatureConversationHidden) {
			a.say("h: " + hideUnsupported)
			return a, nil, true
		}
		a.conv.inclusive = !a.conv.inclusive
		return a, a.readWorkspaces(), true
	case "up":
		w.scroll--
	case "down":
		w.scroll++
	case "pgup":
		w.scroll -= step
	case "pgdown":
		w.scroll += step
	}
	w.scroll = min(max(w.scroll, 0), max(len(w.items)-step, 0))
	return a, nil, true
}

// workspaceRow is one workspace on one row: time, count, whether a turn is
// running, and the workspace as safe text, with the TUI's own directory marked.
func (a *App) workspaceRow(item wire.WorkspaceItem) string {
	mark := " "
	if item.Workspace != nil && *item.Workspace == a.workDir {
		mark = "*"
	}
	when := "-"
	if item.LastSubmittedAt != nil {
		when = activity(*item.LastSubmittedAt)
	}
	running := ""
	if item.Running {
		running = ", running"
	}
	name := "(no workspace)"
	if item.Workspace != nil {
		name = safeLine(*item.Workspace)
	}
	noun := "conversations"
	if item.Conversations == 1 {
		noun = "conversation"
	}
	hidden := ""
	if a.conv != nil && a.conv.inclusive && item.HiddenConversations != nil && *item.HiddenConversations > 0 {
		hidden = fmt.Sprintf(", %d hidden", *item.HiddenConversations)
	}
	return fmt.Sprintf("%s %s  %d %s%s%s  %s", mark, when, item.Conversations, noun, hidden, running, name)
}

// workspaceLines draws the list in at most rows lines of width: a title, a
// window of the rows from the scroll position, and the keys.
func (a *App) workspaceLines(rows, width int) []string {
	c, w := a.conv, a.conv.workspaces
	width = max(width, 1)
	out := []string{ansi.Truncate("workspaces, latest activity first (* is "+safeLine(a.workDir)+"):", width, "…")}
	body := max(rows-2, 0)
	w.page = body
	switch {
	case c.err != nil:
		out = append(out, ansi.Truncate("  "+formatRefusal(c.err), width, "…"))
	case !c.loaded:
		out = append(out, "  loading…")
	case len(w.items) == 0:
		out = append(out, "  no workspaces")
	default:
		first := w.scroll
		for i := first; i < len(w.items) && i < first+body; i++ {
			out = append(out, ansi.Truncate("  "+a.workspaceRow(w.items[i]), width, "…"))
		}
	}
	out = append(out, ansi.Truncate("↑ ↓ PgUp PgDn scroll · h hidden · Enter or Esc close", width, "…"))
	if len(out) > rows && rows > 0 {
		out = append(out[:rows-1], out[len(out)-1])
	}
	return out
}
