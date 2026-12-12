package tui

import (
	"os"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/server"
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

// retryAnswered runs the line and waits until a retry request has been seen and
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
	if sent() != 0 {
		t.Fatalf("%d requests sent", sent())
	}
}

// Case 16: a prefix that names more than one turn sends nothing.
func TestRetryCommandRefusesAnAmbiguousPrefix(t *testing.T) {
	r := startConvRig(t, 1)
	openedConversation(t, r, "hello")
	r.app.state.Scope.add("shared-one")
	r.app.state.Scope.add("shared-two")
	if got := enterNothing(t, r.app, "/retry shared"); !strings.Contains(got, "is ambiguous") {
		t.Fatalf("ambiguous prefix: %q", got)
	}
	if n := len(r.rec.requests()); n != 0 {
		t.Fatalf("%d requests sent", n)
	}
}

// acceptingRetryEngine accepts a retry submit by running a plain turn in the
// retry's conversation, so a retry's reply is a real one.
type acceptingRetryEngine struct{ server.Engine }

func (e acceptingRetryEngine) Submit(req wire.SubmitRequest) (wire.SubmitReply, error) {
	if req.RetryOf != "" {
		req = wire.SubmitRequest{SubmissionID: req.SubmissionID, Input: "retried", Workspace: req.Workspace, ConversationID: req.ConversationID}
	}
	return e.Engine.Submit(req)
}

// acceptingRetryRig is a rig whose engine accepts retry submits, with a
// conversation of one turn open.
func acceptingRetryRig(t *testing.T) (*convRig, string) {
	t.Helper()
	r := startConvRig(t, 3)
	id := openedConversation(t, r, "hello")
	r.stop()
	serveNames(t, r.paths, acceptingRetryEngine{r.h.Engine}, r.h, nil)
	r.run(r.app.reconnect())
	r.until("reconnected", func(string) bool {
		return r.app.state.ConnState == ConnStateConnected && r.app.cl.HelloHasFeature(wire.FeatureRetry)
	})
	return r, id
}

// Case 16 and the carried lines, accepted: the draft and its staged
// attachment stay, the retry turn's input is not the draft, the one-shot
// preset is used up, the rounds, the trim point and the quick profile are
// sent, the submit is no longer outstanding, and the command line is kept in
// the input history.
func TestRetryAcceptedLeavesTheDraftAndSendsWhatIsInForce(t *testing.T) {
	r, id := acceptingRetryRig(t)
	first := r.app.conversationTurns()[0]
	r.app.state.Status.QuickProfiles = []wire.QuickProfile{{Name: "fast", Preset: "solo", DefinitionSHA256: "d1"}}
	r.typeLine("/quick fast")
	r.typeLine("/rounds 1")
	r.app.state.ContextFrom = first
	r.app.state.NextPreset = "solo"

	r.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/retry")})
	r.send(tea.KeyMsg{Type: tea.KeyEnter})
	// What is typed before the reply lands is a draft for the next submit.
	r.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("draft ")})
	if !r.app.insertAttachment("file.txt", 12) {
		t.Fatal("insert refused")
	}
	draft := r.app.input.Value()
	r.until("the retry turn and its reply", func(string) bool {
		return len(r.app.conversationTurns()) == 2 && r.app.state.NextPreset == "" && len(retryRequests(r)) == 1
	})

	got := retryRequests(r)[0]
	if got.RetryOf != first || got.Input != "" || len(got.Attachments) != 0 {
		t.Fatalf("retry request %+v", got)
	}
	if got.QuickProfile == nil || *got.QuickProfile != "fast" || got.Preset == nil || *got.Preset != "solo" {
		t.Fatalf("quick profile %v, preset %v", got.QuickProfile, got.Preset)
	}
	if got.MaxRounds == nil || *got.MaxRounds != 1 || got.ContextFromTurn == nil || *got.ContextFromTurn != first {
		t.Fatalf("rounds %v, trim point %v", got.MaxRounds, got.ContextFromTurn)
	}
	if got.ConversationID == nil || *got.ConversationID != id {
		t.Fatalf("conversation %v", got.ConversationID)
	}
	if r.app.input.Value() != draft || !slices.Equal(r.app.attached.paths(), []string{"file.txt"}) {
		t.Fatalf("draft %q (was %q), staged %v", r.app.input.Value(), draft, r.app.attached.paths())
	}
	retryTurn := r.app.conversationTurns()[1]
	if _, ok := r.app.inputs[retryTurn]; ok {
		t.Fatal("the draft was recorded as the retry turn's input")
	}
	if r.app.state.NextPreset != "" {
		t.Fatalf("not used up: %q cur %q turns %v inputs %v out %v", r.app.state.NextPreset, r.app.state.CurrentTurn, r.app.conversationTurns(), r.app.inputs, r.app.submitsOut)
	}
	if len(r.app.submitsOut) != 0 {
		t.Fatalf("outstanding submits %v", r.app.submitsOut)
	}
	if !slices.Contains(r.app.history.entries, "/retry") {
		t.Fatalf("history %v lacks /retry", r.app.history.entries)
	}

	// A named turn that is not the last one.
	r.app.clearInput()
	r.typeLine("/retry " + first[:8])
	r.until("the second retry", func(string) bool { return len(retryRequests(r)) == 2 })
	if second := retryRequests(r)[1]; second.RetryOf != first || second.SubmissionID == got.SubmissionID {
		t.Fatalf("second retry %+v", second)
	}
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

// /help and the README's command table both list /retry.
func TestHelpAndReadmeListRetry(t *testing.T) {
	raw, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "| `/retry") {
		t.Error("the README's command table does not list /retry")
	}
	if !slices.ContainsFunc(commandHelp, func(l string) bool { return strings.HasPrefix(l, "/retry ") }) {
		t.Error("/help does not list /retry")
	}
}
