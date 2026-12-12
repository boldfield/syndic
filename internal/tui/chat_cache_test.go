package tui

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/wire"
)

// changeOneTurn is a step that changes one turn of the chat, or what draws it, and not the others.
type changeOneTurn struct {
	name string
	do   func(a *App)
}

func oneTurnChanges() []changeOneTurn {
	count := func(n int) *int { return &n }
	return []changeOneTurn{
		{"a body arrives for an earlier turn", func(a *App) { a.content.Store("candidate:cand-t3", "# new\n\nthe body that arrived later", nil) }},
		{"a body fails for an earlier turn", func(a *App) { a.content.Store("candidate:cand-t4", "", fmt.Errorf("gone\nsecond line")) }},
		{"a review count appears", func(a *App) { a.reviewCounts["t2"] = count(3) }},
		{"a review count changes", func(a *App) { a.reviewCounts["t2"] = count(4) }},
		{"a review count goes", func(a *App) { a.reviewCounts["t2"] = nil }},
		{"trim", func(a *App) { a.state.ContextFrom = "t6" }},
		{"trim undone", func(a *App) { a.state.ContextFrom = "" }},
		{"raw on", func(a *App) { a.rawMode = true }},
		{"raw off", func(a *App) { a.rawMode = false }},
		{"resize", func(a *App) { a.Update(resizeMsg(90, 30)) }},
		{"resize back", func(a *App) { a.Update(resizeMsg(120, 40)) }},
		{"drawer opens", func(a *App) {
			a.openDrawer(1)
			for i := 0; i < 10; i++ {
				a.update(drawerFrameMsg{})
			}
		}},
		{"selection moves", func(a *App) { a.reviewsDrawer.SelectDown() }},
		{"selection moves again", func(a *App) { a.reviewsDrawer.SelectUp(); a.reviewsDrawer.SelectUp() }},
		{"a reconnect notice", func(a *App) {
			a.missedTerminalEvents["t5"] = "approved"
			a.missedTerminalEventsTm["t5"] = "12:00:00"
		}},
		{"an override reason", func(a *App) {
			ti := a.state.Turns["t7"]
			ti.State, ti.TerminalReason = "overridden", ptr("override")
			a.state.Turns["t7"] = ti
			a.overrideReasons["t7"] = "the human knew better"
		}},
		{"another override reason", func(a *App) { a.overrideReasons["t7"] = "a second thought" }},
		{"a verdict arrives", func(a *App) { approveBy(a, "t8", "reviewer-one") }},
		{"a turn is typed", func(a *App) { a.inputs["t9"] = "typed here instead" }},
		{"a turn is no longer ended", func(a *App) {
			ti := a.state.Turns["t10"]
			ti.State = "running"
			a.state.Turns["t10"] = ti
		}},
		{"a conversation switch", func(a *App) {
			a.state.Scope = &TurnScope{ConversationID: "c2", Turns: map[string]bool{"t2": true, "t3": true, "t7": true}, Order: []string{"t3", "t2", "t7"}}
		}},
		{"a switch back", func(a *App) { a.state.Scope = nil }},
		{"a retry turn's record is read", func(a *App) {
			a.state = MergeTurn(a.state, "t4", &wire.TurnReply{State: "approved", RetryOf: "t3-source-turn-id"}, time.Time{})
		}},
	}
}

// Each step changes one turn; the kept rows equal a fresh build and the screen is the one
// drawn with nothing kept.
func TestChatTurnCacheDrawsWhatBuildingEveryTurnDraws(t *testing.T) {
	build := func(reuse bool) *App {
		a := longChatApp(t, 14)
		a.noChatReuse = !reuse
		return a
	}
	kept, fresh := build(true), build(false)
	for i, c := range oneTurnChanges() {
		for _, a := range []*App{kept, fresh} {
			c.do(a)
			a.chatLaidOut, a.chatKeptValid = false, false // the state changed without a message
		}
		if k, f := kept.View(), fresh.View(); k != f {
			t.Fatalf("after step %d (%s) the views differ:\nkept:\n%s\nfresh:\n%s", i, c.name, k, f)
		}
		// A typed key keeps the rows just laid out; the screen is still the fresh one.
		for _, a := range []*App{kept, fresh} {
			a.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")})
		}
		if k, f := kept.View(), fresh.View(); k != f {
			t.Fatalf("after step %d (%s) and a typed key the views differ:\nkept:\n%s\nfresh:\n%s", i, c.name, k, f)
		}
		wl, wr, wlast, ws := chatRows(kept.state, kept.chatIn())
		gl, gr, glast, gs := kept.chatTurnRows.rows(kept.state, kept.chatIn())
		if !reflect.DeepEqual(wl, gl) || !reflect.DeepEqual(wr, gr) || wlast != glast || !reflect.DeepEqual(ws, gs) {
			t.Fatalf("after step %d (%s) the kept rows differ from a fresh build", i, c.name)
		}
		// The same again, with the cache now holding the turns of this state.
		gl, gr, glast, gs = kept.chatTurnRows.rows(kept.state, kept.chatIn())
		if !reflect.DeepEqual(wl, gl) || !reflect.DeepEqual(wr, gr) || wlast != glast || !reflect.DeepEqual(ws, gs) {
			t.Fatalf("after step %d (%s) the reused rows differ from a fresh build", i, c.name)
		}
	}
}

func TestChatTurnCacheRebuildsOnlyTheTurnThatChanged(t *testing.T) {
	a := longChatApp(t, 10)
	for _, c := range []changeOneTurn{oneTurnChanges()[0], oneTurnChanges()[2], oneTurnChanges()[15]} {
		a.chatTurnRows.rows(a.state, a.chatIn())
		before := a.chatTurnRows.builds
		c.do(a)
		a.chatTurnRows.rows(a.state, a.chatIn())
		if got := a.chatTurnRows.builds - before; got != 1 {
			t.Errorf("%s rebuilt %d turns, want 1", c.name, got)
		}
	}
}

func TestChatTurnCacheDropsTurnsThatLeftTheScope(t *testing.T) {
	a := longChatApp(t, 10)
	a.state.Scope = &TurnScope{ConversationID: "c2", Turns: map[string]bool{"t2": true}, Order: []string{"t2"}}
	a.chatTurnRows.rows(a.state, a.chatIn())
	if n := len(a.chatTurnRows.turns); n != 1 {
		t.Fatalf("%d turns kept, want 1", n)
	}
}

func TestTypingRebuildsNoEndedTurn(t *testing.T) {
	a := longChatApp(t, 60)
	before := a.chatTurnRows.builds
	for i := 0; i < 100; i++ {
		a.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a' + rune(i%26)}})
		a.View()
	}
	if got := a.chatTurnRows.builds - before; got != 0 {
		t.Fatalf("typing rebuilt %d ended turns, want none", got)
	}
	// A typed key does not even lay the chat out again.
	calls := a.chatRowsCalls
	a.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("z")})
	a.View()
	if a.chatRowsCalls != calls {
		t.Fatalf("a typed key laid the chat out again")
	}
}

func BenchmarkChatTypedKeyAndView(b *testing.B) {
	for _, c := range []struct {
		turns int
		reuse bool
	}{{60, false}, {60, true}, {240, false}, {240, true}} {
		b.Run(fmt.Sprintf("turns=%d/reuse=%t", c.turns, c.reuse), func(b *testing.B) {
			a := longChatApp(b, c.turns)
			a.noChatReuse = !c.reuse
			key := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")}
			erase := tea.KeyMsg{Type: tea.KeyBackspace}
			b.ResetTimer()
			// One operation is a key and its erasure, so the input never grows and every
			// case does the same work.
			for i := 0; i < b.N; i++ {
				a.update(key)
				a.View()
				a.update(erase)
				a.View()
			}
		})
	}
}

// Case 16: a retry turn shows `retry of turn <id>` under its input, also when its rows were cached
// before the record said so; the source and an ordinary turn draw no such line.
func TestRetryTurnShowsItsSourceUnderItsInput(t *testing.T) {
	a := longChatApp(t, 6)
	a.chatTurnRows.rows(a.state, a.chatIn())
	before := a.View()
	if strings.Contains(before, "retry of turn") {
		t.Fatalf("an ordinary turn draws the line:\n%s", before)
	}
	a.state = MergeTurn(a.state, "t4", &wire.TurnReply{State: "approved", RetryOf: "t3-source-turn-id"}, time.Time{})
	a.chatLaidOut, a.chatKeptValid = false, false
	lines, _, _, _ := a.chatTurnRows.rows(a.state, a.chatIn())
	want := contentPrefix + "retry of turn t3-sourc"
	n := 0
	for _, l := range lines {
		if strings.Contains(l, "retry of turn") {
			n++
			if l != want {
				t.Errorf("line %q, want %q", l, want)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d retry lines, want 1", n)
	}
}

// The line is drawn for a turn whose retry_of came from turn_submitted, with the source not loaded.
func TestRetryTurnFromTurnSubmittedDrawsItsLineGolden(t *testing.T) {
	asciiProfile(t)
	a := longChatApp(t, 0)
	a.workDir = "/ws"
	addTurn(a, "t1", 1, "approved", "question 1 about the code", "A short answer.")
	ti := a.state.Turns["t1"]
	ti.RetryOf = "0123456789abcdef"
	a.state.Turns["t1"] = ti
	v := a.View()
	if !strings.Contains(v, "  retry of turn 01234567\n") && !strings.Contains(v, "  retry of turn 01234567 ") {
		t.Fatalf("no retry line:\n%s", v)
	}
	assertGolden(t, "retry-turn-line-120x40", v)
}

// turn_submitted carries retry_of into the turn's info.
func TestTurnSubmittedRecordsRetryOf(t *testing.T) {
	var s State
	s = apply(s, chatFrame(t, 1, wire.EventKindTurnSubmitted, wire.EvTurnSubmitted{TurnID: "t1", SubmissionID: "s2", RetryOf: "t1"}))
	if got := s.Turns["t1"].RetryOf; got != "t1" {
		t.Fatalf("RetryOf %q, want t1", got)
	}
}
