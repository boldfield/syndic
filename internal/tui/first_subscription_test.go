package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
)

// historyEvents are the event frames of two finished turns of conversation c1:
// t1 a review turn, t2 a review turn whose reviewer looked a file up and whose
// change set was applied. They precede a first subscription that starts at the
// current run.
func historyEvents(t *testing.T) []wire.Frame {
	t.Helper()
	f := func(seq int64, kind string, body any) wire.Frame { return chatFrame(t, seq, kind, body) }
	var out []wire.Frame
	seq := int64(0)
	add := func(kind string, body any) {
		seq++
		out = append(out, f(seq, kind, body))
	}
	for _, turn := range []string{"t1", "t2"} {
		author, review, verdict := "att-"+turn+"-a", "att-"+turn+"-r", "v-"+turn
		add(wire.EventKindTurnSubmitted, wire.EvTurnSubmitted{TurnID: turn, SubmissionID: "sub-" + turn, Preset: "review", ConversationID: "c1"})
		add(wire.EventKindAttemptBegun, wire.EvAttemptBegun{AttemptID: author, Participant: "auth", Phase: "author", Epoch: 1})
		add(wire.EventKindAttemptCompleted, wire.EvAttemptCompleted{AttemptID: author, Status: "complete"})
		add(wire.EventKindAttemptBegun, wire.EvAttemptBegun{AttemptID: review, Participant: "rev-a", Phase: "review", Epoch: 1})
		if turn == "t2" {
			add(wire.EventKindToolCallAccepted, map[string]any{"call_id": "c1", "attempt_id": review, "participant": "rev-a", "name": "read_file", "class": "read", "args_sha256": sum(`{"path":"main.go"}`)})
			add(wire.EventKindToolResult, map[string]any{"result_id": "r1", "call_id": "c1", "status": "ok", "byte_len": 1})
		}
		add(wire.EventKindAttemptCompleted, wire.EvAttemptCompleted{AttemptID: review, Status: "complete"})
		add(wire.EventKindVerdictRecorded, wire.EvVerdictRecorded{VerdictID: verdict, AttemptID: review, Parsed: true, ValidationStatus: "valid"})
		if turn == "t2" {
			add(wire.EventKindVerdictEvidence, map[string]any{"verdict_id": verdict, "attempt_id": review, "participant": "rev-a", "result_ids": []string{"r1"}, "observation_ids": []string{}})
		}
		add(wire.EventKindTurnState, wire.EvTurnState{TurnID: turn, State: "approved"})
	}
	return out
}

// historyRecords are the turn records, transcripts and evidence the engine
// answers for those turns.
func historyRecords(t *testing.T, a *App) (records map[string]*wire.TurnReply, transcripts map[string][]wire.TranscriptItem, evidence []wire.EvidenceItem) {
	budget := wire.BudgetRecord{}
	records = map[string]*wire.TurnReply{}
	transcripts = map[string][]wire.TranscriptItem{}
	for _, turn := range []string{"t1", "t2"} {
		author, review := "att-"+turn+"-a", "att-"+turn+"-r"
		cand, input := "cand-"+turn, "in-"+turn
		hash := "abcdef1234567890" + turn
		a.content.Store("candidate:"+cand, "answer of "+turn, nil)
		a.content.Store(wire.ContentRef(input), "question of "+turn, nil)
		a.content.Store("text:"+author, "answer of "+turn, nil)
		ref := wire.ContentRef(input)
		rec := &wire.TurnReply{
			State: "approved", Mode: "review", Preset: "review", CandidateHash: &hash, CandidateID: &cand, InputRef: &ref,
			Budget: budget,
			Attempts: []wire.AttemptRecord{
				{ID: author, Participant: "auth", Phase: "author", Epoch: 1, Status: "complete"},
				{ID: review, Participant: "rev-a", Phase: "review", Epoch: 1, Status: "complete"},
			},
			Verdicts: []wire.VerdictRecord{{ID: "v-" + turn, AttemptID: review, Parsed: true, ValidationStatus: "valid"}},
		}
		if turn == "t2" {
			rec.Verdicts[0].ResultIDs = []string{"r1"}
			rec.ChangeSet = changeSetFixture(a, "applied", "applied", "applied", "applied")
		}
		records[turn] = rec
		transcripts[turn] = []wire.TranscriptItem{{ID: "m-" + turn, Ref: "text:" + author, SHA256: sum(turn), ByteLen: 5}}
	}
	for _, f := range historyEvents(t) {
		switch f.Kind {
		case wire.EventKindToolCallAccepted, wire.EventKindToolResult, wire.EventKindVerdictEvidence:
		default:
			continue
		}
		evidence = append(evidence, wire.EvidenceItem{Seq: f.Seq, Kind: f.Kind, Data: f.Body})
	}
	return records, transcripts, evidence
}

// scopeApp is an app opened on conversation c1 with turns t1 and t2.
func scopeApp(t *testing.T) *App {
	t.Helper()
	asciiProfile(t)
	a := chatApp(t)
	a.height, a.width = 60, 120
	a.openConversation("c1", []string{"t1", "t2"})
	return a
}

func renderTabs(t *testing.T, a *App, transcripts map[string][]wire.TranscriptItem) map[string]string {
	t.Helper()
	out := map[string]string{}
	loadArgs(a)
	a.tab = tabChat
	out["chat"] = a.View()
	for _, turn := range []string{"t1", "t2"} {
		// The tab shows the newest turn; point it at each turn in turn.
		a.tTurn, a.tItems, a.tLines, a.tRows = turn, nil, nil, nil
		a.Update(transcriptMsg{gen: a.gen, turn: turn, items: transcripts[turn]})
		a.tab = tabTranscript
		a.tStale = true
		out["transcript "+turn] = a.View()
	}
	for _, turn := range a.changeEntries() {
		a.setEntryExpanded(turn, true)
	}
	a.tab = tabChanges
	out["changes"] = a.View()
	return out
}

// openedOnHistory is an app opened on c1 and given what the engine answers for
// its turns; with fed set it was also fed the turns' event frames first.
func openedOnHistory(t *testing.T, fed bool) map[string]string {
	t.Helper()
	a := scopeApp(t)
	if fed {
		feed(a, historyEvents(t)...)
	}
	records, transcripts, evidence := historyRecords(t, a)
	for _, turn := range []string{"t1", "t2"} {
		a.Update(turnMsg{gen: a.gen, id: turn, turn: records[turn]})
	}
	endFirstLoad(a)
	a.Update(evidenceMsg{gen: a.gen, turn: "t2", items: evidence})
	return renderTabs(t, a, transcripts)
}

// The newest turn is told from its submit seq and time, which only the
// turn_submitted event carries; with ids against that order the record alone
// picks the wrong turn for the transcript and changes tabs.
func TestOlderConversationNewestTurnWithoutItsEventFrames(t *testing.T) {
	if !firstSubscriptionAtCurrentRun {
		t.Skip("the first subscription starts at 0: a turn's submit seq is always replayed")
	}
	a := scopeApp(t)
	a.openConversation("c1", []string{"z-old", "a-new"}) // the newer turn's id sorts first
	for _, id := range []string{"z-old", "a-new"} {
		a.Update(turnMsg{gen: a.gen, id: id, turn: &wire.TurnReply{State: "approved", Mode: "review", Preset: "review"}})
	}
	if got := answerTurn(a.state); got != "a-new" {
		t.Errorf("answerTurn = %q, want the newest turn a-new", got)
	}
}

func TestOlderConversationDrawsTheSameWithoutItsEventFrames(t *testing.T) {
	fed := openedOnHistory(t, true)
	bare := openedOnHistory(t, false)
	for name, want := range fed {
		if got := bare[name]; got != want {
			t.Errorf("%s differs without the event frames:\n--- fed\n%s\n--- record only\n%s", name, want, got)
		}
	}
	if !strings.Contains(bare["chat"], "answer of t1") || !strings.Contains(bare["changes"], "a.txt") {
		t.Errorf("fixture draws nothing:\n%s\n%s", bare["chat"], bare["changes"])
	}
}

// openElsewhere is an app opened on c1, connected to an engine whose status
// lists turn o1 of conversation c2 as open. With fed set it was also fed o1's
// submission first, as a replay from 0 would.
func openElsewhere(t *testing.T, fed bool) *App {
	t.Helper()
	a := scopeApp(t)
	a.state.ConnState = ConnStateConnecting
	if fed {
		feed(a, chatFrame(t, 3, wire.EventKindTurnSubmitted, wire.EvTurnSubmitted{TurnID: "o1", SubmissionID: "sub-o1", Preset: "review", ConversationID: "c2"}))
	}
	cl := dialApplyEngine(t, &applyEngine{})
	status := wire.StatusReply{DefaultPreset: "review", TurnsOpen: []string{"o1"}, Revision: wire.Revision{Default: 2, Ceiling: 5}}
	a.Update(connectedMsg{gen: a.gen, cl: cl, status: status})
	// The connection itself begins the read of o1's record; answer that read.
	rs := a.recSync["o1"]
	if rs.status != readPending || rs.began == 0 {
		t.Fatalf("record read of the open turn o1 = %+v, want one begun on connect", rs)
	}
	a.Update(turnMsg{gen: a.gen, id: "o1", seq: rs.began, turn: &wire.TurnReply{State: "reviewing", Mode: "review", Preset: "review"}})
	return a
}

func TestTurnOpenElsewhereBeforeTheStartStillBlocksASubmit(t *testing.T) {
	a := openElsewhere(t, false)
	if got := a.state.Status.TurnsOpen; len(got) != 1 || got[0] != "o1" {
		t.Fatalf("turns open = %v, want [o1]", got)
	}
	items := statusItemsOf(a.state, time.Now(), false, true, "")
	if items.state != "reviewing" {
		t.Errorf("status line state = %q, want the open turn's state %q, not idle", items.state, "reviewing")
	}
	busy := &wire.Error{Code: "busy", TurnID: ptr("o1")}
	a.Update(submitMsg{sub: submission{id: "s1", input: "again"}, err: busy})
	if !strings.HasPrefix(a.refusal, "busy") || !strings.Contains(a.refusal, "o1") {
		t.Errorf("refusal = %q, want a busy refusal naming the open turn", a.refusal)
	}
	if v := a.View(); !strings.Contains(v, "busy") {
		t.Errorf("view does not show the refusal:\n%s", v)
	}
	// Which conversation owns the open turn is known only from its
	// turn_submitted event (TurnConversation); without it the refusal still
	// names the turn.
	if fed := openElsewhere(t, true); !strings.Contains(fed.state.TurnConversation["o1"], "c2") {
		t.Errorf("TurnConversation = %v after the event", fed.state.TurnConversation)
	}
}
