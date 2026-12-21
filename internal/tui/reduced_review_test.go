package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

func reducedTurn(a *App) {
	addTurn(a, "t1", 1, "approved", "q", "answer")
	ti := a.state.Turns["t1"]
	reason := "approved_reduced:rev-a"
	ti.TerminalReason = &reason
	ti.Author, ti.Reviewers = "auth", []string{"rev-b"}
	a.state.Turns["t1"] = ti
	approveBy(a, "t1", "rev-b")
}

func TestReducedReviewLineFollowsTheApprovalLine(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	reducedTurn(a)
	lines := chatView(a)
	i := lineOf(t, lines, "approved by rev-b")
	want := "REDUCED REVIEW: 1 of 2 required reviewers; excused rev-a"
	if i+1 >= len(lines) || !strings.Contains(lines[i+1], want) {
		t.Errorf("no %q after the approval line:\n%s", want, strings.Join(lines, "\n"))
	}

	b := chatApp(t)
	addTurn(b, "t1", 1, "approved", "q", "answer")
	reason := "all_approved"
	ti := b.state.Turns["t1"]
	ti.TerminalReason = &reason
	b.state.Turns["t1"] = ti
	approveBy(b, "t1", "rev-b")
	if v := b.View(); strings.Contains(v, "REDUCED REVIEW") {
		t.Errorf("a plain approval shows a reduced review:\n%s", v)
	}
}

func TestStripShowsTheTerminalReasonAndDropsItBeforeTheState(t *testing.T) {
	s := State{ConnState: ConnStateConnected, CurrentTurn: "t1", Turns: map[string]TurnInfo{}}
	reason := "approved_reduced:rev-a"
	s.Turns["t1"] = TurnInfo{ID: "t1", Preset: "review", State: "approved", TerminalReason: &reason}
	now := time.Now()
	if got := renderStrip(s, 120, now, false); !strings.Contains(got, "approved · approved_reduced:rev-a") {
		t.Errorf("strip = %q", got)
	}
	it := statusItemsOf(s, now, false, true, "")
	for w := 12; w < 80; w++ {
		line := fitStatusLine(it, w)
		if strings.Contains(line, "approved_reduced") && !strings.Contains(line, "approved ·") {
			t.Errorf("width %d: reason outlived the state: %q", w, line)
		}
		if cellWidth(line) > w {
			t.Errorf("width %d: line is %d cells, over", w, cellWidth(line))
		}
	}
}

func TestApplyFormShowsTheReducedReviewLine(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	reducedTurn(a)
	ti := a.state.Turns["t1"]
	ti.ChangeSet = &wire.ChangeSetRecord{ID: "cs1", State: "pending"}
	a.state.Turns["t1"] = ti
	lines, _ := applyFormWithOwn(a.state, "t1", "cand-t1", "/ws", changesInput{}, false)
	if i := lineOf(t, lines, "REDUCED REVIEW: 1 of 2 required reviewers; excused rev-a"); i < 2 {
		t.Errorf("line at %d, want below the title and candidate:\n%s", i, strings.Join(lines, "\n"))
	}
}

// A60 and A73 end to end: two reviewers, min_reviewers = 1, one suspended; the
// other approves, and the strip and the chat say the approval is reduced.
func TestReducedApprovalReachesTheStripAndTheChat(t *testing.T) {
	asciiProfile(t)
	roster := strings.Replace(enginetest.RosterTOML, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "llama4"]`, 1)
	roster = strings.Replace(roster, `required_reviewers = ["reviewer"]`, "required_reviewers = [\"reviewer\", \"reviewer2\"]\nmin_reviewers = 1", 1)
	roster = strings.Replace(roster, "[[endpoints]]", `[[participants]]
id = "reviewer2"
model = "llama4"
route = "api"
endpoint = "local"
eligible_roles = ["reviewer"]
pool = "default"
accept_unknown_truncation = true

[[endpoints]]`, 1)
	h := enginetest.New(t, roster, map[string][]fake.Step{
		"author":    {enginetest.Reply(answerText)},
		"reviewer":  {approve()},
		"reviewer2": {approve()},
	})
	err := h.Store.Tx(func(tx *journal.Tx) error {
		now := h.Clock.Now().UTC()
		_, err := tx.SetHealthState("local", "llama3", journal.HealthSuspended, "quota", now, 30*time.Second, now.Add(30*time.Second))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	paths := newPaths(t)
	startServer(t, paths, h.Engine, h)
	d := attachDriver(t, paths, t.TempDir(), WithConversation("", nil))
	d.until("connected", func(string) bool { return d.app.state.ConnState == ConnStateConnected && d.strip() != "" })
	d.typeLine("what is the answer?")
	// The approver's name comes from the verdict and attempt records, which can
	// reach the TUI after the turn's terminal state (a turn read can return the
	// approved state with older record lists); the outcome line is redrawn when
	// they arrive. Wait for the line with its name, then for the line under it.
	d.until("the approval line with the approver's name, then the reduced review line", func(v string) bool {
		i := strings.Index(v, "approved by reviewer2 against ")
		return i >= 0 && strings.Contains(v[i:], "REDUCED REVIEW: 1 of 2 required reviewers; excused reviewer")
	})
	d.until("the reason in the strip", func(string) bool { return strings.Contains(d.strip(), "approved_reduced:reviewer") })
	v := d.app.View()
	if i, j := strings.Index(v, "approved by reviewer2"), strings.Index(v, "REDUCED REVIEW"); i < 0 || j < i {
		t.Errorf("REDUCED REVIEW does not follow the approval line:\n%s", v)
	}

	// A73: the apply form, built from this run's state, says the same.
	var turn string
	for id := range d.app.state.Turns {
		turn = id
	}
	st := d.app.state
	st.Turns = map[string]TurnInfo{turn: st.Turns[turn]}
	ti := st.Turns[turn]
	ti.ChangeSet = &wire.ChangeSetRecord{ID: "cs1", State: "pending"}
	st.Turns[turn] = ti
	lines, _ := applyFormWithOwn(st, turn, "cand-"+turn, "/ws", changesInput{}, false)
	lineOf(t, lines, "REDUCED REVIEW: 1 of 2 required reviewers; excused reviewer")

	// A replayed turn shows the same line: a second client opens the ended turn.
	second := attachDriver(t, paths, t.TempDir(), WithConversation(d.app.state.Scope.ConversationID, []string{turn}))
	second.until("the replayed reduced review line", func(v string) bool {
		return strings.Contains(v, "REDUCED REVIEW: 1 of 2 required reviewers; excused reviewer")
	})
}

func TestStripIgnoresATurnOutsideTheConversation(t *testing.T) {
	reason := "approved_reduced:rev-a"
	s := State{
		ConnState: ConnStateConnected,
		Scope:     &TurnScope{ConversationID: "mine", Turns: map[string]bool{}},
		Turns:     map[string]TurnInfo{"other": {ID: "other", State: "approved", SubmitSeq: 99, TerminalReason: &reason}},
	}
	if got := renderStrip(s, 120, time.Now(), false); strings.Contains(got, "approved_reduced") {
		t.Errorf("strip shows another conversation's reason: %q", got)
	}
}

func TestStripFollowsTheConversationOrderOnTiedMetadata(t *testing.T) {
	older, newer := "approved_reduced:rev-old", "approved_reduced:rev-new"
	s := State{
		ConnState: ConnStateConnected,
		Status:    &wire.StatusReply{DefaultPreset: "review"},
		Scope: &TurnScope{
			ConversationID: "mine",
			Turns:          map[string]bool{"older": true, "newer": true},
			Order:          []string{"older", "newer"},
		},
		Turns: map[string]TurnInfo{
			"older": {ID: "older", State: "approved", TerminalReason: &older},
			"newer": {ID: "newer", State: "approved", TerminalReason: &newer},
		},
	}
	for i := 0; i < 50; i++ {
		got := renderStrip(s, 120, time.Now(), false)
		if !strings.Contains(got, "rev-new") || strings.Contains(got, "rev-old") {
			t.Fatalf("strip does not show the newest turn's reason: %q", got)
		}
	}
}
