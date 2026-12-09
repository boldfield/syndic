package engine

import (
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func TestApprovingRoundExcusals(t *testing.T) {
	xs := []journal.Excusal{
		{Round: 1, Participant: "r2", Cause: "cooldown"},
		{Round: 2, Participant: "r3", Cause: "suspended:x"},
	}
	got := approvingRoundExcusals(xs, []string{"r3"})
	if len(got) != 1 || got[0].Participant != "r3" || got[0].Cause != "suspended:x" {
		t.Fatalf("got %+v", got)
	}
}

func TestHistoryLabelReduced(t *testing.T) {
	turn := journal.HistoryTurn{ID: "t", State: StateApproved, Reason: "approved_reduced:r2"}
	got, err := historyLabel(turn, func() (int, error) { return 3, nil })
	if err != nil || got != "reviewed by 2 of 3" {
		t.Fatalf("got %q, %v", got, err)
	}
	turn.Reason = "all_approved"
	got, _ = historyLabel(turn, func() (int, error) { t.Fatal("read preset"); return 0, nil })
	if got != "reviewed" {
		t.Fatalf("got %q", got)
	}
}
