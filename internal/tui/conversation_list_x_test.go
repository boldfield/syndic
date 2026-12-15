package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/wire"
)

// inclusiveList opens the list in the inclusive kind and waits for it.
func (p *proxied) inclusiveList() {
	p.t.Helper()
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	p.outcome(p.key("", runesKey("h")))
}

// selectRow moves the selection to the row of id.
func (p *proxied) selectRow(id string) {
	p.t.Helper()
	p.app.resetSel()
	for i := 0; selectedID(p.app) != id; i++ {
		if i > len(p.app.conv.visible()) {
			p.t.Fatalf("row %s is not listed", id)
		}
		p.app.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
}

// pressX presses x, runs the request it made to its reply and gives the reply
// to the App; it returns what the App then asks for, run to its messages.
func (p *proxied) pressX() []tea.Msg {
	p.t.Helper()
	cmd := p.key("", runesKey("x"))
	if cmd == nil {
		p.t.Fatal("x sent no request")
	}
	msg := cmd()
	if _, ok := msg.(listChangeMsg); !ok {
		p.t.Fatalf("x made %T", msg)
	}
	_, next := p.app.Update(msg)
	return messagesOf(next)
}

func (p *proxied) handleAll(msgs []tea.Msg) {
	for _, m := range msgs {
		p.app.Update(m)
	}
}

// v22 section 4: x hides a row and shows a hidden one, the list is read again
// from its first page in the kind it has, and the chat stays, also where the
// row is the open conversation.
func TestChooserXHidesAndShowsAndReadsAgain(t *testing.T) {
	p := startProxied(t, true)
	open := p.conv("/ws/here", "open one")
	other := p.conv("/ws/here", "other one")
	p.enter("/switch " + open)
	p.wantOpen(open)
	p.inclusiveList()
	for _, id := range []string{other, open} {
		p.selectRow(id)
		m := p.log.Mark()
		msgs := p.pressX()
		if !p.isHidden(id) {
			t.Fatalf("x did not hide %s", id)
		}
		if p.app.conv == nil || p.app.conv.loaded {
			t.Fatal("the list was not set to read again")
		}
		p.handleAll(msgs)
		if kinds := p.listKinds(m); len(kinds) != 1 || !kinds[0] {
			t.Fatalf("the reading again was %v, want one inclusive reading", kinds)
		}
		if p.app.conversationID != open {
			t.Fatalf("the chat moved to %q", p.app.conversationID)
		}
		var row *wire.ConversationSummary
		for i, r := range p.app.conv.items {
			if r.ID == id {
				row = &p.app.conv.items[i]
			}
		}
		if row == nil || row.Hidden == nil || !*row.Hidden {
			t.Fatalf("row %s is not marked hidden after reading again", id)
		}
	}
	// And x on a hidden row shows it.
	p.selectRow(other)
	p.handleAll(p.pressX())
	if p.isHidden(other) {
		t.Error("x did not show the hidden row")
	}
	if p.app.showsOut[other] != 0 {
		t.Errorf("a show is still counted: %v", p.app.showsOut)
	}
}

// An x on the open conversation's row that shows it is this TUI's own pending
// show, from the time it is sent until its reply is handled.
func TestChooserXShowOfTheOpenRowIsAPendingShow(t *testing.T) {
	p := startProxied(t, true)
	open := p.conv("/ws/here", "open one")
	p.enter("/switch " + open)
	p.wantOpen(open)
	p.hide(open)
	p.inclusiveList()
	p.selectRow(open)
	cmd := p.key("", runesKey("x"))
	if p.app.showsOut[open] != 1 {
		t.Fatalf("the show is not counted: %v", p.app.showsOut)
	}
	_, next := p.app.Update(cmd())
	p.handleAll(messagesOf(next))
	if p.app.showsOut[open] != 0 || p.isHidden(open) || p.app.conversationID != open {
		t.Fatalf("shows %v, hidden %v, open %q", p.app.showsOut, p.isHidden(open), p.app.conversationID)
	}
}

// x with no row, on a row of another directory, on a row whose state is not
// known, while a read is under way, and in the default listing sends nothing;
// each state is reached by the keys that make it.
func TestChooserXDoesNothingWhereItHasNoEffect(t *testing.T) {
	p := startProxied(t, true)
	here := p.conv("/ws/here", "here one")
	elsewhere := p.conv("/ws/elsewhere", "elsewhere one")
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	m := p.log.Mark()
	nothing := func(why string) {
		t.Helper()
		_, cmd := p.app.Update(runesKey("x"))
		if sent := p.sentOfTypes(m, wire.RequestConversationHidden, wire.RequestConversations); cmd != nil || len(sent) != 0 {
			t.Errorf("%s: x sent something: command returned %v, requests %v", why, cmd != nil, sent)
		}
	}
	nothing("the default listing")
	walk := firstOf[conversationsMsg](t, messagesOf(p.key("", runesKey("h"))))
	m = p.log.Mark()
	nothing("a read of the list under way")
	p.app.Update(withoutHidden(walk))
	p.selectRow(here)
	nothing("a row whose state is not known")
	p.app.Update(walk) // an answer of the reading before is dropped: the reading is still the same one
	p.outcome(p.key("", runesKey("h")))
	p.outcome(p.key("", runesKey("h")))
	m = p.log.Mark()
	for i, r := range p.app.conv.visible() { // the arrow keys skip it: the guard is for a selection that is not made by them
		if r.ID == elsewhere {
			p.app.conv.sel = i
		}
	}
	nothing("a row of another directory")
	p.app.Update(runesKey("/"))
	p.app.Update(runesKey("nomatch"))
	p.app.Update(tabKey())
	if len(p.app.conv.visible()) != 0 {
		t.Fatal("the filter matches a row")
	}
	nothing("no row selected")
}

// Against an engine without the feature x says so and sends nothing.
func TestChooserXWithoutTheFeatureSendsNothing(t *testing.T) {
	p := startProxiedWith(t, true, []string{wire.FeatureConversationHidden})
	p.conv("/ws/here", "one")
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	m := p.log.Mark()
	_, cmd := p.app.Update(runesKey("x"))
	if sent := p.sentOfTypes(m, wire.RequestConversationHidden, wire.RequestConversations); cmd != nil || len(sent) != 0 {
		t.Errorf("x sent something: command returned %v, requests %v", cmd != nil, sent)
	}
	if v := p.app.View(); !strings.Contains(v, "does not support hiding") {
		t.Errorf("no notice that hiding is not supported:\n%s", v)
	}
}

// While the filter holds the keyboard x is text of the filter.
func TestChooserXWhileFilteringIsFilterText(t *testing.T) {
	a := chooserApp(t)
	a.Update(runesKey("/"))
	if _, cmd := a.Update(runesKey("x")); cmd != nil || a.conv.filter != "x" {
		t.Errorf("cmd %v, filter %q", cmd != nil, a.conv.filter)
	}
}

func TestChooserHintLineAndHelpNameX(t *testing.T) {
	a := chooserApp(t)
	if v := a.View(); !strings.Contains(v, "x hide/show") {
		t.Errorf("hint line lacks x:\n%s", v)
	}
	if !strings.Contains(strings.Join(keyHelp, "\n"), "x (conversation list)") {
		t.Error("/help does not list x")
	}
}

// startReading sets the open list to a new inclusive reading under way and
// returns the walk's answer for it, whose rows were sent without hidden.
func startReading(p *proxied, ids ...string) conversationsMsg {
	p.app.conv.inclusive = true
	_ = p.app.readConversations()
	ws := "/ws/here"
	msg := conversationsMsg{gen: p.app.gen, epoch: p.app.conv.epoch, inclusive: true}
	for _, id := range ids {
		msg.items = append(msg.items, wire.ConversationSummary{ID: id, Workspace: &ws})
	}
	return msg
}

// Two rows sent without hidden in one reading: marked not known until each
// read answers; both marks are set and the list is not read again.
func TestChooserRowsSentWithoutHiddenAreReadAndMarked(t *testing.T) {
	p := startProxied(t, true)
	a := p.conv("/ws/here", "one")
	b := p.conv("/ws/here", "two")
	p.hide(b)
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	m := p.log.Mark()
	_, cmd := p.app.Update(startReading(p, a, b))
	reads := messagesOf(cmd)
	if len(reads) != 2 {
		t.Fatalf("%d reads started, want 2", len(reads))
	}
	for _, r := range p.app.conv.items {
		if !strings.Contains(p.app.conversationRow(r), "not known") {
			t.Errorf("row %s is not marked not known", r.ID)
		}
	}
	for _, r := range reads {
		_, again := p.app.Update(r)
		if again != nil {
			t.Error("a read of a row of the current reading caused a reading again")
		}
	}
	if !p.app.conv.loaded {
		t.Error("the list was read again")
	}
	if got := p.log.Count(m, wire.RequestConversations); got != 0 {
		t.Errorf("%d listings after the rows", got)
	}
	for _, r := range p.app.conv.items {
		line := p.app.conversationRow(r)
		if strings.Contains(line, "not known") || strings.Contains(line, "[hidden]") != (r.ID == b) {
			t.Errorf("row %s: %s", r.ID, line)
		}
	}
	// The mark is not text the filter matches.
	p.app.Update(runesKey("/"))
	p.app.Update(runesKey("known"))
	if rows := p.app.conv.visible(); len(rows) != 0 {
		t.Errorf("the mark matched the filter: %+v", rows)
	}
}

// A read of a row that fails leaves the row not known, says so, and x does
// nothing on it.
func TestChooserFailedRowReadLeavesTheRowNotKnown(t *testing.T) {
	p := startProxied(t, true)
	a := p.conv("/ws/here", "one")
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	p.log.Fail(func(r enginetest.SentRequest) bool { return r.Type == wire.RequestConversationHidden })
	_, cmd := p.app.Update(startReading(p, a))
	p.handleAll(messagesOf(cmd))
	if row := p.app.conv.items[0]; row.Hidden != nil || !strings.Contains(p.app.conversationRow(row), "not known") {
		t.Fatalf("row %+v", row)
	}
	if v := p.app.View(); !strings.Contains(v, "could not read whether conversation") {
		t.Errorf("the failure is not said:\n%s", v)
	}
	p.app.conv.loaded = true
	if _, cmd := p.app.Update(runesKey("x")); cmd != nil {
		t.Error("x acted on a row not known")
	}
}

// An answer that raises the highest seq reads the list that is open now again,
// where it is of a read of an earlier reading, also while that list loads; a
// first observation at seq 0 does not.
func TestChooserRiseOfSeqReadsTheListAgain(t *testing.T) {
	p := startProxied(t, true)
	id := p.conv("/ws/here", "one")
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	early := startReading(p, id)
	_ = p.app.readConversations() // a later reading is current, and loading
	answer := func(seq int64) rowReadMsg {
		return rowReadMsg{gen: p.app.gen, epoch: early.epoch, conv: id, cl: p.app.cl,
			reply: wire.ConversationHiddenReply{ID: id, Hidden: true, Seq: seq}}
	}
	before := p.app.conv.epoch
	if _, cmd := p.app.Update(answer(0)); cmd != nil || p.app.conv.epoch != before {
		t.Fatal("a first observation at seq 0 caused a reading again")
	}
	_, cmd := p.app.Update(answer(3))
	if cmd == nil || p.app.conv.epoch != before+1 || p.app.conv.loaded {
		t.Fatalf("a rise did not read the loading list again: epoch %d", p.app.conv.epoch)
	}
	if _, cmd := p.app.Update(answer(3)); cmd != nil {
		t.Error("an answer that does not raise caused a reading again")
	}
	for _, row := range p.app.conv.items {
		if row.Hidden != nil {
			t.Errorf("an answer of an earlier reading set a mark on %s", row.ID)
		}
	}
	// The answer of a reconciling read counts the same.
	_, cmd = p.app.Update(hiddenReadMsg{conv: id, cl: p.app.cl, reply: wire.ConversationHiddenReply{ID: id, Seq: 5}})
	if cmd == nil || p.app.conv.epoch != before+2 {
		t.Error("the answer of a read raising the seq did not read the list again")
	}
}

// An answer that arrived on an earlier connection sets no mark and counts
// nowhere.
func TestChooserRowReadOfAnEarlierConnectionSetsNoMark(t *testing.T) {
	p := startProxied(t, true)
	id := p.conv("/ws/here", "one")
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	msg := startReading(p, id)
	p.app.Update(msg)
	_, cmd := p.app.Update(rowReadMsg{gen: p.app.gen, epoch: msg.epoch, conv: id, cl: &client.Client{},
		reply: wire.ConversationHiddenReply{ID: id, Hidden: true, Seq: 100}})
	if cmd != nil || p.app.conv.items[0].Hidden != nil || len(p.app.hiddenSeqs) != 0 {
		t.Errorf("an old connection's answer was used: %v %v", p.app.conv.items[0].Hidden, p.app.hiddenSeqs)
	}
}

// The reply to a change is never dropped: with the list closed it is reported,
// opens no list and counts in the highest seq; a success that stores nothing
// reads an open list again, in its kind now; a refusal is reported as one.
func TestChooserReplyOfAChangeWhateverBecameOfTheList(t *testing.T) {
	p := startProxied(t, true)
	id := p.conv("/ws/here", "one")
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	ok := listChangeMsg{conv: id, hide: false, cl: p.app.cl, reply: wire.ConversationHiddenReply{ID: id, Seq: 0}}
	// Open and in the default kind: read again, without a rise.
	_, cmd := p.app.Update(ok)
	if cmd == nil || p.app.conv.loaded || p.app.conv.inclusive {
		t.Fatalf("a success that stores nothing did not read the list again, in its kind")
	}
	p.app.closeConversations()
	ok.reply.Seq = 7
	if _, cmd := p.app.Update(ok); cmd != nil || p.app.conv != nil {
		t.Fatal("a reply opened a list that was closed")
	}
	if p.app.hiddenSeqs[id] != 7 || !strings.Contains(hideNotice(p.app), "is shown") {
		t.Errorf("seq %v, notice %q", p.app.hiddenSeqs, hideNotice(p.app))
	}
	refused := listChangeMsg{conv: id, hide: true, cl: p.app.cl, err: &wire.Error{Code: wire.ErrorCodeNotFound}}
	if _, cmd := p.app.Update(refused); cmd != nil || p.app.conv != nil {
		t.Error("a refusal did something")
	}
	if got := hideNotice(p.app); !strings.Contains(got, "x: conversation "+id) {
		t.Errorf("the refusal is not reported: %q", got)
	}
}

// A success of /hide or /unhide from the chat reads an open list again.
func TestChooserListReadAgainAfterAChatShow(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	setHiddenElsewhere(t, r, id, true)
	msg := enterHide(t, r, "/unhide")
	r.app.conv = &convChooser{sel: -1, loaded: true}
	_, cmd := r.app.Update(msg)
	if cmd == nil || r.app.conv.loaded {
		t.Error("the open list was not read again")
	}
}

// An x with no answer is not known, is not sent again and moves nothing; once
// connected again an open list is read again if hello has the feature, and the
// TUI says it could not be refreshed if not.
func TestChooserXWithNoAnswer(t *testing.T) {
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
		open := p.app.conversationID
		_, cmd := p.app.Update(listChangeMsg{conv: id, hide: true, cl: p.app.cl, err: errors.Join(client.ErrNoReply, errors.New("ended"))})
		if cmd != nil || len(p.app.hiddenUnknown) != 1 || !p.app.hiddenUnknown[0].list {
			t.Fatalf("feature %v: cmd %v, pending %+v", feature, cmd != nil, p.app.hiddenUnknown)
		}
		if got := hideNotice(p.app); !strings.Contains(got, "not known") || !strings.Contains(got, "may still take effect") {
			t.Errorf("feature %v: notice %q", feature, got)
		}
		cmds := p.app.afterReconnectHidden()
		if feature {
			if len(cmds) != 2 || p.app.conv.loaded {
				t.Errorf("%d commands, loaded %v: want a read of the state and of the list", len(cmds), p.app.conv.loaded)
			}
		} else if len(cmds) != 0 || !strings.Contains(hideNotice(p.app), "could not be refreshed") {
			t.Errorf("%d commands, notice %q", len(cmds), hideNotice(p.app))
		}
		if p.app.conversationID != open {
			t.Error("the chat moved")
		}
	}
}
