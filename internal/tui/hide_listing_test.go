package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// pressEnter types the line and presses Enter, and returns what the key
// started, run to its messages and not yet handled by the App.
func pressEnter(r *convRig, line string) []tea.Msg {
	r.app.input.SetValue(line)
	_, cmd := r.app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return messagesOf(cmd)
}

func setHiddenElsewhere(t *testing.T, r *convRig, id string, hidden bool) {
	t.Helper()
	if _, err := dial(t, r.paths).SetConversationHidden(context.Background(), id, hidden); err != nil {
		t.Fatal(err)
	}
}

// listingRead reads a listing that has the open conversation by the key a
// person presses: the chooser of /conversations, or the walk of a /switch that
// is refused for the workspace after listing it. other is a conversation of
// another workspace made before the open one, which the walk ends at.
func listingRead(t *testing.T, r *convRig, how, other string) tea.Msg {
	t.Helper()
	line := "/conversations"
	if how == "switch" {
		line = "/switch " + other
	}
	msgs := pressEnter(r, line)
	for _, m := range msgs {
		switch m.(type) {
		case conversationsMsg, switchMsg:
			return m
		}
	}
	t.Fatalf("%q read no listing", line)
	return nil
}

// The conversation is seen in a listing after /hide was sent, from another
// client's show: the TUI reads the state before it leaves, stays when it is
// not hidden and does not say it is hidden, stays and says so when the read
// fails, and holds the prompt until it decides.
func TestHideReadsAfterAListingThroughTheKeyPath(t *testing.T) {
	for _, how := range []string{"conversations", "switch"} {
		for _, fail := range []bool{false, true} {
			r := startConvRig(t, 1)
			other := submitElsewhere(t, r, "/ws/elsewhere", "first")
			id := openedConversation(t, r, "hello")
			msg := enterHide(t, r, "/hide")
			setHiddenElsewhere(t, r, id, false)
			list := listingRead(t, r, how, other)
			if sw, ok := list.(switchMsg); ok && len(sw.listed) == 0 {
				t.Fatalf("%s: the walk listed nothing; err %v", how, sw.err)
			}
			r.handle(list)
			r.app.Update(tea.KeyMsg{Type: tea.KeyEsc}) // the chooser, if one is open
			reads := r.handleReads(msg)
			if len(reads) != 1 || r.app.conversationID != id {
				t.Fatalf("%s: %d reads, screen %q", how, len(reads), r.app.conversationID)
			}
			if !r.app.holdsPrompt() {
				t.Fatalf("%s: the prompt is not held during the read", how)
			}
			r.app.input.SetValue("a draft")
			if _, cmd := r.app.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
				t.Fatalf("%s: a prompt was submitted during the read", how)
			}
			read := reads[0]
			want := "not hidden"
			if fail {
				read.reply, read.err = wire.ConversationHiddenReply{}, errors.Join(client.ErrNoReply, errors.New("ended"))
				want = "could not read"
			}
			r.handle(read)
			wantStays(t, r, id, "conversation "+id+" is hidden")
			if got := hideNotice(r.app); !strings.Contains(got, want) {
				t.Fatalf("%s fail=%v: notice %q, want %q", how, fail, got, want)
			}
			if r.app.holdsPrompt() {
				t.Fatalf("%s: the hold outlived the decision", how)
			}
		}
	}
}

// A second conflicting listing is read while the reconciling read is under way,
// and that read answers hidden: the TUI stays and says why, and holds the prompt
// until then.
func TestHideStaysWhenASecondListingIsReadDuringTheRead(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	msg := enterHide(t, r, "/hide")
	setHiddenElsewhere(t, r, id, false)
	r.handle(listingRead(t, r, "conversations", ""))
	r.app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	_, cmd := r.app.Update(msg)
	second := listingRead(t, r, "conversations", "") // read while it is shown
	setHiddenElsewhere(t, r, id, true)               // the read will answer hidden
	reads := readsOf(messagesOf(cmd))
	if len(reads) != 1 || !reads[0].reply.Hidden {
		t.Fatalf("%d reads, or not hidden", len(reads))
	}
	r.handle(second) // handled while the read is under way
	r.app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if !r.app.holdsPrompt() {
		t.Fatal("the prompt is not held during the read")
	}
	r.app.input.SetValue("a draft")
	if _, cmd := r.app.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
		t.Fatal("a prompt was submitted during the read")
	}
	r.handle(reads[0])
	wantStays(t, r, id)
	if got := hideNotice(r.app); !strings.Contains(got, "seen again") {
		t.Fatalf("notice %q does not say why", got)
	}
	if r.app.holdsPrompt() {
		t.Fatal("the hold outlived the decision")
	}
}

// The list that had the conversation is closed before its read or the reply is
// handled: it was seen all the same, and the reconciling read is made.
func TestHideReadsAfterAListingClosedBeforeItWasHandled(t *testing.T) {
	r := startConvRig(t, 1)
	id := openedConversation(t, r, "hello")
	msg := enterHide(t, r, "/hide")
	setHiddenElsewhere(t, r, id, false)
	list := listingRead(t, r, "conversations", "")
	r.app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if r.app.conv != nil {
		t.Fatal("Esc did not close the list")
	}
	r.handle(list)
	if r.app.conv != nil {
		t.Fatal("a closed list was drawn")
	}
	reads := r.handleReads(msg)
	if len(reads) != 1 || r.app.conversationID != id {
		t.Fatalf("%d reads, screen %q", len(reads), r.app.conversationID)
	}
	r.handle(reads[0])
	wantStays(t, r, id, "conversation "+id+" is hidden")
}

// A /hide or /unhide with no answer, then a real reconnection: where the new
// hello has the feature the state is read and nothing is sent again; a read
// that finds the conversation hidden does not make the TUI leave and is not
// taken as proof that the request ran; the notices name the command.
func TestHideWithNoAnswerReadsAfterARealReconnection(t *testing.T) {
	for _, word := range []string{"/hide", "/unhide"} {
		r := startConvRig(t, 1)
		id := openedConversation(t, r, "hello")
		if word == "/unhide" {
			setHiddenElsewhere(t, r, id, true)
		}
		msg := enterHide(t, r, word) // the request ran; its reply is lost
		msg.reply, msg.err = wire.ConversationHiddenReply{}, errors.Join(client.ErrPossiblySent, errors.New("given up"))
		r.handle(msg)
		if !strings.Contains(r.app.View(), word) {
			t.Fatalf("%s: the view does not name it:\n%s", word, r.app.View())
		}
		// Another client puts the state the other way: a request sent again would undo it.
		setHiddenElsewhere(t, r, id, word == "/unhide")
		wantHidden := word == "/unhide"
		r.run(r.app.reconnect())
		r.until("the state read after reconnection", func(string) bool {
			return r.app.state.ConnState == ConnStateConnected && len(r.app.hiddenUnknown) == 0 &&
				strings.Contains(hideNotice(r.app), "this does not show whether the change ran")
		})
		got := hideNotice(r.app)
		if !strings.Contains(got, word+":") {
			t.Fatalf("%s: notice %q", word, got)
		}
		if wantHidden != strings.Contains(got, "is hidden") {
			t.Fatalf("%s: notice %q does not match the state", word, got)
		}
		if storedHidden(t, r, id) != wantHidden {
			t.Fatalf("%s: the request was sent again", word)
		}
		if r.app.conversationID != id || r.app.holdsPrompt() {
			t.Fatalf("%s: screen %q", word, r.app.conversationID)
		}
		if strings.Contains(got, "ran;") || strings.Contains(got, "was changed") {
			t.Fatalf("%s: notice %q takes it as proof the request ran", word, got)
		}
		if !strings.Contains(r.app.View(), word) {
			t.Fatalf("%s: the view does not name it:\n%s", word, r.app.View())
		}
	}
}

// The same, reconnecting to an engine without the feature: the TUI says it
// could not read the state, names the command, and sends nothing.
func TestHideWithNoAnswerAfterARealReconnectionWithoutTheFeature(t *testing.T) {
	for _, word := range []string{"/hide", "/unhide"} {
		r := startConvRig(t, 1)
		id := openedConversation(t, r, "hello")
		if word == "/unhide" {
			setHiddenElsewhere(t, r, id, true)
		}
		msg := enterHide(t, r, word)
		msg.reply, msg.err = wire.ConversationHiddenReply{}, errors.Join(client.ErrNoReply, errors.New("ended"))
		r.handle(msg)
		r.stop()
		serveNames(t, r.paths, noFeaturesEngine{r.h.Engine}, r.h, nil)
		r.run(r.app.reconnect())
		r.until("connected without the feature", func(string) bool {
			return r.app.state.ConnState == ConnStateConnected && !r.app.cl.HelloHasFeature(wire.FeatureConversationHidden) &&
				len(r.app.hiddenUnknown) == 0
		})
		got := hideNotice(r.app)
		if !strings.Contains(got, word+":") || !strings.Contains(got, "could not read") {
			t.Fatalf("%s: notice %q", word, got)
		}
		if !strings.Contains(r.app.View(), word) || r.app.conversationID != id {
			t.Fatalf("%s: view:\n%s", word, r.app.View())
		}
	}
}
