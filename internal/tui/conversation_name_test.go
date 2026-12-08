package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const nameConvA = "0123456789abcdef"

func nameReply(id, name string, seq int64) conversationNameMsg {
	r := wire.ConversationNameReply{ID: id, Seq: seq}
	if name != "" {
		r.Name = &name
	}
	return conversationNameMsg{reply: r}
}

func nameApp(t *testing.T) *App {
	t.Helper()
	a := chatFollowApp(t)
	a.openConversation(nameConvA, nil)
	a.convTurns = 2
	return a
}

// nameless is the conversation line the View draws at width w with no name,
// and the right-hand part it holds.
func namelessAt(t *testing.T, w int) (line, right string) {
	t.Helper()
	a := nameApp(t)
	a.Update(resizeMsg(w, 24))
	line = conversationLine(a)
	return line, strings.TrimSpace(strings.TrimPrefix(line, ansi.Strip(a.conversationHeader())))
}

// lineAt is the conversation line the View draws at width w.
func lineAt(a *App, w int) string {
	a.Update(resizeMsg(w, 24))
	return conversationLine(a)
}

func TestNameShownAfterIdForOpenConversation(t *testing.T) {
	a := nameApp(t)
	a.Update(nameReply(nameConvA, "plan", 1))
	if got, want := lineAt(a, 120), "conversation 01234567 plan, 2 turns · workspace /ws"; !strings.HasPrefix(got, want) {
		t.Fatalf("line %q, want prefix %q", got, want)
	}
}

func TestNameNeverDisplacesTheRightHandPart(t *testing.T) {
	_, right := namelessAt(t, 200)
	w := ansi.StringWidth(nameApp(t).conversationHeader()) + 1 + ansi.StringWidth(right)
	bare, _ := namelessAt(t, w)
	if !strings.HasSuffix(bare, right) || ansi.StringWidth(bare) != w {
		t.Fatalf("the nameless line %q does not just fit width %d", bare, w)
	}
	a := nameApp(t)
	a.Update(nameReply(nameConvA, "a long name for it", 1))
	if got := lineAt(a, w); got != bare {
		t.Fatalf("line %q at the width the nameless line just fits, want %q", got, bare)
	}
}

func TestNameIsCutWithEllipsisKeepingTheRest(t *testing.T) {
	_, right := namelessAt(t, 200)
	w := ansi.StringWidth(nameApp(t).conversationHeader()) + 1 + ansi.StringWidth(right) + 6
	a := nameApp(t)
	a.Update(nameReply(nameConvA, "abcdefghijkl", 1))
	got := lineAt(a, w)
	want := "conversation 01234567 abcd…, 2 turns · workspace /ws " + right
	if got != want || ansi.StringWidth(got) != w {
		t.Fatalf("line %q, want %q", got, want)
	}
	// Room for the name's separator and nothing after it: no name, as today.
	bare, _ := namelessAt(t, w-5)
	if got := lineAt(a, w-5); got != bare {
		t.Fatalf("line %q with no room for the ellipsis, want %q", got, bare)
	}
}

func TestNameWithEscapeIsDrawnAsSafeText(t *testing.T) {
	a := nameApp(t)
	a.Update(nameReply(nameConvA, "x\x1b[31my\nz", 1))
	a.Update(resizeMsg(200, 24))
	v := a.View()
	if strings.Contains(v, "\x1b[31m") {
		t.Fatalf("raw escape in the view %q", v)
	}
	if got := conversationLine(a); !strings.Contains(got, `x\x1b[31my\x0az`) {
		t.Fatalf("line %q lacks the escaped name", got)
	}
}

// A late lower-seq reply does not bring the old name back, in the open
// conversation or after leaving by /switch and returning by /switch.
func TestLowerSeqDoesNotBringAnOldNameBack(t *testing.T) {
	r := startConvRig(t, 2)
	a := submitElsewhere(t, r, "/ws/here", "alpha")
	b := submitElsewhere(t, r, "/ws/here", "beta")
	r.command("/switch "+a[:8], "switched to conversation "+a[:8])
	r.app.Update(nameReply(a, "new", 5))
	r.app.Update(nameReply(a, "old", 3))
	if got := conversationLine(r.app); !strings.Contains(got, "conversation "+a[:8]+" new,") {
		t.Fatalf("line %q after a lower seq", got)
	}
	r.command("/switch "+b[:8], "switched to conversation "+b[:8])
	r.command("/switch "+a[:8], "switched to conversation "+a[:8])
	r.app.Update(nameReply(a, "old", 3))
	if got := conversationLine(r.app); strings.Contains(got, "old") {
		t.Fatalf("line %q: the old name came back after leaving and returning", got)
	}
	r.app.Update(nameReply(a, "new", 5))
	if got := conversationLine(r.app); !strings.Contains(got, "conversation "+a[:8]+" new,") {
		t.Fatalf("line %q after an equal seq", got)
	}
}

// A reply for A that arrives after /new, and after /switch to B, changes
// nothing on screen: no name, no notice; its seq is still kept.
func TestReplyForAnotherConversationChangesNothingButKeepsSeq(t *testing.T) {
	r := startConvRig(t, 2)
	a := submitElsewhere(t, r, "/ws/here", "alpha")
	b := submitElsewhere(t, r, "/ws/here", "beta")
	r.command("/switch "+a[:8], "switched to conversation "+a[:8])
	r.app.Update(nameReply(a, "mine", 1))
	r.command("/new", "new conversation; the next submit creates it")
	before := r.app.View()
	r.app.Update(nameReply(a, "late", 2))
	if after := r.app.View(); after != before || strings.Contains(after, "late") {
		t.Fatalf("a reply after /new changed the screen:\n%s\n---\n%s", before, after)
	}
	r.command("/switch "+b[:8], "switched to conversation "+b[:8])
	before = r.app.View()
	r.app.Update(nameReply(a, "later", 4))
	if after := r.app.View(); after != before || strings.Contains(after, "later") {
		t.Fatalf("a reply for A while B is open changed the screen:\n%s\n---\n%s", before, after)
	}
	if r.app.nameSeqs[a] != 4 {
		t.Fatalf("seq kept %d, want 4", r.app.nameSeqs[a])
	}
}

func TestNoNameBetweenNewAndFirstSubmit(t *testing.T) {
	r := startConvRig(t, 2)
	a := submitElsewhere(t, r, "/ws/here", "alpha")
	r.command("/switch "+a[:8], "switched to conversation "+a[:8])
	r.app.Update(nameReply(a, "plan", 1))
	r.command("/new", "new conversation; the next submit creates it")
	if v := r.app.View(); strings.Contains(v, "plan") {
		t.Fatalf("a name after /new:\n%s", v)
	}
}

// A rig on the real engine: the engine's hello has conversation_names, and a
// conversation with a name shows it once the opening's read is answered.
func TestOpeningReadsTheName(t *testing.T) {
	r := startConvRig(t, 1)
	id := submitElsewhere(t, r, "/ws/here", "hello")
	if _, err := r.app.cl.SetConversationName(r.app.ctx, id, "Named"); err != nil {
		t.Fatal(err)
	}
	r.typeLine("/switch " + id[:8])
	r.until("the name on the conversation line", func(string) bool {
		return strings.Contains(conversationLine(r.app), "conversation "+id[:8]+" Named,")
	})
}

// namedElsewhere makes a conversation in this workspace and names it.
func namedElsewhere(t *testing.T, r *convRig, input, name string) string {
	t.Helper()
	id := submitElsewhere(t, r, "/ws/here", input)
	if _, err := r.app.cl.SetConversationName(r.app.ctx, id, name); err != nil {
		t.Fatal(err)
	}
	return id
}

func wantNameOnLine(r *convRig, id, name string) {
	r.t.Helper()
	r.until("the name "+name+" on the conversation line", func(string) bool {
		return strings.Contains(conversationLine(r.app), "conversation "+id[:8]+" "+name+",")
	})
}

// The read follows an opening from the conversation list, by Enter.
func TestOpeningFromTheListReadsTheName(t *testing.T) {
	r := startConvRig(t, 1)
	id := namedElsewhere(t, r, "hello", "Listed")
	r.command("/conversations", "conversations in /ws/here", "Listed")
	for r.app.conv.visible()[r.app.conv.sel].ID != id {
		r.send(tea.KeyMsg{Type: tea.KeyDown})
	}
	r.send(tea.KeyMsg{Type: tea.KeyEnter})
	wantNameOnLine(r, id, "Listed")
}

// The read follows the opening at start.
func TestStartReadsTheName(t *testing.T) {
	r := startConvRig(t, 1)
	id := namedElsewhere(t, r, "hello", "Started")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d := &driver{t: t, app: NewApp(ctx, r.paths.Socket, WithWorkDir("/ws/here"), WithConversation(id, nil)), msgs: make(chan tea.Msg, 1024)}
	d.app.Update(resizeMsg(80, 24))
	d.run(d.app.Init())
	d.until("the name on the conversation line", func(string) bool {
		return strings.Contains(conversationLine(d.app), "conversation "+id[:8]+" Started,")
	})
}

// The read follows a reconnect, with the name changed meanwhile.
func TestReconnectReadsTheName(t *testing.T) {
	r := startConvRig(t, 1)
	id := namedElsewhere(t, r, "hello", "Before")
	r.typeLine("/switch " + id[:8])
	wantNameOnLine(r, id, "Before")
	if _, err := r.app.cl.SetConversationName(r.app.ctx, id, "After"); err != nil {
		t.Fatal(err)
	}
	r.typeLine("/resume")
	wantNameOnLine(r, id, "After")
	if r.app.gen != 1 {
		t.Fatalf("gen = %d, want one reconnect", r.app.gen)
	}
}

// Without conversation_names in hello, no read of the name is sent.
func TestNoReadWithoutTheFeature(t *testing.T) {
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
	d := &driver{t: t, app: NewApp(ctx, paths.Socket, WithWorkDir("/ws/here"), WithConversation("", nil)), msgs: make(chan tea.Msg, 1024)}
	d.app.Update(resizeMsg(80, 24))
	d.run(d.app.Init())
	d.until("connected", func(string) bool { return d.app.state.ConnState == ConnStateConnected })

	other := dial(t, paths)
	reply, err := other.Submit(ctx, wire.SubmitRequest{SubmissionID: "nofeat", Input: "hi", Workspace: "/ws/here"})
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(reply.TurnID, engine.StateApproved)
	if _, err := other.SetConversationName(ctx, reply.ConversationID, "Hidden"); err != nil {
		t.Fatal(err)
	}
	if d.app.cl.HelloHasFeature(wire.FeatureConversationNames) {
		t.Fatal("the connection has conversation_names")
	}
	d.typeLine("/switch " + reply.ConversationID[:8])
	d.until("the switch", func(string) bool { return d.app.conversationID == reply.ConversationID })
	if cmd := readNameCmd(ctx, d.app.cl, reply.ConversationID); cmd != nil {
		t.Fatal("a read of the name was built without the feature")
	}
	// Let anything in flight land: the opening's batch has been run by send.
	for {
		select {
		case m := <-d.msgs:
			d.send(m)
			continue
		default:
		}
		break
	}
	if _, ok := d.app.nameSeqs[reply.ConversationID]; ok {
		t.Fatal("a name reply arrived without the feature")
	}
	if got := conversationLine(d.app); strings.Contains(got, "Hidden") {
		t.Fatalf("line %q shows a name", got)
	}
}

// noFeaturesEngine answers hello as an engine that has no feature to name.
type noFeaturesEngine struct{ server.Engine }

func (n noFeaturesEngine) Hello() wire.HelloReply {
	h := n.Engine.Hello()
	h.Features = nil
	return h
}

// Through the engine: the list shows a named conversation by its name and the
// filter finds it by the name.
func TestListShowsNameFromEngineAndFilterFindsIt(t *testing.T) {
	r := startConvRig(t, 2)
	named := namedElsewhere(t, r, "hello", "Roadmap")
	plain := submitElsewhere(t, r, "/ws/here", "other question")
	r.command("/conversations", "conversations in /ws/here", "Roadmap", "other question")
	if !r.app.conv.loaded || r.app.conv.err != nil {
		t.Fatalf("list not loaded: %+v", r.app.conv)
	}
	if v := r.app.View(); strings.Contains(v, "hello") {
		t.Errorf("the named row still shows its preview:\n%s", v)
	}
	r.send(runesKey("/"))
	for _, c := range "roadmap" {
		r.send(runesKey(string(c)))
	}
	if got := r.app.conv.visible(); len(got) != 1 || got[0].ID != named {
		t.Errorf("filter keeps %v, want only %s (not %s)", got, named, plain)
	}
	r.send(tea.KeyMsg{Type: tea.KeyEnter})
	wantNameOnLine(r, named, "Roadmap")
}
