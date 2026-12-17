package journal_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func recordMarks(t *testing.T, db *journal.DB, destination, server, directory string) {
	t.Helper()
	err := journal.NewStore(db).Tx(func(tx *journal.Tx) error {
		if err := tx.RecordMCPFileHolding(destination); err != nil {
			return err
		}
		return tx.RecordMCPStateFileHolding(server, directory)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func copyJournalFiles(t *testing.T, src, dst string, suffixes ...string) {
	t.Helper()
	for _, s := range suffixes {
		b, err := os.ReadFile(src + s)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst+s, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadMCPMarksReadOnlySeesMarksInTheWriteAheadLog(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "j.db")
	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	recordMarks(t, db, "https://a.example/mcp", "a", "a/p1/ws1")

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	walBefore, err := os.ReadFile(path + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	marks, err := journal.ReadMCPMarksReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(marks.Destinations) != 1 || marks.Destinations[0] != "https://a.example/mcp" ||
		len(marks.Directories) != 1 || marks.Directories[0].Server != "a" {
		t.Fatalf("marks = %+v", marks)
	}
	after, _ := os.ReadFile(path)
	walAfter, _ := os.ReadFile(path + "-wal")
	if !bytes.Equal(before, after) {
		t.Error("main file changed")
	}
	if !bytes.Equal(walBefore, walAfter) {
		t.Error("write-ahead log changed")
	}
}

func TestReadMCPMarksReadOnlyIsOneSnapshot(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "j.db")
	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	recordMarks(t, db, "https://a.example/mcp", "a", "a/p1/ws1")
	marks, err := journal.ReadMCPMarksReadOnlyBetween(path, func() {
		recordMarks(t, db, "https://b.example/mcp", "b", "b/p1/ws1")
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(marks.Destinations) != 1 || len(marks.Directories) != 1 {
		t.Fatalf("a commit between the queries was half seen: %+v", marks)
	}
	again, err := journal.ReadMCPMarksReadOnly(path)
	if err != nil || len(again.Destinations) != 2 || len(again.Directories) != 2 {
		t.Fatalf("later read = %+v, %v", again, err)
	}
}

func TestReadMCPMarksReadOnlyNoJournal(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "absent.db")
	if _, err := journal.ReadMCPMarksReadOnly(path); !errors.Is(err, journal.ErrNoJournal) {
		t.Fatalf("err = %v, want ErrNoJournal", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("the read created the journal")
	}
}

func TestReadMCPMarksReadOnlyUnreadableOrWrongSchemaIsAnError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	garbage := filepath.Join(dir, "garbage.db")
	if err := os.WriteFile(garbage, bytes.Repeat([]byte("not a database "), 200), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.db")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{garbage, empty, dir} {
		_, err := journal.ReadMCPMarksReadOnly(p)
		if err == nil || errors.Is(err, journal.ErrNoJournal) {
			t.Errorf("%s: err = %v, want a read error", p, err)
		}
	}
	if b, _ := os.ReadFile(empty); len(b) != 0 {
		t.Error("the empty file was written")
	}
}

func TestReadMCPMarksReadOnlyDoesNotMigrate(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	recordMarks(t, db, "https://a.example/mcp", "a", "a/p1/ws1")
	if _, err := db.Conn().Exec(`DELETE FROM schema_version WHERE version = (SELECT MAX(version) FROM schema_version)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	if _, err := journal.ReadMCPMarksReadOnly(path); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("a journal of an older schema changed")
	}
}

func TestReadMCPMarksReadOnlySidecars(t *testing.T) {
	t.Parallel()
	t.Run("closed cleanly with both sidecars absent", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "j.db")
		db, err := journal.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		recordMarks(t, db, "https://a.example/mcp", "a", "a/p1/ws1")
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(path + "-wal")
		_ = os.Remove(path + "-shm")
		before, _ := os.ReadFile(path)
		marks, err := journal.ReadMCPMarksReadOnly(path)
		if err != nil || len(marks.Destinations) != 1 || len(marks.Directories) != 1 {
			t.Fatalf("marks = %+v, %v", marks, err)
		}
		after, _ := os.ReadFile(path)
		if !bytes.Equal(before, after) {
			t.Error("main file changed")
		}
		entries, _ := os.ReadDir(filepath.Dir(path))
		for _, e := range entries {
			switch e.Name() {
			case "j.db", "j.db-wal", "j.db-shm":
			default:
				t.Errorf("unexpected file %s", e.Name())
			}
		}
		if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() != 0 {
			t.Errorf("write-ahead log holds %d bytes the read wrote", fi.Size())
		}
	})
	t.Run("marks in the log with the shared-memory file absent", func(t *testing.T) {
		t.Parallel()
		src := filepath.Join(t.TempDir(), "j.db")
		db, err := journal.Open(src)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		recordMarks(t, db, "https://a.example/mcp", "a", "a/p1/ws1")
		dst := filepath.Join(t.TempDir(), "copy.db")
		copyJournalFiles(t, src, dst, "", "-wal")
		walBefore, _ := os.ReadFile(dst + "-wal")
		mainBefore, _ := os.ReadFile(dst)
		marks, err := journal.ReadMCPMarksReadOnly(dst)
		if err != nil || len(marks.Destinations) != 1 || len(marks.Directories) != 1 {
			t.Fatalf("marks = %+v, %v", marks, err)
		}
		walAfter, _ := os.ReadFile(dst + "-wal")
		if !bytes.Equal(walBefore, walAfter) {
			t.Error("write-ahead log changed")
		}
		if mainAfter, _ := os.ReadFile(dst); !bytes.Equal(mainBefore, mainAfter) {
			t.Error("main file changed")
		}
		entries, _ := os.ReadDir(filepath.Dir(dst))
		for _, e := range entries {
			switch e.Name() {
			case "copy.db", "copy.db-wal", "copy.db-shm":
			default:
				t.Errorf("unexpected file %s", e.Name())
			}
		}
	})
	t.Run("sidecars can be neither opened nor created", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		path := filepath.Join(dir, "j.db")
		db, err := journal.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		recordMarks(t, db, "https://a.example/mcp", "a", "a/p1/ws1")
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(path + "-wal")
		_ = os.Remove(path + "-shm")
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(dir, 0o700) }()
		if f, err := os.Create(filepath.Join(dir, "probe")); err == nil {
			_ = f.Close()
			t.Skip("directory permissions are not enforced (running as root)")
		}
		mainBefore, _ := os.ReadFile(path)
		marks, err := journal.ReadMCPMarksReadOnly(path)
		if err == nil || errors.Is(err, journal.ErrNoJournal) {
			t.Fatalf("marks = %+v, err = %v; want a read error", marks, err)
		}
		if mainAfter, _ := os.ReadFile(path); !bytes.Equal(mainBefore, mainAfter) {
			t.Error("main file changed")
		}
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.Name() != "j.db" {
				t.Errorf("unexpected file %s", e.Name())
			}
		}
	})
}
