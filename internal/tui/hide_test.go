package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// hideNotice is what the last command said, as it was said before it wraps.
func hideNotice(a *App) string { return a.refusal + " " + strings.Join(a.panel, " ") }

// enterHide types the line and presses Enter, runs the request it started to
// its reply and holds the reply: the App has not handled it.
func enterHide(t *testing.T, r *convRig, line string) hideReplyMsg {
	t.Helper()
	r.app.input.SetValue(line)
	_, cmd := r.app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("%q sent no request; it said %q", line, hideNotice(r.app))
	}
	// The key may start other work with the request; take the request's reply.
	var msg hideReplyMsg
	found := false
	var visit func(tea.Cmd)
	visit = func(c tea.Cmd) {
		if c == nil {
			return
		}
		switch m := c().(type) {
		case hideReplyMsg:
			msg, found = m, true
		case tea.BatchMsg:
			for _, sub := range m {
				visit(sub)
			}
		}
	}
	visit(cmd)
	if !found {
		t.Fatalf("%q did not make a hide request", line)
	}
	return msg
}

// enterNothing presses Enter on the line and wants no request to be made.
func enterNothing(t *testing.T, a *App, line string) string {
	t.Helper()
	a.refusal, a.panel = "", nil
	a.input.SetValue(line)
	if _, cmd := a.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
		t.Fatalf("%q sent a request", line)
	}
	return hideNotice(a)
}

func storedHidden(t *testing.T, r *convRig, id string) bool {
	t.Helper()
	reply, err := dial(t, r.paths).ConversationHidden(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return reply.Hidden
}

func (r *convRig) handle(msg tea.Msg) { r.app.Update(msg) }

func TestHideBeforeTheFirstSubmitSendsNothing(t *testing.T) {
	r := startConvRig(t, 1)
	for _, line := range []string{"/hide", "/unhide"} {
		if got := enterNothing(t, r.app, line); !strings.Contains(got, "nothing to") {
			t.Fatalf("%q said %q", line, got)
		}
	}
	r.command("/new", "new conversation")
	for _, line := range []string{"/hide", "/unhide"} {
		if got := enterNothing(t, r.app, line); !strings.Contains(got, "nothing to") {
			t.Fatalf("after /new, %q said %q", line, got)
		}
	}
}

// /hide, by the path a key press takes: the request goes out, and on the reply
// the screen holds an empty conversation that the next submit creates, the
// notice names the id, the steps of undo are gone and the input history stays.
func TestHideLeavesTheConversation(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	msg := enterHide(t, r, "/hide")
	r.app.undo.push(inputState{})
	if len(r.app.undo.steps) == 0 {
		t.Fatal("no step of undo to end")
	}
	r.handle(msg)
	if r.app.conversationID != "" {
		t.Fatal("the screen did not leave the conversation")
	}
	if got := hideNotice(r.app); !strings.Contains(got, id) || !strings.Contains(got, "/switch") {
		t.Fatalf("the notice %q does not name %s and /switch", got, id)
	}
	if !storedHidden(t, r, id) {
		t.Fatal("the engine does not hold the conversation as hidden")
	}
	if len(r.app.undo.steps) != 0 {
		t.Fatal("the steps of undo were kept")
	}
	if !slices.Contains(r.app.history.entries, "/hide") {
		t.Fatal("the input history lost /hide")
	}
	if r.app.state.Scope == nil || r.app.state.Scope.ConversationID != "" {
		t.Fatalf("the scope is %#v, want an empty conversation", r.app.state.Scope)
	}
}

// What runs there runs on, and the notice names each cause on its own: a turn
// running, an apply outstanding; a discard outstanding is not an apply.
func TestHideNoticeSaysWhatRunsOn(t *testing.T) {
	turn := "turn-open-0001"
	for name, c := range map[string]struct {
		running, apply, discard bool
		has, hasNot             []string
	}{
		"a turn":    {running: true, has: []string{"turn turn-ope", "runs on"}, hasNot: []string{"apply"}},
		"an apply":  {apply: true, has: []string{"an apply of turn turn-ope", "runs on"}, hasNot: []string{"; turn "}},
		"a discard": {discard: true, hasNot: []string{"apply", "runs on"}},
		"nothing":   {hasNot: []string{"apply", "runs on"}},
	} {
		r := startConvRig(t, 1)
		id := openedConversation(t, r, "hello")
		r.app.state.Scope.add(turn)
		if c.running {
			r.app.state.CurrentTurn = turn
			r.app.state.TurnState[turn] = engine.StateSubmitted
		}
		if c.apply || c.discard {
			r.app.commandStarted(turn, "cs1")
		}
		if c.discard {
			r.app.discardStarted(turn, "cs1")
		}
		msg := enterHide(t, r, "/hide")
		r.handle(msg)
		got := hideNotice(r.app)
		if r.app.conversationID != "" || !strings.Contains(got, id) {
			t.Fatalf("%s: the screen holds %q, the notice is %q", name, r.app.conversationID, got)
		}
		for _, s := range c.has {
			if !strings.Contains(got, s) {
				t.Errorf("%s: the notice %q lacks %q", name, got, s)
			}
		}
		for _, s := range c.hasNot {
			if strings.Contains(got, s) {
				t.Errorf("%s: the notice %q has %q", name, got, s)
			}
		}
	}
}

// The rendered chat shows the notices of /hide and /unhide, by the path a key
// press takes; and after /hide the next submit creates a new conversation.
func TestHideAndUnhideAreShownAndTheNextSubmitCreates(t *testing.T) {
	r := startConvRig(t, 2)
	id := openedConversation(t, r, "hello")
	r.command("/hide", "is hidden", "/switch "+id)
	if r.app.conversationID != "" {
		t.Fatal("the screen did not leave the conversation")
	}
	if v := r.app.View(); !strings.Contains(v, "hidden") || !strings.Contains(v, "/switch") {
		t.Fatalf("the view does not show the notice:\n%s", v)
	}
	r.typeLine("again")
	r.until("a new conversation", func(string) bool { return r.app.conversationID != "" && r.app.conversationID != id })
	r.command("/unhide", "is shown")
	if v := r.app.View(); !strings.Contains(v, "shown") {
		t.Fatalf("the view does not show the notice:\n%s", v)
	}
}

// A switch to another conversation before the reply, and a switch away and
// back to the same id, each leave the screen where it is, with the notice.
func TestHideReplyAfterAnotherOpeningChangesOnlyTheNotice(t *testing.T) {
	r := startConvRig(t, 3)
	a := openedConversation(t, r, "alpha")
	b := submitElsewhere(t, r, "/ws/here", "beta")
	for _, back := range []bool{false, true} {
		r.command("/switch "+a[:8], "switched to conversation "+a[:8])
		msg := enterHide(t, r, "/hide")
		r.command("/switch "+b[:8], "switched to conversation "+b[:8])
		if back {
			r.command("/switch "+a[:8], "switched to conversation "+a[:8])
		}
		want := b
		if back {
			want = a
		}
		r.handle(msg)
		if r.app.conversationID != want {
			t.Fatalf("back=%v: the screen holds %q, want %q", back, r.app.conversationID, want)
		}
		if got := hideNotice(r.app); !strings.Contains(got, a) || !strings.Contains(got, "hidden") {
			t.Fatalf("back=%v: the notice %q", back, got)
		}
		if _, err := r.app.cl.SetConversationHidden(context.Background(), a, false); err != nil {
			t.Fatal(err)
		}
	}
}

// /hide then /unhide, replies handled in the other order: the hide's reply, of
// the lower seq, clears nothing and does not say the conversation is hidden.
func TestHideReplyOfALowerSeqIsOfAStateReplaced(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	hide := enterHide(t, r, "/hide")
	show := enterHide(t, r, "/unhide")
	if show.reply.Seq <= hide.reply.Seq || show.reply.Hidden || !hide.reply.Hidden {
		t.Fatalf("hide %+v, show %+v", hide.reply, show.reply)
	}
	r.handle(show)
	if r.app.conversationID != id || !strings.Contains(hideNotice(r.app), "shown") {
		t.Fatalf("after the show: screen %q, notice %q", r.app.conversationID, hideNotice(r.app))
	}
	r.handle(hide)
	got := hideNotice(r.app)
	if r.app.conversationID != id {
		t.Fatal("the lower seq cleared the screen")
	}
	if strings.Contains(got, "is hidden") || strings.Contains(got, "not hidden") || !strings.Contains(got, "changed since") {
		t.Fatalf("the notice %q", got)
	}
	if r.app.hiddenSeqs[id] != show.reply.Seq {
		t.Fatalf("the mark is %d, want %d", r.app.hiddenSeqs[id], show.reply.Seq)
	}
}

// A refusal leaves the conversation open, with a notice.
func TestHideRefusalLeavesTheConversationOpen(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	msg := enterHide(t, r, "/hide")
	msg.reply = wire.ConversationHiddenReply{}
	msg.err = &wire.Error{Code: wire.ErrorCodeStopping}
	r.handle(msg)
	if r.app.conversationID != id || !strings.Contains(hideNotice(r.app), "stopping") {
		t.Fatalf("screen %q, notice %q", r.app.conversationID, hideNotice(r.app))
	}
}

// A matched reply handled after the TUI began to reconnect is a known outcome,
// a success or a refusal: the screen stays, it is reported as that, and the
// highest seq of the earlier connection is neither kept nor used.
func TestHideReplyHandledAfterReconnectionBeganIsKnown(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	msg := enterHide(t, r, "/hide")
	refused := msg
	refused.reply = wire.ConversationHiddenReply{}
	refused.err = &wire.Error{Code: wire.ErrorCodeNotFound}
	r.app.reconnect()
	if len(r.app.hiddenSeqs) != 0 {
		t.Fatal("the marks of the earlier connection were kept")
	}
	r.handle(msg)
	got := hideNotice(r.app)
	if r.app.conversationID != id || !strings.Contains(got, "hidden") || strings.Contains(got, "not known") {
		t.Fatalf("a success: screen %q, notice %q", r.app.conversationID, got)
	}
	if len(r.app.hiddenSeqs) != 0 {
		t.Fatalf("an answer of an earlier connection set a mark: %v", r.app.hiddenSeqs)
	}
	r.handle(refused)
	got = hideNotice(r.app)
	if r.app.conversationID != id || !strings.Contains(got, "not_found") || strings.Contains(got, "not known") {
		t.Fatalf("a refusal: screen %q, notice %q", r.app.conversationID, got)
	}
}

// A change that may have been sent and has no reply is reported as not known,
// is not sent again, and leaves the conversation open.
func TestHideWithNoAnswerIsNotKnown(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	msg := enterHide(t, r, "/hide")
	msg.reply = wire.ConversationHiddenReply{}
	msg.err = errors.Join(client.ErrNoReply, errors.New("the connection ended"))
	_, cmd := r.app.Update(msg)
	if cmd != nil {
		t.Fatal("a request was made for a change with no answer")
	}
	if got := hideNotice(r.app); r.app.conversationID != id || !strings.Contains(got, "not known") || !strings.Contains(got, "may still take effect") {
		t.Fatalf("screen %q, notice %q", r.app.conversationID, got)
	}
}

// /unhide on a conversation that is not hidden is a success that stores
// nothing; on a hidden one opened by id it shows it again and keeps it open.
func TestUnhideKeepsTheConversationOpen(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	before, err := dial(t, r.paths).ConversationHidden(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	r.command("/unhide", "is shown")
	if r.app.conversationID != id {
		t.Fatal("/unhide moved the chat")
	}
	after, err := dial(t, r.paths).ConversationHidden(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if after.Hidden || after.Seq != before.Seq {
		t.Fatalf("/unhide on a shown conversation stored something: %+v then %+v", before, after)
	}
	// Hidden elsewhere, opened by id, shown again.
	if _, err := dial(t, r.paths).SetConversationHidden(context.Background(), id, true); err != nil {
		t.Fatal(err)
	}
	r.command("/switch "+id[:8], "switched to conversation "+id[:8])
	r.command("/unhide", "is shown")
	if r.app.conversationID != id || storedHiddenNow(t, r, id) {
		t.Fatal("/unhide left the conversation hidden or moved the chat")
	}
}

func storedHiddenNow(t *testing.T, r *convRig, id string) bool { return storedHidden(t, r, id) }

// Against an engine with v21 and without this feature each command says hiding
// is not supported and sends nothing.
func TestHideWithoutTheFeatureSendsNothing(t *testing.T) {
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
	d.app.Update(resizeMsg(100, 24))
	d.run(d.app.Init())
	d.until("connected", func(string) bool { return d.app.state.ConnState == ConnStateConnected })
	reply, err := dial(t, paths).Submit(ctx, wire.SubmitRequest{SubmissionID: "nf", Input: "hi", Workspace: "/ws/here"})
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(reply.TurnID, engine.StateApproved)
	d.typeLine("/switch " + reply.ConversationID[:8])
	d.until("the switch", func(string) bool { return d.app.conversationID == reply.ConversationID })
	for _, line := range []string{"/hide", "/unhide"} {
		if got := enterNothing(t, d.app, line); !strings.Contains(got, "does not support hiding") {
			t.Fatalf("%q said %q", line, got)
		}
	}
	if d.app.conversationID != reply.ConversationID {
		t.Fatal("the chat moved")
	}
}

func TestLeavesConversationNeedsEveryCondition(t *testing.T) {
	all := leaveInputs{hidden: true, sameOpening: true, sameConnection: true}
	if !leavesConversation(all) {
		t.Fatal("the plain case does not leave")
	}
	for name, in := range map[string]leaveInputs{
		"not hidden":       {sameOpening: true, sameConnection: true},
		"other opening":    {hidden: true, sameConnection: true},
		"other connection": {hidden: true, sameOpening: true},
		"stale":            {hidden: true, sameOpening: true, sameConnection: true, stale: true},
	} {
		if leavesConversation(in) {
			t.Errorf("%s: leaves", name)
		}
	}
}

func TestHelpListsHideAndUnhide(t *testing.T) {
	for _, c := range []string{"/hide", "/unhide"} {
		found := false
		for _, l := range commandHelp {
			found = found || strings.HasPrefix(l, c+" ")
		}
		if !found {
			t.Errorf("/help does not list %s", c)
		}
	}
}
