package tui

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

// retryRequests are the retry submits the observer has seen.
func retryRequests(r *convRig) []wire.SubmitRequest {
	var out []wire.SubmitRequest
	for _, q := range r.rec.requests() {
		if q.RetryOf != "" {
			out = append(out, q)
		}
	}
	return out
}

// retryWants runs the line and waits until a retry request has been seen and
// the engine's answer to it is on the screen.
func (r *convRig) retryAnswered(line string, n int, parts ...string) {
	r.t.Helper()
	r.typeLine(line)
	r.until(line+" answered", func(v string) bool {
		if len(retryRequests(r)) < n {
			return false
		}
		v += "\n" + strings.Join(r.app.panel, " ")
		for _, p := range parts {
			if !strings.Contains(v, p) {
				return false
			}
		}
		return true
	})
}

// Case 16: /retry names the last turn, sends no input or attachments and the
// workspace of the TUI; the engine's refusal is shown as built; the text of
// the input and the preset's one-shot behave as the document says.
func TestRetryCommandSendsARetrySubmitForTheLastTurn(t *testing.T) {
	r := startConvRig(t, 2)
	id := openedConversation(t, r, "hello")
	turns := r.app.conversationTurns()
	if len(turns) != 1 {
		t.Fatalf("turns %v", turns)
	}
	r.app.state.NextPreset = "solo"
	r.retryAnswered("/retry", 1, "not_retryable", "state:approved")
	got := retryRequests(r)[0]
	if got.RetryOf != turns[0] || got.Input != "" || len(got.Attachments) != 0 || got.SubmissionID == "" || got.Workspace != "/ws/here" {
		t.Fatalf("retry request %+v", got)
	}
	if got.ConversationID == nil || *got.ConversationID != id {
		t.Fatalf("conversation %v, want %s", got.ConversationID, id)
	}
	if got.Preset == nil || *got.Preset != "solo" || got.QuickProfile != nil {
		t.Fatalf("preset %v, quick profile %v", got.Preset, got.QuickProfile)
	}
	// A refused retry submit leaves the one-shot preset as a refused submit does.
	if r.app.state.NextPreset != "solo" {
		t.Fatalf("a refused retry used up the preset: %q", r.app.state.NextPreset)
	}
	r.app.state.NextPreset = ""
	r.retryAnswered("/retry "+turns[0][:6], 2, "not_retryable")
	second := retryRequests(r)[1]
	if second.RetryOf != turns[0] || second.Preset != nil || second.QuickProfile != nil || second.SubmissionID == got.SubmissionID {
		t.Fatalf("second retry request %+v", second)
	}
}

func TestRetryCommandRefusesLocally(t *testing.T) {
	r := startConvRig(t, 1)
	sent := func() int { return len(r.rec.requests()) }
	// An empty conversation.
	if got := enterNothing(t, r.app, "/retry"); !strings.Contains(got, "this conversation has no turns") {
		t.Fatalf("empty conversation: %q", got)
	}
	openedConversation(t, r, "hello")
	if got := enterNothing(t, r.app, "/retry zzzz"); !strings.Contains(got, `no turn "zzzz"`) {
		t.Fatalf("unknown prefix: %q", got)
	}
	if sent() != 0 {
		t.Fatalf("%d requests sent", sent())
	}
	cl := r.app.cl
	r.app.cl = nil
	if got := enterNothing(t, r.app, "/retry"); !strings.Contains(got, "engine: not connected") {
		t.Fatalf("no connection: %q", got)
	}
	r.app.cl = cl
}

func TestRetryCommandWithoutTheFeature(t *testing.T) {
	r := startConvRig(t, 1)
	openedConversation(t, r, "hello")
	r.stop()
	serveNames(t, r.paths, noFeaturesEngine{r.h.Engine}, r.h, nil)
	r.run(r.app.reconnect())
	r.until("connected without the feature", func(string) bool {
		return r.app.state.ConnState == ConnStateConnected && !r.app.cl.HelloHasFeature(wire.FeatureRetry)
	})
	if got := enterNothing(t, r.app, "/retry"); strings.TrimSpace(got) != "the engine does not support retry" {
		t.Fatalf("got %q", got)
	}
}

// The reply of a retry submit neither clears what was typed since nor records
// it as the retry turn's input.
func TestRetryReplyLeavesTheInputAlone(t *testing.T) {
	a := offlineApp(t)
	a.input.SetValue("draft")
	sub := submission{id: "s1", retryOf: "t1"}
	a.submitStarted(sub.id, "")
	a.state.NextPreset = "solo"
	a.onSubmit(submitMsg{sub: sub, turnID: "t2", conversationID: "c1"})
	if a.input.Value() != "draft" {
		t.Fatalf("input %q", a.input.Value())
	}
	if _, ok := a.inputs["t2"]; ok {
		t.Fatal("the input box's text was recorded as the retry turn's input")
	}
	if a.state.NextPreset != "" || a.conversationID != "c1" || a.state.CurrentTurn != "t2" {
		t.Fatalf("preset %q, conversation %q, current %q", a.state.NextPreset, a.conversationID, a.state.CurrentTurn)
	}
}
