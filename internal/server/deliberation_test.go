package server_test

import (
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

func TestDeliberationRequest(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	reply, err := c.Submit(ctx, reviewReq("deliberation-1"))
	if err != nil {
		t.Fatal(err)
	}
	row := waitTerminal(t, h, reply.TurnID)
	if row.TerminalState != engine.StateApproved {
		t.Fatalf("terminal state = %q, want %q", row.TerminalState, engine.StateApproved)
	}
	attempts, err := h.Store.ListAttempts(reply.TurnID)
	if err != nil || len(attempts) == 0 {
		t.Fatalf("attempts = %v, %v", attempts, err)
	}
	// The harness roster has an author and a reviewer: they stand in for the
	// two proposers, and the first attempt's author for the integrator.
	byParticipant := map[string]journal.AttemptRow{}
	var order []string
	for _, a := range attempts {
		if _, ok := byParticipant[a.Participant]; !ok {
			byParticipant[a.Participant] = a
			order = append(order, a.Participant)
		}
	}
	if len(order) < 2 {
		t.Fatalf("attempts of %v, want two participants", order)
	}

	// Recorded out of order: the reply orders by phase, then roster.
	err = h.Store.Tx(func(tx *journal.Tx) error {
		item := func(_ string, pos int, label, body string) journal.DeliberationItemInput {
			a := byParticipant[order[pos]]
			return journal.DeliberationItemInput{TurnID: reply.TurnID, Participant: a.Participant, RosterPosition: pos, AttemptID: a.ID, Label: label, Content: []byte(body)}
		}
		if _, err := tx.RecordDisposition(item("integrator", 0, "", "disposition"), 1, row.CandidateID); err != nil {
			return err
		}
		if _, err := tx.RecordCritique(item("p2", 1, "critique 2", "critique two")); err != nil {
			return err
		}
		if _, err := tx.RecordProposal(item("p2", 1, "proposal 2", "proposal two")); err != nil {
			return err
		}
		if _, err := tx.RecordCritique(item("p1", 0, "critique 1", "critique one")); err != nil {
			return err
		}
		if _, err := tx.RecordProposal(item("p1", 0, "proposal 1", "proposal one")); err != nil {
			return err
		}
		if err := tx.SetDeliberationPhase(reply.TurnID, journal.PhaseReview); err != nil {
			return err
		}
		return tx.SetCandidateDeliberationHash(row.CandidateID, "dh")
	})
	if err != nil {
		t.Fatal(err)
	}

	var got []wire.DeliberationItem
	var cursor *string
	limit := 2
	pages := 0
	for {
		page, err := c.Deliberation(ctx, reply.TurnID, cursor, &limit)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		got = append(got, page.Items...)
		if page.NextCursor == nil {
			break
		}
		if len(page.Items) != 2 {
			t.Fatalf("short page of %d before the last", len(page.Items))
		}
		cursor = page.NextCursor
	}
	if pages != 3 || len(got) != 5 {
		t.Fatalf("pages = %d, items = %+v", pages, got)
	}
	wantLabels := []string{"proposal 1", "proposal 2", "critique 1", "critique 2", ""}
	wantPhases := []string{"propose", "propose", "critique", "critique", "integrate"}
	for i, it := range got {
		if it.Label != wantLabels[i] || it.Phase != wantPhases[i] || it.AttemptID == "" || it.Content.ByteLen == 0 ||
			it.Content.Ref != wire.ContentRef(it.Content.SHA256) {
			t.Errorf("item %d = %+v", i, it)
		}
		if disp := i == 4; disp != (it.Round != nil && it.CandidateID != nil) {
			t.Errorf("item %d round/candidate = %v/%v", i, it.Round, it.CandidateID)
		}
	}
	if d := got[4]; *d.Round != 1 || *d.CandidateID != row.CandidateID {
		t.Errorf("disposition = %+v", d)
	}

	if _, err := c.Deliberation(ctx, reply.TurnID, nil, new(int)); err == nil {
		t.Error("limit 0 accepted")
	}
	bad := "junk"
	if _, err := c.Deliberation(ctx, reply.TurnID, &bad, nil); err == nil {
		t.Error("bad cursor accepted")
	}

	turn, err := c.Turn(ctx, reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if turn.Mode != journal.ModeDeliberate {
		t.Errorf("turn mode %q", turn.Mode)
	}
	if turn.Phase == nil || *turn.Phase != journal.PhaseReview || turn.DeliberationHash == nil || *turn.DeliberationHash != "dh" {
		t.Errorf("turn phase %v, deliberation hash %v", turn.Phase, turn.DeliberationHash)
	}
}
