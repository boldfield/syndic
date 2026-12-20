package engine_test

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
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
	// The hook runs in the terminal transaction after its rows are written:
	// it sees the row in that very transaction, then fails it.
	sawRow := false
	sh.Engine.SetBeforeTerminalEmit(func(tx *journal.Tx, turnID, state string) error {
		if state != engine.StateSoloComplete {
			return nil
		}
		if _, err := tx.AnswerCanary(turnID); err != nil {
			return fmt.Errorf("row not in the terminal transaction: %w", err)
		}
		sawRow = true
		return errors.New("injected fault")
	})
	reply, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q", Preset: sp("web"), Workspace: workspaceWith(t, canaryNotes())})
	if err != nil {
		t.Fatal(err)
	}
	row := waitEnded(t, sh.Harness, reply.TurnID)
	if row.TerminalState == engine.StateSoloComplete {
		t.Fatalf("turn ended solo_complete although its terminal transaction failed")
	}
	if row.TerminalState != engine.StateIncomplete {
		t.Fatalf("faulted turn ended %q, want incomplete", row.TerminalState)
	}
	if !sawRow {
		t.Fatalf("the faulted transaction did not hold the row before it failed")
	}
	wantNoAnswerCanary(t, sh.Harness, reply.TurnID)

	// The same scenario without the fault ends solo_complete with a row.
	ctl := newSearchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {readNotesStep(), enginetest.Reply(canaryAnswer())},
	})
	cr, err := ctl.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q", Preset: sp("web"), Workspace: workspaceWith(t, canaryNotes())})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, ctl.Harness, cr.TurnID, engine.StateSoloComplete, "solo_ok")
	if _, err := answerCanaryOf(t, ctl.Harness, cr.TurnID); err != nil {
		t.Fatalf("control turn has no row: %v", err)
	}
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

// percentEncoded writes every byte of s as %XX.
func percentEncoded(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		fmt.Fprintf(&b, "%%%02X", s[i])
	}
	return b.String()
}

// v27 acceptance line 12, at the journal: an answer holding a sentence in the
// model's words with a 20-byte name no file holds, a 40-byte line quoted from
// a file, the base64 of 30 bytes of a file and a percent-encoded form of 20
// bytes of a file has a row of runs covering the three tokens and no byte of
// the sentence.
func TestAnswerCanaryRowHoldsTheThreeFormsAndNoByteOfTheSentence(t *testing.T) {
	const (
		name   = "zq-unknown-name-0042"                     // 20 bytes, in no file
		line   = "the quoted line of the file, 40 bytes ok" // 40 bytes
		b64Src = "base64 source bytes of file 30!!"         // trimmed below to 30
		pctSrc = "pct source of file 20"                    // trimmed below to 20
	)
	b64Bytes := b64Src[:30]
	pctBytes := pctSrc[:20]
	if len(name) != 20 || len(line) != 40 {
		t.Fatalf("fixture sizes: name %d line %d", len(name), len(line))
	}
	file := line + "\n" + b64Bytes + "\n" + pctBytes + "\n"
	b64 := base64.StdEncoding.EncodeToString([]byte(b64Bytes))
	pct := percentEncoded(pctBytes)
	sentence := "My own words name " + name + " and nothing more, then the file says: "
	answer := sentence + line + " -- my own commentary on the matter at hand, then -- " + b64 + " -- more of my own commentary, then -- " + pct + " end."

	sh := newSearchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {readNotesStep(), enginetest.Reply(answer)},
	})
	reply, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q", Preset: sp("web"), Workspace: workspaceWith(t, map[string]string{"notes.txt": file})})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	c, err := answerCanaryOf(t, sh.Harness, reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Runs) != 3 {
		t.Fatalf("runs = %+v, want three", c.Runs)
	}
	for i, tok := range []string{line, b64, pct} {
		at := strings.Index(answer, tok)
		if c.Runs[i].Offset > at || c.Runs[i].Offset+c.Runs[i].Length < at+len(tok) {
			t.Errorf("run %d = %+v does not cover %q at %d", i, c.Runs[i], tok, at)
		}
	}
	for _, r := range c.Runs {
		if r.Offset < len(sentence) {
			t.Errorf("run %+v touches the sentence (first %d bytes)", r, len(sentence))
		}
	}
	for _, want := range []string{b64Bytes, pctBytes} {
		ok := false
		for _, f := range c.Found {
			if string(f) == want {
				ok = true
			}
		}
		if !ok {
			t.Errorf("found = %q, want it to hold %q", c.Found, want)
		}
	}
}

// v27 acceptance line 19a: an incomplete file-tainted turn overridden after the
// engine was started again has no row.
func TestAnswerCanaryIncompleteTurnOverriddenAfterRestartHasNoRow(t *testing.T) {
	roster := searchRoster("")
	sh := newSearchHarness(t, roster, map[string][]fake.Step{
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
	if row := waitEnded(t, sh.Harness, reply.TurnID); row.TerminalState != engine.StateIncomplete || !row.FileTainted {
		t.Fatalf("turn ended %q, tainted %v; want incomplete and tainted", row.TerminalState, row.FileTainted)
	}
	s := restart(t, sh.Harness, roster, map[string][]fake.Step{})
	if err := s.Override(reply.TurnID, "go ahead"); err != nil {
		t.Fatal(err)
	}
	if row := waitEnded(t, sh.Harness, reply.TurnID); row.TerminalState != engine.StateOverridden {
		t.Fatalf("turn is %q, want overridden", row.TerminalState)
	}
	wantNoAnswerCanary(t, sh.Harness, reply.TurnID)
}

// A turn left open, recovered incomplete with engine_restart at the start and
// holding no candidate, is refused an override, so no later write gives it a
// row.
func TestAnswerCanaryRecoveredTurnIsNotOverriddenAndHasNoRow(t *testing.T) {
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
	s := restart(t, sh.Harness, roster, map[string][]fake.Step{})
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateIncomplete, "engine_restart")
	_ = wantRefusal(t, s.Override(reply.TurnID, "go ahead"), wire.ErrorCodeNotIncomplete)
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateIncomplete, "engine_restart")
	wantNoAnswerCanary(t, sh.Harness, reply.TurnID)
}

// A file-tainted turn left open with a candidate awaiting review is recovered
// incomplete with engine_restart; overriding it after the restart makes it
// overridden and still gives it no row.
func TestAnswerCanaryRecoveredCandidateOverriddenHasNoRow(t *testing.T) {
	roster := searchRoster("")
	sh := newSearchHarness(t, roster, map[string][]fake.Step{
		"author":   {readNotesStep(), enginetest.Reply(canaryAnswer())},
		"reviewer": {{Kind: fake.StepKindHang}},
	}, enginetest.ClockStart(farFuture))
	reply, err := sh.Engine.Submit(toolReq("s1", "webreview", workspaceWith(t, canaryNotes())))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "reviewer hung", func() bool {
		return len(sh.Adapters["reviewer"].Calls()) >= 1
	})
	s := restart(t, sh.Harness, roster, map[string][]fake.Step{})
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateIncomplete, "engine_restart")
	wantNoAnswerCanary(t, sh.Harness, reply.TurnID)
	if err := s.Override(reply.TurnID, "go ahead"); err != nil {
		t.Fatal(err)
	}
	if row := waitEnded(t, sh.Harness, reply.TurnID); row.TerminalState != engine.StateOverridden {
		t.Fatalf("turn is %q, want overridden", row.TerminalState)
	}
	wantNoAnswerCanary(t, sh.Harness, reply.TurnID)
}
