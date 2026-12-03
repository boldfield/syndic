package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// markdownAnswer is a few kilobytes of Markdown: prose, a list, a fenced code block and a table.
func markdownAnswer(n int) string {
	var b strings.Builder
	for i := 0; i < 6; i++ {
		fmt.Fprintf(&b, "Turn %d, paragraph %d: the answer explains how the parts fit together, with enough words to wrap across several rows of a terminal.\n\n", n, i)
	}
	b.WriteString("- first point of the list\n- second point of the list\n- third point, which is somewhat longer than the rest of them so it wraps\n\n")
	b.WriteString("```go\nfunc add(a, b int) int {\n\treturn a + b\n}\n\nfunc main() {\n\tfmt.Println(add(1, 2))\n}\n```\n\n")
	b.WriteString("| name | value | note |\n|------|-------|------|\n| alpha | 1 | first |\n| beta | 2 | second |\n| gamma | 3 | third |\n\n")
	for i := 0; i < 4; i++ {
		fmt.Fprintf(&b, "Closing paragraph %d of turn %d adds a little more prose to make the answer some kilobytes long.\n\n", i, n)
	}
	return b.String()
}

// longChatApp is the chat tab at 120 by 40 with turns ended turns, the answers served from the content cache.
func longChatApp(t testing.TB, turns int) *App {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a := NewApp(ctx, "", WithTerminalCapabilities(TerminalCapabilities{Color: true, AltScreen: true}))
	a.now = func() time.Time { return chatNow }
	a.state.ConnState = ConnStateConnected
	a.state.Status = &wire.StatusReply{DefaultPreset: "review", Revision: wire.Revision{Default: 2, Ceiling: 5}}
	a.terminalCapabilities = TerminalCapabilities{Color: true, AltScreen: true}
	a.mouseEnabled = true
	a.width, a.height = 120, 40
	for i := 1; i <= turns; i++ {
		addTurn(a, fmt.Sprintf("t%d", i), int64(i), "approved", fmt.Sprintf("question %d about the code", i), markdownAnswer(i))
	}
	a.View()
	return a
}

var (
	wheelUp   = tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp}
	wheelDown = tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown}
)

func BenchmarkChatWheelAndView(b *testing.B) {
	for _, c := range []struct {
		turns int
		reuse bool
	}{{60, false}, {60, true}, {240, false}, {240, true}} {
		b.Run(fmt.Sprintf("turns=%d/reuse=%t", c.turns, c.reuse), func(b *testing.B) {
			a := longChatApp(b, c.turns)
			a.noChatReuse = !c.reuse
			a.update(wheelUp)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if i%2 == 0 {
					a.update(wheelDown)
				} else {
					a.update(wheelUp)
				}
				a.View()
			}
		})
	}
}

func TestChatWheelBurstLaysTheRowsOutOnce(t *testing.T) {
	a := longChatApp(t, 60)
	a.update(wheelUp)
	a.View()
	before := a.chatRowsCalls
	for i := 0; i < 200; i++ {
		if i%2 == 0 {
			a.update(wheelUp)
		} else {
			a.update(wheelDown)
		}
		a.View()
	}
	if got := a.chatRowsCalls - before; got > 1 {
		t.Fatalf("chatRows ran %d times during the burst, want at most 1", got)
	}
	if !a.chatLaidOut {
		t.Fatal("the rows were dropped by the burst")
	}
}

func TestChatScrollOnlyMessagesKeepTheRowsAndOthersDropThem(t *testing.T) {
	a := longChatApp(t, 10)
	for _, m := range []tea.Msg{wheelUp, tea.KeyMsg{Type: tea.KeyPgUp}, tea.KeyMsg{Type: tea.KeyHome}, tea.KeyMsg{Type: tea.KeyEnd}, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")}} {
		a.layoutChat()
		a.update(m)
		if !a.chatLaidOut || !a.chatKeptValid {
			t.Fatalf("%T %v dropped the rows", m, m)
		}
	}
	for _, m := range []tea.Msg{resizeMsg(100, 30), tickMsg{}} {
		a.layoutChat()
		a.update(m)
		if a.chatLaidOut || a.chatKeptValid {
			t.Fatalf("%T kept the rows", m)
		}
	}
}

// The same messages, with and without the rows kept, draw the same screen after each.
func TestChatReuseDrawsWhatLayingOutEveryTimeDraws(t *testing.T) {
	build := func(reuse bool) *App {
		a := longChatApp(t, 12)
		a.noChatReuse = !reuse
		a.state.Turns["open"] = TurnInfo{ID: "open", State: "running", Preset: "review", SubmitSeq: 99, SubmittedAt: chatNow}
		a.state.TurnState["open"] = "running"
		a.state.CurrentTurn = "open"
		a.chatLaidOut, a.chatKeptValid = false, false // the state changed without a message
		return a
	}
	key := func(k tea.KeyType) tea.Msg { return tea.KeyMsg{Type: k} }
	runes := func(s string) tea.Msg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }
	var msgs []tea.Msg
	msgs = append(msgs, wheelUp, wheelUp, wheelDown, key(tea.KeyPgUp), key(tea.KeyPgUp), key(tea.KeyUp), key(tea.KeyDown),
		key(tea.KeyHome), wheelDown, key(tea.KeyPgDown), runes("hello"), key(tea.KeyHome), key(tea.KeyEnd), key(tea.KeyEnter),
		submitMsg{sub: submission{id: "s1", input: "hello"}, turnID: "sent", conversationID: "c1"}, wheelUp, key(tea.KeyPgUp),
		submitMsg{sub: submission{id: "s2", input: "again"}, err: errors.New("refused")}, wheelDown)
	for _, f := range toolFrames(t) {
		msgs = append(msgs, eventMsg{frame: f}, wheelUp)
	}
	msgs = append(msgs, key(tea.KeyPgUp), resizeMsg(90, 30), wheelUp, key(tea.KeyPgUp), resizeMsg(120, 40), wheelDown,
		runes("/raw on"), key(tea.KeyEnter), wheelUp, key(tea.KeyPgUp), key(tea.KeyEnd), key(tea.KeyCtrlO), wheelUp, key(tea.KeyCtrlO), key(tea.KeyPgUp), wheelDown)
	kept, fresh := build(true), build(false)
	for i, m := range msgs {
		if e, ok := m.(eventMsg); ok {
			e.gen = kept.gen
			m = e
		}
		kept.Update(m)
		if e, ok := m.(eventMsg); ok {
			e.gen = fresh.gen
			m = e
		}
		fresh.Update(m)
		if k, f := kept.View(), fresh.View(); k != f {
			t.Fatalf("after message %d (%T %v) the views differ:\nkept:\n%s\nfresh:\n%s", i, m, m, k, f)
		}
	}
}
