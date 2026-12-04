package journal

import (
	"errors"
	"fmt"
)

// ErrScopeBroken reports that a nested scope could not be rolled back or
// released. The transaction is then in an unknown state and must fail.
var ErrScopeBroken = errors.New("journal: nested scope could not be undone")

// nestedScopeName names every savepoint Nested opens. SQLite resolves a repeated
// name to the most recent open savepoint, so scopes nest without distinct names.
const nestedScopeName = "journal_nested"

// nestedRollbackHook, when set by a test, replaces the rollback of a scope.
var nestedRollbackHook func() error

// Nested runs fn inside a nested scope of the transaction: a savepoint. When fn
// returns nil the scope is released and what fn wrote is part of the
// transaction like any other write. When fn returns an error, or panics, the
// scope is rolled back and released, so nothing fn wrote survives and the
// writes made before the scope are untouched; the error is returned unchanged
// and the panic is re-raised. Scopes may be nested; undoing an inner one leaves
// the outer one's earlier writes.
//
// What it contains: a statement refused by a CHECK, a trigger or a foreign key
// fails alone and leaves the transaction usable, so a scope can undo the rest
// of its writes and let the transaction go on.
//
// What it does not contain: a failure to roll back or release the scope, which
// returns an error satisfying errors.Is(err, ErrScopeBroken) (carrying fn's
// error too, where there was one) and which the caller must let fail the
// transaction; and any error that has already invalidated the transaction.
//
// Nested takes no lock and begins no transaction; it must be called from inside
// the function given to Store.Tx, on the *Tx that function received.
func (tx *Tx) Nested(fn func() error) (err error) {
	if _, serr := tx.tx.Exec("SAVEPOINT " + nestedScopeName); serr != nil {
		return fmt.Errorf("%w: open scope: %w", ErrScopeBroken, serr)
	}

	defer func() {
		r := recover()
		if r == nil {
			return
		}
		// Best effort: the panic goes on to Store.Tx, which rolls everything back.
		_ = tx.undoNested()
		panic(r)
	}()

	if fnErr := fn(); fnErr != nil {
		if uerr := tx.undoNested(); uerr != nil {
			return fmt.Errorf("%w: %w: %w", ErrScopeBroken, uerr, fnErr)
		}
		return fnErr
	}

	if _, rerr := tx.tx.Exec("RELEASE SAVEPOINT " + nestedScopeName); rerr != nil {
		return fmt.Errorf("%w: release scope: %w", ErrScopeBroken, rerr)
	}
	return nil
}

// undoNested rolls back to the innermost open scope and releases it.
func (tx *Tx) undoNested() error {
	if nestedRollbackHook != nil {
		if err := nestedRollbackHook(); err != nil {
			return fmt.Errorf("roll back scope: %w", err)
		}
	} else if _, err := tx.tx.Exec("ROLLBACK TO SAVEPOINT " + nestedScopeName); err != nil {
		return fmt.Errorf("roll back scope: %w", err)
	}
	if _, err := tx.tx.Exec("RELEASE SAVEPOINT " + nestedScopeName); err != nil {
		return fmt.Errorf("release scope: %w", err)
	}
	return nil
}
