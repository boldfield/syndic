package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
)

var escKey = tea.KeyMsg{Type: tea.KeyEsc}

// withoutHidden is a walk's answer whose rows were sent without hidden.
func withoutHidden(msg conversationsMsg) conversationsMsg {
	rows := make([]wire.ConversationSummary, len(msg.items))
	copy(rows, msg.items)
	for i := range rows {
		rows[i].Hidden = nil
	}
	msg.items = rows
	return msg
}

func firstOf[T tea.Msg](t *testing.T, msgs []tea.Msg) T {
	t.Helper()
	for _, m := range msgs {
		if v, ok := m.(T); ok {
			return v
		}
	}
	var zero T
	t.Fatalf("no %T among %d messages", zero, len(msgs))
	return zero
}

func listedRow(a *App, id string) *wire.ConversationSummary {
	if a.conv == nil {
		return nil
	}
	for i := range a.conv.items {
		if a.conv.items[i].ID == id {
			return &a.conv.items[i]
		}
	}
	return nil
}

// openList opens /conversations on a convRig and handles the listing.
func (r *convRig) openList() {
	r.t.Helper()
	for _, m := range pressEnter(r, "/conversations") {
		r.app.Update(m)
	}
	if r.app.conv == nil || !r.app.conv.loaded {
		r.t.Fatal("the list did not load")
	}
}

// pressKey presses a key and returns what its command made, not yet handled.
func (r *convRig) pressKey(key tea.KeyMsg) []tea.Msg {
	_, cmd := r.app.Update(key)
	return messagesOf(cmd)
}

// handleKey presses a key and handles every message its command makes.
func (r *convRig) handleKey(key tea.KeyMsg) {
	for _, m := range r.pressKey(key) {
		r.app.Update(m)
	}
}

func (r *convRig) selectRow(id string) {
	r.t.Helper()
	r.app.resetSel()
	for i := 0; selectedID(r.app) != id; i++ {
		if i > len(r.app.conv.visible()) {
			r.t.Fatalf("row %s is not listed", id)
		}
		r.app.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
}

// "`/hide` commits, then `/unhide` by this TUI commits, and the hide's reply is
// handled first ... The same with the show being `x` on the open conversation's
// row."
func TestChooserXShowOnTheOpenRowIsTheShowAHideWaitsFor(t *testing.T) {
	type outcome struct {
		name   string
		change func(m *listChangeMsg)
		stays  bool
		read   bool
	}
	for _, c := range []outcome{
		{"success", func(*listChangeMsg) {}, true, false},
		{"refused", func(m *listChangeMsg) {
			m.reply, m.err = wire.ConversationHiddenReply{}, &wire.Error{Code: wire.ErrorCodeStopping}
		}, false, true},
		{"not known", func(m *listChangeMsg) {
			m.reply, m.err = wire.ConversationHiddenReply{}, errors.Join(client.ErrNoReply, errors.New("ended"))
		}, true, false},
	} {
		r := startConvRig(t, 1)
		id := openedConversation(t, r, "hello")
		hide := enterHide(t, r, "/hide")
		r.openList()
		r.handleKey(runesKey("h"))
		r.selectRow(id)
		show := firstOf[listChangeMsg](t, r.pressKey(runesKey("x")))
		if show.hide || r.app.showsOut[id] != 1 {
			t.Fatalf("%s: x did not start a show: %+v %v", c.name, show.hide, r.app.showsOut)
		}
		if c.name == "refused" {
			// The show failed: the conversation is hidden, as the hide left it.
			setHiddenElsewhere(t, r, id, true)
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
			if r.app.conversationID != id {
				t.Fatalf("%s: decided before the read", c.name)
			}
			r.handle(reads[0])
			if r.app.conversationID != "" {
				t.Fatalf("%s: the read said hidden and the TUI did not leave: %q", c.name, hideNotice(r.app))
			}
		} else {
			wantStays(t, r, id)
		}
		if c.name == "not known" && !strings.Contains(hideNotice(r.app), "no known outcome") {
			t.Errorf("%s: the notice does not say why: %q", c.name, hideNotice(r.app))
		}
		if r.app.holdsPrompt() || len(r.app.hideWaits) != 0 {
			t.Fatalf("%s: the decision did not end", c.name)
		}
	}
}

// "A `/hide` success of `seq` 1 is held; another client shows the conversation;
// a read of its row for a list answers `hidden: false` with `seq` 2, and in a
// second case a page of a default listing has the conversation; the list is
// closed before either is handled; the success is let through: in the first
// case it is of a state replaced and the chat stays; in the second the
// reconciling read is made."
func TestHideSuccessHeldWhileAnotherClientShowsAndTheListCloses(t *testing.T) {
	t.Run("a read of its row", func(t *testing.T) {
		r := startConvRig(t, 1)
		id := openedConversation(t, r, "hello")
		hide := enterHide(t, r, "/hide")
		setHiddenElsewhere(t, r, id, false)
		r.openList()
		walk := firstOf[conversationsMsg](t, r.pressKey(runesKey("h")))
		_, rowCmd := r.app.Update(withoutHidden(walk))
		row := firstOf[rowReadMsg](t, messagesOf(rowCmd))
		if row.reply.Hidden || row.reply.Seq != 2 {
			t.Fatalf("the read answered %+v", row.reply)
		}
		r.app.Update(escKey)
		if r.app.conv != nil {
			t.Fatal("the list did not close")
		}
		r.handle(row)
		if reads := r.handleReads(hide); len(reads) != 0 {
			t.Fatalf("%d reads for a state already replaced", len(reads))
		}
		wantStays(t, r, id, "conversation "+id+" is hidden")
		if r.app.holdsPrompt() {
			t.Fatal("the prompt is still held")
		}
	})
	t.Run("a page of a default listing", func(t *testing.T) {
		r := startConvRig(t, 1)
		id := openedConversation(t, r, "hello")
		hide := enterHide(t, r, "/hide")
		setHiddenElsewhere(t, r, id, false)
		page := firstOf[conversationsMsg](t, pressEnter(r, "/conversations"))
		r.app.Update(escKey)
		if r.app.conv != nil {
			t.Fatal("the list did not close")
		}
		r.handle(page)
		reads := r.handleReads(hide)
		if len(reads) != 1 || r.app.conversationID != id {
			t.Fatalf("%d reads, screen %q", len(reads), r.app.conversationID)
		}
		r.handle(reads[0])
		wantStays(t, r, id, "conversation "+id+" is hidden")
	})
}

// "An inclusive reading starts the read of a row; `h`, and the default list
// shows the conversation; another client hides it; the earlier read answers
// `hidden: true`: nothing of it is drawn, and the default list is read again
// and no longer has the row. The same with the answer arriving while the
// default list is still loading."
func TestChooserEarlierRowReadThatSaysHiddenReadsTheDefaultListAgain(t *testing.T) {
	for _, loading := range []bool{false, true} {
		p := startProxied(t, true)
		id := p.conv("/ws/here", "one")
		p.enter("/conversations")
		p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
		walk := firstOf[conversationsMsg](t, messagesOf(p.key("", runesKey("h"))))
		_, rowCmd := p.app.Update(withoutHidden(walk))
		if rowCmd == nil {
			t.Fatal("the row was not read")
		}
		toDefault := p.key("", runesKey("h"))
		if !loading {
			p.app.Update(firstOf[conversationsMsg](t, messagesOf(toDefault)))
			if row := listedRow(p.app, id); row == nil || p.app.conv.inclusive {
				t.Fatal("the default list does not show the conversation")
			}
		}
		p.hide(id)
		answer := firstOf[rowReadMsg](t, messagesOf(rowCmd))
		if !answer.reply.Hidden {
			t.Fatalf("loading %v: the read did not say hidden", loading)
		}
		m := p.log.Mark()
		_, again := p.app.Update(answer)
		if row := listedRow(p.app, id); row != nil && row.Hidden != nil {
			t.Errorf("loading %v: the earlier read's answer is drawn: %v", loading, *row.Hidden)
		}
		for _, msg := range messagesOf(again) {
			p.app.Update(msg)
		}
		if kinds := p.listKinds(m); len(kinds) != 1 || kinds[0] {
			t.Fatalf("loading %v: the reading again was %v, want one default reading", loading, kinds)
		}
		if !p.app.conv.loaded || p.app.conv.inclusive || listedRow(p.app, id) != nil {
			t.Fatalf("loading %v: loaded %v, inclusive %v, row %v", loading, p.app.conv.loaded, p.app.conv.inclusive, listedRow(p.app, id))
		}
	}
}

// "An answer of `seq` 100 arrives on a connection and is not yet handled; the
// TUI reconnects, to an engine whose journal has that conversation at `seq` 2;
// the old answer is handled, and a read on the new connection answers `seq` 2:
// the new answer sets the mark and the old one sets none. Once with the old
// answer that of a read, once that of a change, which is reported as its known
// outcome."
func TestChooserAnswerOfAnEarlierConnectionSetsNoMark(t *testing.T) {
	for _, change := range []bool{false, true} {
		p := startProxied(t, true)
		id := p.conv("/ws/here", "one")
		p.enter("/conversations")
		p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
		p.outcome(p.key("", runesKey("h")))
		old := p.app.cl
		var held tea.Msg = rowReadMsg{gen: p.app.gen, epoch: p.app.conv.epoch, conv: id, cl: old,
			reply: wire.ConversationHiddenReply{ID: id, Hidden: true, Seq: 100}}
		if change {
			held = listChangeMsg{conv: id, hide: true, cl: old, reply: wire.ConversationHiddenReply{ID: id, Hidden: true, Seq: 100}}
		}
		p.hide(id)
		if _, err := p.h.Store.ChangeConversationHidden(id, false, func(int64) bool { return true }); err != nil {
			t.Fatal(err)
		}
		p.run(p.app.reconnect())
		p.until("reconnected", func(string) bool { return p.app.state.ConnState == ConnStateConnected && p.app.cl != old })
		// A new reading on the new connection, whose row is sent without hidden.
		p.app.Update(tea.KeyMsg{Type: tea.KeyEsc})
		p.enter("/conversations")
		p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
		_, cmd := p.app.Update(held)
		if p.app.hiddenSeqs[id] == 100 {
			t.Fatalf("change %v: the old answer was counted: %v", change, p.app.hiddenSeqs)
		}
		for _, row := range p.app.conv.items {
			if row.Hidden != nil {
				t.Fatalf("change %v: the old answer set a mark", change)
			}
		}
		if change {
			if got := hideNotice(p.app); !strings.Contains(got, "is hidden") || strings.Contains(got, "not known") {
				t.Errorf("the old change is not reported as its known outcome: %q", got)
			}
		}
		for _, m := range messagesOf(cmd) {
			p.app.Update(m)
		}
		// A new reading on the new connection, whose row is sent without hidden.
		walk := firstOf[conversationsMsg](t, messagesOf(p.key("", runesKey("h"))))
		_, rowCmd := p.app.Update(withoutHidden(walk))
		answer := firstOf[rowReadMsg](t, messagesOf(rowCmd))
		if answer.reply.Seq != 2 {
			t.Fatalf("the new connection answered seq %d, want 2", answer.reply.Seq)
		}
		p.app.Update(answer)
		if row := listedRow(p.app, id); row == nil || row.Hidden == nil || *row.Hidden || p.app.hiddenSeqs[id] != 2 {
			t.Fatalf("change %v: the new answer set no mark: %v %v", change, row, p.app.hiddenSeqs)
		}
	}
}

// "In the inclusive list, `x` on a hidden row and then `h` before the reply:
// the default list is read; the reply arrives; the list is read again from its
// first page, in the default kind, and has the row. The same with the list
// closed before the reply: no list opens, and the outcome is in a notice."
func TestChooserXThenHBeforeTheReply(t *testing.T) {
	for _, closed := range []bool{false, true} {
		p := startProxied(t, true)
		id := p.conv("/ws/here", "one")
		p.hide(id)
		p.enter("/conversations")
		p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
		p.outcome(p.key("", runesKey("h")))
		p.selectRow(id)
		change := firstOf[listChangeMsg](t, messagesOf(p.key("", runesKey("x"))))
		if change.hide {
			t.Fatal("x on a hidden row did not show it")
		}
		if closed {
			p.app.Update(escKey)
		} else {
			p.outcome(p.key("", runesKey("h")))
			if p.app.conv.inclusive || !p.app.conv.loaded {
				t.Fatal("h did not read the default list")
			}
		}
		m := p.log.Mark()
		_, cmd := p.app.Update(change)
		msgs := messagesOf(cmd)
		if closed {
			if p.app.conv != nil || len(p.listKinds(m)) != 0 {
				t.Fatal("a reply opened a list that was closed")
			}
			if got := hideNotice(p.app); !strings.Contains(got, "is shown") {
				t.Errorf("the outcome is not in a notice: %q", got)
			}
			continue
		}
		for _, msg := range msgs {
			p.app.Update(msg)
		}
		if kinds := p.listKinds(m); len(kinds) != 1 || kinds[0] {
			t.Fatalf("the reading again was %v, want one default reading", kinds)
		}
		if row := listedRow(p.app, id); row == nil || !p.app.conv.loaded || p.app.conv.inclusive {
			t.Fatal("the default list read again does not have the row")
		}
	}
}

// "A walk of the list, and a read of one row, each sampling a conversation
// while it is hidden; `/unhide` from the chat then succeeds; the earlier read
// completes: it is dropped, and the list shows the row not hidden."
func TestChooserReadSamplingAHiddenRowIsDroppedAfterAChatUnhide(t *testing.T) {
	for _, how := range []string{"walk", "row"} {
		r := startConvRig(t, 1)
		id := openedConversation(t, r, "hello")
		setHiddenElsewhere(t, r, id, true)
		// The /unhide is entered, and its request is let through below.
		r.app.input.SetValue("/unhide")
		_, unhideCmd := r.app.Update(tea.KeyMsg{Type: tea.KeyEnter})
		r.openList()
		walk := firstOf[conversationsMsg](t, r.pressKey(runesKey("h")))
		var held tea.Msg = walk
		if how == "row" {
			_, rowCmd := r.app.Update(withoutHidden(walk))
			held = firstOf[rowReadMsg](t, messagesOf(rowCmd))
		}
		unhide := firstOf[hideReplyMsg](t, messagesOf(unhideCmd))
		_, cmd := r.app.Update(unhide)
		again := messagesOf(cmd)
		r.app.Update(held)
		if row := listedRow(r.app, id); how == "row" && row != nil && row.Hidden != nil {
			t.Fatalf("%s: the old read set a mark: %v", how, *row.Hidden)
		}
		if how == "walk" && r.app.conv.loaded {
			t.Fatalf("%s: the old walk was drawn", how)
		}
		for _, m := range again {
			r.app.Update(m)
		}
		row := listedRow(r.app, id)
		if !r.app.conv.loaded || row == nil || row.Hidden == nil || *row.Hidden {
			t.Fatalf("%s: the list does not show the row not hidden: %+v", how, row)
		}
	}
}

// "Two `x` on two rows whose readings-again overlap: only the later reading is
// shown."
func TestChooserTwoXOverlappingReadingsShowTheLater(t *testing.T) {
	p := startProxied(t, true)
	a := p.conv("/ws/here", "one")
	b := p.conv("/ws/here", "two")
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	p.outcome(p.key("", runesKey("h")))
	p.selectRow(a)
	first := firstOf[listChangeMsg](t, messagesOf(p.key("", runesKey("x"))))
	p.selectRow(b)
	second := firstOf[listChangeMsg](t, messagesOf(p.key("", runesKey("x"))))
	_, c1 := p.app.Update(first)
	epoch1 := p.app.conv.epoch
	_, c2 := p.app.Update(second)
	if p.app.conv.epoch == epoch1 {
		t.Fatal("the second change did not make a later reading")
	}
	earlier := messagesOf(c1)
	later := messagesOf(c2)
	for _, m := range earlier {
		p.app.Update(m)
	}
	if p.app.conv.loaded {
		t.Fatal("the earlier reading was shown")
	}
	for _, m := range later {
		p.app.Update(m)
	}
	if !p.app.conv.loaded {
		t.Fatal("the later reading was not shown")
	}
	for _, id := range []string{a, b} {
		if row := listedRow(p.app, id); row == nil || row.Hidden == nil || !*row.Hidden {
			t.Errorf("row %s is not marked hidden", id)
		}
	}
}

// "Against an engine without the feature, `Tab` and `/` work as here. With a
// filter typed, `Tab`: the filter's text and the selection are kept and the
// list has the keyboard; ... `x` acts on the selected row, and `/` returns the
// keyboard to the filter with its text."
func TestChooserTabThenXWithoutTheFeature(t *testing.T) {
	p := startProxiedWith(t, true, []string{wire.FeatureConversationHidden})
	id := p.conv("/ws/here", "findme")
	p.conv("/ws/here", "other")
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	p.app.Update(runesKey("/"))
	p.app.Update(runesKey("findme"))
	p.selectRow(id)
	p.app.Update(tabKey())
	if p.app.conv.filtering || p.app.conv.filter != "findme" || selectedID(p.app) != id {
		t.Fatalf("Tab: filtering %v, filter %q, selected %q", p.app.conv.filtering, p.app.conv.filter, selectedID(p.app))
	}
	m := p.log.Mark()
	// x writes a conversation_hidden request, and a conversations one to read the list again.
	_, cmd := p.app.Update(runesKey("x"))
	if sent := p.sentOfTypes(m, wire.RequestConversationHidden, wire.RequestConversations); cmd != nil || len(sent) != 0 {
		t.Fatalf("x sent something: command returned %v, requests %v", cmd != nil, sent)
	}
	if got := hideNotice(p.app); !strings.Contains(got, "does not support hiding") {
		t.Errorf("x did not say hiding is not supported: %q", got)
	}
	p.app.Update(runesKey("/"))
	if !p.app.conv.filtering || p.app.conv.filter != "findme" {
		t.Errorf("/ did not return the keyboard to the filter: %v %q", p.app.conv.filtering, p.app.conv.filter)
	}
}

// "`x` that may have been sent, with no reply: not known, not sent again; after
// reconnection the open list is read again where the new `hello` has the
// feature, and the TUI says it could not be refreshed where not; the chat does
// not move."
func TestChooserXWithNoAnswerAfterReconnection(t *testing.T) {
	for _, feature := range []bool{true, false} {
		var p *proxied
		if feature {
			p = startProxied(t, true)
		} else {
			p = startProxiedWith(t, true, []string{wire.FeatureConversationHidden})
		}
		id := p.conv("/ws/here", "one")
		p.enter("/conversations")
		p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
		if feature {
			p.outcome(p.key("", runesKey("h")))
			p.selectRow(id)
			change := firstOf[listChangeMsg](t, messagesOf(p.key("", runesKey("x"))))
			change.reply, change.err = wire.ConversationHiddenReply{}, errors.Join(client.ErrNoReply, errors.New("ended"))
			p.app.Update(change)
		} else {
			p.app.hiddenUnknown = append(p.app.hiddenUnknown, hiddenPending{conv: id, word: "x", list: true})
		}
		open := p.app.conversationID
		m := p.log.Mark()
		old := p.app.cl
		p.run(p.app.reconnect())
		p.until("reconnected", func(string) bool { return p.app.state.ConnState == ConnStateConnected && p.app.cl != old })
		if feature {
			p.until("the list and the state read again", func(string) bool {
				return len(p.listKinds(m)) > 0 && p.requested(m, wire.RequestConversationHidden) > 0
			})
			if p.requested(m, wire.RequestConversationHidden) == 0 {
				t.Error("the state was not read")
			}
			for _, r := range p.log.Since(m) {
				if r.Type == wire.RequestConversationHidden && strings.Contains(string(r.Line), `"hidden"`) {
					t.Error("the change was sent again")
				}
			}
		} else {
			if got := hideNotice(p.app); !strings.Contains(got, "could not be refreshed") {
				t.Errorf("notice %q", got)
			}
		}
		if p.app.conversationID != open {
			t.Error("the chat moved")
		}
	}
}

// "The reply to a change is never dropped ... a success makes the list that is
// open now read again": also where the reply is handled after the TUI began to
// reconnect, on the list open on the new connection.
func TestChooserSuccessOfAChangeHandledAfterReconnectionReadsTheOpenList(t *testing.T) {
	p := startProxied(t, true)
	id := p.conv("/ws/here", "one")
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	p.outcome(p.key("", runesKey("h")))
	p.selectRow(id)
	change := firstOf[listChangeMsg](t, messagesOf(p.key("", runesKey("x"))))
	old := p.app.cl
	p.run(p.app.reconnect())
	p.until("reconnected", func(string) bool { return p.app.state.ConnState == ConnStateConnected && p.app.cl != old })
	p.app.conv.loaded = true
	m := p.log.Mark()
	_, cmd := p.app.Update(change)
	if cmd == nil || p.app.conv.loaded {
		t.Fatal("the open list was not set to read again")
	}
	for _, msg := range messagesOf(cmd) {
		p.app.Update(msg)
	}
	if kinds := p.listKinds(m); len(kinds) != 1 || !kinds[0] {
		t.Fatalf("the reading again was %v, want one inclusive reading", kinds)
	}
}
