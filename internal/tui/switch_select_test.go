package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// namedHere makes a conversation of /ws/here named name, and does not open it.
func namedHere(t *testing.T, r *convRig, input, name string) string {
	t.Helper()
	return namedElsewhere(t, r, input, name)
}

func (r *convRig) wantOpen(id string) {
	r.t.Helper()
	r.until("conversation "+id[:8]+" to open", func(string) bool { return r.app.conversationID == id })
}

func TestSwitchByNameOpensIt(t *testing.T) {
	r := startConvRig(t, 4)
	fix := namedHere(t, r, "one", "fix")
	spaced := namedHere(t, r, "two", "a  b")
	r.typeLine("/switch fix")
	r.wantOpen(fix)
	r.typeLine("/switch a  b")
	r.wantOpen(spaced)
	r.typeLine("/switch fix  ")
	r.wantOpen(fix)
}

func TestSwitchWithNothingIsTheUsageRefusal(t *testing.T) {
	r := startConvRig(t, 1)
	for _, line := range []string{"/switch", "/switch   "} {
		r.typeLine(line)
		if !strings.Contains(r.app.refusal, "usage: /switch <id or name>") {
			t.Errorf("%q: refusal = %q, want the usage text", line, r.app.refusal)
		}
	}
}

// A line break, a tab or U+00A0 at either end of a full id is white space, and
// the id is opened, with the feature and, below, without it.
func TestSwitchIDWithOtherWhiteSpace(t *testing.T) {
	r := startConvRig(t, 4)
	id := namedHere(t, r, "one", "n")
	other := namedHere(t, r, "two", id+" ")
	if other == id {
		t.Fatal("same conversation")
	}
	for _, sp := range []string{"\n", "\t", " "} {
		for _, line := range []string{"/switch " + id + sp, "/switch " + sp + id} {
			r.app.openConversation("", nil)
			r.run(dispatch(r.app, line))
			r.wantOpen(id)
		}
	}
}

func TestSwitchWithoutTheFeatureReadsWordsAsBefore(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
		"author": {enginetest.Reply("a"), enginetest.Reply("b"), enginetest.Reply("c")}, "reviewer": {approve(), approve(), approve()},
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
	r := &driver{t: t, app: NewApp(ctx, paths.Socket, WithWorkDir("/ws/here"), WithConversation("", nil)), msgs: make(chan tea.Msg, 1024)}
	r.app.Update(resizeMsg(80, 24))
	r.run(r.app.Init())
	r.until("connected", func(string) bool { return r.app.state.ConnState == ConnStateConnected })

	reply, err := dial(t, paths).Submit(ctx, wire.SubmitRequest{SubmissionID: "nf", Input: "hi", Workspace: "/ws/here"})
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(reply.TurnID, engine.StateApproved)
	id := reply.ConversationID
	if _, err := dial(t, paths).SetConversationName(ctx, id, "fix"); err != nil {
		t.Fatal(err)
	}
	r.typeLine("/switch a b")
	if !strings.Contains(r.app.refusal, "usage: /switch") {
		t.Errorf("refusal = %q, want usage", r.app.refusal)
	}
	r.typeLine("/switch fix")
	r.until("not_found", func(v string) bool { return strings.Contains(v, "not_found") })
	if r.app.conversationID == id {
		t.Error("a name was matched without the feature")
	}
	r.run(dispatch(r.app, "/switch "+id[:8]+"\u00a0"))
	r.until("the prefix opens", func(string) bool { return r.app.conversationID == id })
}

func TestSwitchNotConnected(t *testing.T) {
	a := offlineApp(t)
	for line, want := range map[string]string{"/switch a b": "usage: /switch", "/switch x": "engine: not connected", "/switch": "usage: /switch"} {
		a.refusal = ""
		if cmd := dispatch(a, line); cmd != nil {
			t.Errorf("%q built a command", line)
		}
		if !strings.Contains(a.refusal, want) {
			t.Errorf("%q: refusal = %q, want %q", line, a.refusal, want)
		}
	}
}

// A selector one byte over the frame bound is not sent and the connection stays usable.
func TestSwitchSelectorTooLongToSend(t *testing.T) {
	r := startConvRig(t, 2)
	id := namedHere(t, r, "one", "fix")
	probe, err := r.app.cl.PrepareConversationSelect("", r.app.workDir)
	if err != nil {
		t.Fatal(err)
	}
	probe.Drop()
	room := wire.MaxFrameBytes - probe.Size()
	r.typeLine("/switch " + strings.Repeat("x", room+1))
	r.until("the notice", func(v string) bool { return strings.Contains(v, "selector is too long to send") })
	if r.app.conversationID == id {
		t.Fatal("opened")
	}
	r.typeLine("/switch fix")
	r.wantOpen(id)
	// One byte shorter is sent, and answered.
	r.typeLine("/switch " + strings.Repeat("x", room-1))
	r.until("not_found", func(v string) bool { return strings.Contains(v, "not_found") })
}

// A row of the list opens by its full id, with no lookup.
func TestListRowOpensDirectly(t *testing.T) {
	r := startConvRig(t, 2)
	id := namedHere(t, r, "one", "row")
	r.command("/conversations", "conversations in /ws/here", "row")
	for r.app.conv.visible()[r.app.conv.sel].ID != id {
		r.send(tea.KeyMsg{Type: tea.KeyDown})
	}
	r.send(tea.KeyMsg{Type: tea.KeyEnter})
	r.wantOpen(id)
}
