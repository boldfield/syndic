package engine_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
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

// A reviewer that blocked round 0 and is suspended at round 1 is not excused
// when the preset allows excusal; override still works. A preset without
// min_reviewers keeps v4: the suspended reviewer ends the turn.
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
		if min == "" {
			if row.TerminalState != engine.StateIncomplete || strings.HasPrefix(row.TerminalReason, "block:") || !strings.HasPrefix(row.TerminalReason, "reviewer_failed:") {
				t.Fatalf("min %q: turn ended %q %q, want v4 incomplete reviewer_failed", min, row.TerminalState, row.TerminalReason)
			}
			continue
		}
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

// A malformed row recorded after the revision request does not end the item,
// and the item is the same after a restart.
func TestOpenItemMalformedRowKeepsItemAcrossRestart(t *testing.T) {
	var h *enginetest.Harness
	var turn string
	between := func() {
		suspendRow(t, h, "local2", "llama3", "quota")
		attempts := attemptsOf(h, turn, "r1")
		err := h.Store.Tx(func(tx *journal.Tx) error {
			_, err := tx.RecordVerdict(attempts[len(attempts)-1], "h", "", "x", "malformed")
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), authorThen(between)},
		"r1":     {v2Verdict("0", "approve-with-changes", "")},
		"r2":     {v2Verdict("0", "approve", ""), v2Verdict("1", "approve", "")},
	}
	h = enginetest.New(t, openItemRoster("1"), scripts)
	turn = submitExcusal(t, h)
	wantEnd(t, h, turn, engine.StateIncomplete, "revision_request:r1")
	read := func() string {
		got := ""
		err := h.Store.Tx(func(tx *journal.Tx) error {
			st, ok, err := tx.LatestQualifyingVerdict(turn, "r1")
			if err != nil || !ok {
				t.Fatalf("latest qualifying verdict: %v %v", ok, err)
			}
			got = st
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := read()
	if before != "revision_request" {
		t.Fatalf("latest qualifying verdict = %q, want revision_request", before)
	}
	restart(t, h, openItemRoster("1"), nil)
	if after := read(); after != before {
		t.Fatalf("after restart latest qualifying verdict = %q, want %q", after, before)
	}
	row := waitEnded(t, h, turn)
	if row.TerminalReason != "revision_request:r1" {
		t.Fatalf("after restart turn reason = %q", row.TerminalReason)
	}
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
	wireOf := func() []wire.Excusal {
		var out []wire.Excusal
		err := h.Store.Tx(func(tx *journal.Tx) error {
			var err error
			out, err = engine.ExcusalsWire(tx, turn)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := wireOf()
	if len(before) != 2 || before[0].Round != 0 || before[1].Round != 1 {
		t.Fatalf("wire excusals = %+v", before)
	}
	restart(t, h, openItemRoster("1"), nil)
	if after := wireOf(); !reflect.DeepEqual(after, before) {
		t.Fatalf("after restart excusals = %+v, want %+v", after, before)
	}
}
