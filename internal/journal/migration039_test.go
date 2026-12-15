package journal_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func TestMigration039ExistingAttemptAndDispatchRowsHaveNullCacheColumns(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	copyOldJournal(t, path, 38)
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'mh')`,
		`INSERT INTO conversations (id, workspace) VALUES ('c1', '/ws')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id) VALUES ('t1', 'r1', 'review', 'c1')`,
		`INSERT INTO attempts (id, turn_id, participant, phase, epoch, dispatched_at, state, usage_prompt, usage_completion) VALUES ('a1', 't1', 'p', 'proposal', 1, '2026-01-01T00:00:00Z', 'pending', 7, 3)`,
		`INSERT INTO attempt_dispatches (attempt_id, dispatch_index, dispatched_at, usage_prompt, usage_completion) VALUES ('a1', 0, '2026-01-01T00:00:00Z', 7, 3)`,
	} {
		if _, err := conn.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := journal.Open(path)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer func() { _ = db.Close() }()
	for _, q := range []string{
		`SELECT COUNT(*) FROM attempts WHERE id = 'a1' AND usage_prompt = 7 AND usage_completion = 3 AND usage_cache_read IS NULL AND usage_cache_write IS NULL`,
		`SELECT COUNT(*) FROM attempt_dispatches WHERE attempt_id = 'a1' AND usage_prompt = 7 AND usage_completion = 3 AND usage_cache_read IS NULL AND usage_cache_write IS NULL`,
	} {
		var n int
		if err := db.Conn().QueryRow(q).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%s: n = %d, %v; want 1", q, n, err)
		}
	}
	var v int
	if err := db.Conn().QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&v); err != nil || v < 39 {
		t.Fatalf("version = %d, %v; want at least 39", v, err)
	}
}

// tableWithoutCacheColumns renders every row of a table on all columns but the
// two cache columns migration 039 adds, so a test of an earlier migration can
// compare the table without them.
func tableWithoutCacheColumns(t *testing.T, conn *sql.DB, table string) string {
	t.Helper()
	var cols []string
	rows, err := conn.Query(`SELECT name FROM pragma_table_info('` + table + `') WHERE name NOT IN ('usage_cache_read', 'usage_cache_write') ORDER BY cid`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, `"`+c+`"`)
	}
	_ = rows.Close()
	data, err := conn.Query(`SELECT ` + strings.Join(cols, ", ") + ` FROM ` + table + ` ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = data.Close() }()
	var b strings.Builder
	b.WriteString(strings.Join(cols, ","))
	for data.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := data.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "\n%#v", vals)
	}
	if err := data.Err(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}
