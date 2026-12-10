package journal

import (
	"database/sql"
	"encoding/base64"
	"fmt"
	"strings"
	"time"
)

// WorkspaceRow is one entry of the list of workspaces: the conversations that
// have Workspace, or, when it is nil, those that have none.
type WorkspaceRow struct {
	Workspace     *string
	Conversations int
	// LastSubmittedAt is the latest instant, by time, at which any turn of any
	// of the conversations was submitted; nil when none has a turn.
	LastSubmittedAt *time.Time
	// LastSubmittedDigits is how many digits of a fraction of a second the
	// journal recorded for LastSubmittedAt.
	LastSubmittedDigits int
	// Running is whether one or more turns are open in any of them.
	Running bool
	// HiddenConversations is how many of the conversations are hidden; it is
	// set only by an inclusive listing, where the counts above are of all.
	HiddenConversations int
	// Cursor resumes the listing after this entry.
	Cursor string
}

// WorkspacePage is one page of ListWorkspacesPage. More reports that entries
// remain after the last row.
type WorkspacePage struct {
	Rows []WorkspaceRow
	More bool
}

// Workspace cursors stand for a position in the order and not for an entry:
// "n" is after the null entry, "w" and the unpadded URL-safe base64 of the
// text is after that workspace. A cursor of an inclusive listing has "h" before
// either form; one from before v22 is a default cursor.
const (
	workspaceCursorNull      = "n"
	workspaceCursorText      = "w"
	workspaceCursorInclusive = "h"
)

func workspaceCursor(workspace *string, includeHidden bool) string {
	cursor := workspaceCursorNull
	if workspace != nil {
		cursor = workspaceCursorText + base64.RawURLEncoding.EncodeToString([]byte(*workspace))
	}
	if includeHidden {
		return workspaceCursorInclusive + cursor
	}
	return cursor
}

// parseWorkspaceCursor returns the position a cursor stands for: afterNull is
// true for a position after the null entry, and otherwise after is the text
// the position follows. An empty cursor is the beginning.
// A cursor of the other kind than includeHidden is ErrMalformedCursor.
func parseWorkspaceCursor(cursor string, includeHidden bool) (start bool, after string, afterNull bool, err error) {
	inclusive := strings.HasPrefix(cursor, workspaceCursorInclusive)
	if inclusive {
		cursor = cursor[len(workspaceCursorInclusive):]
	}
	if cursor != "" && inclusive != includeHidden {
		return false, "", false, fmt.Errorf("workspace cursor of the other listing: %w", ErrMalformedCursor)
	}
	if inclusive && cursor == "" {
		return false, "", false, fmt.Errorf("invalid workspace cursor: %w", ErrMalformedCursor)
	}
	switch {
	case cursor == "":
		return true, "", false, nil
	case cursor == workspaceCursorNull:
		return false, "", true, nil
	case strings.HasPrefix(cursor, workspaceCursorText):
		enc := base64.RawURLEncoding.Strict()
		b, derr := enc.DecodeString(cursor[len(workspaceCursorText):])
		if derr != nil {
			return false, "", false, fmt.Errorf("invalid workspace cursor: %w", ErrMalformedCursor)
		}
		return false, string(b), false, nil
	}
	return false, "", false, fmt.Errorf("invalid workspace cursor: %w", ErrMalformedCursor)
}

// ListWorkspacesPage reads, from one committed state, up to limit workspaces
// in the order of their text as bytes, the null entry first, from the position
// cursor stands for. Two conversations are in one workspace when their
// recorded texts are equal byte for byte.
func (s *Store) ListWorkspacesPage(cursor string, limit int, includeHidden bool) (page WorkspacePage, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		page, txErr = tx.ListWorkspacesPage(cursor, limit, includeHidden)
		return txErr
	})
	return page, err
}

// ListWorkspacesPage implements Store.ListWorkspacesPage.
//
// A default listing (includeHidden false) counts only conversations that are
// not hidden and lists only workspaces that have one; an inclusive listing
// counts every conversation and says how many are hidden.
func (tx *Tx) ListWorkspacesPage(cursor string, limit int, includeHidden bool) (WorkspacePage, error) {
	limit = min(max(limit, 1), 200)
	start, after, afterNull, err := parseWorkspaceCursor(cursor, includeHidden)
	if err != nil {
		return WorkspacePage{}, err
	}

	const hiddenNow = `COALESCE((SELECT ch.hidden FROM conversation_hidden ch WHERE ch.conversation_id = c.id ORDER BY ch.seq DESC LIMIT 1), 0)`
	// The BINARY collation compares text as bytes, and NULL sorts first.
	where := "1=1"
	var args []any
	switch {
	case afterNull:
		where = "c.workspace IS NOT NULL"
	case !start:
		where = "c.workspace > CAST(? AS TEXT)"
		args = append(args, after)
	}
	if !includeHidden {
		where += " AND " + hiddenNow + " = 0"
	}
	args = append(args, limit+1) // one lookahead entry tells whether more remain
	rows, err := tx.tx.Query(`SELECT c.workspace, COUNT(*), SUM(`+hiddenNow+`) FROM conversations c WHERE `+where+
		` GROUP BY c.workspace ORDER BY c.workspace COLLATE BINARY LIMIT ?`, args...)
	if err != nil {
		return WorkspacePage{}, fmt.Errorf("query workspaces: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []WorkspaceRow
	for rows.Next() {
		var ws sql.NullString
		var row WorkspaceRow
		if err := rows.Scan(&ws, &row.Conversations, &row.HiddenConversations); err != nil {
			return WorkspacePage{}, fmt.Errorf("scan workspace: %w", err)
		}
		if ws.Valid {
			text := ws.String
			row.Workspace = &text
		}
		if !includeHidden {
			row.HiddenConversations = 0
		}
		row.Cursor = workspaceCursor(row.Workspace, includeHidden)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return WorkspacePage{}, fmt.Errorf("scan workspaces: %w", err)
	}
	_ = rows.Close()

	page := WorkspacePage{More: len(out) > limit}
	if page.More {
		out = out[:limit]
	}
	page.Rows = out
	if len(out) == 0 {
		return page, nil
	}

	// The turns of the listed workspaces, in the same snapshot. The latest
	// instant is found by parsing the stored text: compared as text, a time
	// with no fraction would rank after a later one in the same second.
	byText := make(map[string]*WorkspaceRow, len(out))
	var nullRow *WorkspaceRow
	for i := range out {
		if out[i].Workspace == nil {
			nullRow = &out[i]
		} else {
			byText[*out[i].Workspace] = &out[i]
		}
	}
	turnWhere := "1=1"
	var turnArgs []any
	switch {
	case afterNull:
		turnWhere = "c.workspace IS NOT NULL"
	case !start:
		turnWhere = "c.workspace > CAST(? AS TEXT)"
		turnArgs = append(turnArgs, after)
	}
	if last := out[len(out)-1].Workspace; last != nil {
		turnWhere += " AND (c.workspace IS NULL OR c.workspace <= CAST(? AS TEXT))"
		turnArgs = append(turnArgs, *last)
	} else {
		turnWhere += " AND c.workspace IS NULL"
	}
	if !includeHidden {
		turnWhere += " AND " + hiddenNow + " = 0"
	}
	trows, err := tx.tx.Query(`SELECT c.workspace, t.submitted_at, t.terminal_state IS NULL
		FROM turns t JOIN conversations c ON c.id = t.conversation_id WHERE `+turnWhere, turnArgs...)
	if err != nil {
		return WorkspacePage{}, fmt.Errorf("query workspace turns: %w", err)
	}
	defer func() { _ = trows.Close() }()
	for trows.Next() {
		var ws, submitted sql.NullString
		var open bool
		if err := trows.Scan(&ws, &submitted, &open); err != nil {
			return WorkspacePage{}, fmt.Errorf("scan workspace turn: %w", err)
		}
		row := nullRow
		if ws.Valid {
			row = byText[ws.String]
		}
		if row == nil {
			continue
		}
		row.Running = row.Running || open
		if !submitted.Valid {
			continue
		}
		at, err := parseTime(submitted.String)
		if err != nil {
			return WorkspacePage{}, fmt.Errorf("parse submitted_at: %w", err)
		}
		if row.LastSubmittedAt == nil || at.After(*row.LastSubmittedAt) {
			row.LastSubmittedAt = &at
			row.LastSubmittedDigits = recordedFractionDigits(submitted.String)
		}
	}
	if err := trows.Err(); err != nil {
		return WorkspacePage{}, fmt.Errorf("scan workspace turns: %w", err)
	}
	return page, nil
}

// recordedFractionDigits counts the digits of the fraction of a second in a
// recorded RFC 3339 time, zero when it has none.
func recordedFractionDigits(recorded string) int {
	dot := strings.IndexByte(recorded, '.')
	if dot < 0 {
		return 0
	}
	n := 0
	for _, c := range recorded[dot+1:] {
		if c < '0' || c > '9' {
			break
		}
		n++
	}
	return n
}
