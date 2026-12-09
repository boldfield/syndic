package prompt

import (
	"strings"
	"testing"
)

func TestDeliveryNamesEachExcused(t *testing.T) {
	msgs := Delivery(DeliveryInput{
		TerminalState: "approved", TerminalReason: "approved_reduced:r2,r3", CandidateHash: "h",
		Excused: []Excused{{"r2", "suspended:auth"}, {"r3", "cooldown"}},
	})
	got := msgs[1].Content
	want := "Candidate Hash: h\n" +
		"Excused: r2 did not review the approved candidate: suspended:auth\n" +
		"Excused: r3 did not review the approved candidate: cooldown\n\n"
	if !strings.Contains(got, want) {
		t.Fatalf("delivery:\n%s", got)
	}
	if strings.Contains(Delivery(DeliveryInput{TerminalState: "approved"})[1].Content, "Excused") {
		t.Fatal("unreduced delivery mentions excusal")
	}
}
