package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// resize gives the App another terminal size; the replies of the last
// message's reads stay to be handled.
func (r *sandboxRig) resize(w, h int) {
	last := r.last
	r.update(tea.WindowSizeMsg{Width: w, Height: h})
	r.last = last
}

// esc presses Esc.
func (r *sandboxRig) esc() { r.update(tea.KeyMsg{Type: tea.KeyEsc}) }

// key presses one key, keeping the replies of the last message's reads.
func (r *sandboxRig) key(k tea.KeyType) {
	last := r.last
	r.update(tea.KeyMsg{Type: k})
	r.last = last
}

// fillChat puts n finished turns of the open conversation in the chat, each
// with an answer of several lines, so the chat is longer than the window.
func (r *sandboxRig) fillChat(n int) {
	r.t.Helper()
	a := r.app
	for i := 1; i <= n; i++ {
		id := fmt.Sprintf("old-%d", i)
		var answer []string
		for j := range 6 {
			answer = append(answer, fmt.Sprintf("answer %d line %d", i, j))
		}
		addTurn(a, id, int64(i), "approved", fmt.Sprintf("question %d", i), strings.Join(answer, "\n"))
		a.state.Scope.add(id)
	}
	endFirstLoad(a)
}

// chatNoticeRows is every row of the chat, as laid out now, that a notice of
// this delta is drawn as, in the chat's order.
func (r *sandboxRig) chatNoticeRows() []string {
	l := r.app.layoutChat()
	var rows []string
	for i, row := range l.rows {
		if strings.HasPrefix(row.Item, noticeItemPrefix) && i < len(l.lines) {
			rows = append(rows, l.lines[i])
		}
	}
	return rows
}

// wantNoticesWhole checks, through App.View, that each notice wanted is in
// the chat and readable whole by scrolling it: every row the chat draws a
// notice as is seen on some page as PgDn moves the chat from its top to its
// bottom, no row is wider than the terminal, and the rows, joined, carry each
// notice entire. The chat is left at the bottom. The body must be the chat's.
func (r *sandboxRig) wantNoticesWhole(what string, present, admitted bool) {
	r.t.Helper()
	a := r.app
	r.wantNotice(what, present, admitted)
	if a.tab != tabChat || len(a.panel) > 0 || a.conv != nil || a.question != nil || a.confirm != nil || a.applyForm != nil {
		r.t.Fatalf("%s: the body is not the chat's", what)
	}
	want := r.chatNoticeRows()
	r.key(tea.KeyHome)
	seen := map[string]bool{}
	for range 400 {
		for _, row := range strings.Split(a.View(), "\n") {
			if cellWidth(row) > a.width {
				r.t.Errorf("%s: a row wider than %d: %q", what, a.width, row)
			}
			seen[strings.TrimRight(row, " ")] = true
		}
		before := a.layoutChat().first
		r.key(tea.KeyPgDown)
		if a.layoutChat().first == before {
			break
		}
	}
	for _, row := range want {
		if !seen[strings.TrimRight(row, " ")] {
			r.t.Errorf("%s: the chat's row %q is on no page", what, row)
		}
	}
	whole := flat(strings.Join(want, " "))
	if got := strings.Contains(whole, noticePresentState); got != present {
		r.t.Errorf("%s: the notice of the present state whole in the chat's rows = %v, want %v:\n%s", what, got, present, strings.Join(want, "\n"))
	}
	if got := strings.Contains(whole, noticeAdmittedTurn); got != admitted {
		r.t.Errorf("%s: the notice of the admitted turn whole in the chat's rows = %v, want %v:\n%s", what, got, admitted, strings.Join(want, "\n"))
	}
	r.key(tea.KeyEnd)
}

// wantOnScreen checks that a chat following at the bottom shows the text
// whole in the frame now.
func (r *sandboxRig) wantOnScreen(what, text string) {
	r.t.Helper()
	if v := r.app.View(); !strings.Contains(flat(v), text) {
		r.t.Errorf("%s: %q is not on the screen:\n%s", what, text, v)
	}
}

// Deliverable 4: the notice of the present state is shown in the chat when a
// snapshot arrives that gives a stored opt-out the roster no longer permits,
// once for a conversation while it stays open: not again at a submit, not
// again at a later read of the same state, and not while no snapshot is
// held: it leaves the chat at a moment that drops the snapshot and at a
// reconnect, and the read that shows the state again puts it back, one row.
// Another conversation opened has its own, and its chat does not carry the
// first conversation's. Where the first snapshot after a reconnect shows the
// state for the first time, it is shown then. A chat following at the bottom
// shows it when it arrives.
func TestSandboxPresentStateNoticeOncePerOpening(t *testing.T) {
	t.Run("shown at the opening", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature) // openFix
		r := newSandboxRig(t, eng)
		r.wantNoticeCounts("the read not answered", 0, 0)
		r.handle(r.one("the connection"))
		r.wantNoticeCounts("the read answered", 1, 0)
		r.wantOnScreen("the read answered", noticePresentState)

		r.submit("t1", "", true)
		r.wantNoticeCounts("a submit: the admitted turn's, not the present state's again", 1, 1)
		r.endTurn("t1")
		r.submit("t2", "", false)
		r.wantNoticeCounts("a submit whose reply says nothing", 1, 1)
		r.endTurn("t2")

		// An event drops the snapshot: while none is held the notice is not
		// in the chat; the read of the same state puts it back, once.
		o := at(openFix, 2)
		eng.reply.Store(&o)
		r.event(sandboxConv, 2, true)
		r.wantPhrase("the event, its read not answered", phraseChecking)
		r.wantNoticeCounts("the event, its read not answered", 0, 1)
		r.handle(r.one("the event"))
		r.wantNoticeCounts("the same state read again", 1, 1)
		r.wantOnScreen("the same state read again", noticePresentState)

		r.reconnect()
		r.wantPhrase("reconnected, the read not answered", phraseChecking)
		r.wantNoticeCounts("reconnected, the read not answered", 0, 1)
		r.handle(r.one("the reconnect"))
		r.wantPhrase("the reconnect's read", phraseNotPermitted)
		r.wantNoticeCounts("the same opening after a reconnect", 1, 1)

		r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
		r.wantNoticeCounts("conv-2 opened, its read not answered: conv-1's notices are not its", 0, 0)
		r.handle(r.one("conv-2"))
		r.wantNoticeCounts("conv-2's read", 1, 0)
		r.wantOnScreen("conv-2's read", noticePresentState)
	})
	t.Run("first shown after a reconnect", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		eng.reply.Store(&plainFix)
		r := newSandboxRig(t, eng)
		r.handle(r.one("the connection"))
		r.wantNoticeCounts("no opt-out", 0, 0)
		eng.reply.Store(&openFix) // the engine started again under a roster that withdrew the key
		r.reconnect()
		r.wantNoticeCounts("reconnected, the read not answered", 0, 0)
		r.handle(r.one("the reconnect"))
		r.wantNoticeCounts("the first snapshot that shows the state", 1, 0)
		r.wantOnScreen("the first snapshot that shows the state", noticePresentState)
	})
	t.Run("once while the conversation stays open", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature) // openFix
		r := newSandboxRig(t, eng)
		r.handle(r.one("the connection"))
		r.wantNoticeCounts("the read answered", 1, 0)
		// Another client removes the opt-out, then stores it again: the
		// state returns, and the notice was shown for this opening.
		p := at(plainFix, 2)
		eng.reply.Store(&p)
		r.event(sandboxConv, 2, false)
		r.handle(r.one("the clearing event"))
		r.wantPhrase("no opt-out", "")
		r.wantNoticeCounts("no opt-out: the notice states the present, and left", 0, 0)
		o := at(openFix, 3)
		eng.reply.Store(&o)
		r.event(sandboxConv, 3, true)
		r.handle(r.one("the opt-out stored again"))
		r.wantPhrase("the opt-out stored again", phraseNotPermitted)
		r.wantNoticeCounts("the state returned in the same opening", 1, 0)
	})
}

// Deliverables 4 and 5: both notices are rows of the chat, and no key
// dismisses them: Esc, Enter and a cycle of Tab leave them, and they are
// read whole by scrolling. The notice of the admitted turn is history and
// stays: a clearing event, a snapshot of another state, a lost connection
// and a reconnect leave it. The notice of the present state states the
// present and leaves no row behind: it is gone while the snapshot is dropped
// and while the snapshot says another state, gone while the connection is
// lost, and back, once, when the read after the reconnect shows the state
// again.
func TestSandboxNoticesAreRowsOfTheChat(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantNoticeCounts("the read answered", 1, 0)
	r.submit("t1", "", true)
	r.wantNoticeCounts("the turn admitted", 1, 1)

	// A short message on the line under the body is left alone by both.
	r.app.say("hidden")
	if v := r.app.View(); !strings.Contains(v, "hidden") {
		t.Fatal("the outcome is not shown")
	}
	r.esc()
	r.key(tea.KeyEnter)
	r.wantNoticeCounts("Esc and Enter", 1, 1)
	for range r.app.tabCount() {
		r.key(tea.KeyTab)
		r.wantNoticeCounts("Tab", 1, 1)
	}
	if r.app.tab != tabChat {
		t.Fatalf("the tabs did not cycle back to the chat: %v", r.app.tab)
	}
	r.wantNoticesWhole("back on the chat", true, true)
	r.endTurn("t1")
	r.wantNoticeCounts("the turn ended", 1, 1)

	// The clearing event drops the snapshot: the line says checking, the
	// chat keeps the admitted turn's row and the present state's is gone;
	// the read gives another state, and it stays gone.
	p := at(plainFix, 2)
	eng.reply.Store(&p)
	r.event(sandboxConv, 2, false)
	r.wantPhrase("the event", phraseChecking)
	r.wantNoticeCounts("the event dropped the snapshot", 0, 1)
	r.wantSentenceOnScreen("the event dropped the snapshot", noticePresentState, false)
	r.handle(r.one("the event"))
	r.wantPhrase("the read answered", "")
	r.wantNoticeCounts("a snapshot of another state", 0, 1)
	r.wantSentenceOnScreen("a snapshot of another state", noticePresentState, false)

	// The opt-out is stored again, and read: the notice is back, one row.
	o := at(openFix, 3)
	eng.reply.Store(&o)
	r.event(sandboxConv, 3, true)
	r.handle(r.one("the opt-out stored again"))
	r.wantPhrase("the opt-out stored again", phraseNotPermitted)
	r.wantNoticeCounts("the opt-out stored again", 1, 1)

	// The connection is lost, and made again: the chat keeps the admitted
	// turn's row through both; the present state's is gone while no
	// connection holds a snapshot, and the read after the reconnect shows it
	// once more.
	_, connect := r.app.Update(eventMsg{gen: r.app.gen, err: errors.New("connection reset")})
	if r.app.sandboxHeld() != nil {
		t.Fatal("a snapshot held with no connection")
	}
	if v := r.app.View(); !strings.Contains(v, "engine: reconnecting") {
		t.Fatalf("not reconnecting:\n%s", v)
	}
	r.wantNoticeCounts("the connection lost, none made yet", 0, 1)
	r.wantSentenceOnScreen("the connection lost, none made yet", noticePresentState, false)
	r.wantPhrase("the connection lost", "")
	r.update(finishConnect(t, r.app, connect))
	r.wantPhrase("connected, the read not answered", phraseChecking)
	r.wantNoticeCounts("connected, the read not answered", 0, 1)
	r.handle(r.one("the reconnect"))
	r.wantPhrase("the read answered", phraseNotPermitted)
	r.wantNoticeCounts("the same opening after the reconnect", 1, 1)
	r.wantNoticesWhole("the same opening after the reconnect", true, true)
}

// wantSentenceOnScreen checks whether the frame, as drawn now, carries the
// sentence whole, and whether the chat's rows do.
func (r *sandboxRig) wantSentenceOnScreen(what, sentence string, want bool) {
	r.t.Helper()
	if got := strings.Contains(r.screen(), sentence); got != want {
		r.t.Errorf("%s: %q on the screen = %v, want %v:\n%s", what, sentence, got, want, r.app.View())
	}
	if got := strings.Contains(flat(chatBody(r.app)), sentence); got != want {
		r.t.Errorf("%s: %q in the chat's rows = %v, want %v:\n%s", what, sentence, got, want, chatBody(r.app))
	}
}

// Deliverable 5: the notice of an admitted turn is of its turn and its
// conversation, not of an opening. A reply to a submit, carrying
// opt_out_not_applied, that is handled after the operator switched to another
// conversation is shown in that conversation's chat nowhere, and is not lost:
// when the conversation it was submitted in is opened again and its turn's
// record read, the notice stands immediately after that turn's rows, on
// screen with the chat at the bottom, and a read answered then shows it no
// second time. The reply of the open conversation is shown when handled,
// whether or not a snapshot is held, beside its turn.
func TestSandboxAdmittedTurnNoticeFollowsItsTurn(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	opening := r.one("the connection")
	eng.submit.Store(&wire.SubmitReply{TurnID: "t1", ConversationID: sandboxConv, OptOutNotApplied: true})
	late := r.sendEnter("hello")
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
	conv2 := r.one("conv-2")
	r.update(late)
	r.wantNoticeCounts("conv-1's reply handled in conv-2", 0, 0)
	r.wantSentenceOnScreen("conv-1's reply handled in conv-2", noticeAdmittedTurn, false)
	if n := r.app.notices; len(n) != 1 || n[0].conv != sandboxConv || n[0].turn != "t1" || n[0].lines[0] != noticeAdmittedTurn {
		t.Fatalf("the notice is not kept as conv-1's, of turn t1: %+v", n)
	}
	r.handle(opening)
	r.wantNoticeCounts("conv-1's late read", 0, 0)

	// conv-2's own reply is shown when handled, with no snapshot held.
	eng.submit.Store(&wire.SubmitReply{TurnID: "t2", ConversationID: "conv-2", OptOutNotApplied: true})
	r.enter("again")
	r.wantNoticeCounts("conv-2's reply, no snapshot held", 0, 1)
	r.wantOnScreen("conv-2's reply", noticeAdmittedTurn)
	r.wantPhrase("a turn recorded required open, no snapshot held", "")
	r.handle(conv2)
	r.wantNoticeCounts("conv-2's read: the present state's, not the admitted turn's again", 1, 1)
	r.endTurn("t2")

	// Back to conv-1, which lists t1: while its record loads the notice
	// waits with it; read, the turn is drawn with the notice right after
	// its rows, and conv-2's notice is not here.
	eng.answerTurn("t1", wire.TurnReply{State: "approved", Preset: "review"})
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: sandboxConv, Turns: []wire.ConversationTurnSummary{{ID: "t1"}}}})
	back := r.one("conv-1 opened again")
	if !r.app.firstLoadInProgress() {
		t.Fatal("conv-1's record is not loading")
	}
	r.readRecords()
	if r.app.firstLoadInProgress() {
		t.Fatal("conv-1's record did not load")
	}
	r.wantNoticeCounts("conv-1 opened again, its record read", 0, 1)
	r.wantOnScreen("conv-1 opened again", noticeAdmittedTurn)
	r.wantNoticeBesideTurn("conv-1 opened again", "t1", noticeAdmittedTurn)
	r.handle(back)
	r.wantNoticeCounts("conv-1's read: the present state's; the admitted turn's not again", 1, 1)
	r.wantNoticeBesideTurn("conv-1's read", "t1", noticeAdmittedTurn)
	r.wantNoticesWhole("conv-1's read", true, true)
}

// wantNoticeBesideTurn checks that the chat, as laid out now, draws the
// turn's rows and then, immediately after them, the notice's rows.
func (r *sandboxRig) wantNoticeBesideTurn(what, turn, notice string) {
	r.t.Helper()
	l := r.app.layoutChat()
	end := -1
	for i, row := range l.rows {
		if strings.HasPrefix(row.Item, turn+"/") || row.Item == turn {
			end = i + 1
		}
	}
	if end < 0 {
		r.t.Fatalf("%s: turn %s is not drawn:\n%s", what, turn, chatBody(r.app))
	}
	if end >= len(l.rows) || !strings.HasPrefix(l.rows[end].Item, noticeItemPrefix) {
		r.t.Fatalf("%s: no notice follows turn %s's rows:\n%s", what, turn, chatBody(r.app))
	}
	item := l.rows[end].Item
	var rows []string
	for i := end; i < len(l.rows) && l.rows[i].Item == item; i++ {
		rows = append(rows, l.lines[i])
	}
	if got := flat(strings.Join(rows, " ")); !strings.Contains(got, notice) {
		r.t.Errorf("%s: the notice after turn %s is not %q: %q", what, turn, notice, got)
	}
}

// Deliverables 4 and 5: Enter is pressed while the opening read is
// outstanding (line 25), and the two replies, the read's and the submit's
// carrying opt_out_not_applied, are then handled with no key between them,
// as they arrive in one frame. Both notices are in the chat, in the order
// handled, each whole, at 100x30 and at the smallest size the TUI draws,
// 40x10, where the chat is scrolled to read them. The submit goes over the
// wire. The status line carries the phrase of the snapshot beside them.
func TestSandboxNoticesCoexistInEitherOrder(t *testing.T) {
	sizes := []struct{ w, h int }{{100, 30}, {40, 10}}
	for _, size := range sizes {
		for _, presentFirst := range []bool{true, false} {
			name := map[bool]string{true: "present state first", false: "admitted turn first"}[presentFirst]
			t.Run(name+"/"+strconv.Itoa(size.w)+"x"+strconv.Itoa(size.h), func(t *testing.T) {
				eng := newSandboxEngine(t, sandboxFeature) // openFix
				r := newSandboxRig(t, eng)
				r.resize(size.w, size.h)
				opening := r.one("the connection")
				eng.submit.Store(&wire.SubmitReply{TurnID: "t1", ConversationID: sandboxConv, OptOutNotApplied: true})
				admitted := r.sendEnter("hello")
				// The line's phrase before the fit, which at 40 cells drops it.
				if got := r.phrases(); got != phraseChecking {
					t.Errorf("Enter while checking: the line carries %q", got)
				}
				first, second := noticePresentState, noticeAdmittedTurn
				if presentFirst {
					r.handle(opening)
					r.wantNoticesWhole("the present state", true, false)
					r.update(admitted)
					r.wantNoticesWhole("then the admitted turn", true, true)
				} else {
					first, second = second, first
					r.update(admitted)
					r.wantNoticesWhole("the admitted turn", false, true)
					r.handle(opening)
					r.wantNoticesWhole("then the present state", true, true)
				}
				body := flat(chatBody(r.app))
				if i, j := strings.Index(body, first), strings.Index(body, second); i < 0 || j < i {
					t.Errorf("the notices are not in the order handled: %d, %d:\n%s", i, j, chatBody(r.app))
				}
				if rows := strings.Split(r.app.View(), "\n"); len(rows) != size.h {
					t.Errorf("%d rows, want %d", len(rows), size.h)
				}
				if got := r.phrases(); got != phraseNotPermitted {
					t.Errorf("the line carries %q", got)
				}
				if footer := r.footer(); cellWidth(footer) > size.w {
					t.Errorf("the status row at %d cells: %q", size.w, footer)
				}
				r.endTurn("t1")
				r.wantNoticeCounts("the turn ended", 1, 1)
			})
		}
	}
}

// Deliverables 4 and 5: a notice is a row of the chat, read by scrolling it
// like any row at every supported size, 40x10 included, and wrapped to the
// width of each frame, so a resize re-wraps it and no row exceeds the width.
// A chat following at the bottom shows a notice when it arrives, after the
// turns it had drawn; a chat scrolled away counts its rows as new.
func TestSandboxNoticesReadableAtEverySizeAndAcrossResize(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	r.fillChat(4)
	r.resize(120, 30)
	r.wantOnScreen("the chat at the bottom", "answer 4 line 5")
	r.handle(r.one("the connection"))
	r.wantNoticesWhole("the read answered at 120 columns", true, false)
	r.wantOnScreen("a chat following at the bottom shows the notice", noticePresentState)
	body := chatBody(r.app)
	if i, j := strings.Index(body, "answer 4 line 5"), strings.Index(body, noticePresentState); i < 0 || j < i {
		t.Errorf("the notice does not stand after the turns drawn before it: %d, %d:\n%s", i, j, body)
	}
	if rows := r.chatNoticeRows(); len(rows) != 1 {
		t.Errorf("at 120 columns the notice is %d rows, want 1: %q", len(rows), rows)
	}

	r.resize(60, 30)
	r.wantNoticesWhole("shrunk to 60 columns", true, false)
	if rows := r.chatNoticeRows(); len(rows) < 2 {
		t.Errorf("at 60 columns the notice is %d rows, want it wrapped: %q", len(rows), rows)
	}
	if r.app.sandboxHeld() == nil {
		t.Fatal("the snapshot left with the resize")
	}

	// Scrolled away from the bottom, the chat counts the rows that arrive.
	r.key(tea.KeyHome)
	r.submit("t1", "", true)
	if l := r.app.layoutChat(); l.bottom || l.count == 0 {
		t.Errorf("a chat scrolled away does not count the notice's rows as new: bottom %v, count %d", l.bottom, l.count)
	}
	r.wantNoticesWhole("the admitted turn at 60 columns", true, true)
	r.resize(40, 10)
	r.wantNoticesWhole("shrunk to 40x10", true, true)
	r.resize(120, 30)
	r.wantNoticesWhole("grown to 120 columns", true, true)
	if rows := r.chatNoticeRows(); len(rows) != 2 {
		t.Errorf("at 120 columns the two notices are %d rows, want 2: %q", len(rows), rows)
	}
	r.wantPhrase("grown to 120 columns", phraseNotPermitted)
	r.endTurn("t1")
}

// openChooser opens /conversations with two rows listed, conv-1 open and
// conv-2 selectable, and checks the chooser is drawn with its legend.
func (r *sandboxRig) openChooser() {
	r.t.Helper()
	r.app.input.SetValue("/conversations")
	r.key(tea.KeyEnter)
	if r.app.conv == nil {
		r.t.Fatalf("no chooser open: %q", r.app.refusal)
	}
	r.update(conversationsMsg{gen: r.app.gen, epoch: r.app.conv.epoch, items: []wire.ConversationSummary{{ID: sandboxConv, Preview: "the first"}, {ID: "conv-2", Preview: "the second"}}})
	r.wantChooser("opened", 0)
}

// wantChooser checks, through App.View, that the chooser's rows and legend
// are on the screen with the row sel selected, and that no notice of this
// delta is drawn over it.
func (r *sandboxRig) wantChooser(what string, sel int) {
	r.t.Helper()
	v := r.app.View()
	for _, want := range []string{"the first", "the second", "↑ ↓ select · Enter switch"} {
		if !strings.Contains(v, want) {
			r.t.Errorf("%s: %q is not on the screen:\n%s", what, want, v)
		}
	}
	if r.app.conv == nil || r.app.conv.sel != sel {
		r.t.Errorf("%s: the chooser's selection is not %d: %+v", what, sel, r.app.conv)
	}
	marker := "› " + map[int]string{0: "*", 1: " "}[sel]
	if !strings.Contains(v, marker) {
		r.t.Errorf("%s: the selected row is not marked %q:\n%s", what, marker, v)
	}
	if s := flat(v); strings.Contains(s, noticePresentState) || strings.Contains(s, noticeAdmittedTurn) {
		r.t.Errorf("%s: a notice is drawn over the chooser:\n%s", what, v)
	}
}

// Deliverables 4 and 5: a notice that arrives with the conversation chooser
// open takes nothing from it: the rows and the legend stay on the screen,
// the selection keys still move the selection, and the notice is in the chat
// when the chooser closes; for each notice, at a width where the notice
// would have needed the panel.
func TestSandboxNoticesWithChooserOpen(t *testing.T) {
	t.Run("present state", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature) // openFix
		r := newSandboxRig(t, eng)
		r.resize(80, 30)
		opening := r.one("the connection")
		r.openChooser()
		r.handle(opening)
		r.wantPhrase("the read answered with the chooser open", phraseNotPermitted)
		r.wantNoticeCounts("the read answered with the chooser open", 1, 0)
		r.wantChooser("the read answered", 0)
		r.key(tea.KeyDown)
		r.wantChooser("Down", 1)
		r.key(tea.KeyUp)
		r.wantChooser("Up", 0)
		r.esc()
		if r.app.conv != nil {
			t.Fatal("Esc left the chooser open")
		}
		r.wantNoticesWhole("the chooser closed", true, false)
		r.wantOnScreen("the chooser closed", noticePresentState)
	})
	t.Run("admitted turn", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		eng.reply.Store(&plainFix)
		r := newSandboxRig(t, eng)
		r.resize(80, 30)
		r.handle(r.one("the connection"))
		eng.submit.Store(&wire.SubmitReply{TurnID: "t1", ConversationID: sandboxConv, OptOutNotApplied: true})
		admitted := r.sendEnter("hello")
		r.openChooser()
		r.update(admitted)
		r.wantNoticeCounts("the reply handled with the chooser open", 0, 1)
		r.wantChooser("the reply handled", 0)
		r.key(tea.KeyDown)
		r.wantChooser("Down", 1)
		r.esc()
		if r.app.conv != nil {
			t.Fatal("Esc left the chooser open")
		}
		r.wantNoticesWhole("the chooser closed", false, true)
		r.wantOnScreen("the chooser closed", noticeAdmittedTurn)
		r.endTurn("t1")
	})
}

// Deliverables 4 and 5: with a /release confirmation awaiting its reason,
// each notice goes in the chat and takes nothing from the confirmation,
// whose question, warning and reason field stay the operator's to answer, on
// the plain reason prompt and on the Huh form alike, at 80x30 and at 40x10,
// and across a resize between them while the confirmation is open. The Huh
// form is offered at 80x24 and above, so it opens at 80x30 and is resized to
// 40x10 and back; the plain prompt opens at both sizes. Esc then cancels the
// confirmation as it would have, and the chat shows the notices.
func TestSandboxNoticesWithReasonConfirmOpen(t *testing.T) {
	sizes := []struct{ w, h int }{{80, 30}, {40, 10}}
	for _, huh := range []bool{false, true} {
		for _, size := range sizes {
			if huh && size.w < 80 {
				continue
			}
			name := map[bool]string{false: "plain reason prompt", true: "Huh form"}[huh]
			t.Run(name+"/"+strconv.Itoa(size.w)+"x"+strconv.Itoa(size.h), func(t *testing.T) {
				eng := newSandboxEngine(t, sandboxFeature) // openFix
				r := newSandboxRigWith(t, eng, WithConversation(sandboxConv, nil), WithTerminalCapabilities(TerminalCapabilities{Color: huh}))
				r.resize(size.w, size.h)
				opening := r.one("the connection")
				eng.submit.Store(&wire.SubmitReply{TurnID: "t1", ConversationID: sandboxConv, OptOutNotApplied: true})
				admitted := r.sendEnter("hello")
				r.app.input.SetValue("/release pool-a")
				r.key(tea.KeyEnter)
				if r.app.confirm == nil {
					t.Fatalf("no confirmation open: %q", r.app.refusal)
				}
				if got := r.app.reasonForm != nil && r.app.reasonForm.useHuh; got != huh {
					t.Fatalf("Huh form = %v, want %v", got, huh)
				}
				wantConfirm := func(what string) {
					t.Helper()
					s := r.screen()
					for _, want := range []string{"release held capacity on pool pool-a?", "reason>"} {
						if !strings.Contains(s, want) {
							t.Errorf("%s: %q is not on the screen:\n%s", what, want, r.app.View())
						}
					}
					if r.app.confirm == nil {
						t.Errorf("%s: the confirmation is no longer open", what)
					}
					if strings.Contains(s, noticePresentState) || strings.Contains(s, noticeAdmittedTurn) {
						t.Errorf("%s: a notice is drawn over the confirmation:\n%s", what, r.app.View())
					}
					for _, row := range strings.Split(r.app.View(), "\n") {
						if cellWidth(row) > r.app.width {
							t.Errorf("%s: a row wider than %d: %q", what, r.app.width, row)
						}
					}
				}
				wantConfirm("the confirmation open")
				r.handle(opening)
				r.wantNoticeCounts("the read answered with the confirmation open", 1, 0)
				wantConfirm("the read answered")
				r.update(admitted)
				r.wantNoticeCounts("the submit's reply with the confirmation open", 1, 1)
				wantConfirm("the submit's reply")

				// A resize while the confirmation is open: to the other size and back.
				other := sizes[0]
				if size == other {
					other = sizes[1]
				}
				r.resize(other.w, other.h)
				wantConfirm("resized to " + strconv.Itoa(other.w) + "x" + strconv.Itoa(other.h))
				r.wantNoticeCounts("resized", 1, 1)
				r.resize(size.w, size.h)
				wantConfirm("resized back")

				r.esc()
				if r.app.confirm != nil {
					t.Fatal("esc left the confirmation open")
				}
				if v := r.app.View(); !strings.Contains(v, "release cancelled; nothing sent") {
					t.Errorf("the cancel's outcome is not shown:\n%s", v)
				}
				r.wantNoticesWhole("the confirmation cancelled", true, true)
				r.endTurn("t1")
			})
		}
	}
}

// Deliverables 4 and 5: with a yes/no question open, the notices go in the
// chat and the question's lines stay, the question still the operator's to
// answer; the chat shows them when it is answered.
func TestSandboxNoticesWithQuestionOpen(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	r.resize(60, 30)
	opening := r.one("the connection")
	r.update(submitMsg{sub: submission{id: "s1", input: "my question"}, err: &wire.Error{Code: wire.ErrorCodeProvisional}})
	if r.app.question == nil {
		t.Fatal("no question open")
	}
	r.handle(opening)
	r.wantNoticeCounts("the read answered with the question open", 1, 0)
	if s := r.screen(); !strings.Contains(s, provisionalQuestionText) || strings.Contains(s, noticePresentState) {
		t.Fatalf("the question is not whole, or the notice is drawn over it:\n%s", r.app.View())
	}
	if r.app.question == nil {
		t.Fatal("the notice closed the question")
	}
	r.submit("t1", "", true)
	r.wantNoticeCounts("a reply with opt_out_not_applied, the question open", 1, 1)
	if s := r.screen(); !strings.Contains(s, provisionalQuestionText) || strings.Contains(s, noticeAdmittedTurn) {
		t.Fatalf("the question is not whole, or the notice is drawn over it:\n%s", r.app.View())
	}
	r.wantPhrase("the question open", phraseNotPermitted)
	r.esc()
	if r.app.question != nil {
		t.Fatal("esc left the question open")
	}
	if v := r.app.View(); !strings.Contains(v, "provisional deadlines not accepted") {
		t.Errorf("the answer's outcome is not shown:\n%s", v)
	}
	r.wantNoticesWhole("the question answered", true, true)
	r.endTurn("t1")
}

// Deliverables 4 and 5: with /help open, the notices go in the chat and the
// help panel is left as it is; Esc closes the help, and the chat shows them.
func TestSandboxNoticesWithHelpOpen(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	opening := r.one("the connection")
	r.app.input.SetValue("/help")
	r.key(tea.KeyEnter)
	if len(r.app.panel) == 0 || !strings.Contains(r.app.View(), "commands:") {
		t.Fatalf("no help panel:\n%s", r.app.View())
	}
	panel := strings.Join(r.app.panel, "\n")
	r.handle(opening)
	r.submit("t1", "", true)
	r.wantNoticeCounts("both notices with the help open", 1, 1)
	if got := strings.Join(r.app.panel, "\n"); got != panel {
		t.Errorf("the help panel changed:\n%s", got)
	}
	if s := r.screen(); !strings.Contains(s, "commands:") || strings.Contains(s, noticePresentState) || strings.Contains(s, noticeAdmittedTurn) {
		t.Errorf("the help is not shown, or a notice is drawn over it:\n%s", r.app.View())
	}
	r.esc()
	if len(r.app.panel) != 0 {
		t.Fatal("esc left the help open")
	}
	r.wantNoticesWhole("the help closed", true, true)
	r.endTurn("t1")
}

// withApplyTurn gives the rig's App an approved turn t1 of the open
// conversation with a change set at base in a temporary workspace, so /apply
// opens its form.
func (r *sandboxRig) withApplyTurn() {
	r.t.Helper()
	asciiProfile(r.t)
	dir := r.t.TempDir()
	for name, body := range map[string]string{"a.txt": "one\ntwo\nthree\n", "c.txt": "keep\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	a := r.app
	a.terminalCapabilities.Color = false
	a.workDir = dir
	addTurn(a, "t1", 1, "approved", "q", "answer")
	approveBy(a, "t1", "rev")
	withChangeSet(a, "t1", changeSetFixture(a, "appliable", "pending", "pending", "pending"))
	a.state.Scope.add("t1")
	a.setEntryExpanded("t1", true)
	endFirstLoad(a)
}

// Deliverables 4 and 5: with the /apply form open, the notices go in the
// chat and the form is left as it is, its refresh notwithstanding; when the
// form closes the chat shows them.
func TestSandboxNoticesWithApplyFormOpen(t *testing.T) {
	const formTitle = "Apply change set cs1 of turn t1?"
	t.Run("present state", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature) // openFix
		r := newSandboxRig(t, eng)
		opening := r.one("the connection")
		r.resize(80, 40)
		r.withApplyTurn()
		openApply(t, r.app)
		r.wantPhrase("the form open, the read not answered", phraseChecking)
		r.handle(opening)
		r.wantPhrase("the read answered", phraseNotPermitted)
		r.wantNoticeCounts("the read answered with the form open", 1, 0)
		if s := r.screen(); !strings.Contains(s, formTitle) || strings.Contains(s, noticePresentState) {
			t.Fatalf("the form is not shown whole, or the notice is drawn over it:\n%s", r.app.View())
		}
		if r.app.applyForm == nil {
			t.Fatal("the notice closed the form")
		}
		r.esc()
		if r.app.applyForm != nil {
			t.Fatal("esc left the form open")
		}
		r.wantNoticesWhole("the form closed", true, false)
	})
	t.Run("admitted turn", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRig(t, eng)
		r.one("the connection") // left unanswered: sandbox: checking
		r.resize(80, 40)
		r.withApplyTurn()
		openApply(t, r.app)
		eng.submit.Store(&wire.SubmitReply{TurnID: "t9", ConversationID: sandboxConv, OptOutNotApplied: true})
		msg, ok := submitCmd(r.app.ctx, r.app.cl, submission{id: "sub-1", input: "hello"}, nil)().(submitMsg)
		if !ok || msg.err != nil || !msg.optOutNotApplied {
			t.Fatalf("the submit answered %+v", msg)
		}
		r.update(msg)
		r.wantNoticeCounts("the reply handled with the form open", 0, 1)
		if s := r.screen(); !strings.Contains(s, formTitle) || strings.Contains(s, noticeAdmittedTurn) {
			t.Fatalf("the form is not shown whole, or the notice is drawn over it:\n%s", r.app.View())
		}
		r.wantPhrase("a turn recorded required open, no snapshot", "")
		r.esc()
		if r.app.applyForm != nil {
			t.Fatal("esc left the form open")
		}
		r.wantNoticesWhole("the form closed", false, true)
		r.endTurn("t9")
	})
}

// Deliverable 6: holding no snapshot withholds nothing: a retry is sent while
// the status line carries sandbox: checking, it admits a new turn, and the
// reply's sandbox is what the line then follows.
func TestSandboxCheckingRetryIsSent(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureRetry)
	r := newSandboxRig(t, eng)
	r.wantPhrase("checking", phraseChecking)
	eng.submit.Store(&wire.SubmitReply{TurnID: "t1", ConversationID: sandboxConv})
	r.enter("hello")
	r.wantPhrase("a turn recorded required open, no snapshot", "")
	r.endTurn("t1")
	r.wantPhrase("the turn ended, no snapshot", phraseChecking)

	eng.submit.Store(&wire.SubmitReply{TurnID: "t2", ConversationID: sandboxConv, Sandbox: "none"})
	retry := cmdRetry(r.app, nil)
	if retry == nil {
		t.Fatalf("no retry was sent while checking: %q", r.app.refusal)
	}
	msg, ok := retry().(submitMsg)
	if !ok || msg.err != nil || msg.turnID != "t2" || msg.sandbox != "none" {
		t.Fatalf("the retry answered %+v", msg)
	}
	if got := eng.submitted(); len(got) != 2 || got[1].RetryOf != "t1" {
		t.Fatalf("submits received: %+v", got)
	}
	r.update(msg)
	r.wantPhrase("the retry's turn open, recorded none, no snapshot", phraseNoSandbox)
	if ti := r.app.state.Turns["t2"]; ti.Sandbox != "none" || ti.RetryOf != "t1" && ti.RetryOf != "" {
		t.Errorf("the retry's record: %+v", ti)
	}
	r.endTurn("t2")
	r.wantPhrase("the retry's turn ended, no snapshot", phraseChecking)
}

// Deliverable 5: a retry's reply carrying opt_out_not_applied shows the
// notice of the admitted turn as a submit's does, once, in the chat.
func TestSandboxRetryNotAppliedShowsNotice(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureRetry) // openFix
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantNoticeCounts("the read answered", 1, 0)
	eng.submit.Store(&wire.SubmitReply{TurnID: "t1", ConversationID: sandboxConv})
	r.enter("hello")
	r.endTurn("t1")
	eng.submit.Store(&wire.SubmitReply{TurnID: "t2", ConversationID: sandboxConv, OptOutNotApplied: true})
	retry := cmdRetry(r.app, nil)
	if retry == nil {
		t.Fatalf("no retry was sent: %q", r.app.refusal)
	}
	msg, ok := retry().(submitMsg)
	if !ok || msg.err != nil || msg.turnID != "t2" || !msg.optOutNotApplied {
		t.Fatalf("the retry answered %+v", msg)
	}
	r.update(msg)
	r.wantNoticeCounts("the retry's reply", 1, 1)
	r.wantOnScreen("the retry's reply", noticeAdmittedTurn)
	r.wantPhrase("the retry's turn open, recorded required", phraseNotPermitted)
	r.endTurn("t2")
}

// wantNoticesScrolledCounts is wantNoticesWhole with the count of each
// notice: scrolling the actual View from Home to the bottom, every row the
// chat draws a notice as is on some page, and the rows, joined, carry the
// sentence of the present state present times and the sentence of an
// admitted turn admitted times. The chat is left at the bottom.
func (r *sandboxRig) wantNoticesScrolledCounts(what string, present, admitted int) {
	r.t.Helper()
	r.wantNoticeCounts(what, present, admitted)
	r.wantNoticesWhole(what, present > 0, admitted > 0)
	whole := flat(strings.Join(r.chatNoticeRows(), " "))
	if got := strings.Count(whole, noticePresentState); got != present {
		r.t.Errorf("%s: the sentence of the present state readable %d times, want %d", what, got, present)
	}
	if got := strings.Count(whole, noticeAdmittedTurn); got != admitted {
		r.t.Errorf("%s: the sentence of an admitted turn readable %d times, want %d", what, got, admitted)
	}
}

// admitNotApplied submits n turns of the open conversation over the wire,
// each admitted with opt_out_not_applied and ended before the next, and
// returns their ids, in order.
func (r *sandboxRig) admitNotApplied(conv, prefix string, n int) []string {
	r.t.Helper()
	var ids []string
	for i := 1; i <= n; i++ {
		id := fmt.Sprintf("%s-%d", prefix, i)
		r.eng.submit.Store(&wire.SubmitReply{TurnID: id, ConversationID: conv, OptOutNotApplied: true})
		r.enter("question " + id)
		r.endTurn(id)
		ids = append(ids, id)
	}
	return ids
}

// Deliverables 4 and 5, and the operator's rule of round 4: neither notice
// of this delta is subject to the reload notices' cap (maxEngineNotices) or
// to any eviction by count. In a conversation whose stored opt-out the
// roster no longer permits every submit's reply carries opt_out_not_applied,
// so the cap is reached in exactly the case this feature is for. With more
// than maxEngineNotices such submits in one conversation and the snapshot
// unchanged, and some in a second conversation, including a reply handled
// late after a switch and followed by maxEngineNotices admissions elsewhere:
// scrolling the actual View from Home to the bottom, the sentence of the
// present state is readable exactly once in each open conversation, every
// admitted-turn notice stands beside its turn when its conversation is open,
// and nothing of one conversation shows in the other.
func TestSandboxNoticesAreNotEvictedByCount(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix for every conversation
	r := newSandboxRig(t, eng)
	r.resize(120, 30)
	r.handle(r.one("the connection"))
	r.wantNoticesScrolledCounts("conv-1 opened", 1, 0)
	presentOne := r.app.presentNotice

	// conv-1's first submit: the reply is held until after a switch to
	// conv-2, where it is shown nowhere.
	eng.submit.Store(&wire.SubmitReply{TurnID: "t1", ConversationID: sandboxConv, OptOutNotApplied: true})
	late := r.sendEnter("hello")
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
	r.handle(r.one("conv-2"))
	r.wantNoticesScrolledCounts("conv-2 opened", 1, 0)
	r.update(late)
	r.wantNoticesScrolledCounts("conv-1's late reply handled in conv-2", 1, 0)
	r.wantSentenceOnScreen("conv-1's late reply handled in conv-2", noticeAdmittedTurn, false)

	// maxEngineNotices admissions in conv-2, the snapshot unchanged.
	two := r.admitNotApplied("conv-2", "t2", maxEngineNotices)
	r.wantHeld("conv-2 after its admissions", &openFix)
	r.wantPhrase("conv-2 after its admissions", phraseNotPermitted)
	r.wantNoticesScrolledCounts("conv-2 after its admissions", 1, maxEngineNotices)
	for _, id := range two {
		r.wantNoticeBesideTurn("conv-2 after its admissions", id, noticeAdmittedTurn)
	}
	body := chatBody(r.app)
	if i, j := strings.Index(body, noticePresentState), strings.Index(body, "question t2-1"); i < 0 || j < 0 || j < i {
		t.Errorf("conv-2's present-state notice does not stand where it was added, before its turns: %d, %d", i, j)
	}

	// Back to conv-1, which lists t1: its late notice was evicted by none of
	// conv-2's admissions and stands beside t1; conv-2's are not here, and
	// the present-state notice is shown once, on the read.
	eng.answerTurn("t1", wire.TurnReply{State: "approved", Preset: "review"})
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: sandboxConv, Turns: []wire.ConversationTurnSummary{{ID: "t1"}}}})
	back := r.one("conv-1 opened again")
	r.readRecords()
	r.wantNoticesScrolledCounts("conv-1 opened again, its record read", 0, 1)
	r.wantNoticeBesideTurn("conv-1 opened again", "t1", noticeAdmittedTurn)
	r.handle(back)
	r.wantNoticesScrolledCounts("conv-1's read", 1, 1)
	r.wantNoticeBesideTurn("conv-1's read", "t1", noticeAdmittedTurn)
	if r.app.presentNotice == presentOne {
		t.Fatal("conv-1's second opening reuses the first opening's row")
	}
	presentOne = r.app.presentNotice

	// More than maxEngineNotices admissions in conv-1, the snapshot
	// unchanged: the present-state row is the one added at the read, in its
	// place, and every admitted-turn notice stands beside its turn.
	one := r.admitNotApplied(sandboxConv, "t1", maxEngineNotices+1)
	r.wantHeld("conv-1 after its admissions", &openFix)
	r.wantPhrase("conv-1 after its admissions", phraseNotPermitted)
	if r.app.presentNotice != presentOne {
		t.Errorf("the present-state row was replaced: id %d, want %d", r.app.presentNotice, presentOne)
	}
	r.wantNoticesScrolledCounts("conv-1 after its admissions", 1, maxEngineNotices+2)
	r.wantNoticeBesideTurn("conv-1 after its admissions", "t1", noticeAdmittedTurn)
	for _, id := range one {
		r.wantNoticeBesideTurn("conv-1 after its admissions", id, noticeAdmittedTurn)
	}
	body = chatBody(r.app)
	if i, j := strings.Index(body, noticePresentState), strings.Index(body, "question t1-1"); i < 0 || j < 0 || j < i {
		t.Errorf("conv-1's present-state notice does not stand where it was added, before the turns submitted after it: %d, %d", i, j)
	}
	// A later read of the same state adds no second row.
	later := at(openFix, 9)
	eng.reply.Store(&later)
	r.update(r.eventFrame(sandboxConv, 9, true))
	r.wantNoticesScrolledCounts("the event's read outstanding", 0, maxEngineNotices+2)
	r.handle(r.one("the event's read"))
	r.wantHeld("the event's read answered", &later)
	r.wantNoticesScrolledCounts("the event's read answered", 1, maxEngineNotices+2)

	// Back to conv-2, listing its turns: all of its notices survive conv-1's
	// admissions, each beside its turn, and none of conv-1's is here.
	var listed []wire.ConversationTurnSummary
	for _, id := range two {
		eng.answerTurn(id, wire.TurnReply{State: "approved", Preset: "review"})
		listed = append(listed, wire.ConversationTurnSummary{ID: id})
	}
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2", Turns: listed}})
	back = r.one("conv-2 opened again")
	r.readRecords()
	r.handle(back)
	r.wantNoticesScrolledCounts("conv-2 opened again", 1, maxEngineNotices)
	for _, id := range two {
		r.wantNoticeBesideTurn("conv-2 opened again", id, noticeAdmittedTurn)
	}
	if strings.Contains(chatBody(r.app), "question t1-") {
		t.Errorf("conv-1's turns are drawn in conv-2:\n%s", chatBody(r.app))
	}

	// The reload notices keep their cap, and evict no notice of this delta.
	for i := range maxEngineNotices + 1 {
		r.app.addEngineNotice(r.app.opening, nil, []string{fmt.Sprintf("refusal %d", i)})
	}
	capped := 0
	for _, n := range r.app.notices {
		if !n.anchored() {
			capped++
		}
	}
	if capped != maxEngineNotices {
		t.Errorf("the reload's notices kept: %d, want %d", capped, maxEngineNotices)
	}
	r.resize(120, 30) // the rows kept from the last scroll are laid out again
	r.wantNoticeCounts("after the reload's notices", 1, maxEngineNotices)
	rows := strings.Join(r.chatNoticeRows(), "\n")
	if !strings.Contains(rows, "refusal 1\n") || strings.Contains(rows, "refusal 0\n") {
		t.Errorf("the reload's oldest notice did not go, or the next did:\n%s", rows)
	}
}
