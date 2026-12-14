package journal

// SetApplyHook installs a test hook on the apply stages and returns a restore
// function.
func SetApplyHook(h func(stage, path string) error) (restore func()) {
	prev := applyHook
	applyHook = h
	return func() { applyHook = prev }
}

// OpenMigrated opens a private copy of the migrated template at path; see
// openMigrated.
var OpenMigrated = openMigrated

// CopyFixture copies a journal built once per test binary to dst; see
// copyFixture.
var CopyFixture = copyFixture
