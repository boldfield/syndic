package tui

import (
	"context"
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

const turnSentence = "the turn's token budget was reached: 900 of 1000 tokens. Raise turn_max_estimated_tokens under [budgets] in the roster and restart syndicd."

func TestBudgetTurnExplainedLive(t *testing.T) {
	a := budgetApp("budget:turn", nil, 200)
	a.state.LastBudgetNotice = &BudgetNotice{Kind: "turn_max_estimated_tokens", TurnID: "t1", Estimated: i64(900), Limit: 1000}
	v := a.View()
	if !strings.Contains(v, "budget:turn") || !strings.Contains(v, turnSentence) {
		t.Fatalf("chat lacks the explanation:\n%s", v)
	}
	if strings.Index(v, "budget:turn") > strings.Index(v, turnSentence) {
		t.Fatalf("explanation is not under the reason:\n%s", v)
	}
	if w := whyView(a, "budget:turn", wire.BudgetRecord{}); !strings.Contains(w, turnSentence) {
		t.Fatalf("/why lacks the explanation:\n%s", w)
	}
}

func TestBudgetTurnExplainedFromRecord(t *testing.T) {
	rec := &wire.BudgetRecord{Reserved: i64(200), Charged: i64(900), Limit: i64(1000), Exhausted: true}
	a := budgetApp("budget:turn", rec, 200)
	if v := a.View(); !strings.Contains(v, turnSentence) {
		t.Fatalf("chat lacks the explanation from the record:\n%s", v)
	}
	if w := whyView(a, "budget:turn", *rec); !strings.Contains(w, turnSentence) {
		t.Fatalf("/why lacks the explanation from the record:\n%s", w)
	}
}

func TestBudgetContextExplained(t *testing.T) {
	a := budgetApp("budget:context:reviewer", nil, 200)
	a.state.LastBudgetNotice = &BudgetNotice{Kind: "context", TurnID: "t1", Participant: ptr("reviewer"), Admitted: i64(5000), Limit: 4096}
	want := "the request to reviewer did not fit its context: 5000 of 4096 tokens. Start a new conversation with /new, or use a participant with a larger context."
	if v := a.View(); !strings.Contains(v, want) {
		t.Fatalf("chat lacks the explanation:\n%s", v)
	}
	if w := whyView(a, "budget:context:reviewer", wire.BudgetRecord{}); !strings.Contains(w, want) {
		t.Fatalf("/why lacks the explanation:\n%s", w)
	}
}

func TestBudgetExplanationWithoutFigures(t *testing.T) {
	got := budgetExplanation("t1", "budget:turn", nil, &wire.BudgetRecord{Limit: i64(0), Reserved: i64(0)})
	want := "the turn's token budget was reached. Raise turn_max_estimated_tokens under [budgets] in the roster and restart syndicd."
	if got != want {
		t.Fatalf("got %q", got)
	}
	got = budgetExplanation("t1", "budget:context:p", nil, nil)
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
	got := budgetExplanation("t1", "budget:context:reviewer", nil, rec)
	if strings.ContainsAny(got, "0123456789") {
		t.Fatalf("got %q", got)
	}
}
