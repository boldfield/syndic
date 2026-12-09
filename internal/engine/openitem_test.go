package engine_test

import (
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// openItemRoster is excusalRoster with a round limit of two.
func openItemRoster(min string) string {
	return excusalRoster(min) + "\n[revision]\nmax_rounds = 2\n"
}

// authorThen is an author reply, revisedText, that first runs between rounds.
func authorThen(between func()) fake.Step {
	return enginetest.ReplyFunc(func(_ transport.CompleteRequest) string {
		between()
		return revisedText
	})
}

func recoverRow(t *testing.T, h *enginetest.Harness, endpoint, model string) {
	t.Helper()
	err := h.Store.Tx(func(tx *journal.Tx) error {
		_, err := tx.SetHealthState(endpoint, model, journal.HealthHealthy, "", h.Clock.Now().UTC(), 0, time.Time{})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A reviewer that blocked round 0 and is suspended at round 1 is not excused,
// whether or not the preset allows excusal; override still works.
func TestOpenItemBlockNotExcusedWhenSuspended(t *testing.T) {
	for _, min := range []string{"1", ""} {
		var h *enginetest.Harness
		scripts := map[string][]fake.Step{
			"author": {enginetest.Reply(authorText), authorThen(func() { suspendRow(t, h, "local2", "llama3", "quota") })},
			"r1":     {v2Verdict("0", "block", "b1")},
			"r2":     {v2Verdict("0", "approve", ""), v2Verdict("1", "approve", "")},
		}
		h = enginetest.New(t, openItemRoster(min), scripts)
		turn := submitExcusal(t, h)
		row := waitEnded(t, h, turn)
		if row.TerminalState != engine.StateIncomplete || !strings.HasPrefix(row.TerminalReason, "block:") {
			t.Fatalf("min %q: turn ended %q %q, want incomplete block:<id>", min, row.TerminalState, row.TerminalReason)
		}
		if n := len(excusals(t, h, turn)); n != 0 {
			t.Fatalf("min %q: %d excusals, want none", min, n)
		}
		if n := len(h.Adapters["r2"].Calls()); n > 1 {
			t.Fatalf("min %q: r2 reviewed round 1 (%d calls) though the turn could not be approved", min, n)
		}
		if err := h.Engine.Override(turn, "go ahead"); err != nil {
			t.Fatalf("min %q: override: %v", min, err)
		}
	}
}

// A reviewer whose round 0 verdict was a revision request and that approves the
// revised candidate leaves no open item.
func TestOpenItemRevisionRequestEndsOnApprove(t *testing.T) {
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), enginetest.Reply(revisedText)},
		"r1":     {v2Verdict("0", "approve-with-changes", ""), v2Verdict("1", "approve", "")},
		"r2":     {v2Verdict("0", "approve", ""), v2Verdict("1", "approve", "")},
	}
	h := enginetest.New(t, openItemRoster("1"), scripts)
	wantEnd(t, h, submitExcusal(t, h), engine.StateApproved, "all_approved")
}

// A reviewer with a standing revision request that is suspended at round 1, or
// cooling past the deadline, is not excused.
func TestOpenItemRevisionRequestNotExcused(t *testing.T) {
	for _, how := range []string{"suspended", "cooling"} {
		var h *enginetest.Harness
		between := func() {
			if how == "suspended" {
				suspendRow(t, h, "local2", "llama3", "quota")
			} else {
				reviewerCooldown(t, h, h.Clock.Now().Add(24*time.Hour), true)
			}
		}
		scripts := map[string][]fake.Step{
			"author": {enginetest.Reply(authorText), authorThen(between)},
			"r1":     {v2Verdict("0", "approve-with-changes", "")},
			"r2":     {v2Verdict("0", "approve", ""), v2Verdict("1", "approve", "")},
		}
		h = enginetest.New(t, openItemRoster("1"), scripts)
		turn := submitExcusal(t, h)
		wantEnd(t, h, turn, engine.StateIncomplete, "revision_request:r1")
		if n := len(excusals(t, h, turn)); n != 0 {
			t.Fatalf("%s: %d excusals, want none", how, n)
		}
	}
}

// The item is read from the verdict rows: a malformed row neither begins nor
// ends it, and the read is the same on a fresh transaction.
func TestOpenItemReadFromVerdictRows(t *testing.T) {
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), enginetest.Reply(revisedText)},
		"r1":     {v2Verdict("0", "approve-with-changes", ""), v2Verdict("1", "approve", "")},
		"r2":     {v2Verdict("0", "approve", ""), v2Verdict("1", "approve", "")},
	}
	h := enginetest.New(t, openItemRoster("1"), scripts)
	turn := submitExcusal(t, h)
	waitEnded(t, h, turn)
	check := func(want string) {
		t.Helper()
		err := h.Store.Tx(func(tx *journal.Tx) error {
			got, ok, err := tx.LatestQualifyingVerdict(turn, "r1")
			if err != nil || !ok || got != want {
				t.Fatalf("latest qualifying verdict = %q %v %v, want %q", got, ok, err, want)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	check("valid")
	attempt := ""
	for _, a := range attemptsOf(h, turn, "r1") {
		attempt = a
	}
	err := h.Store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordVerdict(attempt, "h", "", "x", "malformed")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	check("valid")
}

// A reviewer excused in round 0 that recovers is dispatched in round 1 and
// reviews the current candidate; the author's revision request names it as not
// having reviewed round 0, and excused lists the round 0 excusal.
func TestOpenItemExcusedRecoversInNextRound(t *testing.T) {
	var h *enginetest.Harness
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), authorThen(func() { recoverRow(t, h, "local2", "llama3") })},
		"r1":     {v2Verdict("1", "approve", "")},
		"r2":     {v2Verdict("0", "approve-with-changes", ""), v2Verdict("1", "approve", "")},
	}
	h = enginetest.New(t, openItemRoster("1"), scripts)
	suspendRow(t, h, "local2", "llama3", "quota")
	turn := submitExcusal(t, h)
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	if n := len(h.Adapters["r1"].Calls()); n != 1 {
		t.Fatalf("r1 calls = %d, want 1 (round 1)", n)
	}
	var msgs string
	for _, m := range h.Adapters["author"].Calls()[1].Request.Messages {
		msgs += m.Content + "\n"
	}
	if !strings.Contains(msgs, "reviewer 1 did not review this candidate: suspended:quota") {
		t.Fatalf("revision request lacks the excusal line:\n%s", msgs)
	}
	xs := excusals(t, h, turn)
	if len(xs) != 1 || xs[0].Round != 0 || xs[0].Participant != "r1" {
		t.Fatalf("excusals = %+v", xs)
	}
}

// excused lists every round's excusals in round order; approved_reduced lists
// only the approving round's.
func TestOpenItemExcusedEveryRoundReducedApprovingRound(t *testing.T) {
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), enginetest.Reply(revisedText)},
		"r1":     {},
		"r2":     {v2Verdict("0", "approve-with-changes", ""), v2Verdict("1", "approve", "")},
	}
	h := enginetest.New(t, openItemRoster("1"), scripts)
	suspendRow(t, h, "local2", "llama3", "quota")
	turn := submitExcusal(t, h)
	wantEnd(t, h, turn, engine.StateApproved, "approved_reduced:r1")
	xs := excusals(t, h, turn)
	if len(xs) != 2 || xs[0].Round != 0 || xs[1].Round != 1 || xs[0].Participant != "r1" || xs[1].Participant != "r1" {
		t.Fatalf("excusals = %+v, want r1 in rounds 0 and 1", xs)
	}
	err := h.Store.Tx(func(tx *journal.Tx) error {
		wire, err := engine.ExcusalsWire(tx, turn)
		if err != nil || len(wire) != 2 || wire[0].Round != 0 || wire[1].Round != 1 {
			t.Fatalf("wire excusals = %+v, %v", wire, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
