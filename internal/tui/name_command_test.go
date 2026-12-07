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
)

// nameNotice is the one line a command said, as it was said before it wraps.
func nameNotice(a *App) string { return a.refusal + " " + strings.Join(a.panel, " ") }

// storedName reads the engine's name for id over another connection.
func storedName(t *testing.T, r *convRig, id string) string {
	t.Helper()
	reply, err := dial(t, r.paths).ConversationName(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Name == nil {
		return "<none>"
	}
	return *reply.Name
}

// openedConversation makes a conversation elsewhere and opens it with /switch.
func openedConversation(t *testing.T, r *convRig, input string) string {
	t.Helper()
	id := submitElsewhere(t, r, "/ws/here", input)
	r.command("/switch "+id[:8], "switched to conversation "+id[:8])
	// The opening's read of the name is answered: nothing else is in flight
	// to take a request id.
	r.until("the opening's read", func(string) bool { _, ok := r.app.nameSeqs[id]; return ok })
	return id
}

func TestNameCommandRecognition(t *testing.T) {
	a := nameApp(t)
	for _, line := range []string{"/name\nx", "/namex", "/name\n"} {
		a.refusal = ""
		a.input.SetValue(line)
		_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil || !strings.HasPrefix(a.refusal, "unknown command: ") {
			t.Fatalf("%q: cmd %v, refusal %q, want an unknown command", line, cmd, a.refusal)
		}
	}
	for line, want := range map[string]string{
		"/name": "", "/name   ": "", "/name a  b": "a  b", "/name   a": "a", "/name a \n": "a \n", "/name  --clear ": "--clear ",
	} {
		if arg, ok := nameArgument(line); !ok || arg != want {
			t.Fatalf("%q: argument %q, %v, want %q", line, arg, ok, want)
		}
	}
}

func TestNameCommandStoresShowsAndClears(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	for _, c := range []struct{ line, stored string }{
		{"/name a  b", "a  b"},
		{"/name   a", "a"},
		{"/name --clear", "<none>"},
		{"/name a", "a"},
		{"/name --clear  ", "<none>"},
	} {
		r.typeLine(c.line)
		r.until(c.line, func(string) bool {
			return storedName(t, r, id) == c.stored && strings.Contains(nameNotice(r.app), "conversation "+id[:8])
		})
	}
	r.typeLine("/name keep")
	r.until("keep on the line", func(string) bool { return strings.Contains(conversationLine(r.app), "conversation "+id[:8]+" keep,") })
	for _, line := range []string{"/name", "/name   "} {
		r.typeLine(line)
		r.until(line+" shows the name", func(string) bool { return strings.Contains(nameNotice(r.app), "is named keep") })
		if got := storedName(t, r, id); got != "keep" {
			t.Fatalf("%q changed the name to %q", line, got)
		}
	}
	r.typeLine("/name --clear")
	r.until("the name removed", func(string) bool { return strings.Contains(nameNotice(r.app), "has no name now") })
	r.typeLine("/name")
	r.until("no name said", func(string) bool {
		return strings.Contains(nameNotice(r.app), "has no name") && !strings.Contains(nameNotice(r.app), "now")
	})
}

func TestNameCommandBeforeFirstSubmitAndAfterNew(t *testing.T) {
	r := startConvRig(t, 1)
	check := func() {
		for _, line := range []string{"/name x", "/name", "/name   ", "/name --clear"} {
			r.app.refusal, r.app.panel = "", nil
			r.typeLine(line)
			if got := nameNotice(r.app); !strings.Contains(got, "no conversation yet") {
				t.Fatalf("%q said %q", line, got)
			}
		}
	}
	check()
	id := openedConversation(t, r, "hello")
	r.command("/new", "new conversation")
	check()
	if got := storedName(t, r, id); got != "<none>" {
		t.Fatalf("a name %q was sent", got)
	}
}

func TestNameCommandWithoutTheFeature(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
		"author": {enginetest.Reply("a"), enginetest.Reply("b")}, "reviewer": {approve(), approve()},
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
	reply, err := dial(t, paths).Submit(ctx, wire.SubmitRequest{SubmissionID: "nf", Input: "hi", Workspace: "/ws/here"})
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(reply.TurnID, engine.StateApproved)
	d.typeLine("/switch " + reply.ConversationID[:8])
	d.until("the switch", func(string) bool { return d.app.conversationID == reply.ConversationID })
	for _, line := range []string{"/name x", "/name", "/name --clear"} {
		d.app.refusal, d.app.panel = "", nil
		d.typeLine(line)
		if got := nameNotice(d.app); !strings.Contains(got, "engine does not support") {
			t.Fatalf("%q said %q", line, got)
		}
	}
}

// probeRequest prepares, and drops, the request /name would make for name:
// it takes the next request id, which it reports.
func probeRequest(t *testing.T, a *App, conv, name string) (id string, size int) {
	t.Helper()
	p, err := a.cl.Prepare(wire.RequestConversationName, wire.ConversationNameRequest{ID: conv, Name: &name})
	if err != nil {
		t.Fatal(err)
	}
	p.Drop()
	return p.ID(), p.Size()
}

// enterName types the command into the input and presses Enter.
func enterName(r *convRig, line string) {
	r.app.input.SetValue(line)
	r.send(tea.KeyMsg{Type: tea.KeyEnter})
}

// The request that exactly fits reaches the engine and one byte over is not
// sent, with the same argument, heavy with characters JSON escapes, and the
// id of two digits in one run and three in the other, a competing call
// having taken the last two-digit id.
func TestNameCommandSizesTheRequestWithItsId(t *testing.T) {
	for _, competing := range []bool{false, true} {
		r := startConvRig(t, 1)
		id := openedConversation(t, r, "hello")
		var size int
		for {
			got, s := probeRequest(t, r.app, id, `""""`)
			if len(got) > 2 {
				t.Fatalf("ids ran past 99 (%s) before the probe", got)
			}
			if got == "97" {
				size = s
				break
			}
		}
		// 98 is taken now, so the command's request carries 99, or 100 once
		// a competing call has taken 99.
		if _, _ = probeRequest(t, r.app, id, ""); competing {
			probeRequest(t, r.app, id, "")
		}
		delta := wire.MaxFrameBytes - size
		name := strings.Repeat(`"`, 4+delta/2) + strings.Repeat("a", delta%2)
		enterName(r, "/name "+name)
		if competing {
			// One byte over: nothing is sent.
			r.until("the name too long to send", func(string) bool { return strings.Contains(nameNotice(r.app), "too long to send") })
			if got := storedName(t, r, id); got != "<none>" {
				t.Fatalf("a name was stored: %q", got)
			}
		} else {
			// It exactly fits: the engine received it and judged the text.
			r.until("the engine's answer", func(string) bool { return strings.Contains(nameNotice(r.app), "conversation "+id[:8]+": ") })
			if strings.Contains(nameNotice(r.app), "too long to send") {
				t.Fatalf("a request that fits was not sent: %s", nameNotice(r.app))
			}
		}
	}
}

// A name too long for a frame is not sent, the connection stays open and the
// next request on it is answered, and no outcome that is not known is said.
func TestNameCommandTooLongToSend(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	enterName(r, "/name "+strings.Repeat("a", wire.MaxFrameBytes))
	r.until("the name too long to send", func(string) bool { return strings.Contains(nameNotice(r.app), "too long to send") })
	if strings.Contains(nameNotice(r.app), "not known") {
		t.Fatalf("an outcome not known was said: %s", nameNotice(r.app))
	}
	if _, err := r.app.cl.ConversationName(r.app.ctx, id); err != nil {
		t.Fatalf("the next request on the connection: %v", err)
	}
	if got := storedName(t, r, id); got != "<none>" {
		t.Fatalf("a name was stored: %q", got)
	}
}

// A name that fits and ends in a pasted line break reaches the engine
// unchanged, which refuses it with its reason.
func TestNameCommandLineBreakIsRefusedByTheEngine(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	enterName(r, "/name abc\n")
	r.until("the engine's refusal", func(string) bool {
		return strings.Contains(nameNotice(r.app), "conversation "+id[:8]+": ") && strings.Contains(nameNotice(r.app), "invalid_name")
	})
	if got := storedName(t, r, id); got != "<none>" {
		t.Fatalf("a name was stored: %q", got)
	}
}

// pasteAndEnter pastes text as a bracketed paste and presses Enter.
func pasteAndEnter(r *convRig, text string) {
	r.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text), Paste: true})
	r.send(tea.KeyMsg{Type: tea.KeyEnter})
}

func TestNamePastedLineBreakIsRefusedByTheEngine(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	pasteAndEnter(r, "/name abc\n")
	r.until("the engine's refusal", func(string) bool {
		return strings.Contains(nameNotice(r.app), "conversation "+id[:8]+": ") && strings.Contains(nameNotice(r.app), "invalid_name")
	})
	if got := storedName(t, r, id); got != "<none>" {
		t.Fatalf("a name was stored: %q", got)
	}
}

// A tab in a pasted line is put in the input as spaces; all of them are the
// name.
func TestNamePastedTabIsStoredAsTheSpacesTheInputPut(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	pasteAndEnter(r, "/name a\tb")
	var want string
	r.until("the name stored", func(string) bool {
		want = storedName(t, r, id)
		return want != "<none>"
	})
	if !strings.HasPrefix(want, "a ") || !strings.HasSuffix(want, " b") || strings.Trim(want[1:len(want)-1], " ") != "" || strings.ContainsAny(want, "\t") {
		t.Fatalf("stored %q, want a, the spaces the input put for the tab, and b", want)
	}
	if len(want) < 4 {
		t.Fatalf("stored %q: the tab's spaces were lost", want)
	}
}

func TestHelpAndCommandListHaveName(t *testing.T) {
	found := false
	for _, e := range commandEntries() {
		found = found || strings.HasPrefix(e.usage, "/name")
	}
	if !found {
		t.Fatal("the command table lacks /name")
	}
}

// originate presses Enter on a /name line and runs the request it makes, as
// the engine answers it, but does not deliver the reply to the App.
func originate(t *testing.T, r *convRig, line string) tea.Msg {
	t.Helper()
	r.app.input.SetValue(line)
	_, cmd := r.app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("%q made no request", line)
	}
	msg, ok := cmd().(nameReplyMsg)
	if !ok || msg.err != nil {
		t.Fatalf("%q: reply %#v", line, msg)
	}
	return msg
}

func TestNameReplyAfterNewAndSwitchChangesNothing(t *testing.T) {
	r := startConvRig(t, 2)
	a := openedConversation(t, r, "alpha")
	b := submitElsewhere(t, r, "/ws/here", "beta")
	reply := originate(t, r, "/name x")
	r.command("/new", "new conversation")
	r.command("/switch "+b[:8], "switched to conversation "+b[:8])
	r.until("B's read", func(string) bool { _, ok := r.app.nameSeqs[b]; return ok })
	r.app.refusal, r.app.panel = "", nil
	before := r.app.View()
	r.app.Update(reply)
	if after := r.app.View(); after != before || r.app.refusal != "" {
		t.Fatalf("A's reply changed the screen:\n%s\n---\n%s", before, after)
	}
	if got := storedName(t, r, a); got != "x" {
		t.Fatalf("stored %q", got)
	}
}

func TestNameTwoRenamesAnsweredInOppositeOrder(t *testing.T) {
	r := startConvRig(t, 1)
	openedConversation(t, r, "hello")
	first := originate(t, r, "/name first")
	second := originate(t, r, "/name second")
	r.app.Update(second)
	r.app.Update(first)
	if got := conversationLine(r.app); !strings.Contains(got, " second,") || strings.Contains(got, "first") {
		t.Fatalf("line %q", got)
	}
}

func TestNameReadAnsweredAfterRenameAndReopen(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	r.typeLine("/name old")
	r.until("old", func(string) bool { return strings.Contains(conversationLine(r.app), " old,") })
	read := originate(t, r, "/name")
	rename := originate(t, r, "/name new")
	r.command("/new", "new conversation")
	r.app.Update(rename) // A is not open
	if strings.Contains(r.app.View(), "new,") {
		t.Fatal("a rename of a conversation that is not open was shown")
	}
	r.typeLine("/switch " + id[:8])
	r.until("the reopening shows new", func(string) bool { return strings.Contains(conversationLine(r.app), " new,") })
	r.app.Update(read) // the old read, late
	if got := conversationLine(r.app); !strings.Contains(got, " new,") || strings.Contains(got, "old") {
		t.Fatalf("line %q", got)
	}
}

func replyFor(conv string, action nameAction, name string, seq int64) nameReplyMsg {
	r := wire.ConversationNameReply{ID: conv, Seq: seq}
	if name != "" {
		r.Name = &name
	}
	return nameReplyMsg{conv: conv, action: action, reply: r}
}

func TestNameReplyAfterLeavingShowsNothing(t *testing.T) {
	r := startConvRig(t, 2)
	a := submitElsewhere(t, r, "/ws/here", "alpha")
	b := submitElsewhere(t, r, "/ws/here", "beta")
	r.command("/switch "+a[:8], "switched to conversation "+a[:8])
	r.command("/new", "new conversation")
	r.command("/switch "+b[:8], "switched to conversation "+b[:8])
	r.app.refusal, r.app.panel = "", nil
	before := r.app.View()
	r.app.Update(replyFor(a, nameSet, "x", 1))
	if after := r.app.View(); after != before || r.app.refusal != "" {
		t.Fatalf("a reply for A changed the screen:\n%s\n---\n%s", before, after)
	}
	if r.app.nameSeqs[a] != 1 {
		t.Fatal("its seq was not kept")
	}
}

func TestNameRepliesInTheOppositeOrderShowTheLaterRename(t *testing.T) {
	a := nameApp(t)
	a.Update(replyFor(nameConvA, nameSet, "second", 2))
	a.Update(replyFor(nameConvA, nameSet, "first", 1))
	if got := conversationLine(a); !strings.Contains(got, " second,") {
		t.Fatalf("line %q", got)
	}
	if got := nameNotice(a); !strings.Contains(got, "second") || strings.Contains(got, "first") {
		t.Fatalf("notice %q gives not the held name", got)
	}
}

func TestNameReadReplyAfterRenameAndReopenIsNotShown(t *testing.T) {
	a := nameApp(t)
	a.openConversation("", nil)
	a.Update(replyFor(nameConvA, nameSet, "new", 2)) // A is not open
	if a.convName != nil {
		t.Fatal("a name was shown for a conversation that is not open")
	}
	a.openConversation(nameConvA, nil)
	a.Update(replyFor(nameConvA, nameShow, "old", 1)) // the old read
	if a.convName != nil {
		t.Fatalf("the old name %q is shown", *a.convName)
	}
	if got := nameNotice(a); !strings.Contains(got, "changed since") || strings.Contains(got, "old") {
		t.Fatalf("notice %q", got)
	}
}

func TestNameRenameAnsweredAfterReopeningShowsTheNewName(t *testing.T) {
	a := nameApp(t)
	a.openConversation("", nil)
	a.openConversation(nameConvA, nil)
	a.Update(nameReply(nameConvA, "old", 1))
	a.Update(replyFor(nameConvA, nameSet, "new", 2))
	if got := conversationLine(a); !strings.Contains(got, " new,") {
		t.Fatalf("line %q", got)
	}
}

func TestNameBareReadWithLowerSeqReportsTheHeldName(t *testing.T) {
	a := nameApp(t)
	a.Update(nameReply(nameConvA, "held", 5))
	a.Update(replyFor(nameConvA, nameShow, "older", 3))
	if got := nameNotice(a); !strings.Contains(got, "held") || strings.Contains(got, "older") {
		t.Fatalf("notice %q", got)
	}
}

func TestNameRefusalIsShownWhereverTheOperatorIsAndSaysWhich(t *testing.T) {
	a := nameApp(t)
	a.openConversation("", nil)
	a.Update(nameReplyMsg{conv: nameConvA, action: nameSet, err: &wire.Error{Code: "bad_request"}})
	if got := nameNotice(a); !strings.Contains(got, "conversation "+nameConvA[:8]) || !strings.Contains(got, "bad_request") {
		t.Fatalf("notice %q", got)
	}
}
