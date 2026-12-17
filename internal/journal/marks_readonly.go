package journal

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
)

// ErrNoJournal is returned by ReadMCPMarksReadOnly when there is no journal
// file at the path: there are then no marks. It is not an unreadable journal.
var ErrNoJournal = errors.New("no journal file")

// ReadMCPMarksReadOnly reads the marks in force from the journal at path as
// one committed snapshot, for a caller that must change nothing (the check
// of a reload). It is a path of its own: it runs no migration, sets no pragma
// and opens the database read-only, so it writes no transaction to the
// write-ahead log, runs no checkpoint and changes no content of the main
// file. SQLite may create the -wal and -shm files beside the journal and
// coordinate readers in them; where that cannot be had the read fails.
//
// The outcomes are: the marks and a nil error; ErrNoJournal when no file is
// at path; any other error when the journal is present but cannot be read,
// its schema does not hold the marks, or reader coordination cannot be had.
// An error is never to be taken as no marks.
func ReadMCPMarksReadOnly(path string) (MCPMarks, error) {
	return readMCPMarksReadOnly(path, nil)
}

// beforeSecondQuery wraps a querier so that between runs once, just before
// the second query, which lets a test commit between the two marks queries.
type beforeSecondQuery struct {
	marksQuerier
	between func()
	n       int
}

func (q *beforeSecondQuery) Query(query string, args ...any) (*sql.Rows, error) {
	q.n++
	if q.n == 2 && q.between != nil {
		q.between()
	}
	return q.marksQuerier.Query(query, args...)
}

func readMCPMarksReadOnly(path string, between func()) (MCPMarks, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return MCPMarks{}, ErrNoJournal
		}
		return MCPMarks{}, fmt.Errorf("stat journal: %w", err)
	}
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() + "?mode=ro"
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return MCPMarks{}, fmt.Errorf("open journal read-only: %w", err)
	}
	defer func() { _ = conn.Close() }()
	conn.SetMaxOpenConns(1)
	tx, err := conn.Begin()
	if err != nil {
		return MCPMarks{}, fmt.Errorf("begin read transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	marks, err := mcpMarksInForce(&beforeSecondQuery{marksQuerier: tx, between: between})
	if err != nil {
		return MCPMarks{}, fmt.Errorf("read marks: %w", err)
	}
	return marks, nil
}
