package journal_test

import (
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/journal"
)

func TestHealthGenerationsNeverRepeatAcrossRestart(t *testing.T) {
	t.Parallel()
	s, p := cdStoreOpened(t)
	seen := map[int64]bool{}
	note := func(g int64) {
		t.Helper()
		if seen[g] {
			t.Fatalf("generation %d repeated", g)
		}
		seen[g] = true
	}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	cdTx(t, s, func(tx *journal.Tx) {
		r, err := tx.GetHealthRow("e", "m")
		if err != nil {
			t.Fatal(err)
		}
		note(r.Generation)
		for _, st := range []string{journal.HealthSuspended, journal.HealthTrial, journal.HealthHealthy, journal.HealthSuspended} {
			r, err = tx.SetHealthState("e", "m", st, "c", now, time.Second, now)
			if err != nil {
				t.Fatal(err)
			}
			note(r.Generation)
		}
		// Suspending again, same state, still takes a new one.
		r, _ = tx.SetHealthState("e", "m", journal.HealthSuspended, "operator", now, 0, time.Time{})
		note(r.Generation)
	})
	db2, err := journal.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db2.Close() }()
	s2 := journal.NewStore(db2)
	cdTx(t, s2, func(tx *journal.Tx) {
		r, _ := tx.GetHealthRow("e", "m")
		if r.State != journal.HealthSuspended || r.Cause != "operator" {
			t.Fatalf("row not restored: %+v", r)
		}
		r, _ = tx.SetHealthState("e", "m", journal.HealthTrial, "", now, 0, time.Time{})
		note(r.Generation)
		r, _ = tx.SetHealthState("e", "m", journal.HealthHealthy, "", now, 0, time.Time{})
		note(r.Generation)
		o, _ := tx.GetHealthRow("e", "")
		note(o.Generation)
		if o.Model != "*" {
			t.Fatalf("endpoint row model = %q", o.Model)
		}
	})
}

func TestHealthTrialOwnership(t *testing.T) {
	t.Parallel()
	s, _ := cdStore(t)
	now := time.Now()
	cdTx(t, s, func(tx *journal.Tx) {
		mk := func(e, m, st string) {
			if _, err := tx.SetHealthState(e, m, st, "", now, 0, time.Time{}); err != nil {
				t.Fatal(err)
			}
		}
		mk("e", "m", journal.HealthTrial)
		mk("e", "*", journal.HealthTrial)
		mk("f", "m", journal.HealthSuspended)
		if ok, _ := tx.TakeTrial("a1", journal.HealthKey{"f", "m"}); ok {
			t.Fatal("took a suspended row")
		}
		if ok, _ := tx.TakeTrial("a1", journal.HealthKey{"e", "m"}, journal.HealthKey{"f", "m"}); ok {
			t.Fatal("took one of two")
		}
		if ok, _ := tx.TakeTrial("a1", journal.HealthKey{"e", "m"}); !ok {
			t.Fatal("could not take free trial row")
		}
		if ok, _ := tx.TakeTrial("a2", journal.HealthKey{"e", "m"}, journal.HealthKey{"e", "*"}); ok {
			t.Fatal("took an owned row")
		}
		rows, _ := tx.ListHealthRows()
		for _, r := range rows {
			if r.Model == "*" && r.EndpointName == "e" && r.TrialOwner != "" {
				t.Fatal("partial take left an owner")
			}
		}
		if err := tx.SetHealthTrialOwner("e", "m", ""); err != nil {
			t.Fatal(err)
		}
		if ok, _ := tx.TakeTrial("a2", journal.HealthKey{"e", "m"}, journal.HealthKey{"e", "*"}); !ok {
			t.Fatal("could not take both")
		}
		// Leaving trial clears the owner.
		r, _ := tx.SetHealthState("e", "m", journal.HealthSuspended, "x", now, 0, time.Time{})
		if r.TrialOwner != "" {
			t.Fatal("owner kept after leaving trial")
		}
		if err := tx.ClearAllTrialOwners(); err != nil {
			t.Fatal(err)
		}
		rows, _ = tx.ListHealthRows()
		for _, r := range rows {
			if r.TrialOwner != "" {
				t.Fatalf("owner left: %+v", r)
			}
		}
		un, _ := tx.ListUnhealthyRows()
		if len(un) != 3 {
			t.Fatalf("unhealthy = %d, want 3", len(un))
		}
	})
}

func TestHealthStreakAndLastResult(t *testing.T) {
	t.Parallel()
	s, _ := cdStore(t)
	at := time.Date(2026, 12, 1, 1, 2, 3, 0, time.UTC)
	cdTx(t, s, func(tx *journal.Tx) {
		before, _ := tx.GetHealthRow("e", "m")
		_ = tx.SetHealthStreak("e", "m", 2)
		_ = tx.SetHealthLastResult("e", "m", journal.LastResult{Class: "server_fault", TransportStatus: "http_503", At: at})
		r, _ := tx.GetHealthRow("e", "m")
		if r.Streak != 2 || r.Generation != before.Generation {
			t.Fatalf("row = %+v", r)
		}
		if r.LastResult == nil || r.LastResult.Class != "server_fault" || r.LastResult.TransportStatus != "http_503" || !r.LastResult.At.Equal(at) {
			t.Fatalf("last_result = %+v", r.LastResult)
		}
	})
}
