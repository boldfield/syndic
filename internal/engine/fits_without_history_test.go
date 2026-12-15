package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/wire"
)

// v24 delta, section 4, "Why history does not fit".

// A context refusal in a root conversation whose history would fit without it
// carries true; the other members are as they were.
func TestFitsWithoutHistoryTrueWhenOnlyHistoryOverflows(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil, enginetest.WithContextBound("author", 30000))
	chunk := strings.Repeat("a", 10000)
	var conv *string
	for _, id := range []string{"s1", "s2"} {
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: id, Input: chunk, ConversationID: conv})
		if err != nil {
			t.Fatalf("submit %s: %v", id, err)
		}
		waitEnded(t, h, reply.TurnID)
		conv = &reply.ConversationID
	}
	_, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s3", Input: chunk, ConversationID: conv})
	we := wantBudgetError(t, err, "context")
	if we.Participant == nil || *we.Participant != "author" || we.Limit == nil || *we.Limit != 27000 ||
		we.Admission == nil || *we.Admission <= *we.Limit {
		t.Fatalf("refusal = %+v", we)
	}
	if we.FitsWithoutHistory == nil || !*we.FitsWithoutHistory {
		t.Fatalf("fits_without_history = %v, want true", we.FitsWithoutHistory)
	}
}

// An input too large by itself is refused with false, as is any other context
// refusal that history does not cause; a turn-limit refusal gains no member.
func TestFitsWithoutHistoryFalseWhenInputAloneOverflows(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	_, err := submitInput(t, h, "s1", strings.Repeat("a", 120000))
	we := wantBudgetError(t, err, "context")
	if we.FitsWithoutHistory == nil || *we.FitsWithoutHistory {
		t.Fatalf("fits_without_history = %v, want false", we.FitsWithoutHistory)
	}
}
