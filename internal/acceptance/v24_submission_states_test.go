package acceptance

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// Case 7 of section 6 of docs/design/v24-delta-forks-and-submissions.md, the
// lookup clause: a lookup is answered while the engine is probing, by the real
// engine, over the control socket. While stopping, an open connection is sent
// the stopping notice and closed, so no lookup can be asked of it; that part
// of the clause is open in the ledger. The close clauses are the engine's
// (TestCloseSubmissionStatesAndRestart).
func TestV24SubmissionLookupWhileProbing(t *testing.T) {
	t.Parallel()
	l := newLifecycle(t, lifecycleRoster("flat"))
	closedAt := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var turnID string
	if err := l.Store.Tx(func(tx *journal.Tx) error {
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
	if _, err := l.DB.Conn().Exec(`UPDATE turns SET submission_id = ? WHERE id = ?`, "admitted-early", turnID); err != nil {
		t.Fatal(err)
	}

	finish := l.bootProbing(lifeCfg{}, "reviewer")
	p := l.rawPeer(t, true)
	check := func(state string) {
		t.Helper()
		if got := p.submission(state+"-a", `{"submission_id":"admitted-early"}`); got.Outcome != wire.SubmissionAdmitted || got.TurnID != turnID {
			t.Fatalf("lookup of an admitted id while %s = %+v", state, got)
		}
		if got := p.submission(state+"-c", `{"submission_id":"closed-early"}`); got.Outcome != wire.SubmissionClosed {
			t.Fatalf("lookup of a closed id while %s = %+v", state, got)
		}
		if got := p.submission(state+"-u", `{"submission_id":"never-seen"}`); got.Outcome != wire.SubmissionUnknown {
			t.Fatalf("lookup of an unknown id while %s = %+v", state, got)
		}
	}
	check("probing")
	finish()
}
