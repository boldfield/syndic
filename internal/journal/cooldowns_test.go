package journal_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/journal"
)

// cdStore opens a fresh journal, a copy of the migrated template.
func cdStore(t *testing.T) (*journal.Store, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cd.db")
	db := journal.OpenMigrated(t, p)
	t.Cleanup(func() { _ = db.Close() })
	return journal.NewStore(db), p
}

// cdStoreOpened is cdStore for a test that restarts the journal: it creates
// the journal through journal.Open, as a restart test always has.
func cdStoreOpened(t *testing.T) (*journal.Store, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cd.db")
	db, err := journal.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return journal.NewStore(db), p
}

func cdTx(t *testing.T, s *journal.Store, fn func(tx *journal.Tx)) {
	t.Helper()
	if err := s.Tx(func(tx *journal.Tx) error { fn(tx); return nil }); err != nil {
		t.Fatal(err)
	}
}

var cdNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func rec(t *testing.T, tx *journal.Tx, scope, id, model string, d time.Duration, unb bool, cause string) {
	t.Helper()
	if err := tx.RecordCooldown(journal.Cooldown{ScopeKey: scope, Identity: id, Model: model,
		NotBefore: cdNow.Add(d), Unbounded: unb, Cause: cause, ObservedAt: cdNow}); err != nil {
		t.Fatal(err)
	}
}

func TestCooldownLaterNotBeforeStandsEitherOrder(t *testing.T) {
	t.Parallel()
	for _, order := range [][2]time.Duration{{time.Hour, 2 * time.Hour}, {2 * time.Hour, time.Hour}} {
		s, _ := cdStore(t)
		cdTx(t, s, func(tx *journal.Tx) {
			rec(t, tx, "k", "i", "*", order[0], false, "a")
			rec(t, tx, "k", "i", "*", order[1], false, "b")
			rows, _ := tx.ListCooldowns(cdNow)
			if len(rows) != 1 || !rows[0].NotBefore.Equal(cdNow.Add(2*time.Hour)) {
				t.Fatalf("rows = %+v", rows)
			}
		})
	}
}

func TestCooldownUnboundedOutlastsBounded(t *testing.T) {
	t.Parallel()
	s, _ := cdStore(t)
	cdTx(t, s, func(tx *journal.Tx) {
		rec(t, tx, "k", "i", "*", 24*time.Hour, false, "b")
		rec(t, tx, "k", "i", "*", 0, true, "unrepresentable_wait")
		rec(t, tx, "k", "i", "*", 48*time.Hour, false, "b2")
		c, ok, err := tx.MatchCooldown("k", "i", "m", cdNow)
		if err != nil || !ok || !c.Unbounded || c.Cause != "unrepresentable_wait" {
			t.Fatalf("got %+v %v %v", c, ok, err)
		}
	})
}

func TestCooldownSharedScopeTwoIdentitiesSurviveRename(t *testing.T) {
	t.Parallel()
	for _, aFirst := range []bool{true, false} {
		s, _ := cdStore(t)
		cdTx(t, s, func(tx *journal.Tx) {
			a := func() { rec(t, tx, "name:X", "idA", "*", time.Hour, false, "a") }
			b := func() { rec(t, tx, "name:X", "idB", "*", 3*time.Hour, false, "b") }
			if aFirst {
				a()
				b()
			} else {
				b()
				a()
			}
			rows, _ := tx.ListCooldowns(cdNow)
			if len(rows) != 2 {
				t.Fatalf("rows = %+v", rows)
			}
			// X renamed: scope keys differ now, identities still match.
			ca, ok, _ := tx.MatchCooldown("name:Y", "idA", "m", cdNow)
			if !ok || !ca.NotBefore.Equal(cdNow.Add(time.Hour)) {
				t.Fatalf("A: %+v %v", ca, ok)
			}
			cb, ok, _ := tx.MatchCooldown("idB", "idB", "m", cdNow)
			if !ok || !cb.NotBefore.Equal(cdNow.Add(3*time.Hour)) {
				t.Fatalf("B: %+v %v", cb, ok)
			}
		})
	}
}

func TestCooldownMatchModelsAndMaximum(t *testing.T) {
	t.Parallel()
	s, _ := cdStore(t)
	cdTx(t, s, func(tx *journal.Tx) {
		rec(t, tx, "k", "i", "*", time.Hour, false, "scope")
		rec(t, tx, "k", "i", "m1", 2*time.Hour, false, "model")
		rec(t, tx, "k", "i", "m2", 5*time.Hour, false, "other")
		c, ok, _ := tx.MatchCooldown("k", "i", "m1", cdNow)
		if !ok || c.Cause != "model" {
			t.Fatalf("%+v", c)
		}
		c, ok, _ = tx.MatchCooldown("k", "i", "m3", cdNow)
		if !ok || c.Cause != "scope" {
			t.Fatalf("%+v", c)
		}
		if _, ok, _ = tx.MatchCooldown("z", "z", "m1", cdNow); ok {
			t.Fatal("unrelated matched")
		}
	})
}

func TestCooldownExpiredDeletedOnRead(t *testing.T) {
	t.Parallel()
	s, _ := cdStore(t)
	cdTx(t, s, func(tx *journal.Tx) {
		rec(t, tx, "k", "i", "*", time.Hour, false, "x")
		if _, ok, _ := tx.MatchCooldown("k", "i", "m", cdNow.Add(2*time.Hour)); ok {
			t.Fatal("expired matched")
		}
		rows, _ := tx.ListCooldowns(cdNow)
		if len(rows) != 0 {
			t.Fatalf("expired row kept: %+v", rows)
		}
	})
}

func TestCooldownClearAndRestart(t *testing.T) {
	t.Parallel()
	s, p := cdStoreOpened(t)
	cdTx(t, s, func(tx *journal.Tx) {
		rec(t, tx, "name:X", "idA", "*", time.Hour, false, "a")
		rec(t, tx, "name:X", "idB", "m", 0, true, "b")
		rec(t, tx, "other", "idC", "*", time.Hour, false, "c")
	})
	db2, err := journal.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db2.Close() }()
	s2 := journal.NewStore(db2)
	cdTx(t, s2, func(tx *journal.Tx) {
		got, err := tx.ClearCooldownsFor("name:X", "idA", "m", cdNow)
		if err != nil || len(got) != 2 {
			t.Fatalf("clear for: %+v %v", got, err)
		}
		got, err = tx.ClearCooldownsByScope("name:X")
		if err != nil || len(got) != 0 {
			t.Fatalf("by scope: %+v %v", got, err)
		}
		got, _ = tx.ClearCooldownsByScope("other")
		if len(got) != 1 {
			t.Fatalf("by scope other: %+v", got)
		}
	})
}
