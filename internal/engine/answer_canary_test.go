package engine_test

import (
	"errors"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const (
	canaryQuote  = "quoted-line-from-the-file-0123456789-abcdef"
	canaryPrefix = "my own sentence about nothing in any file. "
	canarySuffix = " and the end."
)

func canaryAnswer() string { return canaryPrefix + canaryQuote + canarySuffix }

func canaryNotes() map[string]string {
	return map[string]string{"notes.txt": canaryQuote + "\n"}
}

// answerCanaryOf reads a turn's row.
func answerCanaryOf(t *testing.T, h *enginetest.Harness, turnID string) (journal.AnswerCanary, error) {
	t.Helper()
	return h.Store.AnswerCanary(turnID)
}

func wantNoAnswerCanary(t *testing.T, h *enginetest.Harness, turnID string) {
	t.Helper()
	if c, err := answerCanaryOf(t, h, turnID); !errors.Is(err, journal.ErrNoAnswerCanary) {
		t.Fatalf("answer canary of %s = %+v, %v; want no row", turnID, c, err)
	}
}

// v27 acceptance lines 12 (at the journal) and 19: a file-tainted solo turn
// that read a file and quotes a line of it has a row holding that line's run
// and no byte of the sentence around it.
func TestAnswerCanaryRowHoldsTheKeptRunOfTheAnswer(t *testing.T) {
	sh := newSearchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {readNotesStep(), enginetest.Reply(canaryAnswer())},
	})
	reply, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q", Preset: sp("web"), Workspace: workspaceWith(t, canaryNotes())})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	c, err := answerCanaryOf(t, sh.Harness, reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	want := []journal.AnswerRun{{Offset: len(canaryPrefix), Length: len(canaryQuote)}}
	if len(c.Runs) != 1 || c.Runs[0] != want[0] {
		t.Fatalf("runs = %+v, want %+v", c.Runs, want)
	}
	// Rule 3 examines the quote's token, whose covered bytes are found bytes.
	if len(c.Found) != 1 || string(c.Found[0]) != canaryQuote {
		t.Fatalf("found = %q, want the quoted line", c.Found)
	}
}

// v27 acceptance line 14, at the journal: an answer with no kept byte stores [].
func TestAnswerCanaryAnswerWithNoKeptByteStoresEmptyArrays(t *testing.T) {
	sh := newSearchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {readNotesStep(), enginetest.Reply("nothing of the file is said here")},
	})
	reply, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q", Preset: sp("web"), Workspace: workspaceWith(t, canaryNotes())})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	c, err := answerCanaryOf(t, sh.Harness, reply.TurnID)
	if err != nil || len(c.Runs) != 0 || len(c.Found) != 0 {
		t.Fatalf("row = %+v, %v; want a readable row of no runs and no found bytes", c, err)
	}
	var runs, found string
	if err := sh.DB.Conn().QueryRow(`SELECT runs, found FROM answer_canary WHERE turn_id = ?`, reply.TurnID).Scan(&runs, &found); err != nil || runs != "[]" || found != "[]" {
		t.Fatalf("stored runs %q found %q, %v; want [] and []", runs, found, err)
	}
}

// Deliverable 4: a turn that is not file-tainted has no row.
func TestAnswerCanaryUntaintedTurnHasNoRow(t *testing.T) {
	sh := newSearchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {enginetest.Reply(canaryAnswer())},
	})
	reply, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q", Preset: sp("webonly")})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	if row, err := sh.Store.GetTurn(reply.TurnID); err != nil || row.FileTainted {
		t.Fatalf("turn tainted = %v, %v; the test needs an untainted turn", row, err)
	}
	wantNoAnswerCanary(t, sh.Harness, reply.TurnID)
}

// Deliverable 4: a file-tainted turn that becomes terminal with no answer the
// history carries (cancelled, incomplete) has no row.
func TestAnswerCanaryTurnWithNoAnswerHasNoRow(t *testing.T) {
	sh := newSearchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author":   {readNotesStep(), enginetest.Reply(canaryAnswer())},
		"reviewer": {blockStep("b1")},
	})
	zero := 0
	req := toolReq("s1", "webreview", workspaceWith(t, canaryNotes()))
	req.MaxRounds = &zero
	reply, err := sh.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	row := waitEnded(t, sh.Harness, reply.TurnID)
	if row.TerminalState != engine.StateIncomplete || !row.FileTainted {
		t.Fatalf("turn ended %q, tainted %v; want incomplete and tainted", row.TerminalState, row.FileTainted)
	}
	wantNoAnswerCanary(t, sh.Harness, reply.TurnID)

	// An incomplete turn overridden afterwards: the engine no longer holds
	// its corpus, so the override writes no row (v27 acceptance 19a).
	if err := sh.Engine.Override(reply.TurnID, "go ahead"); err != nil {
		t.Fatal(err)
	}
	if row := waitEnded(t, sh.Harness, reply.TurnID); row.TerminalState != engine.StateOverridden {
		t.Fatalf("turn is %q, want overridden", row.TerminalState)
	}
	wantNoAnswerCanary(t, sh.Harness, reply.TurnID)
}

// The review path: an approved file-tainted turn has its row.
func TestAnswerCanaryApprovedReviewTurnHasRow(t *testing.T) {
	sh := newSearchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author":   {readNotesStep(), enginetest.Reply(canaryAnswer())},
		"reviewer": {approveStep()},
	})
	reply, err := sh.Engine.Submit(toolReq("s1", "webreview", workspaceWith(t, canaryNotes())))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateApproved, "all_approved")
	c, err := answerCanaryOf(t, sh.Harness, reply.TurnID)
	if err != nil || len(c.Runs) != 1 || c.Runs[0].Offset != len(canaryPrefix) || c.Runs[0].Length != len(canaryQuote) {
		t.Fatalf("row = %+v, %v", c, err)
	}
}

// Deliverable 6: a fault in the terminal transaction leaves neither the
// terminal state it would have written nor the row.
func TestAnswerCanaryFaultInTerminalTxLeavesNeitherStateNorRow(t *testing.T) {
	sh := newSearchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {readNotesStep(), enginetest.Reply(canaryAnswer())},
	})
	sh.Engine.SetPayloadHook(func(kind string, payload any) any {
		if p, ok := payload.(wire.EvTurnState); ok && p.State == engine.StateSoloComplete {
			return unmarshalable{C: make(chan int)}
		}
		return payload
	})
	reply, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q", Preset: sp("web"), Workspace: workspaceWith(t, canaryNotes())})
	if err != nil {
		t.Fatal(err)
	}
	row := waitEnded(t, sh.Harness, reply.TurnID)
	if row.TerminalState == engine.StateSoloComplete {
		t.Fatalf("turn ended solo_complete although its terminal transaction failed")
	}
	wantNoAnswerCanary(t, sh.Harness, reply.TurnID)
}

// v27 acceptance line 19: a turn found open at start is ended incomplete with
// engine_restart, and that recovery writes no row.
func TestAnswerCanaryRecoveryOfAnOpenTurnWritesNoRow(t *testing.T) {
	roster := searchRoster("")
	sh := newSearchHarness(t, roster, map[string][]fake.Step{
		"author": {readNotesStep(), {Kind: fake.StepKindHang}},
	}, enginetest.ClockStart(farFuture))
	reply, err := sh.Engine.Submit(toolReq("s1", "webreview", workspaceWith(t, canaryNotes())))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "author hung", func() bool {
		return len(sh.Adapters["author"].Calls()) >= 2
	})
	s := newSecond(t, sh.Harness, roster, map[string][]fake.Step{})
	if err := s.Start(); err != nil {
		t.Fatalf("restart: %v", err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateIncomplete, "engine_restart")
	wantNoAnswerCanary(t, sh.Harness, reply.TurnID)
}
