package tui

import (
	"fmt"
	"sort"
	"time"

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
	epoch int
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
	a.convEpoch++
	a.conv = &convChooser{sel: -1, epoch: a.convEpoch, workspaces: &workspaceList{}}
	gen, epoch, cl, ctx := a.gen, a.convEpoch, a.cl, a.ctx
	return func() tea.Msg {
		var items []wire.WorkspaceItem
		cursor := ""
		for {
			reply, err := cl.Workspaces(ctx, cursor, wire.MaxConversationListSize)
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
	sortWorkspaceItems(msg.items)
	a.conv.loaded, a.conv.err, a.conv.workspaces.items = true, msg.err, msg.items
	return a, nil
}

// workspaceInstant parses an item's time; ok is false when it has none.
func workspaceInstant(item wire.WorkspaceItem) (time.Time, bool) {
	if item.LastSubmittedAt == nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, *item.LastSubmittedAt)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// sortWorkspaceItems orders by last submission as an instant, latest first;
// entries with no time last; among equals by workspace as bytes, the null
// entry last. The command line sorts the same way, in its own package.
func sortWorkspaceItems(items []wire.WorkspaceItem) {
	sort.SliceStable(items, func(i, j int) bool {
		ti, oki := workspaceInstant(items[i])
		tj, okj := workspaceInstant(items[j])
		if oki != okj {
			return oki
		}
		if oki && !ti.Equal(tj) {
			return ti.After(tj)
		}
		wi, wj := items[i].Workspace, items[j].Workspace
		if (wi == nil) != (wj == nil) {
			return wj == nil
		}
		if wi == nil {
			return false
		}
		return *wi < *wj
	})
}

// workspaceKey handles a key while the list of workspaces is open. It is
// read-only: there is nothing to choose, filter or start. Ctrl+C and Ctrl+D
// are not the list's.
func (a *App) workspaceKey(msg tea.KeyMsg) (tea.Model, tea.Cmd, bool) {
	w := a.conv.workspaces
	step := max(w.page, 1)
	switch msg.String() {
	case "ctrl+c", "ctrl+d":
		return nil, nil, false
	case "esc", "enter":
		a.closeConversations()
	case "up":
		w.scroll--
	case "down":
		w.scroll++
	case "pgup":
		w.scroll -= step
	case "pgdown":
		w.scroll += step
	}
	w.scroll = min(max(w.scroll, 0), max(len(w.items)-1, 0))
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
	return fmt.Sprintf("%s %s  %d %s%s  %s", mark, when, item.Conversations, noun, running, name)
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
		first := min(w.scroll, max(len(w.items)-body, 0))
		for i := first; i < len(w.items) && i < first+body; i++ {
			out = append(out, ansi.Truncate("  "+a.workspaceRow(w.items[i]), width, "…"))
		}
	}
	out = append(out, ansi.Truncate("↑ ↓ PgUp PgDn scroll · Enter or Esc close", width, "…"))
	if len(out) > rows && rows > 0 {
		out = append(out[:rows-1], out[len(out)-1])
	}
	return out
}
