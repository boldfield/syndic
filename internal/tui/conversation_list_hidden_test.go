package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/wire"
)

func tabKey() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyTab} }

func boolPtr(b bool) *bool { return &b }

// v22 section 4, the chooser: Tab gives the keyboard from the filter to the
// list with text and selection kept; "/" gives it back with the text kept.
func TestChooserTabAndSlashPassTheKeyboardKeepingTextAndSelection(t *testing.T) {
	a := chooserApp(t)
	a.Update(runesKey("/"))
	a.Update(runesKey("question"))
	a.Update(tea.KeyMsg{Type: tea.KeyDown})
	want := selectedID(a)
	a.Update(tabKey())
	if a.conv.filtering || a.conv.filter != "question" || selectedID(a) != want {
		t.Fatalf("after Tab: filtering %v, filter %q, selected %q (want %q)", a.conv.filtering, a.conv.filter, selectedID(a), want)
	}
	a.Update(runesKey("/"))
	if !a.conv.filtering || a.conv.filter != "question" {
		t.Fatalf("after /: filtering %v, filter %q", a.conv.filtering, a.conv.filter)
	}
	a.Update(tabKey())
	a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if a.conv != nil {
		t.Error("Esc did not close the list")
	}
}

// While the filter has the keyboard, h is text of the filter and sends nothing.
func TestChooserHWhileFilteringIsFilterText(t *testing.T) {
	a := chooserApp(t)
	a.Update(runesKey("/"))
	_, cmd := a.Update(runesKey("h"))
	if cmd != nil || a.conv.filter != "h" || a.conv.inclusive {
		t.Errorf("cmd %v, filter %q, inclusive %v", cmd != nil, a.conv.filter, a.conv.inclusive)
	}
}

func TestChooserHintLineNamesHAndTab(t *testing.T) {
	a := chooserApp(t)
	if v := a.View(); !strings.Contains(v, "h hidden") {
		t.Errorf("hint line lacks h:\n%s", v)
	}
	a.Update(runesKey("/"))
	if v := a.View(); !strings.Contains(v, "Tab") {
		t.Errorf("filter hint line lacks Tab:\n%s", v)
	}
	all := strings.Join(keyHelp, "\n")
	for _, want := range []string{"h (conversation list)", "x (conversation list)", "Tab (conversation list)"} {
		if !strings.Contains(all, want) {
			t.Errorf("/help does not list %q", want)
		}
	}
}

// Against an engine with v21 and without hiding, h says so and sends nothing;
// Tab and / work.
func TestChooserHWithoutTheFeatureSendsNothing(t *testing.T) {
	p := startProxiedWith(t, true, []string{wire.FeatureConversationHidden})
	p.conv("/ws/here", "one")
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	m := p.log.Mark()
	_, cmd := p.app.Update(runesKey("h"))
	sent := p.sentOfTypes(m, wire.RequestConversations)
	if cmd != nil || p.app.conv.inclusive || len(sent) != 0 {
		t.Errorf("h sent something: command returned %v, requests %v, inclusive %v", cmd != nil, sent, p.app.conv.inclusive)
	}
	if v := p.app.View(); !strings.Contains(v, "does not support hiding") {
		t.Errorf("no notice that hiding is not supported:\n%s", v)
	}
	p.app.Update(runesKey("/"))
	if !p.app.conv.filtering {
		t.Error("/ did not give the keyboard to the filter")
	}
	p.app.Update(tabKey())
	if p.app.conv.filtering {
		t.Error("Tab did not give the keyboard to the list")
	}
}

// h keeps the selected row when it is still listed, though it is not the
// first of the new reading; with no row selected it keeps nothing.
func TestChooserHKeepsTheSelectedRow(t *testing.T) {
	p := startProxied(t, true)
	for _, n := range []string{"alpha", "beta", "gamma"} {
		p.conv("/ws/here", n)
	}
	hidden := p.conv("/ws/here", "delta")
	p.hide(hidden)
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	p.app.Update(tea.KeyMsg{Type: tea.KeyDown})
	p.app.Update(tea.KeyMsg{Type: tea.KeyDown})
	want := selectedID(p.app)
	if want == p.app.conv.visible()[0].ID {
		t.Fatal("the selection is the first row")
	}
	p.outcome(p.key("", runesKey("h")))
	if got := selectedID(p.app); got != want {
		t.Errorf("selected %q after h, want %q", got, want)
	}
	// A stale selection is not restored when none is selected at h.
	p.app.Update(runesKey("/"))
	p.app.Update(runesKey("nomatch"))
	p.app.Update(tabKey())
	p.outcome(p.key("", runesKey("h")))
	if got := selectedID(p.app); got != "" {
		t.Errorf("a stale selection %q was restored", got)
	}
}

// h pressed again while the reading of the first h is held keeps the row
// selected before either: once the current reading arrives it is selected, and
// the held one, let through later, is not drawn.
func TestChooserHTwiceWhileLoadingKeepsTheSelectedRow(t *testing.T) {
	p := startProxied(t, true)
	for _, n := range []string{"alpha", "beta", "gamma"} {
		p.conv("/ws/here", n)
	}
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	p.app.Update(tea.KeyMsg{Type: tea.KeyDown})
	p.app.Update(tea.KeyMsg{Type: tea.KeyDown})
	want := selectedID(p.app)
	if want == "" || want == p.app.conv.visible()[0].ID {
		t.Fatalf("the selection %q is not a later row", want)
	}
	held := p.key("", runesKey("h"))
	if held == nil {
		t.Fatal("h sent no request")
	}
	p.outcome(p.key("", runesKey("h")))
	if p.app.conv.inclusive {
		t.Fatal("two presses of h did not return to the default listing")
	}
	if got := selectedID(p.app); got != want {
		t.Errorf("selected %q after h twice, want %q", got, want)
	}
	p.outcome(held)
	if got := selectedID(p.app); got != want {
		t.Errorf("selected %q after the held reading arrived, want %q", got, want)
	}
}

// v22 section 6: Enter on a hidden row whose workspace walk reaches it on a
// later page: every page inclusive, no conversation_select, opened, still hidden.
func TestChooserEnterOnHiddenRowOnALaterPage(t *testing.T) {
	p := startProxied(t, true)
	hidden := p.hiddenOnSecondPage("/ws/here")
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	p.outcome(p.key("", runesKey("h")))
	for i := 0; selectedID(p.app) != hidden; i++ {
		if i > len(p.app.conv.visible()) {
			t.Fatal("the hidden row is not in the inclusive listing")
		}
		p.app.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	m := p.log.Mark()
	p.send(tea.KeyMsg{Type: tea.KeyEnter})
	p.wantOpen(hidden)
	kinds := p.listKinds(m)
	if len(kinds) < 2 {
		t.Fatalf("%d pages walked, want at least 2", len(kinds))
	}
	for i, k := range kinds {
		if !k {
			t.Errorf("page %d sent no include_hidden: true", i+1)
		}
	}
	if n := p.requested(m, wire.RequestConversationSelect); n != 0 {
		t.Errorf("%d conversation_select requests sent", n)
	}
	if !p.isHidden(hidden) {
		t.Error("Enter showed the conversation again")
	}
}

// A current reading that fails after an older one succeeded shows the error
// and no row.
func TestChooserCurrentReadingFailsAfterOlderSucceeded(t *testing.T) {
	p := startProxied(t, true)
	p.conv("/ws/here", "olderrow")
	p.enter("/conversations")
	p.until("list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	if v := p.app.View(); !strings.Contains(v, "olderrow") {
		t.Fatalf("the older reading is not drawn:\n%s", v)
	}
	p.log.Fail(func(r enginetest.SentRequest) bool { return r.Type == wire.RequestConversations })
	p.outcome(p.key("", runesKey("h")))
	if p.app.conv.err == nil || len(p.app.conv.items) != 0 {
		t.Errorf("err %v, items %+v", p.app.conv.err, p.app.conv.items)
	}
	v := p.app.View()
	if strings.Contains(v, "olderrow") {
		t.Errorf("a row of the older reading is drawn:\n%s", v)
	}
	if want := formatRefusal(p.app.conv.err); !strings.Contains(v, want) {
		t.Errorf("the error %q is not drawn:\n%s", want, v)
	}
}

// v22 section 4: h reads the other kind from the first page; until it is
// complete the list is loading and shows no row of the other kind; the filter
// and the selected row are kept; a hidden row is marked and the mark is not
// filter text; Enter on it opens it and does not show it again.
func TestChooserHChangesKindMarksHiddenAndEnterOpensWithoutShowing(t *testing.T) {
	p := startProxied(t, true)
	shown := p.conv("/ws/here", "shown one")
	hidden := p.conv("/ws/here", "hidden one")
	p.hide(hidden)
	p.enter("/conversations")
	p.until("default list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
	if len(p.app.conv.items) != 1 || p.app.conv.items[0].ID != shown {
		t.Fatalf("default listing: %+v", p.app.conv.items)
	}
	p.app.Update(runesKey("/"))
	p.app.Update(runesKey("one"))
	p.app.Update(tabKey())
	m := p.log.Mark()
	cmd := p.key("", runesKey("h"))
	if kinds := p.listKinds(m); len(kinds) != 0 {
		t.Fatalf("a request was sent before the command ran: %v", kinds)
	}
	if v := p.app.View(); !strings.Contains(v, "loading") || strings.Contains(v, "shown one") {
		t.Fatalf("while reading:\n%s", v)
	}
	if p.app.conv.filter != "one" {
		t.Errorf("filter %q", p.app.conv.filter)
	}
	p.outcome(cmd)
	if kinds := p.listKinds(m); len(kinds) != 1 || !kinds[0] {
		t.Fatalf("kinds %v, want [true]", kinds)
	}
	if got := len(p.app.conv.visible()); got != 2 {
		t.Fatalf("%d rows, want 2", got)
	}
	var marked int
	for _, r := range p.app.conv.visible() {
		line := p.app.conversationRow(r)
		if strings.Contains(line, "[hidden]") {
			marked++
			if r.ID != hidden {
				t.Errorf("wrong row marked: %s", line)
			}
		}
	}
	if marked != 1 {
		t.Errorf("%d rows marked, want 1", marked)
	}
	// The mark is not text the filter matches.
	p.app.Update(runesKey("/"))
	for range "one" {
		p.app.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	}
	p.app.Update(runesKey("hidden]"))
	if rows := p.app.conv.visible(); len(rows) != 0 {
		t.Errorf("the mark matched the filter: %+v", rows)
	}
	p.app.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	p.app.Update(runesKey(" one"))
	p.app.Update(tabKey())
	if selectedID(p.app) != hidden {
		t.Fatalf("selected %q, want the hidden row", selectedID(p.app))
	}
	// h again keeps the selected row when it is still listed; the default listing drops it.
	p.outcome(p.key("", runesKey("h")))
	if len(p.app.conv.visible()) != 0 || p.app.conv.inclusive {
		t.Errorf("default listing again: %+v", p.app.conv.items)
	}
	p.outcome(p.key("", runesKey("h")))
	if selectedID(p.app) != hidden {
		t.Errorf("selected %q after reading again, want %q", selectedID(p.app), hidden)
	}
	m = p.log.Mark()
	p.send(tea.KeyMsg{Type: tea.KeyEnter})
	p.wantOpen(hidden)
	if !p.isHidden(hidden) {
		t.Error("Enter showed the conversation again")
	}
	for _, k := range p.listKinds(m) {
		if !k {
			t.Error("the opening walk was not inclusive")
		}
	}
}

// A reading that is not the current one is not drawn but is seen; a current
// reading that fails shows its error and no row of an older one.
func TestChooserReadingsAreNumbered(t *testing.T) {
	a := chooserApp(t)
	a.conv = &convChooser{sel: -1}
	a.convEpoch++
	a.conv.epoch = a.convEpoch
	old := a.conv.epoch
	a.convEpoch++
	a.conv.epoch = a.convEpoch
	a.hidesPending = map[string]int{"seen": 1}
	stale := conversationsMsg{gen: a.gen, epoch: old, items: []wire.ConversationSummary{{ID: "seen"}, {ID: "other"}}}
	a.onConversations(stale)
	if a.conv.loaded || len(a.conv.items) != 0 {
		t.Fatalf("an older reading was drawn: %+v", a.conv)
	}
	if a.hideConflicts["seen"] != 1 {
		t.Errorf("an older reading was not seen: %v", a.hideConflicts)
	}
	// A hidden: true item of an inclusive reading is not seen as a conflict.
	a.onConversations(conversationsMsg{gen: a.gen, epoch: old, inclusive: true, items: []wire.ConversationSummary{{ID: "seen", Hidden: boolPtr(true)}}})
	if a.hideConflicts["seen"] != 1 {
		t.Errorf("a hidden item counted: %v", a.hideConflicts)
	}
	a.onConversations(conversationsMsg{gen: a.gen, epoch: a.conv.epoch, err: &wire.Error{Code: "boom"}})
	if a.conv.err == nil || len(a.conv.items) != 0 {
		t.Errorf("a failed current reading: err %v, items %+v", a.conv.err, a.conv.items)
	}
	if v := a.View(); strings.Contains(v, "other") {
		t.Errorf("a row of an older reading is drawn:\n%s", v)
	}
}

// A reading's reply after the list closed, after it was opened again and after
// h is dropped.
func TestChooserReadingOfClosedReopenedOrChangedListIsDropped(t *testing.T) {
	p := startProxied(t, true)
	p.conv("/ws/here", "one")
	p.enter("/conversations")
	cmd := p.app.readConversations() // a second reading under way: the opening's own is the first
	first := p.app.conv.epoch - 1
	p.app.closeConversations()
	p.outcome(cmd)
	if p.app.conv != nil {
		t.Fatal("a late reading reopened the list")
	}
	p.enter("/conversations")
	p.app.Update(conversationsMsg{gen: p.app.gen, epoch: first, items: []wire.ConversationSummary{{ID: "late"}}})
	if p.app.conv.loaded && len(p.app.conv.items) == 1 && p.app.conv.items[0].ID == "late" {
		t.Error("a reading of an earlier opening was drawn")
	}
	p.until("loaded", func(string) bool { return p.app.conv.loaded })
	cmd = p.key("", runesKey("h"))
	p.app.Update(conversationsMsg{gen: p.app.gen, epoch: p.app.conv.epoch - 1, items: []wire.ConversationSummary{{ID: "late"}}})
	if p.app.conv.loaded {
		t.Error("a reading from before h was drawn")
	}
	p.outcome(cmd)
	if !p.app.conv.loaded || !p.app.conv.inclusive {
		t.Error("the current reading was not drawn")
	}
}

// v22 section 6, "The TUI": with the filter holding the keyboard, h and x are
// added to the filter and nothing else happens, and n, /, the arrow keys, Esc
// and the armed detach are as before: n and / are text, the arrows move the
// selection, Esc closes the list, and Ctrl-C or Ctrl-D arms the detach without
// changing the list and detaches when pressed again. Enter is
// TestChooserFilterHoldingTheKeyboardEnterSwitchesToTheSelectedRow.
func TestChooserFilterHoldingTheKeyboardKeepsTheOtherKeysAsBefore(t *testing.T) {
	a := chooserApp(t)
	a.Update(runesKey("/"))
	a.Update(runesKey("question"))
	first := selectedID(a)
	a.Update(tea.KeyMsg{Type: tea.KeyDown})
	if second := selectedID(a); second == "" || second == first || !a.conv.filtering {
		t.Errorf("Down: selected %q after %q, filtering %v", second, first, a.conv.filtering)
	}
	a.Update(tea.KeyMsg{Type: tea.KeyUp})
	if got := selectedID(a); got != first {
		t.Errorf("Up: selected %q, want %q", got, first)
	}
	for _, k := range []string{"h", "x", "n", "/"} {
		if _, cmd := a.Update(runesKey(k)); cmd != nil {
			t.Errorf("%s while filtering sent something", k)
		}
	}
	if a.conv == nil || !a.conv.filtering || a.conv.filter != "questionhxn/" || a.conv.inclusive {
		t.Fatalf("filter %q, filtering %v, inclusive %v", a.conv.filter, a.conv.filtering, a.conv.inclusive)
	}
	// The armed detach: the first Ctrl-C or Ctrl-D arms and leaves the list,
	// the filter and the selection as they were; the second detaches.
	for _, key := range []tea.KeyMsg{keyCtrlC, keyCtrlD} {
		c := chooserApp(t)
		c.Update(runesKey("/"))
		c.Update(runesKey("question"))
		c.Update(tea.KeyMsg{Type: tea.KeyDown})
		before := selectedID(c)
		armOnce(t, c, key)
		if c.conv == nil || !c.conv.filtering || c.conv.filter != "question" || selectedID(c) != before {
			t.Fatalf("%s changed the list: %+v, selected %q, want %q", key, c.conv, selectedID(c), before)
		}
		if cmd := press(c, key); !isQuit(cmd) {
			t.Errorf("%s pressed again while filtering did not detach", key)
		}
	}
	b := chooserApp(t)
	b.Update(runesKey("/"))
	b.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if b.conv != nil {
		t.Error("Esc did not close the list while filtering")
	}
}

// v22 section 6, "The TUI": with the filter holding the keyboard, Enter is as
// before: it switches to the selected row of the filtered list and closes it.
func TestChooserFilterHoldingTheKeyboardEnterSwitchesToTheSelectedRow(t *testing.T) {
	r := startConvRig(t, 4)
	runTurn(t, r.driver, "first question")
	first := r.app.conversationID
	r.command("/new", "new conversation")
	runTurn(t, r.driver, "second question")
	second := r.app.conversationID

	r.command("/conversations", "first question", "second question")
	r.send(runesKey("/"))
	for _, c := range "first" {
		r.send(runesKey(string(c)))
	}
	if !r.app.conv.filtering {
		t.Fatal("the filter does not hold the keyboard")
	}
	if got := r.app.conv.visible(); len(got) != 1 || got[0].ID != first || selectedID(r.app) != first {
		t.Fatalf("filter keeps %v, selected %q, want %s", got, selectedID(r.app), first)
	}
	r.send(tea.KeyMsg{Type: tea.KeyEnter})
	r.until("the switch", func(string) bool { return r.app.conversationID == first })
	if r.app.conv != nil {
		t.Error("the list stayed open after Enter")
	}
	if r.app.conversationID == second {
		t.Error("still on the second conversation")
	}
}
