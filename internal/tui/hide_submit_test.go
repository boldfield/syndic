package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// submitHeld types a prompt, presses Enter and holds the request: the engine
// has not been asked, and the returned submission is what the reply carries.
func submitHeld(t *testing.T, r *convRig, text string) submission {
	t.Helper()
	r.app.input.SetValue(text)
	before := len(r.app.submitsOut)
	if _, cmd := r.app.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil {
		t.Fatalf("%q sent no request; it said %q", text, hideNotice(r.app))
	}
	if len(r.app.submitsOut) != before+1 {
		t.Fatalf("the submit is not outstanding: %d entries", len(r.app.submitsOut))
	}
	var sub submission
	for id, s := range r.app.submitsOut {
		if s.conv == r.app.conversationID {
			sub = submission{id: id, input: text, opening: r.app.opening, openingSet: true}
		}
	}
	conv := r.app.conversationID
	sub.conversationID = &conv
	return sub
}

func turnSeen(t *testing.T, r *convRig, sub submission, turn, conv string) {
	t.Helper()
	f := chatFrame(t, 90, wire.EventKindTurnSubmitted, wire.EvTurnSubmitted{TurnID: turn, SubmissionID: sub.id, ConversationID: conv})
	r.app.Update(eventMsg{gen: r.app.gen, frame: f})
}

func hideRefused(t *testing.T, r *convRig, wantWhy string) {
	t.Helper()
	got := enterNothing(t, r.app, "/hide")
	if !strings.Contains(got, wantWhy) {
		t.Fatalf("/hide said %q, want %q", got, wantWhy)
	}
}

// /hide is not sent while a submit has no outcome, and is not held: when the
// reply is handled, /hide entered again is sent.
func TestHideWaitsForTheSubmitsReply(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	sub := submitHeld(t, r, "next")
	hideRefused(t, r, "no reply or turn yet")
	_, cmd := r.app.Update(submitMsg{sub: sub, turnID: "turn-b", conversationID: id})
	wantNoHideFrom(t, cmd)
	if len(r.app.submitsOut) != 0 {
		t.Fatal("the reply did not give the submit its outcome")
	}
	if msg := enterHide(t, r, "/hide"); msg.conv != id {
		t.Fatalf("hid %q", msg.conv)
	}
}

func TestHideWaitsForTheSubmitsTurnSeen(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	sub := submitHeld(t, r, "next")
	hideRefused(t, r, "no reply or turn yet")
	f := chatFrame(t, 90, wire.EventKindTurnSubmitted, wire.EvTurnSubmitted{TurnID: "turn-b", SubmissionID: sub.id, ConversationID: id})
	_, cmd := r.app.Update(eventMsg{gen: r.app.gen, frame: f})
	wantNoHideFrom(t, cmd)
	enterHide(t, r, "/hide")
}

// wantNoHideFrom runs what a handled message returned and fails when it
// sends a /hide by itself.
func wantNoHideFrom(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	var walk func(msg tea.Msg)
	walk = func(msg tea.Msg) {
		switch m := msg.(type) {
		case hideReplyMsg:
			t.Fatalf("a /hide went out by itself: %+v", m)
		case tea.BatchMsg:
			for _, c := range m {
				if c != nil {
					walk(c())
				}
			}
		}
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		walk(msg)
	case <-time.After(50 * time.Millisecond): // a tick that has not fired sends nothing
	}
}

// A submit the library reports never sent does not block /hide; a refusal is
// a reply and does not either.
func TestHideNotBlockedByASubmitNeverSentOrRefused(t *testing.T) {
	for name, err := range map[string]error{
		"never sent": errors.Join(client.ErrNeverSent, errors.New("given up")),
		"refused":    &wire.Error{Code: wire.ErrorCodeBusy},
	} {
		r := startConvRig(t, 1)
		openedConversation(t, r, "hello")
		sub := submitHeld(t, r, "next")
		r.app.Update(submitMsg{sub: sub, err: err})
		if blocked, _ := r.app.blockingSubmit(r.app.conversationID); blocked {
			t.Fatalf("%s: still blocking", name)
		}
		enterHide(t, r, "/hide")
	}
}

// A submit that may have been sent with no reply keeps /hide unavailable
// through a reconnection and through leaving the conversation and opening it
// again, says that this can last and names x and syndic hide; its turn then
// seen, /hide is sent.
func TestHideStaysUnavailableForALateSubmit(t *testing.T) {
	r := startConvRig(t, 2)
	id := openedConversation(t, r, "hello")
	other := submitElsewhere(t, r, "/ws/here", "other")
	sub := submitHeld(t, r, "next")
	r.app.Update(submitMsg{sub: sub, err: errors.Join(client.ErrPossiblySent, errors.New("given up"))})
	check := func(when string) {
		t.Helper()
		got := enterNothing(t, r.app, "/hide")
		for _, part := range []string{"can last", "`x`", "syndic hide", "admitted late"} {
			if !strings.Contains(got, part) {
				t.Fatalf("%s: /hide said %q, want %q", when, got, part)
			}
		}
	}
	check("at once")
	r.run(r.app.reconnect())
	r.until("connected", func(string) bool { return r.app.state.ConnState == ConnStateConnected })
	check("after reconnection")
	r.stop()
	serveNames(t, r.paths, noFeaturesEngine{r.h.Engine}, r.h, nil)
	r.run(r.app.reconnect())
	r.until("connected without the feature", func(string) bool {
		return r.app.state.ConnState == ConnStateConnected && !r.app.cl.HelloHasFeature(wire.FeatureConversationHidden)
	})
	check("after reconnection to an engine without the feature")
	r.stop()
	serveNames(t, r.paths, r.h.Engine, r.h, nil)
	r.run(r.app.reconnect())
	r.until("connected with the feature", func(string) bool {
		return r.app.state.ConnState == ConnStateConnected && r.app.cl.HelloHasFeature(wire.FeatureConversationHidden)
	})
	check("after reconnection to an engine with the feature again")
	r.command("/switch "+other[:8], "switched to conversation "+other[:8])
	r.command("/switch "+id[:8], "switched to conversation "+id[:8])
	check("after leaving and opening again")
	turnSeen(t, r, sub, "turn-b", id)
	enterHide(t, r, "/hide")
}

// A provisional refusal is not an outcome until the question is answered, and
// the resend is a submit under the same guard.
func TestHideWaitsForAProvisionalResend(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	sub := submitHeld(t, r, "next")
	r.app.Update(submitMsg{sub: sub, err: &wire.Error{Code: wire.ErrorCodeProvisional}})
	if blocked, _ := r.app.blockingSubmit(id); !blocked {
		t.Fatal("a provisional refusal not yet answered gave the submit its outcome")
	}
	_, cmd := r.app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if cmd == nil {
		t.Fatal("the answer did not resend")
	}
	if len(r.app.submitsOut) != 1 {
		t.Fatalf("%d outstanding after the resend, want the resend only", len(r.app.submitsOut))
	}
	hideRefused(t, r, "no reply or turn yet")
	for rid := range r.app.submitsOut {
		turnSeen(t, r, submission{id: rid}, "turn-b", id)
	}
	enterHide(t, r, "/hide")
}

// /hide, then a prompt entered before the reply: the draft is kept, nothing is
// submitted and the TUI says why; after the reply the draft is in the empty
// conversation's input and is not sent by itself.
func TestPromptIsHeldWhileHideIsUndecided(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	msg := enterHide(t, r, "/hide")
	r.app.input.SetValue("my draft")
	if _, cmd := r.app.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
		t.Fatal("a prompt was submitted while /hide was undecided")
	}
	if got := hideNotice(r.app); !strings.Contains(got, "/hide") || !strings.Contains(got, "draft is kept") {
		t.Fatalf("the notice %q does not say why", got)
	}
	if view := r.app.View(); !strings.Contains(view, "draft is kept") || !strings.Contains(view, "my draft") {
		t.Fatalf("the view does not show the held draft and why:\n%s", view)
	}
	if r.app.input.Value() != "my draft" || len(r.app.submitsOut) != 0 {
		t.Fatal("the draft was not kept as typed")
	}
	_, cmd := r.app.Update(msg)
	if cmd != nil {
		t.Fatal("the reply sent something")
	}
	if r.app.conversationID != "" || r.app.input.Value() != "my draft" || len(r.app.submitsOut) != 0 {
		t.Fatalf("after leaving %q: conversation %q, draft %q", id, r.app.conversationID, r.app.input.Value())
	}
}

// Each way the decision ends releases the hold: it stays (refused), the
// outcome is not known; the draft can then be submitted, and a later read of
// the state does not renew the hold.
func TestHoldEndsOnEveryDecision(t *testing.T) {
	for name, err := range map[string]error{
		"refused":   &wire.Error{Code: wire.ErrorCodeNotFound},
		"not known": errors.Join(client.ErrNoReply, errors.New("the connection ended")),
		"not sent":  errors.Join(client.ErrNeverSent, errors.New("given up")),
	} {
		r := startConvRig(t, 1)
		openedConversation(t, r, "hello")
		msg := enterHide(t, r, "/hide")
		msg.reply, msg.err = wire.ConversationHiddenReply{}, err
		r.app.Update(msg)
		if r.app.holdsPrompt() {
			t.Fatalf("%s: the hold was not released", name)
		}
		r.app.input.SetValue("draft")
		if _, cmd := r.app.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil {
			t.Fatalf("%s: the draft was not submitted: %q", name, hideNotice(r.app))
		}
	}
}

// A hold is of the opening that sent /hide: a switch to another conversation
// is not held.
func TestHoldIsOfTheOpening(t *testing.T) {
	r := startConvRig(t, 2)
	openedConversation(t, r, "alpha")
	other := submitElsewhere(t, r, "/ws/here", "beta")
	enterHide(t, r, "/hide")
	r.command("/switch "+other[:8], "switched to conversation "+other[:8])
	if r.app.holdsPrompt() {
		t.Fatal("the prompt is held in another conversation")
	}
}

// The regression: a submit's turn is seen, /hide leaves, a new draft is typed,
// and the submit's own delayed reply is handled. It restores neither the old
// conversation nor clears the draft.
func TestLateReplyOfASubmitDoesNotRestoreOrClear(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	sub := submitHeld(t, r, "next")
	turnSeen(t, r, sub, "turn-b", id)
	msg := enterHide(t, r, "/hide")
	r.app.Update(msg)
	if r.app.conversationID != "" {
		t.Fatal("the screen did not leave")
	}
	r.app.input.SetValue("new draft")
	r.app.Update(submitMsg{sub: sub, turnID: "turn-b", conversationID: id})
	if r.app.conversationID != "" || r.app.state.Scope.ConversationID != "" {
		t.Fatalf("the old conversation was restored: %q", r.app.conversationID)
	}
	if r.app.state.Scope.Turns["turn-b"] {
		t.Fatal("the turn was added to the new conversation's scope")
	}
	if r.app.input.Value() != "new draft" {
		t.Fatalf("the draft is %q", r.app.input.Value())
	}
}
