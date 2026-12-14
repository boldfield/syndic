package journal_test

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func TestMigration038ExistingConversationsHaveNullCreationColumns(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	_, conv := seedTurn(t, store, nil)
	var n int
	if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM conversations WHERE id = ? AND fork_turn_id IS NULL AND creation_id IS NULL AND creation_hash IS NULL`, conv).Scan(&n); err != nil || n != 1 {
		t.Fatalf("submit-made conversation: n = %d, %v; want all three null", n, err)
	}
	var v int
	if err := db.Conn().QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&v); err != nil || v < 38 {
		t.Fatalf("version = %d, %v; want at least 38", v, err)
	}
}

// originalConversationRows dumps the columns conversations had before
// migration 038, so a test of an earlier migration can compare the table
// without the three columns that one adds.
func originalConversationRows(t *testing.T, conn *sql.DB) string {
	t.Helper()
	rows, err := conn.Query(`SELECT quote(id), quote(created_at), quote(workspace) FROM conversations ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var b strings.Builder
	for rows.Next() {
		var id, created, ws string
		if err := rows.Scan(&id, &created, &ws); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s,%s,%s\n", id, created, ws)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}
