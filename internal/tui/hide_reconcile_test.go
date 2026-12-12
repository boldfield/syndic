package tui

import (
	"context"
	"errors"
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

// messagesOf runs a command and every command of a batch it returns.
func messagesOf(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	switch m := cmd().(type) {
	case tea.BatchMsg:
		var out []tea.Msg
		for _, c := range m {
			out = append(out, messagesOf(c)...)
		}
		return out
	case nil:
		return nil
	default:
		return []tea.Msg{m}
	}
}

// readsOf picks the reads of a conversation's state out of what a command made.
func readsOf(msgs []tea.Msg) []hiddenReadMsg {
	var out []hiddenReadMsg
	for _, m := range msgs {
		if rd, ok := m.(hiddenReadMsg); ok {
			out = append(out, rd)
		}
	}
	return out
}

// handleReads hands the App a message and returns the reads it then made.
func (r *convRig) handleReads(msg tea.Msg) []hiddenReadMsg {
	_, cmd := r.app.Update(msg)
	return readsOf(messagesOf(cmd))
}

// anotherTurnAdmitted is a turn of another client's admitted in conversation id, seen.
func anotherTurnAdmitted(t *testing.T, r *convRig, id string) {
	t.Helper()
	f := chatFrame(t, 91, wire.EventKindTurnSubmitted, wire.EvTurnSubmitted{TurnID: "turn-other", SubmissionID: "sub-other", ConversationID: id})
	r.app.Update(eventMsg{gen: r.app.gen, frame: f})
}

func showElsewhere(t *testing.T, r *convRig, id string) {
	t.Helper()
	if _, err := dial(t, r.paths).SetConversationHidden(context.Background(), id, false); err != nil {
		t.Fatal(err)
	}
}

func wantStays(t *testing.T, r *convRig, id string, notHave ...string) {
	t.Helper()
	got := hideNotice(r.app)
	if r.app.conversationID != id {
		t.Fatalf("the screen left the conversation; notice %q", got)
	}
	for _, s := range notHave {
		if strings.Contains(got, s) {
			t.Fatalf("the notice %q has %q", got, s)
		}
	}
}

// A turn admitted by another client before the reply: the TUI reads the state
// first. Hidden: it leaves; not hidden: it stays and does not say hidden; the
// read failing: it stays and says so. The prompt is held until it decides.
func TestHideReadsTheStateAfterATurnAdmittedMeanwhile(t *testing.T) {
	for _, c := range []struct {
		name   string
		show   bool
		fail   bool
		leaves bool
		says   string
	}{
		{"hidden", false, false, true, "is hidden"},
		{"not hidden", true, false, false, "not hidden"},
		{"read fails", false, true, false, "could not read"},
	} {
		r := startConvRig(t, 1)
		id := openedConversation(t, r, "hello")
		msg := enterHide(t, r, "/hide")
		anotherTurnAdmitted(t, r, id)
		if c.show {
			showElsewhere(t, r, id)
		}
		reads := r.handleReads(msg)
		if len(reads) != 1 || r.app.conversationID != id {
			t.Fatalf("%s: %d reads, screen %q", c.name, len(reads), r.app.conversationID)
		}
		if !r.app.holdsPrompt() {
			t.Fatalf("%s: the prompt is not held during the read", c.name)
		}
		r.app.input.SetValue("a draft")
		if _, cmd := r.app.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
			t.Fatalf("%s: a prompt was submitted during the read", c.name)
		}
		read := reads[0]
		if c.fail {
			read.reply, read.err = wire.ConversationHiddenReply{}, errors.Join(client.ErrNoReply, errors.New("ended"))
		}
		r.handle(read)
		if c.leaves != (r.app.conversationID == "") {
			t.Fatalf("%s: screen %q", c.name, r.app.conversationID)
		}
		if got := hideNotice(r.app); !strings.Contains(got, c.says) {
			t.Fatalf("%s: notice %q, want %q", c.name, got, c.says)
		}
		if !c.leaves {
			wantStays(t, r, id)
			if c.show && strings.Contains(hideNotice(r.app), "conversation "+id+" is hidden") {
				t.Fatalf("%s: says it is hidden", c.name)
			}
		}
		if r.app.holdsPrompt() {
			t.Fatalf("%s: the hold outlived the decision", c.name)
		}
		if len(r.app.hidesPending) != 0 || len(r.app.hideConflicts) != 0 {
			t.Fatalf("%s: the record outlived the decision", c.name)
		}
	}
}

// Nothing seen: the TUI leaves with no read.
func TestHideWithNothingSeenReadsNothing(t *testing.T) {
	r := startConvRig(t, 1)
	openedConversation(t, r, "hello")
	msg := enterHide(t, r, "/hide")
	if reads := r.handleReads(msg); len(reads) != 0 || r.app.conversationID != "" {
		t.Fatalf("%d reads, screen %q", len(reads), r.app.conversationID)
	}
}

// The conversation seen as an item of a default listing, or of an inclusive
// one with hidden: false, counts even when its list is closed or its walk was
// one a switch began; an inclusive item that is hidden, or does not say, does not.
func TestHideReadsAfterTheConversationIsListed(t *testing.T) {
	no, yes := false, true
	for _, c := range []struct {
		name  string
		feed  func(r *convRig, id string)
		reads int
	}{
		{"default list, closed", func(r *convRig, id string) {
			r.app.Update(conversationsMsg{gen: r.app.gen, epoch: -1, items: []wire.ConversationSummary{{ID: "other"}, {ID: id}}})
		}, 1},
		{"inclusive, hidden false", func(r *convRig, id string) {
			r.app.Update(switchMsg{gen: r.app.gen, err: errors.New("walk failed"), listed: []wire.ConversationSummary{{ID: id, Hidden: &no}}})
		}, 1},
		{"inclusive, hidden true", func(r *convRig, id string) {
			r.app.noteListed([]wire.ConversationSummary{{ID: id, Hidden: &yes}}, true)
		}, 0},
		{"inclusive, not said", func(r *convRig, id string) {
			r.app.noteListed([]wire.ConversationSummary{{ID: id}}, true)
		}, 0},
		{"another conversation", func(r *convRig, id string) {
			r.app.noteListed([]wire.ConversationSummary{{ID: "other"}}, false)
		}, 0},
	} {
		r := startConvRig(t, 1)
		id := openedConversation(t, r, "hello")
		msg := enterHide(t, r, "/hide")
		c.feed(r, id)
		reads := r.handleReads(msg)
		if len(reads) != c.reads {
			t.Fatalf("%s: %d reads, want %d", c.name, len(reads), c.reads)
		}
		if c.reads == 1 && r.app.conversationID != id {
			t.Fatalf("%s: left before the read", c.name)
		}
	}
}

// Seen before /hide is sent, or after the decision, is not seen in that time.
func TestListedBeforeOrAfterHideDoesNotCount(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	r.app.noteListed([]wire.ConversationSummary{{ID: id}}, false)
	anotherTurnAdmitted(t, r, id)
	msg := enterHide(t, r, "/hide")
	if reads := r.handleReads(msg); len(reads) != 0 || r.app.conversationID != "" {
		t.Fatalf("%d reads, screen %q", len(reads), r.app.conversationID)
	}
	r.app.noteListed([]wire.ConversationSummary{{ID: id}}, false)
	if len(r.app.hideConflicts) != 0 {
		t.Fatal("a record was kept with no /hide undecided")
	}
}

// Something conflicting seen while the reconciling read is under way: the TUI
// stays and says why, whatever the read answers. So does a show started then.
func TestHideStaysWhenAnotherConflictIsSeenDuringTheRead(t *testing.T) {
	for _, how := range []string{"turn", "list", "show started"} {
		r := startConvRig(t, 1)
		id := openedConversation(t, r, "hello")
		msg := enterHide(t, r, "/hide")
		anotherTurnAdmitted(t, r, id)
		reads := r.handleReads(msg)
		if len(reads) != 1 {
			t.Fatalf("%s: %d reads", how, len(reads))
		}
		switch how {
		case "turn":
			anotherTurnAdmitted(t, r, id)
		case "list":
			r.app.noteListed([]wire.ConversationSummary{{ID: id}}, false)
		default:
			r.app.input.SetValue("/unhide")
			r.app.Update(tea.KeyMsg{Type: tea.KeyEnter})
		}
		r.handle(reads[0]) // the read answers hidden
		wantStays(t, r, id)
		if got := hideNotice(r.app); !strings.Contains(got, "seen again") {
			t.Fatalf("%s: notice %q does not say why", how, got)
		}
		if r.app.holdsPrompt() {
			t.Fatalf("%s: the hold outlived the decision", how)
		}
	}
}

// An answer whose seq is lower than the highest seen is of a state replaced.
func TestReconcilingReadOfALowerSeqStays(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	msg := enterHide(t, r, "/hide")
	anotherTurnAdmitted(t, r, id)
	reads := r.handleReads(msg)
	r.app.hiddenSeqs[id] = msg.reply.Seq + 5
	r.handle(reads[0])
	wantStays(t, r, id, "conversation "+id+" is hidden")
	if got := hideNotice(r.app); !strings.Contains(got, "changed since") {
		t.Fatalf("notice %q", got)
	}
}

// The opening must still be the one that sent the request, on the same
// connection, when the read is answered.
func TestReconcilingReadAnsweredAfterTheOpeningOrConnectionChanged(t *testing.T) {
	r := startConvRig(t, 2)
	id := openedConversation(t, r, "hello")
	other := submitElsewhere(t, r, "/ws/here", "beta")
	r.command("/switch "+id[:8], "switched to conversation")
	msg := enterHide(t, r, "/hide")
	anotherTurnAdmitted(t, r, id)
	reads := r.handleReads(msg)
	r.command("/switch "+other[:8], "switched to conversation")
	r.handle(reads[0])
	if r.app.conversationID != other {
		t.Fatalf("left %q", other)
	}
	if r.app.holdsPrompt() {
		t.Fatal("hold")
	}

	r.command("/switch "+id[:8], "switched to conversation")
	showElsewhere(t, r, id)
	if _, err := dial(t, r.paths).SetConversationHidden(context.Background(), id, true); err != nil {
		t.Fatal(err)
	}
	msg = enterHide(t, r, "/hide")
	anotherTurnAdmitted(t, r, id)
	reads = r.handleReads(msg)
	r.app.reconnect()
	r.handle(reads[0])
	wantStays(t, r, id)
	if len(r.app.hiddenSeqs) != 0 {
		t.Fatalf("an answer of an earlier connection set a mark: %v", r.app.hiddenSeqs)
	}
	if got := hideNotice(r.app); strings.Contains(got, "not known") {
		t.Fatalf("notice %q", got)
	}
}

// /hide commits, then /unhide commits, and the hide's reply is handled first:
// the chat stays until the show's outcome, and on its success stays.
func TestHideWaitsForAShowOfThisTUI(t *testing.T) {
	type outcome struct {
		name   string
		change func(m *hideReplyMsg)
		stays  bool
		read   bool // a read follows
		says   string
	}
	for _, c := range []outcome{
		{"success", func(*hideReplyMsg) {}, true, false, "later /unhide"},
		{"refused", func(m *hideReplyMsg) {
			m.reply, m.err = wire.ConversationHiddenReply{}, &wire.Error{Code: wire.ErrorCodeStopping}
		}, false, true, ""},
		{"not known", func(m *hideReplyMsg) {
			m.reply, m.err = wire.ConversationHiddenReply{}, errors.Join(client.ErrNoReply, errors.New("ended"))
		}, true, false, "no known outcome"},
		{"success of a lower seq", func(m *hideReplyMsg) { m.reply.Seq = 0 }, false, true, ""},
	} {
		r := startConvRig(t, 1)
		id := openedConversation(t, r, "hello")
		hide := enterHide(t, r, "/hide")
		show := enterHide(t, r, "/unhide")
		// The show is the one that committed last: put the engine back as the
		// hide left it, so that a read after a refusal says hidden.
		if c.name == "refused" || c.name == "success of a lower seq" {
			if _, err := dial(t, r.paths).SetConversationHidden(context.Background(), id, true); err != nil {
				t.Fatal(err)
			}
		}
		if reads := r.handleReads(hide); len(reads) != 0 || r.app.conversationID != id || !r.app.holdsPrompt() {
			t.Fatalf("%s: the hide's reply was acted on: %d reads, screen %q, hold %v", c.name, len(reads), r.app.conversationID, r.app.holdsPrompt())
		}
		c.change(&show)
		reads := r.handleReads(show)
		if c.read != (len(reads) == 1) {
			t.Fatalf("%s: %d reads", c.name, len(reads))
		}
		if c.read {
			if r.app.conversationID != id || !r.app.holdsPrompt() {
				t.Fatalf("%s: decided before the read", c.name)
			}
			r.handle(reads[0])
			if r.app.conversationID != "" {
				t.Fatalf("%s: the read said hidden and the TUI did not leave: %q", c.name, hideNotice(r.app))
			}
		} else {
			wantStays(t, r, id)
			if got := hideNotice(r.app); !strings.Contains(got, c.says) {
				t.Fatalf("%s: notice %q", c.name, got)
			}
		}
		if r.app.holdsPrompt() || len(r.app.hideWaits) != 0 {
			t.Fatalf("%s: the decision did not end", c.name)
		}
	}
}

// A refusal followed by a read that says not hidden stays.
func TestHideAfterARefusedShowReadsNotHidden(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	hide := enterHide(t, r, "/hide")
	show := enterHide(t, r, "/unhide")
	r.handle(hide)
	show.reply, show.err = wire.ConversationHiddenReply{}, &wire.Error{Code: wire.ErrorCodeStopping}
	showElsewhere(t, r, id)
	reads := r.handleReads(show)
	if len(reads) != 1 {
		t.Fatalf("%d reads", len(reads))
	}
	r.handle(reads[0])
	wantStays(t, r, id, "conversation "+id+" is hidden")
}

// Two shows pending at once: the decision waits for both.
func TestHideWaitsForBothOfTwoShows(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	hide := enterHide(t, r, "/hide")
	first := enterHide(t, r, "/unhide")
	second := enterHide(t, r, "/unhide")
	r.handle(hide)
	r.handle(first)
	if r.app.holdsPrompt() != true || r.app.conversationID != id || len(r.app.hideWaits) != 1 {
		t.Fatal("the decision did not wait for the second show")
	}
	second.reply.Seq = first.reply.Seq
	r.handle(second)
	wantStays(t, r, id)
	if r.app.holdsPrompt() {
		t.Fatal("hold")
	}
}

// A show with no answer, and one that may have been sent: handled as v21 handles
// a name. The state is read once connected where the new hello has the feature.
func TestHideWithNoAnswerReadsAfterReconnection(t *testing.T) {
	for _, word := range []string{"/hide", "/unhide"} {
		r := startConvRig(t, 1)
		id := openedConversation(t, r, "hello")
		if word == "/unhide" {
			if _, err := dial(t, r.paths).SetConversationHidden(context.Background(), id, true); err != nil {
				t.Fatal(err)
			}
		}
		msg := enterHide(t, r, word)
		msg.reply, msg.err = wire.ConversationHiddenReply{}, errors.Join(client.ErrPossiblySent, errors.New("given up"))
		reads := r.handleReads(msg)
		if len(reads) != 0 || r.app.conversationID != id || len(r.app.hiddenUnknown) != 1 {
			t.Fatalf("%s: %d reads, screen %q, unknown %v", word, len(reads), r.app.conversationID, r.app.hiddenUnknown)
		}
		if r.app.holdsPrompt() {
			t.Fatalf("%s: the hold stayed", word)
		}
		if got := hideNotice(r.app); !strings.Contains(got, "not known") || !strings.Contains(got, "may still take effect") {
			t.Fatalf("%s: %q", word, got)
		}
		// Connected again with the feature: the state is read, not sent again.
		reads = readsOf(messagesOf(tea.Batch(r.app.afterReconnectHidden()...)))
		if len(reads) != 1 || len(r.app.hiddenUnknown) != 0 {
			t.Fatalf("%s: %d reads after reconnection", word, len(reads))
		}
		r.app.input.SetValue("draft")
		r.handle(reads[0])
		if r.app.conversationID != id {
			t.Fatalf("%s: a read of the state moved the chat", word)
		}
		if r.app.holdsPrompt() {
			t.Fatalf("%s: the read renewed the hold", word)
		}
		if r.app.input.Value() != "draft" || len(r.app.submitsOut) != 0 {
			t.Fatalf("%s: the draft was sent", word)
		}
	}
}

// With no answer after a reconnection to an engine that has the feature, a
// read of the state that says hidden does not make the TUI leave.
func TestReadOfAnUnknownHideThatSaysHiddenDoesNotLeave(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	msg := enterHide(t, r, "/hide")
	msg.reply, msg.err = wire.ConversationHiddenReply{}, errors.Join(client.ErrNoReply, errors.New("ended"))
	r.handle(msg)
	reads := readsOf(messagesOf(tea.Batch(r.app.afterReconnectHidden()...)))
	if len(reads) != 1 {
		t.Fatal("no read")
	}
	if !reads[0].reply.Hidden {
		t.Fatal("the engine does not say hidden")
	}
	r.handle(reads[0])
	wantStays(t, r, id)
	if got := hideNotice(r.app); !strings.Contains(got, "this does not show whether the change ran") {
		t.Fatalf("notice %q takes it as proof the request ran", got)
	}
}

// The new engine has no feature: the TUI says it could not read the state, and
// asks nothing the engine does not support.
func TestHideWithNoAnswerAgainstAnEngineWithoutTheFeature(t *testing.T) {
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
	reply, err := dial(t, paths).Submit(ctx, wire.SubmitRequest{SubmissionID: "nf2", Input: "hi", Workspace: "/ws/here"})
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(reply.TurnID, engine.StateApproved)

	// A change with no answer on the earlier connection, handled after this one.
	d.app.hiddenUnknown = []hiddenPending{{conv: reply.ConversationID, word: "/hide"}}
	if cmds := d.app.afterReconnectHidden(); len(cmds) != 0 {
		t.Fatal("a request the engine does not support was made")
	}
	if got := hideNotice(d.app); !strings.Contains(got, "could not read") {
		t.Fatalf("notice %q", got)
	}
	// And one handled after the TUI reconnected to it, from the earlier client.
	earlier := dial(t, paths)
	known := hideReplyMsg{conv: reply.ConversationID, hide: true, opening: d.app.opening, cl: earlier,
		reply: wire.ConversationHiddenReply{ID: reply.ConversationID, Hidden: true, Seq: 7}}
	_, cmd := d.app.Update(known)
	if cmd != nil || len(d.app.hiddenSeqs) != 0 {
		t.Fatalf("a success of an earlier connection caused a request or set a mark: %v", d.app.hiddenSeqs)
	}
	if got := hideNotice(d.app); !strings.Contains(got, "is hidden") || strings.Contains(got, "not known") {
		t.Fatalf("notice %q", got)
	}
	unknown := hideReplyMsg{conv: reply.ConversationID, hide: true, opening: d.app.opening, cl: earlier,
		err: errors.Join(client.ErrNoReply, errors.New("ended"))}
	if _, cmd := d.app.Update(unknown); cmd != nil {
		t.Fatal("a read was made against an engine without the feature")
	}
	if got := hideNotice(d.app); !strings.Contains(got, "could not read the state") {
		t.Fatalf("notice %q", got)
	}
}

// A reconnection that finds the open conversation hidden leaves it open.
func TestReconnectionThatFindsTheOpenConversationHiddenStaysOpen(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	if _, err := dial(t, r.paths).SetConversationHidden(context.Background(), id, true); err != nil {
		t.Fatal(err)
	}
	r.run(r.app.reconnect())
	r.until("reconnected", func(string) bool { return r.app.state.ConnState == ConnStateConnected })
	if r.app.conversationID != id {
		t.Fatal("the chat left a conversation hidden elsewhere")
	}
}

// A success handled after the TUI began to reconnect: a known outcome, the chat
// stays, and no read. (The reconciling answer is in the test after this.)
func TestSuccessAfterReconnectionBeganMakesNoRead(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	msg := enterHide(t, r, "/hide")
	anotherTurnAdmitted(t, r, id)
	r.app.reconnect()
	if reads := r.handleReads(msg); len(reads) != 0 {
		t.Fatalf("%d reads", len(reads))
	}
	wantStays(t, r, id, "not known")
	if got := hideNotice(r.app); !strings.Contains(got, "is hidden") {
		t.Fatalf("notice %q does not report the known outcome", got)
	}
	if len(r.app.hiddenUnknown) != 0 || r.app.holdsPrompt() {
		t.Fatal("a change with an answer was treated as one without, or the hold stayed")
	}
}

// A reconciling read is under way, the TUI begins to reconnect, and the answer
// saying hidden is handled then: the chat stays, the outcome is a known one, the
// hold ends, and no read is made for a change with no answer.
func TestReconcilingAnswerAfterReconnectionBeganMakesNoRead(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	msg := enterHide(t, r, "/hide")
	anotherTurnAdmitted(t, r, id)
	reads := r.handleReads(msg)
	if len(reads) != 1 || !r.app.holdsPrompt() {
		t.Fatalf("%d reads; the hold is %v", len(reads), r.app.holdsPrompt())
	}
	if !reads[0].reply.Hidden {
		t.Fatal("the engine does not say hidden")
	}
	r.app.reconnect()
	if more := r.handleReads(reads[0]); len(more) != 0 {
		t.Fatalf("%d reads after the answer", len(more))
	}
	wantStays(t, r, id, "not known", "could not read")
	if got := hideNotice(r.app); !strings.Contains(got, "is hidden") {
		t.Fatalf("notice %q does not report the known outcome", got)
	}
	if len(r.app.hiddenUnknown) != 0 || r.app.holdsPrompt() {
		t.Fatal("a change with an answer was treated as one without, or the hold stayed")
	}
}

// A matched success of /hide from a connection that had the feature, handled
// after a real reconnection to an engine without it: reported as known, the
// chat stays, no mark is set, and nothing the new engine lacks is asked.
func TestSuccessOfEarlierConnectionHandledAfterReconnectionWithoutTheFeature(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	msg := enterHide(t, r, "/hide") // the request ran; its reply is held
	if msg.err != nil || !msg.reply.Hidden {
		t.Fatalf("the request did not succeed: %v", msg.err)
	}
	r.stop()
	serveNames(t, r.paths, noFeaturesEngine{r.h.Engine}, r.h, nil)
	r.run(r.app.reconnect())
	r.until("connected without the feature", func(string) bool {
		return r.app.state.ConnState == ConnStateConnected && !r.app.cl.HelloHasFeature(wire.FeatureConversationHidden)
	})
	if reads := r.handleReads(msg); len(reads) != 0 {
		t.Fatalf("%d reads against an engine without the feature", len(reads))
	}
	wantStays(t, r, id, "not known", "could not read")
	if got := hideNotice(r.app); !strings.Contains(got, "is hidden") {
		t.Fatalf("notice %q does not report the known outcome", got)
	}
	if len(r.app.hiddenSeqs) != 0 || len(r.app.hiddenUnknown) != 0 || r.app.holdsPrompt() {
		t.Fatalf("marks %v, unknown %v, hold %v", r.app.hiddenSeqs, r.app.hiddenUnknown, r.app.holdsPrompt())
	}
}
