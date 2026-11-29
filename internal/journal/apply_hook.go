package journal

// SetApplyHook installs a test hook on the apply stages and returns a restore
// function. This is a test seam that allows precise injection of crashes and edits
// at specific phases during apply operations.
func SetApplyHook(h func(stage, path string) error) (restore func()) {
	prev := applyHook
	applyHook = h
	return func() { applyHook = prev }
}
