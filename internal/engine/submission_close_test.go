package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

func wantCloseRefusal(t *testing.T, err error, code string) {
	t.Helper()
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != code {
		t.Fatalf("close = %v, want refusal %q", err, code)
	}
}

// A close that would write is refused while the engine is probing and while it
// is stopping, and writes nothing; admitted, and closed for an id already
// closed, are given in both states; the same close after a restart returns
// closed, and the refused one now writes (v24 delta, section 6, case 7).
func TestCloseSubmissionStatesAndRestart(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	closed := func() int { return env.count(`SELECT COUNT(*) FROM closed_submissions`) }

	// An id closed and an id admitted by an earlier run.
	closedAt := time.Date(2026, 12, 1, 8, 0, 0, 123, time.UTC)
	var turnID string
	if err := env.store.Tx(func(tx *journal.Tx) error {
		if _, err := tx.CloseSubmission("closed-early", closedAt); err != nil {
			return err
		}
		runID, _, err := tx.CreateRun(json.RawMessage(`{}`))
		if err != nil {
			return err
		}
		turnID, err = tx.CreateTurn(runID, "review", nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Conn().Exec(`UPDATE turns SET submission_id = ? WHERE id = ?`, "admitted-early", turnID); err != nil {
		t.Fatal(err)
	}
	var conversationID string
	if err := env.db.Conn().QueryRow(`SELECT conversation_id FROM turns WHERE id = ?`, turnID).Scan(&conversationID); err != nil {
		t.Fatal(err)
	}
	rows := closed()

	// Probing.
	first := env.newEngine(nil)
	var duringProbe struct {
		ran                        bool
		refused, already, admitted error
		alreadyRes, admittedRes    journal.CloseResult
		rows                       int
	}
	var once sync.Once
	env.spies["author"].onProbe = func(string) {
		once.Do(func() {
			duringProbe.ran = true
			_, duringProbe.refused = first.CloseSubmission("new-id")
			duringProbe.alreadyRes, duringProbe.already = first.CloseSubmission("closed-early")
			duringProbe.admittedRes, duringProbe.admitted = first.CloseSubmission("admitted-early")
			duringProbe.rows = closed()
		})
	}
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	if !duringProbe.ran {
		t.Fatal("the probe hook never ran")
	}
	wantCloseRefusal(t, duringProbe.refused, wire.ErrorCodeProbing)
	if duringProbe.already != nil || duringProbe.alreadyRes.Outcome != journal.CloseAlreadyClosed || !duringProbe.alreadyRes.ClosedAt.Equal(closedAt) {
		t.Fatalf("close of a closed id while probing = %+v, %v", duringProbe.alreadyRes, duringProbe.already)
	}
	if duringProbe.admitted != nil || duringProbe.admittedRes.Outcome != journal.CloseAdmitted ||
		duringProbe.admittedRes.TurnID != turnID || duringProbe.admittedRes.ConversationID != conversationID {
		t.Fatalf("close of an admitted id while probing = %+v, %v", duringProbe.admittedRes, duringProbe.admitted)
	}
	if duringProbe.rows != rows {
		t.Fatalf("closed_submissions rows during probing = %d, want %d", duringProbe.rows, rows)
	}

	// Running: a close writes, at the engine's clock.
	written, err := first.CloseSubmission("new-id")
	if err != nil || written.Outcome != journal.CloseClosedNow || !written.ClosedAt.Equal(env.clock.Now()) {
		t.Fatalf("close on a running engine = %+v, %v; want a row at the engine's clock %v", written, err, env.clock.Now())
	}
	if err := first.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Stopping.
	rows = closed()
	_, err = first.CloseSubmission("another-id")
	wantCloseRefusal(t, err, wire.ErrorCodeStopping)
	if closed() != rows {
		t.Fatal("a close refused as stopping wrote a row")
	}
	if res, err := first.CloseSubmission("closed-early"); err != nil || res.Outcome != journal.CloseAlreadyClosed || !res.ClosedAt.Equal(closedAt) {
		t.Fatalf("close of a closed id while stopping = %+v, %v", res, err)
	}
	if res, err := first.CloseSubmission("admitted-early"); err != nil || res.Outcome != journal.CloseAdmitted || res.TurnID != turnID {
		t.Fatalf("close of an admitted id while stopping = %+v, %v", res, err)
	}
	if closed() != rows {
		t.Fatal("a close that writes nothing wrote a row")
	}

	// After a restart the same closes: the written one is closed at its first
	// time, and the refused one writes.
	second := env.start(nil)
	if res, err := second.CloseSubmission("new-id"); err != nil || res.Outcome != journal.CloseAlreadyClosed || !res.ClosedAt.Equal(written.ClosedAt) {
		t.Fatalf("the same close after a restart = %+v, %v; want closed at the first time", res, err)
	}
	if res, err := second.CloseSubmission("another-id"); err != nil || res.Outcome != journal.CloseClosedNow {
		t.Fatalf("the refused close after a restart = %+v, %v", res, err)
	}
}
