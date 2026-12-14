package journal_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

// copyOldJournal copies to path, which must not exist, a journal at schema
// version n: migrations 1 to n applied by hand, each recorded in
// schema_version, with no rows. It is built once per test binary for each n
// and fails the test unless a migration after n exists to upgrade it with.
func copyOldJournal(t *testing.T, path string, n int) {
	t.Helper()
	journal.CopyFixture(t, fmt.Sprintf("migrations 1-%d by hand", n), path, func(t *testing.T, path string) string {
		// Building the old journal is setup: it does not wait for the disk.
		conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=synchronous(OFF)")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(`CREATE TABLE schema_version (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
			t.Fatal(err)
		}
		files, err := filepath.Glob("migrations/0*.sql")
		if err != nil || len(files) < n+1 {
			t.Fatalf("migration files = %v, %v", files, err)
		}
		sort.Strings(files)
		for i, f := range files[:n] {
			content, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Exec(string(content)); err != nil {
				t.Fatalf("apply %s: %v", f, err)
			}
			if _, err := conn.Exec(`INSERT INTO schema_version (version) VALUES (?)`, i+1); err != nil {
				t.Fatal(err)
			}
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		return ""
	})
}
