package journal

import (
	"os"
	"path/filepath"
	"sync"
)

// MigratedTemplate builds, once per test binary, a fully migrated database
// file with no WAL state left behind, and returns its path. Tests that do not
// test Open or a migration copy it instead of applying every migration.
func MigratedTemplate() (string, error) {
	migratedTemplateOnce.Do(func() {
		dir, err := os.MkdirTemp("", "journal-template-")
		if err != nil {
			migratedTemplateErr = err
			return
		}
		path := filepath.Join(dir, "template.db")
		db, err := Open(path)
		if err != nil {
			migratedTemplateErr = err
			return
		}
		// Fold the WAL into the main file so the file alone is the database.
		if _, err := db.Conn().Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			_ = db.Close()
			migratedTemplateErr = err
			return
		}
		migratedTemplateErr = db.Close()
		migratedTemplatePath = path
	})
	return migratedTemplatePath, migratedTemplateErr
}

// CopyMigratedTemplate writes a private copy of the migrated template database
// to path.
func CopyMigratedTemplate(path string) error {
	template, err := MigratedTemplate()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(template)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// RemoveMigratedTemplate deletes the template database, if one was built.
func RemoveMigratedTemplate() {
	if migratedTemplatePath != "" {
		_ = os.RemoveAll(filepath.Dir(migratedTemplatePath))
	}
}

var (
	migratedTemplateOnce sync.Once
	migratedTemplatePath string
	migratedTemplateErr  error
)

// SetApplyHook installs a test hook on the apply stages and returns a restore
// function.
func SetApplyHook(h func(stage, path string) error) (restore func()) {
	prev := applyHook
	applyHook = h
	return func() { applyHook = prev }
}
