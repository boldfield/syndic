package acceptance

import (
	"errors"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Acceptance of case 19 of section 6 of
// docs/design/v24-delta-forks-and-submissions.md, over the control socket.
//
//	Case  Clause                                                         Test
//	19    a line that does not fit: the creation succeeds and the        TestV24FitsWithoutHistory
//	      child's first submit is refused budget, context, with
//	      fits_without_history true; an input too large by itself in
//	      a conversation with no history is refused with it false
//
// The engine's tests (internal/engine/fits_without_history_test.go) hold the
// root-conversation line and the other budget refusals.
func TestV24FitsWithoutHistory(t *testing.T) {
	t.Parallel()
	s := newSuite(t, enginetest.RosterTOML, map[string][]fake.Step{"author": convSteps(40), "reviewer": convSteps(40)},
		enginetest.WithContextBound("author", 30000))
	c := s.Dial(t)
	p := s.rawPeer(t, true)

	chunk := strings.Repeat("a", 7000)
	var last wire.SubmitReply
	var parent string
	for _, id := range []string{"t1", "t2"} {
		var conv *string
		if parent != "" {
			conv = &parent
		}
		last, _ = convSubmit(t, s, c, soloReq(id, chunk, convWorkspaceA, conv))
		parent = last.ConversationID
	}

	child := p.create("f1", createBody(`"creation_id":"fork"`, `"from_turn":`+quoted(last.TurnID))).ConversationID
	_, err := c.Submit(s.ctx(), soloReq("c1", chunk, "", &child))
	we := wantRefusal(t, err, wire.ErrorCodeBudget)
	if we.Budget == nil || *we.Budget != "context" || we.Participant == nil || *we.Participant != "author" || we.Admission == nil || we.Limit == nil {
		t.Fatalf("child's first submit = %+v, want a context refusal naming the author", we)
	}
	if we.FitsWithoutHistory == nil || !*we.FitsWithoutHistory {
		t.Fatalf("fits_without_history = %v, want true", we.FitsWithoutHistory)
	}

	huge := strings.Repeat("a", 60000)
	_, err = c.Submit(s.ctx(), soloReq("big", huge, convWorkspaceB, nil))
	var refused *wire.Error
	if !errors.As(err, &refused) || refused.Budget == nil || *refused.Budget != "context" {
		t.Fatalf("oversized input = %v, want a context refusal", err)
	}
	if refused.FitsWithoutHistory == nil || *refused.FitsWithoutHistory {
		t.Fatalf("fits_without_history = %v, want false", refused.FitsWithoutHistory)
	}
}
