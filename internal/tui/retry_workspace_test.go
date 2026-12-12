package tui

import "testing"

// Case 16, first line: in a conversation that has no workspace, /retry sends the
// TUI's working directory as the workspace, so that adoption works as on any
// submit.
func TestRetryCommandInAConversationWithNoWorkspaceSendsTheWorkingDirectory(t *testing.T) {
	r := startConvRig(t, 2)
	id := submitElsewhere(t, r, "", "no workspace here")
	r.command("/switch "+id[:8], "switched to conversation "+id[:8])
	r.until("the opening's read", func(string) bool { _, ok := r.app.nameSeqs[id]; return ok })
	r.retryAnswered("/retry", 1, "not_retryable")
	got := retryRequests(r)[0]
	if got.Workspace != "/ws/here" {
		t.Fatalf("workspace %q, want the TUI's working directory %q", got.Workspace, "/ws/here")
	}
}
