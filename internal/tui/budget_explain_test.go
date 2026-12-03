package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	"github.com/charmbracelet/x/ansi"
)

// budgetApp is an App holding one turn that ended on reason, the way a record
// fetched after the fact leaves it.
func budgetApp(reason string, rec *wire.BudgetRecord, width int) *App {
	a := NewApp(context.Background(), "unused.sock")
	a.cl = &client.Client{}
	a.width, a.height = width, 40
	a.state.Turns = map[string]TurnInfo{"t1": {ID: "t1", State: "incomplete", SubmitSeq: 1, TerminalReason: &reason, Budget: rec}}
	a.state.TurnState = map[string]string{"t1": "incomplete"}
	return a
}

func whyView(a *App, reason string, rec wire.BudgetRecord) string {
	a.onWhy(whyMsg{gen: a.gen, id: "t1", turn: &wire.TurnReply{State: "incomplete", TerminalReason: &reason, Budget: rec}})
	return a.View()
}

const turnSentence = "the turn's token budget was reached: 950 of 1000 tokens. Raise turn_max_estimated_tokens under [budgets] in the roster and restart syndicd."

// budgetFrame feeds a budget event through the reducer, shaped as the engine
// emits it.
func budgetFrame(t *testing.T, a *App, body wire.EvBudget) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	a.state = apply(a.state, wire.Frame{Seq: 1, Kind: wire.EventKindBudget, Body: raw})
}

// fetchTurn merges a terminal turn reply carrying rec, the way a fetch after a
// restart or a reattach does.
func fetchTurn(a *App, reason string, rec wire.BudgetRecord) {
	a.onTurn(turnMsg{gen: a.gen, id: "t1", turn: &wire.TurnReply{State: "incomplete", TerminalReason: &reason, Budget: rec}})
}

func TestBudgetTurnExplainedLiveAndAfterRestart(t *testing.T) {
	rec := wire.BudgetRecord{Reserved: i64(200), Charged: i64(950), Limit: i64(1000), Exhausted: true}

	// Live: the event (Estimated includes the refused reservation, so it is
	// above the limit) and then the fetched record.
	live := budgetApp("budget:turn", nil, 200)
	budgetFrame(t, live, wire.EvBudget{TurnID: "t1", Budget: "turn_max_estimated_tokens", Estimated: i64(1200), Limit: 1000})
	fetchTurn(live, "budget:turn", rec)
	v := live.View()
	if !strings.Contains(v, "budget:turn") || !strings.Contains(v, turnSentence) {
		t.Fatalf("chat lacks the explanation:\n%s", v)
	}
	if strings.Index(v, "budget:turn") > strings.Index(v, turnSentence) {
		t.Fatalf("explanation is not under the reason:\n%s", v)
	}
	if w := whyView(live, "budget:turn", rec); !strings.Contains(w, turnSentence) {
		t.Fatalf("/why lacks the explanation:\n%s", w)
	}

	// After a restart: no event, only the record through the fetch path.
	restarted := budgetApp("budget:turn", nil, 200)
	fetchTurn(restarted, "budget:turn", rec)
	if v := restarted.View(); !strings.Contains(v, turnSentence) {
		t.Fatalf("restarted chat lacks the explanation from the record:\n%s", v)
	}
	if w := whyView(restarted, "budget:turn", rec); !strings.Contains(w, turnSentence) {
		t.Fatalf("restarted /why lacks the explanation:\n%s", w)
	}
}

func TestBudgetContextExplained(t *testing.T) {
	a := budgetApp("budget:context:reviewer", nil, 400)
	budgetFrame(t, a, wire.EvBudget{TurnID: "t1", Budget: "context", Participant: ptr("reviewer"), Admission: i64(5000), Limit: 4096})
	want := "the request to reviewer did not fit its context: 5000 of 4096 tokens. The conversation's history filled the request. Use /trim <turn> to start the history later, start a new conversation with /new, or use a participant with a larger context."
	if v := a.View(); !strings.Contains(v, want) {
		t.Fatalf("chat lacks the explanation:\n%s", v)
	}
	if w := whyView(a, "budget:context:reviewer", wire.BudgetRecord{}); !strings.Contains(w, want) {
		t.Fatalf("/why lacks the explanation:\n%s", w)
	}
}

func TestBudgetExplanationWithoutFigures(t *testing.T) {
	got := budgetExplanation("t1", "budget:turn", nil, &wire.BudgetRecord{Limit: i64(0), Reserved: i64(0)}, turnToolResults{})
	want := "the turn's token budget was reached. Raise turn_max_estimated_tokens under [budgets] in the roster and restart syndicd."
	if got != want {
		t.Fatalf("got %q", got)
	}
	got = budgetExplanation("t1", "budget:context:p", nil, nil, turnToolResults{})
	if strings.Contains(got, "0") || strings.Contains(got, ": ") || !strings.HasPrefix(got, "the request to p did not fit its context. ") {
		t.Fatalf("got %q", got)
	}
}

func TestBudgetParticipantDrawnSafe(t *testing.T) {
	a := budgetApp("budget:context:evil\x1b[31m", nil, 200)
	v := a.View()
	if strings.Contains(v, "\x1b[31m") || !strings.Contains(v, `evil\x1b[31m did not fit`) || !strings.Contains(v, "the request to evil") {
		t.Fatalf("participant not drawn as safe text:\n%q", v)
	}
}

func TestBudgetExplanationWrapsAt40(t *testing.T) {
	a := budgetApp("budget:turn", &wire.BudgetRecord{Charged: i64(900), Limit: i64(1000)}, 40)
	v := a.View()
	if !strings.Contains(strings.Join(strings.Fields(v), ""), "Raiseturn_max_estimated_tokens") {
		t.Fatalf("explanation missing:\n%s", v)
	}
	for _, row := range strings.Split(v, "\n") {
		if w := ansi.StringWidth(row); w > 40 {
			t.Fatalf("row of %d columns: %q", w, row)
		}
	}
}

func TestBudgetContextFromRecordHasNoFigures(t *testing.T) {
	rec := &wire.BudgetRecord{Projected: i64(12000), Charged: i64(900), Limit: i64(1000)}
	got := budgetExplanation("t1", "budget:context:reviewer", nil, rec, turnToolResults{})
	if strings.ContainsAny(got, "0123456789") {
		t.Fatalf("got %q", got)
	}
}

const contextFirst = "the request to argon did not fit its context: 970604 of 943718 tokens."

func contextNotice() *BudgetNotice {
	return &BudgetNotice{TurnID: "t1", Kind: "context", Participant: ptr("argon"), Admitted: i64(970604), Limit: 943718}
}

func TestBudgetContextAfterToolResults(t *testing.T) {
	got := budgetExplanation("t1", "budget:context:argon", contextNotice(), nil, turnToolResults{Count: 20, Bytes: 20 * 65536})
	if !strings.HasPrefix(got, contextFirst) {
		t.Fatalf("first sentence changed: %q", got)
	}
	for _, want := range []string{"20 tool results", "1.2 MB", "narrower request", "max_calls_per_turn", "max_result_bytes", "larger context"} {
		if !strings.Contains(got, want) {
			t.Fatalf("lacks %q: %q", want, got)
		}
	}
	if strings.Contains(got, "/new") || strings.Contains(got, "/trim") {
		t.Fatalf("advice does not help here: %q", got)
	}
	if strings.Index(got, "narrower") > strings.Index(got, "max_calls_per_turn") || strings.Index(got, "max_result_bytes") > strings.Index(got, "larger context") {
		t.Fatalf("advice out of order: %q", got)
	}
}

func TestBudgetContextAfterOneToolResult(t *testing.T) {
	got := budgetExplanation("t1", "budget:context:argon", contextNotice(), nil, turnToolResults{Count: 1, Bytes: 65536})
	if !strings.HasPrefix(got, contextFirst) || !strings.Contains(got, "1 tool result totalling 64.0 KB") {
		t.Fatalf("got %q", got)
	}
}

func TestBudgetContextNoToolResults(t *testing.T) {
	got := budgetExplanation("t1", "budget:context:argon", contextNotice(), nil, turnToolResults{Seen: true})
	if !strings.HasPrefix(got, contextFirst) || !strings.Contains(got, "/trim <turn>") || !strings.Contains(got, "/new") {
		t.Fatalf("got %q", got)
	}
	if strings.Contains(got, "not known to this client") {
		t.Fatalf("a client that saw the turn claims ignorance: %q", got)
	}
}

func TestBudgetContextClientWithNoRecord(t *testing.T) {
	got := budgetExplanation("t1", "budget:context:argon", nil, nil, turnToolResults{})
	if !strings.Contains(got, "/trim <turn>") || !strings.Contains(got, "/new") || !strings.Contains(got, "not known to this client") {
		t.Fatalf("got %q", got)
	}
	if strings.Contains(got, "tool results totalling") {
		t.Fatalf("states a count it does not have: %q", got)
	}
}

func TestBudgetContextAfterToolCallsThroughViews(t *testing.T) {
	a := budgetApp("budget:context:argon", nil, 300)
	a.state.ToolCalls = map[string]ToolCallInfo{}
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("c%d", i)
		a.state.ToolCalls[id] = ToolCallInfo{ID: id, TurnID: "t1", Participant: "argon", Status: "ok", ByteLen: 65536}
	}
	a.state.ToolCalls["other"] = ToolCallInfo{ID: "other", TurnID: "t0", Status: "ok", ByteLen: 999999}
	budgetFrame(t, a, wire.EvBudget{TurnID: "t1", Budget: "context", Participant: ptr("argon"), Admission: i64(970604), Limit: 943718})
	want := "3 tool results totalling 192.0 KB"
	if v := a.View(); !strings.Contains(v, want) || strings.Contains(v, "/new") {
		t.Fatalf("chat:\n%s", v)
	}
	if w := whyView(a, "budget:context:argon", wire.BudgetRecord{}); !strings.Contains(w, want) || strings.Contains(w, "/new") {
		t.Fatalf("/why:\n%s", w)
	}
}

func TestBudgetContextEarlierRefusedTurnStaysKnown(t *testing.T) {
	// The notice is for t2, the latest refusal; t1 was seen live and made no
	// tool calls, so it must not claim ignorance.
	notice := &BudgetNotice{TurnID: "t2", Kind: "context", Participant: ptr("argon"), Admitted: i64(970604), Limit: 943718}
	s := State{Turns: map[string]TurnInfo{"t1": {ID: "t1", SubmitSeq: 5}}}
	got := budgetExplanation("t1", "budget:context:argon", notice, nil, toolResultsOf(s, "t1"))
	if strings.Contains(got, "not known to this client") || !strings.Contains(got, "/trim <turn>") {
		t.Fatalf("got %q", got)
	}
	if got := budgetExplanation("t0", "budget:context:argon", notice, nil, toolResultsOf(s, "t0")); !strings.Contains(got, "not known to this client") {
		t.Fatalf("unseen turn lacks caveat: %q", got)
	}
}
