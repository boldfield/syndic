package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func str(s string) *string { return &s }

// workspacesApp is an App with the list open and loaded with items, as the
// reply to the request sorts and fills it.
func workspacesApp(t *testing.T, items ...wire.WorkspaceItem) *App {
	t.Helper()
	a := offlineApp(t)
	a.workDir = "/ws/here"
	a.convEpoch++
	a.conv = &convChooser{sel: -1, epoch: a.convEpoch, workspaces: &workspaceList{}}
	a.Update(workspacesMsg{gen: a.gen, epoch: a.convEpoch, items: items})
	return a
}

func workspaceNames(a *App) []string {
	var out []string
	for _, it := range a.conv.workspaces.items {
		if it.Workspace == nil {
			out = append(out, "<nil>")
		} else {
			out = append(out, *it.Workspace)
		}
	}
	return out
}

// The sort itself is tested once, over one table, in internal/wire; this checks
// that the list draws in that order.
func TestWorkspacesListedInSortedOrder(t *testing.T) {
	a := workspacesApp(t,
		wire.WorkspaceItem{Workspace: nil, Conversations: 1},
		wire.WorkspaceItem{Workspace: str("/a"), Conversations: 1, LastSubmittedAt: str("2026-12-01T10:00:00.100Z")},
		wire.WorkspaceItem{Workspace: str("/z"), Conversations: 1, LastSubmittedAt: str("2026-12-01T10:00:00.900Z")},
		wire.WorkspaceItem{Workspace: str("/m"), Conversations: 1},
		wire.WorkspaceItem{Workspace: str("/same-b"), Conversations: 1, LastSubmittedAt: str("2026-12-01T09:00:00Z")},
		wire.WorkspaceItem{Workspace: nil, Conversations: 2, LastSubmittedAt: str("2026-12-01T09:00:00Z")},
		wire.WorkspaceItem{Workspace: str("/same-a"), Conversations: 1, LastSubmittedAt: str("2026-12-01T09:00:00Z")},
	)
	got := strings.Join(workspaceNames(a), " ")
	if want := "/z /a /same-a /same-b <nil> /m <nil>"; got != want {
		t.Fatalf("order %q, want %q", got, want)
	}
}

func TestWorkspacesRowsAndOwnDirectoryMark(t *testing.T) {
	a := workspacesApp(t,
		wire.WorkspaceItem{Workspace: str("/ws/here"), Conversations: 2, Running: true, LastSubmittedAt: str("2026-12-01T10:00:00Z")},
		wire.WorkspaceItem{Workspace: str("/ws/here/"), Conversations: 1},
		wire.WorkspaceItem{Workspace: nil, Conversations: 3},
	)
	v := ansi.Strip(a.View())
	for _, want := range []string{"* ", "2 conversations, running  /ws/here", "-  1 conversation  /ws/here/", "(no workspace)"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
	if n := strings.Count(v, "  * "); n != 1 {
		t.Errorf("%d marked rows, want 1:\n%s", n, v)
	}
}

func TestWorkspacesSafeTextOnOneRow(t *testing.T) {
	a := workspacesApp(t, wire.WorkspaceItem{Workspace: str("/a\nb\x1b[31mred"), Conversations: 1})
	row := a.workspaceRow(a.conv.workspaces.items[0])
	if strings.ContainsAny(row, "\n\x1b") {
		t.Fatalf("row %q holds a raw control character", row)
	}
	if !strings.Contains(row, `\x0a`) {
		t.Fatalf("row %q does not draw the line break as safe text", row)
	}
	if v := a.View(); strings.Contains(v, "\x1b[31m") {
		t.Fatalf("view holds the escape sequence:\n%q", v)
	}
}

func TestWorkspacesScrollAndClose(t *testing.T) {
	var items []wire.WorkspaceItem
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m", "n", "o", "p", "q", "r", "s", "t", "u", "v", "w", "x", "y", "z"} {
		items = append(items, wire.WorkspaceItem{Workspace: str("/w/" + n), Conversations: 1})
	}
	a := workspacesApp(t, items...)
	// firstRow is the workspace on the first row the view draws.
	firstRow := func() string {
		for _, line := range strings.Split(ansi.Strip(a.View()), "\n") {
			if i := strings.Index(line, "/w/"); i >= 0 {
				return line[i:]
			}
		}
		return ""
	}
	a.View()
	page := a.conv.workspaces.page
	if page < 4 || page >= len(items) {
		t.Fatalf("page %d does not suit %d items", page, len(items))
	}
	at := func(i int) string { return "/w/" + string(rune('a'+i)) }
	expect := func(after string, i int) {
		t.Helper()
		if got := firstRow(); got != at(i) {
			t.Fatalf("after %s the first row is %q, want %q", after, got, at(i))
		}
	}
	expect("opening", 0)
	press(a, tea.KeyMsg{Type: tea.KeyDown})
	expect("Down", 1)
	press(a, tea.KeyMsg{Type: tea.KeyUp})
	press(a, tea.KeyMsg{Type: tea.KeyUp})
	expect("Up above the top", 0)
	press(a, tea.KeyMsg{Type: tea.KeyPgDown})
	expect("PgDn", min(page, len(items)-page))
	for range 10 {
		press(a, tea.KeyMsg{Type: tea.KeyPgDown})
	}
	last := len(items) - page
	expect("PgDn to the end", last)
	if v := a.View(); !strings.Contains(v, at(len(items)-1)) {
		t.Fatalf("the last row is not shown:\n%s", v)
	}
	press(a, tea.KeyMsg{Type: tea.KeyDown})
	expect("Down at the bottom", last)
	press(a, tea.KeyMsg{Type: tea.KeyUp})
	expect("Up from the bottom", last-1)
	press(a, tea.KeyMsg{Type: tea.KeyPgUp})
	expect("PgUp from the row above the bottom", max(last-1-page, 0))
	for _, k := range []tea.KeyType{tea.KeyEsc, tea.KeyEnter} {
		a := workspacesApp(t, items...)
		press(a, tea.KeyMsg{Type: k})
		if a.conv != nil {
			t.Errorf("%v left the list open", k)
		}
	}
}

func TestWorkspacesHaveNoShortcutOrFilter(t *testing.T) {
	a := workspacesApp(t, wire.WorkspaceItem{Workspace: str("/a"), Conversations: 1})
	a.conversationID = "keep"
	for _, k := range []string{"n", "/", "x"} {
		if cmd := press(a, runesKey(k)); cmd != nil {
			t.Errorf("%q returned a command", k)
		}
	}
	if a.conv == nil || a.conversationID != "keep" || a.input.Value() != "" || a.conv.filtering || a.conv.filter != "" {
		t.Fatalf("a key acted: list %v, conversation %q, input %q", a.conv != nil, a.conversationID, a.input.Value())
	}
}

func TestWorkspacesEnterWithDraftSubmitsNothingAndKeepsDraft(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	typeRunes(a, "text")
	steps := len(a.undo.steps)
	a.conv = &convChooser{sel: -1, loaded: true, workspaces: &workspaceList{items: []wire.WorkspaceItem{{Workspace: str("/a"), Conversations: 1}}}}
	if cmd := press(a, tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
		t.Fatal("Enter returned a command")
	}
	wantHistory(t, a, "older")
	wantInput(t, a, "text")
	if a.conv != nil || len(a.undo.steps) != steps {
		t.Fatalf("list open %v, undo steps %d, want closed and %d", a.conv != nil, len(a.undo.steps), steps)
	}
	a.conv = &convChooser{sel: -1, loaded: true, workspaces: &workspaceList{}}
	for _, k := range []tea.KeyMsg{ctrlP, ctrlN, ctrlUnderscore} {
		press(a, k)
		wantInput(t, a, "text")
		if a.conv == nil || a.walk != nil {
			t.Fatalf("a history or undo key acted: list %v, walk %v", a.conv != nil, a.walk)
		}
	}
}

func TestWorkspacesCtrlCNeedsTwoPresses(t *testing.T) {
	a := workspacesApp(t, wire.WorkspaceItem{Workspace: str("/a"), Conversations: 1})
	a.state.CurrentTurn = "t-running"
	armOnce(t, a, keyCtrlC)
	if a.conv == nil {
		t.Fatal("the first Ctrl+C closed the list")
	}
	// The command is the quit itself, not a batch that also cancels the turn.
	if cmd := press(a, keyCtrlC); !isQuit(cmd) {
		t.Fatal("the second Ctrl+C did not detach")
	}
	if a.state.CurrentTurn != "t-running" {
		t.Fatalf("the second Ctrl+C touched the running turn: %q", a.state.CurrentTurn)
	}
	a = workspacesApp(t)
	a.input.SetValue("draft")
	if cmd := press(a, keyCtrlC); isQuit(cmd) || a.exitArmed || a.conv == nil || a.input.Value() != "" {
		t.Fatalf("over a draft: quit=%v armed=%v list=%v input=%q", isQuit(cmd), a.exitArmed, a.conv != nil, a.input.Value())
	}
}

func TestWorkspacesListedInHelpAndCommands(t *testing.T) {
	found := false
	for _, e := range commandEntries() {
		found = found || e.name == "workspaces"
	}
	if !found {
		t.Fatal("the command list lacks /workspaces")
	}
	if _, ok := commands["workspaces"]; !ok {
		t.Fatal("the command table lacks /workspaces")
	}
}

// Through the engine, by the path Enter takes: the list shows each workspace
// and marks the TUI's own.
func TestWorkspacesCommandThroughEngine(t *testing.T) {
	r := startConvRig(t, 2)
	submitElsewhere(t, r, "/ws/here", "mine")
	submitElsewhere(t, r, "/ws/other", "theirs")
	r.command("/workspaces", "/ws/here", "/ws/other", "1 conversation")
	v := ansi.Strip(r.app.View())
	for _, line := range strings.Split(v, "\n") {
		if strings.Contains(line, "/ws/here") != strings.Contains(line, "  * ") && strings.Contains(line, "/ws/") && !strings.Contains(line, "(* is") {
			t.Errorf("mark on the wrong row: %q", line)
		}
	}
	r.send(tea.KeyMsg{Type: tea.KeyEsc})
	if r.app.conv != nil {
		t.Fatal("Esc left the list open")
	}
}

func TestWorkspacesAgainstEngineWithoutTheFeature(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
		"author": {enginetest.Reply("a")}, "reviewer": {approve()},
	})
	paths := newPaths(t)
	srv := server.New(server.Options{Paths: paths, Engine: noFeaturesEngine{h.Engine}, Store: h.Store, Hub: h.Hub})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	sctx, scancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Serve(sctx); close(done) }()
	t.Cleanup(func() { scancel(); <-done; _ = srv.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d := &driver{t: t, app: NewApp(ctx, paths.Socket, WithWorkDir("/ws/here"), WithConversation("", nil)), msgs: make(chan tea.Msg, 1024)}
	d.app.Update(resizeMsg(80, 24))
	d.run(d.app.Init())
	d.until("connected", func(string) bool { return d.app.state.ConnState == ConnStateConnected })
	d.app.input.SetValue("/workspaces")
	if _, cmd := d.app.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
		t.Fatal("/workspaces sent a request")
	}
	if got := nameNotice(d.app); !strings.Contains(got, "engine does not support") || d.app.conv != nil {
		t.Fatalf("notice %q, list open %v", got, d.app.conv != nil)
	}
}

// Through the engine, by the path Enter takes: every workspace is listed, the
// one submitted to last first.
func TestWorkspacesCommandListsLatestFirst(t *testing.T) {
	r := startConvRig(t, 2)
	submitElsewhere(t, r, "/ws/first", "one")
	submitElsewhere(t, r, "/ws/second", "two")
	submitElsewhere(t, r, "/ws/third", "three")
	r.command("/workspaces", "/ws/first", "/ws/second", "/ws/third")
	v := ansi.Strip(r.app.View())
	i1, i2, i3 := strings.Index(v, "/ws/first"), strings.Index(v, "/ws/second"), strings.Index(v, "/ws/third")
	if i3 >= i2 || i2 >= i1 {
		t.Fatalf("not latest first:\n%s", v)
	}
}

// journalTurn writes a turn into a new conversation in workspace ws (nil: none)
// whose submission time is the text at, open or ended, and returns its id.
func journalTurn(t *testing.T, h *enginetest.Harness, ws *string, at string, open bool) string {
	t.Helper()
	var turn string
	err := h.Store.Tx(func(tx *journal.Tx) error {
		conv, err := tx.CreateConversation(ws)
		if err != nil {
			return err
		}
		run, _, err := tx.CreateRun([]byte(`{}`))
		if err != nil {
			return err
		}
		if turn, err = tx.CreateTurnWithConversation(run, "solo", nil, conv); err != nil {
			return err
		}
		if !open {
			return tx.EndTurn(turn, engine.StateIncomplete, "cancelled")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.DB.Conn().Exec(`UPDATE turns SET submitted_at = ? WHERE id = ?`, at, turn); err != nil {
		t.Fatal(err)
	}
	return turn
}

// rowOrder is the workspaces on the rows of the view, in the order drawn.
func rowOrder(view string) []string {
	var out []string
	for _, line := range strings.Split(ansi.Strip(view), "\n") {
		if i := strings.Index(line, "/o/"); i >= 0 {
			out = append(out, strings.Fields(line[i:])[0])
		} else if strings.Contains(line, "(no workspace)") {
			out = append(out, "<null>")
		}
	}
	return out
}

// Through the engine, by the path Enter takes, with submission times whose
// fractions are known: /o/z is later than /o/a within one second, two share an
// instant and go by their text, and the null entry is last at its instant.
func TestWorkspacesCommandOrdersByFractionThenTextNullLast(t *testing.T) {
	r := startConvRig(t, 1)
	journalTurn(t, r.h, str("/o/a"), "2026-12-01T11:00:00.100Z", false)
	journalTurn(t, r.h, str("/o/z"), "2026-12-01T11:00:00.250Z", false)
	journalTurn(t, r.h, str("/o/tie-b"), "2026-12-01T10:00:00.500Z", false)
	journalTurn(t, r.h, str("/o/tie-a"), "2026-12-01T10:00:00.500Z", false)
	journalTurn(t, r.h, nil, "2026-12-01T10:00:00.500Z", false)
	r.command("/workspaces", "/o/a", "/o/z", "/o/tie-a", "/o/tie-b", "(no workspace)")
	got := strings.Join(rowOrder(r.app.View()), " ")
	if want := "/o/z /o/a /o/tie-a /o/tie-b <null>"; got != want {
		t.Fatalf("rows %q, want %q", got, want)
	}
}

// Through the engine, by the path Enter takes: every page is read, a control
// character is drawn as safe text on one row, and the scroll keys move the list.
func TestWorkspacesCommandReadsEveryPageDrawsSafeTextAndScrolls(t *testing.T) {
	r := startConvRig(t, 1)
	const n = 130 // more than one page of the engine's listing
	for i := range n {
		journalTurn(t, r.h, str(fmt.Sprintf("/o/w%03d", i)), fmt.Sprintf("2026-12-01T09:%02d:%02dZ", i/60, i%60), false)
	}
	journalTurn(t, r.h, str("/o/a\nb\x1b[31mred"), "2026-12-01T12:00:00Z", false)
	r.command("/workspaces", "/o/w129")
	if got := len(r.app.conv.workspaces.items); got != n+1 {
		t.Fatalf("%d workspaces listed, want %d (not every page read)", got, n+1)
	}
	r.app.conv.workspaces.scroll = 0
	v := r.app.View()
	if strings.Contains(ansi.Strip(v), "\x1b") {
		t.Fatalf("raw control character in the view:\n%q", v)
	}
	var first string
	for _, line := range strings.Split(ansi.Strip(v), "\n") {
		if strings.Contains(line, `/o/a\x0a`) {
			first = line
		}
	}
	if first == "" || !strings.Contains(first, `\x1b[31mred`) {
		t.Fatalf("no one-row safe text line:\n%s", ansi.Strip(v))
	}
	top := rowOrder(v)[0]
	r.send(tea.KeyMsg{Type: tea.KeyPgDown})
	if after := rowOrder(r.app.View())[0]; after == top {
		t.Fatalf("PgDn did not move the list from %q", top)
	}
	r.send(tea.KeyMsg{Type: tea.KeyPgUp})
	if after := rowOrder(r.app.View())[0]; after != top {
		t.Fatalf("PgUp is at %q, want %q", after, top)
	}
	r.send(tea.KeyMsg{Type: tea.KeyEnter})
	if r.app.conv != nil {
		t.Fatal("Enter left the list open")
	}
}

// Through the engine: with the list open and a turn running, the first Ctrl+C
// leaves the list, the second detaches, and no turn is cancelled.
func TestWorkspacesCommandCtrlCDetachesWithoutCancelling(t *testing.T) {
	r := startConvRig(t, 1)
	turn := journalTurn(t, r.h, str("/o/run"), "2026-12-01T11:00:00Z", true)
	r.command("/workspaces", "/o/run")
	r.send(keyCtrlC)
	if r.app.conv == nil {
		t.Fatal("the first Ctrl+C closed the list")
	}
	cmd := press(r.app, keyCtrlC)
	if !isQuit(cmd) {
		t.Fatal("the second Ctrl+C did not detach")
	}
	var state *string
	if err := r.h.DB.Conn().QueryRow(`SELECT terminal_state FROM turns WHERE id = ?`, turn).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != nil {
		t.Fatalf("the running turn was ended: %q", *state)
	}
}
