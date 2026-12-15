package acceptance

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/wire"
)

// Acceptance of the lines of section 6 of
// docs/design/v24-delta-forks-and-submissions.md that FS-10 owns, through the
// control socket. The engine's own tests (internal/engine/fork_history_test.go)
// cover the rest, byte for byte.
//
//	Case  Clause                                                         Test
//	9     a child's first turn sees turns 1 and 2, and not 3             TestV24ForkHistoryFollowsTheLine
//	10    the parent sees 1, 2, 3; the child's next sees 1, 2, its own   TestV24ForkHistoryFollowsTheLine
//	20    context_from_turn names an inherited turn; the parent's turn   TestV24ForkHistoryFollowsTheLine
//	      after the fork point is unknown_context_from_turn
//	17    taint                                                          engine: TestForkTaintFollowsTheLine, TestForkTaintedChildIsRefusedEgress
//	18    live rendering                                                 engine: TestForkHistoryReadsAChangeSetAppliedAfterTheFork, TestForkHistoryReadsAnOverrideAfterTheFork
//	21    a retry of an inherited turn                                   engine: TestForkRetryOfAnInheritedTurnIsRefused

// includedTurns is the ids of the turns of the document stored under hash, in
// order, after checking that the hash is the hash of the stored bytes.
func includedTurns(t *testing.T, s *suite, hash string) []string {
	t.Helper()
	b, err := s.h.Store.HistoryDocument(hash)
	if err != nil {
		t.Fatalf("history document %s: %v", hash, err)
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != hash {
		t.Fatalf("context hash %s is not the hash of its document", hash)
	}
	doc, err := history.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, turn := range doc.Included() {
		ids = append(ids, turn.ID)
	}
	return ids
}

func TestV24ForkHistoryFollowsTheLine(t *testing.T) {
	t.Parallel()
	s := forkSuite(t)
	c := s.Dial(t)
	p := s.rawPeer(t, true)

	t1, _ := convSubmit(t, s, c, soloReq("t1", "first", convWorkspaceA, nil))
	parent := t1.ConversationID
	t2, _ := convSubmit(t, s, c, soloReq("t2", "second", convWorkspaceA, &parent))
	t3, _ := convSubmit(t, s, c, soloReq("t3", "third", convWorkspaceA, &parent))

	child := p.create("f1", createBody(`"creation_id":"fork"`, `"from_turn":`+quoted(t2.TurnID))).ConversationID
	c1, _ := convSubmit(t, s, c, soloReq("c1", "child first", "", &child))
	if got, want := includedTurns(t, s, c1.ContextHash), []string{t1.TurnID, t2.TurnID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("child's first history = %v, want %v", got, want)
	}

	p4, _ := convSubmit(t, s, c, soloReq("p4", "fourth", convWorkspaceA, &parent))
	if got, want := includedTurns(t, s, p4.ContextHash), []string{t1.TurnID, t2.TurnID, t3.TurnID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("parent's history = %v, want %v", got, want)
	}
	c2, _ := convSubmit(t, s, c, soloReq("c2", "child second", "", &child))
	if got, want := includedTurns(t, s, c2.ContextHash), []string{t1.TurnID, t2.TurnID, c1.TurnID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("child's second history = %v, want %v", got, want)
	}

	trimmed := soloReq("c3", "child third", "", &child)
	trimmed.ContextFromTurn = &t2.TurnID
	c3, _ := convSubmit(t, s, c, trimmed)
	if got, want := includedTurns(t, s, c3.ContextHash), []string{t2.TurnID, c1.TurnID, c2.TurnID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("trimmed history = %v, want %v", got, want)
	}

	past := soloReq("c4", "child fourth", "", &child)
	past.ContextFromTurn = &t3.TurnID
	refuseUnknownContext(t, s, c, past)
}

func refuseUnknownContext(t *testing.T, s *suite, c *client.Client, req wire.SubmitRequest) {
	t.Helper()
	_, err := c.Submit(s.ctx(), req)
	we := wantRefusal(t, err, wire.ErrorCodeBadRequest)
	if we.Detail == nil || *we.Detail != "unknown_context_from_turn" {
		t.Fatalf("detail = %v, want unknown_context_from_turn", we.Detail)
	}
}
