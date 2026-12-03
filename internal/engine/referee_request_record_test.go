package engine_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// reopenedStore stops the engine, checkpoints and closes the harness's journal, then opens its
// file again, as a restart does, so what is read back was written to disk and
// not read through the original connection.
func reopenedStore(t *testing.T, h *enginetest.Harness) *journal.Store {
	t.Helper()
	h.Crash()
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	var path string
	var seq int
	var name string
	if err := h.DB.Conn().QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &path); err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	if path == "" {
		t.Fatal("journal has no file")
	}
	if _, err := h.DB.Conn().Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	if err := h.DB.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := journal.Open(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return journal.NewStore(db)
}

// wantStoredRequests asserts that, after a reopen, the record of every referee
// attempt of the turn rebuilds the messages and tool definitions the fake
// adapter received for it, field for field. It returns the count compared.
func wantStoredRequests(t *testing.T, h *enginetest.Harness, turn string) int {
	t.Helper()
	sent := map[string]transport.CompleteRequest{}
	for _, r := range requestsOf(h, "author") {
		sent[r.Envelope.AttemptID] = r
	}
	attempts := refereeAttempts(t, h, turn)
	store := reopenedStore(t, h)
	for _, a := range attempts {
		req, ok := sent[a.ID]
		if !ok {
			t.Fatalf("adapter received no request for attempt %s", a.ID)
		}
		var msgs []transport.Message
		var defs []transport.Tool
		var found bool
		err := store.Tx(func(tx *journal.Tx) (err error) {
			msgs, defs, found, err = tx.RefereeRequest(a.ID)
			return err
		})
		if err != nil || !found {
			t.Fatalf("record of attempt %s: found %v, err %v", a.ID, found, err)
		}
		if !reflect.DeepEqual(msgs, req.Messages) {
			t.Errorf("attempt %s messages\n%+v\nwant\n%+v", a.ID, msgs, req.Messages)
		}
		// A nil and an empty tool list are the same request: only the
		// definitions, not the slice's nilness, are compared.
		if len(defs) != len(req.Tools) || (len(defs) > 0 && !reflect.DeepEqual(defs, req.Tools)) {
			t.Errorf("attempt %s tools\n%+v\nwant\n%+v", a.ID, defs, req.Tools)
		}
	}
	return len(attempts)
}

func TestWebRefereeRequestIsStoredAndRebuilds(t *testing.T) {
	run := runReferee(t, refereeRoster(""), refereeOpts(), []fake.Step{allowReply()},
		[]webCall{{tools.NameWebSearch, "go testing"}}, []webCall{{tools.NameWebFetch, "https://example.com/b"}})
	wantEnd(t, run.h, run.turn, engine.StateSoloComplete, "solo_ok")
	if n := wantStoredRequests(t, run.h, run.turn); n != 1 {
		t.Fatalf("%d referee attempts compared, want 1", n)
	}
}

func TestMCPRefereeRequestIsStoredAndRebuilds(t *testing.T) {
	h, _, turn, _ := mcpSolo(t, mcpCallHarness{}, `mcp_0_alpha|{"q":"first"}`, `mcp_0_alpha|{"q":"second"}`)
	if n := wantStoredRequests(t, h, turn); n != 2 {
		t.Fatalf("%d referee attempts compared, want 2", n)
	}
}

// A command decision's later request, whose assistant message has empty
// content and several read calls, is stored whole: call ids, argument strings
// and order, and each tool message's call id and fenced result.
func TestCommandRefereeRequestsAreStoredAndRebuild(t *testing.T) {
	step := readStep(
		call("r1", tools.NameReadFile, `{"path":"a.txt"}`),
		call("r2", tools.NameListDir, `{ "path" : "." }`),
		call("r3", tools.NameReadFile, `{"path":"missing.txt"}`),
	)
	step.Text = ""
	run := runCommand(t, refereeRoster(""), refereeOpts(), []fake.Step{step, enginetest.Reply(commandAllow)}, []string{"echo one"}, "cat a.txt")
	wantEnd(t, run.h, run.turn, engine.StateSoloComplete, "solo_ok")
	reqs := requestsOf(run.h, "author")
	if len(reqs) != 4 {
		t.Fatalf("%d requests, want 4", len(reqs))
	}
	later := reqs[2].Messages
	if m := later[2]; m.Role != "assistant" || m.Content != "" || len(m.ToolCalls) != 3 {
		t.Fatalf("assistant message %+v", m)
	}
	if n := wantStoredRequests(t, run.h, run.turn); n != 2 {
		t.Fatalf("%d referee attempts compared, want 2", n)
	}
}

// A request refused at reservation leaves no record.
func TestRefereeRequestRefusedAtReservationLeavesNoRecord(t *testing.T) {
	step := readStep(call("r1", tools.NameReadFile, `{"path":"a.txt"}`))
	probe := runCommand(t, withBudgets(refereeRoster(""), "turn_max_estimated_tokens = 1000000"), refereeOpts(), []fake.Step{step, enginetest.Reply(commandAllow)}, nil, "ls")
	wantEnd(t, probe.h, probe.turn, engine.StateSoloComplete, "solo_ok")
	limit := budgetOf(t, probe.h, probe.turn).Projected
	first := refereeAttempts(t, probe.h, probe.turn)[0]
	room := limit + *first.EstimatedPromptTokens + *first.MaxOutputTokens

	// Room for the first request only: the second is refused.
	run := runCommand(t, withBudgets(refereeRoster(""), "turn_max_estimated_tokens = "+strconv.Itoa(room)), refereeOpts(), []fake.Step{step, enginetest.Reply(commandAllow)}, nil, "ls")
	wantEnd(t, run.h, run.turn, engine.StateIncomplete, "budget:turn")
	waitFor(t, "the outcome", func() bool { return run.done(1) })
	attempts := refereeAttempts(t, run.h, run.turn)
	if len(attempts) != 1 {
		t.Fatalf("%d referee attempts, want the first only", len(attempts))
	}
	var rows int
	if err := run.h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM referee_requests`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("%d records, want the begun attempt's alone", rows)
	}
	err := run.h.Store.Tx(func(tx *journal.Tx) error {
		_, _, ok, err := tx.RefereeRequest(attempts[0].ID)
		if err == nil && !ok {
			t.Error("begun attempt has no record")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
