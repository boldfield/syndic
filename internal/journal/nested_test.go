package journal

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

var errScopeTest = errors.New("scope test failure")

func nestedStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	if err := CopyMigratedTemplate(path); err != nil {
		t.Fatalf("copy migrated template: %v", err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewStore(db)
	runID, _, err := store.CreateRun(json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	var turnID string
	if err := store.Tx(func(tx *Tx) error {
		var err error
		turnID, err = nestedTurn(tx, runID)
		return err
	}); err != nil {
		t.Fatalf("create turn: %v", err)
	}
	return store, turnID
}

func nestedTurn(tx *Tx, runID string) (string, error) {
	if _, err := tx.tx.Exec(`INSERT INTO conversations (id) VALUES ('conv-nested')`); err != nil {
		return "", err
	}
	if _, err := tx.tx.Exec(`INSERT INTO turns (id, run_id, mode, conversation_id) VALUES ('turn-nested', ?, 'review', 'conv-nested')`, runID); err != nil {
		return "", err
	}
	return "turn-nested", nil
}

func nestedEvent(tx *Tx, kind string) error {
	_, err := tx.tx.Exec(`INSERT INTO events (event_type) VALUES (?)`, kind)
	return err
}

func nestedKinds(t *testing.T, store *Store) []string {
	t.Helper()
	var kinds []string
	err := store.Tx(func(tx *Tx) error {
		rows, err := tx.tx.Query(`SELECT event_type FROM events ORDER BY id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				return err
			}
			kinds = append(kinds, k)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	return kinds
}

func wantKinds(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

func TestNestedSuccessCommits(t *testing.T) {
	store, _ := nestedStore(t)
	err := store.Tx(func(tx *Tx) error {
		if err := nestedEvent(tx, "before"); err != nil {
			return err
		}
		if err := tx.Nested(func() error { return nestedEvent(tx, "inside") }); err != nil {
			return err
		}
		return nestedEvent(tx, "after")
	})
	if err != nil {
		t.Fatal(err)
	}
	wantKinds(t, nestedKinds(t, store), "before", "inside", "after")
}

func TestNestedErrorUndoesScopeOnly(t *testing.T) {
	store, _ := nestedStore(t)
	err := store.Tx(func(tx *Tx) error {
		if err := nestedEvent(tx, "before"); err != nil {
			return err
		}
		got := tx.Nested(func() error {
			if err := nestedEvent(tx, "inside"); err != nil {
				return err
			}
			return errScopeTest
		})
		if got != errScopeTest {
			t.Errorf("Nested returned %v, want fn's error unchanged", got)
		}
		return nestedEvent(tx, "after")
	})
	if err != nil {
		t.Fatal(err)
	}
	wantKinds(t, nestedKinds(t, store), "before", "after")
}

func TestNestedContainsRefusedStatements(t *testing.T) {
	t.Parallel()
	cases := map[string]func(tx *Tx, turnID string) error{
		"check": func(tx *Tx, turnID string) error {
			_, err := tx.tx.Exec(`INSERT INTO attempts (id, turn_id, participant, phase, epoch, dispatched_at, state) VALUES ('bad-a', ?, 'p', 'x', 0, 'now', 'bogus')`, turnID)
			return err
		},
		"trigger": func(tx *Tx, _ string) error {
			_, err := tx.tx.Exec(`UPDATE events SET event_type = 'changed'`)
			return err
		},
		"foreign key": func(tx *Tx, _ string) error {
			_, err := tx.tx.Exec(`INSERT INTO events (turn_id, event_type) VALUES ('no-such-turn', 'orphan')`)
			return err
		},
	}
	for name, refused := range cases {
		t.Run(name, func(t *testing.T) {
			store, turnID := nestedStore(t)
			err := store.Tx(func(tx *Tx) error {
				if err := nestedEvent(tx, "before"); err != nil {
					return err
				}
				var inner error
				got := tx.Nested(func() error {
					if err := nestedEvent(tx, "valid-inside"); err != nil {
						return err
					}
					inner = refused(tx, turnID)
					return inner
				})
				if inner == nil {
					t.Error("statement was not refused")
				}
				if got != inner {
					t.Errorf("Nested returned %v, want %v", got, inner)
				}
				return nestedEvent(tx, "after")
			})
			if err != nil {
				t.Fatal(err)
			}
			wantKinds(t, nestedKinds(t, store), "before", "after")
		})
	}
}

func TestNestedJournalSequenceNoGap(t *testing.T) {
	store, turnID := nestedStore(t)
	var failedSeq, laterSeq int64
	err := store.Tx(func(tx *Tx) error {
		_ = tx.Nested(func() error {
			if _, _, _, err := tx.AppendMessage(turnID, "p", "s", nil, []byte("a"), nil); err != nil {
				return err
			}
			failedSeq = tx.lastMessageSeq(t, turnID)
			return errScopeTest
		})
		if _, _, _, err := tx.AppendMessage(turnID, "p", "s", nil, []byte("b"), nil); err != nil {
			return err
		}
		laterSeq = tx.lastMessageSeq(t, turnID)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if failedSeq != laterSeq {
		t.Errorf("sequence after failed scope = %d, want the one it took, %d", laterSeq, failedSeq)
	}
	err = store.Tx(func(tx *Tx) error {
		var n, next int64
		if err := tx.tx.QueryRow(`SELECT COUNT(*) FROM messages`).Scan(&n); err != nil {
			return err
		}
		if err := tx.tx.QueryRow(`SELECT next FROM journal_counter WHERE id = 1`).Scan(&next); err != nil {
			return err
		}
		if n != 1 || next != laterSeq+1 {
			t.Errorf("messages=%d next=%d, want 1 and %d", n, next, laterSeq+1)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// lastMessageSeq reads the journal sequence the newest message of a turn took.
func (tx *Tx) lastMessageSeq(t *testing.T, turnID string) int64 {
	t.Helper()
	var seq int64
	if err := tx.tx.QueryRow(`SELECT sequence FROM messages WHERE turn_id = ? ORDER BY rowid DESC LIMIT 1`, turnID).Scan(&seq); err != nil {
		t.Fatalf("read sequence: %v", err)
	}
	return seq
}

func TestNestedInsideNested(t *testing.T) {
	t.Parallel()
	t.Run("inner fails, outer succeeds", func(t *testing.T) {
		store, _ := nestedStore(t)
		err := store.Tx(func(tx *Tx) error {
			return tx.Nested(func() error {
				if err := nestedEvent(tx, "outer-1"); err != nil {
					return err
				}
				if got := tx.Nested(func() error {
					if err := nestedEvent(tx, "inner"); err != nil {
						return err
					}
					return errScopeTest
				}); got != errScopeTest {
					t.Errorf("inner returned %v", got)
				}
				return nestedEvent(tx, "outer-2")
			})
		})
		if err != nil {
			t.Fatal(err)
		}
		wantKinds(t, nestedKinds(t, store), "outer-1", "outer-2")
	})
	t.Run("inner succeeds, outer fails", func(t *testing.T) {
		store, _ := nestedStore(t)
		err := store.Tx(func(tx *Tx) error {
			if err := nestedEvent(tx, "before"); err != nil {
				return err
			}
			got := tx.Nested(func() error {
				if err := nestedEvent(tx, "outer"); err != nil {
					return err
				}
				if err := tx.Nested(func() error { return nestedEvent(tx, "inner") }); err != nil {
					return err
				}
				return errScopeTest
			})
			if got != errScopeTest {
				t.Errorf("outer returned %v", got)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		wantKinds(t, nestedKinds(t, store), "before")
	})
}

func TestNestedPanicRollsBackTransaction(t *testing.T) {
	store, _ := nestedStore(t)
	func() {
		defer func() {
			if r := recover(); r != "boom" {
				t.Errorf("recovered %v, want the original panic", r)
			}
		}()
		_ = store.Tx(func(tx *Tx) error {
			if err := nestedEvent(tx, "before"); err != nil {
				return err
			}
			return tx.Nested(func() error {
				_ = nestedEvent(tx, "inside")
				panic("boom")
			})
		})
	}()
	wantKinds(t, nestedKinds(t, store))
}

func TestNestedRollbackFailureIsBroken(t *testing.T) {
	store, _ := nestedStore(t)
	nestedRollbackHook = func() error { return errors.New("injected rollback failure") }
	defer func() { nestedRollbackHook = nil }()

	var got error
	err := store.Tx(func(tx *Tx) error {
		if err := nestedEvent(tx, "before"); err != nil {
			return err
		}
		got = tx.Nested(func() error {
			if err := nestedEvent(tx, "inside"); err != nil {
				return err
			}
			return errScopeTest
		})
		return got
	})
	if !errors.Is(got, ErrScopeBroken) {
		t.Fatalf("error %v is not ErrScopeBroken", got)
	}
	if !errors.Is(got, errScopeTest) {
		t.Errorf("error %v does not carry fn's error", got)
	}
	if !errors.Is(err, ErrScopeBroken) {
		t.Errorf("Store.Tx returned %v", err)
	}
	wantKinds(t, nestedKinds(t, store))
}
