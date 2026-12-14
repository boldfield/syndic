package journal

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

// fixtureRoot holds the journals this test binary builds once and copies:
// the migrated template of openMigrated and the fixtures of copyFixture.
// Tests never open them: each gets its own copy.
var fixtureRoot string

func TestMain(m *testing.M) {
	var err error
	if fixtureRoot, err = os.MkdirTemp("", "journal-fixtures-"); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(fixtureRoot)
	os.Exit(code)
}

// openMigrated copies the migrated template, a journal created by Open with
// every migration applied, to path, which must not exist, and opens the copy
// with OpenUnsynced. The test has a private, fully migrated database without
// applying every migration again or waiting for the disk on each commit. It
// is for tests that do not exercise Open, a migration, a restart or
// durability: those open their journal with Open as before.
func openMigrated(t *testing.T, path string) *DB {
	t.Helper()
	copyFixture(t, "migrated template", path, func(t *testing.T, path string) string {
		db, err := Open(path)
		if err != nil {
			t.Fatalf("build migrated template: %v", err)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("close migrated template: %v", err)
		}
		return ""
	})
	db, err := OpenUnsynced(path)
	if err != nil {
		t.Fatalf("open migrated copy: %v", err)
	}
	return db
}

// fixture is one journal under fixtureRoot and what its build returned.
type fixture struct {
	mu    sync.Mutex
	path  string
	meta  string
	built bool
}

var fixtures struct {
	mu sync.Mutex
	m  map[string]*fixture
}

// copyFixture copies the journal that build makes at the path it is given to
// dst, which must not exist, and returns what build returned. build runs,
// with the calling test's t, the first time a test of this binary asks for
// key; later tests, and later runs of the same test under -count, copy what
// it left. build must close every connection it opens, so that the database
// file and any write-ahead log beside it are the whole journal.
func copyFixture(t *testing.T, key, dst string, build func(t *testing.T, path string) string) (meta string) {
	t.Helper()
	fixtures.mu.Lock()
	if fixtures.m == nil {
		fixtures.m = map[string]*fixture{}
	}
	f := fixtures.m[key]
	if f == nil {
		f = &fixture{path: filepath.Join(fixtureRoot, strconv.Itoa(len(fixtures.m)), "journal.db")}
		fixtures.m[key] = f
	}
	fixtures.mu.Unlock()

	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.built {
		// A build that failed in an earlier test may have left files behind.
		dir := filepath.Dir(f.path)
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f.meta = build(t, f.path)
		f.built = true
	}
	if err := copyNewFile(f.path, dst); err != nil {
		t.Fatalf("copy fixture %q: %v", key, err)
	}
	if _, err := os.Stat(f.path + "-wal"); err == nil {
		if err := copyNewFile(f.path+"-wal", dst+"-wal"); err != nil {
			t.Fatalf("copy fixture %q: %v", key, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("copy fixture %q: %v", key, err)
	}
	return f.meta
}

// copyNewFile copies src to dst, failing if dst already exists.
func copyNewFile(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	_, err = io.Copy(out, in)
	return err
}
