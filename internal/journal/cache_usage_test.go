package journal_test

import (
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func TestCacheFiguresOnePresentOneAbsentRoundTrip(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	_, turnID, err := createTestRunAndTurn(t, db, store)
	if err != nil {
		t.Fatal(err)
	}
	id := newDispatchAttempt(t, store, turnID)

	// Before any write, both tables hold null.
	row, err := store.GetAttempt(id)
	if err != nil || row.UsageCacheRead != nil || row.UsageCacheWrite != nil {
		t.Fatalf("fresh attempt = %+v, %v; want null cache figures", row, err)
	}

	err = store.Tx(func(tx *journal.Tx) error {
		if err := tx.SetAttemptUsageWithCache(id, 500, 300, i64(40), nil); err != nil {
			return err
		}
		if ch, err := tx.SettleDispatchWithCache(id, 0, 100, i64(500), i64(300), i64(40), nil); err != nil || !ch {
			t.Fatalf("settle = %v, %v", ch, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	check := func(read, write *int64, what string) {
		t.Helper()
		got := func(p *int64) any {
			if p == nil {
				return nil
			}
			return *p
		}
		want := func(p *int64) any { return got(p) }
		a, err := store.GetAttempt(id)
		if err != nil {
			t.Fatal(err)
		}
		if got(a.UsageCacheRead) != want(read) || got(a.UsageCacheWrite) != want(write) {
			t.Fatalf("%s: attempt cache = %v, %v; want %v, %v", what, got(a.UsageCacheRead), got(a.UsageCacheWrite), want(read), want(write))
		}
		var list []journal.AttemptRow
		if err := store.Tx(func(tx *journal.Tx) error {
			var err error
			list, err = tx.ListAttempts(turnID)
			return err
		}); err != nil || len(list) != 1 {
			t.Fatalf("list = %v, %v", list, err)
		}
		if got(list[0].UsageCacheRead) != want(read) || got(list[0].UsageCacheWrite) != want(write) {
			t.Fatalf("%s: listed attempt cache = %v, %v", what, got(list[0].UsageCacheRead), got(list[0].UsageCacheWrite))
		}
		var d journal.Dispatch
		if err := store.Tx(func(tx *journal.Tx) error {
			var ok bool
			var err error
			d, ok, err = tx.GetDispatch(id, 0)
			if err == nil && !ok {
				t.Fatal("no dispatch")
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if got(d.UsageCacheRead) != want(read) || got(d.UsageCacheWrite) != want(write) {
			t.Fatalf("%s: dispatch cache = %v, %v; want %v, %v", what, got(d.UsageCacheRead), got(d.UsageCacheWrite), want(read), want(write))
		}
	}
	check(i64(40), nil, "one present, one absent")

	// A later settle that raises the charge with no figures keeps the earlier ones.
	if err := store.Tx(func(tx *journal.Tx) error {
		_, err := tx.SettleDispatch(id, 0, 200, nil, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	check(i64(40), nil, "after a settle with no figures")

	// The plain SetAttemptUsage writes null for both.
	if err := store.SetAttemptUsage(id, 1, 2); err != nil {
		t.Fatal(err)
	}
	a, err := store.GetAttempt(id)
	if err != nil || a.UsageCacheRead != nil || a.UsageCacheWrite != nil {
		t.Fatalf("after plain usage write: %+v, %v", a, err)
	}
}
