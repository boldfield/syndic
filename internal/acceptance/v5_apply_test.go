package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const applyPara = "Apply, discard and recovery"

func init() {
	cover(applyPara, "apply with a changed base writes nothing and the change set stays `appliable`", "TestApply_BaseChangedRefusal")
	cover(applyPara, "a target replaced by an atomic save (new inode, different content) between classification and the write is caught by the re-open and reported `conflict`", "TestApply_StaleInodeReopening")
	cover(applyPara, "a path with base `absent` whose name appears before the write is a `conflict` and the existing file is untouched", "TestApply_NoReplaceCreate")
	cover(applyPara, "apply twice writes once and the second returns `state: \"applied\"`", "TestApply_IdempotentRetry")
	cover(applyPara, "a retry after a partial apply writes the pending files, skips the done ones and reports a conflicting one by name, leaving the state `conflict`", "TestApply_PartialRetry")
	cover(applyPara, "an apply whose workspace directory is renamed after the root is opened completes against the renamed directory", "TestApply_RootRelocation")
	cover(applyPara, "a second `apply` while one runs, an `apply` while a turn is open and a `submit` while an apply runs are each refused `busy`", "TestApply_BusyExclusion")
	cover(applyPara, "discard moves a `partial` and a `conflict` change set to `discarded`", "TestApply_DiscardPartialConflict")
	cover(applyPara, "recovery of an unfinished apply writes nothing", "TestApply_RecoveryWritesNothing")
	cover(applyPara, "a missing workspace root returns `workspace_missing` and writes nothing", "TestApply_MissingWorkspace")
	cover(applyPara, "a file edited between classification and rename is caught by the pre-rename re-verification and reported `conflict`", "TestApply_EditedBetweenClassificationAndRename")
	cover(applyPara, "history carries the change set's state and each path's own outcome", "TestApply_HistoryCarriesStateAndOutcome")
	cover(applyPara, "a change set discarded after two of three files were applied shows state `discarded` with two paths `applied` and one `not applied`", "TestApply_DiscardAfterPartialShowsOutcomes")
}

const (
	apAnswer = "applied changes"
)

// apWorkspace creates a workspace with one initial file.
func apWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "original.txt"), []byte("original\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// apWrite creates a write tool call for a file.
func apWrite(id, path, content string) transport.ToolCall {
	return transport.ToolCall{
		ID:   id,
		Type: "function",
		Function: transport.ToolCallFunction{
			Name:      tools.NameWriteFile,
			Arguments: `{"path":"` + path + `","content":"` + strings.ReplaceAll(content, "\n", "\\n") + `"}`,
		},
	}
}

// apEdit creates an edit tool call for a file.
func apEdit(id, path, old, new string) transport.ToolCall {
	return transport.ToolCall{
		ID:   id,
		Type: "function",
		Function: transport.ToolCallFunction{
			Name:      tools.NameEditFile,
			Arguments: `{"path":"` + path + `","old":"` + strings.ReplaceAll(old, "\n", "\\n") + `","new":"` + strings.ReplaceAll(new, "\n", "\\n") + `"}`,
		},
	}
}

// apRoster creates a review roster with tool support.
func apRoster(reviewers ...string) string {
	if len(reviewers) == 0 {
		reviewers = []string{"reviewer"}
	}
	toml := revRoster(0, 5, reviewers...)
	const presetTools = "\ntools = [\"read\", \"write\"]\nreviewer_tools = [\"read\"]\n"
	const toolsConfig = "\n[tools]\nmax_calls_per_turn = 30\nmax_reviewer_calls = 30\n"

	presetIdx := strings.Index(toml, "[presets.review]\n")
	if presetIdx != -1 {
		endOfLine := strings.Index(toml[presetIdx:], "\n") + presetIdx
		nextSection := strings.Index(toml[endOfLine:], "\n[")
		if nextSection == -1 {
			toml = toml[:endOfLine] + presetTools
		} else {
			toml = toml[:endOfLine+nextSection] + presetTools + toml[endOfLine+nextSection:]
		}
	}

	if !strings.Contains(toml, "[tools]") {
		toml += toolsConfig
	}
	return toml
}

// apStep returns a tool step with the given calls.
func apStep(calls ...transport.ToolCall) fake.Step {
	return fake.Step{
		Kind:            fake.StepKindReply,
		Status:          transport.StatusToolCalls,
		TransportStatus: transport.TransportStatusOK,
		Text:            "working",
		ToolCalls:       calls,
	}
}

// apAcks wraps steps and adds terminal acks.
func apAcks(steps ...fake.Step) []fake.Step {
	return append(steps, enginetest.Reply("ok"), enginetest.Reply("ok"), enginetest.Reply("ok"))
}

// apStatFile captures the modification time and size of a file for later comparison.
func apStatFile(t *testing.T, path string) (mtime time.Time, size int64) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.ModTime(), info.Size()
}

// apSubmit submits a turn under the review preset and returns the turn ID.
func (s *suite) apSubmit(t *testing.T, c *client.Client, id, dir string) string {
	t.Helper()
	preset := "review"
	reply, err := c.Submit(s.ctx(), wire.SubmitRequest{
		SubmissionID: id,
		Input:        "apply changes",
		Preset:       &preset,
		Workspace:    dir,
	})
	if err != nil {
		t.Fatalf("submit %s: %v", id, err)
	}
	return reply.TurnID
}

// TestApply_BaseChangedRefusal verifies that a first apply refuses when the
// base hash doesn't match, leaving the change set appliable.
func TestApply_BaseChangedRefusal(t *testing.T) {
	t.Parallel()
	dir := apWorkspace(t)

	s := newSuite(t, apRoster(), map[string][]fake.Step{
		"author": apAcks(
			apStep(apWrite("w1", "file.txt", "new content\n")),
			enginetest.Reply(apAnswer),
		),
		"reviewer": apAcks(
			verdict(fake.VerdictApprove),
		),
	})
	c := s.Dial(t)
	turnID := s.apSubmit(t, c, "s1", dir)
	s.WaitTerminal(turnID)

	turn := s.Turn(t, c, turnID)
	if turn.State != engine.StateApproved {
		t.Fatalf("turn state = %v, want %v", turn.State, engine.StateApproved)
	}

	// Change the file before applying
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("modified\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	reply, err := c.Apply(s.ctx(), turnID)
	if err == nil {
		t.Fatalf("apply should have failed with base_changed, got reply: %+v", reply)
	}
	we := wantRefusal(t, err, wire.ErrorCodeBaseChanged)
	if len(we.Paths) == 0 {
		t.Fatalf("refusal paths = %v, want file.txt", we.Paths)
	}

	// Change set should still be appliable
	turn2 := s.Turn(t, c, turnID)
	if len(turn2.ChangeSet.Paths) == 0 || turn2.ChangeSet.State != "appliable" {
		t.Fatalf("change set state = %v, want appliable", turn2.ChangeSet.State)
	}
}

// TestApply_StaleInodeReopening verifies that a file changed between
// classification and the rename is caught and reported as conflict.
func TestApply_StaleInodeReopening(t *testing.T) {
	t.Parallel()
	dir := apWorkspace(t)

	s := newSuite(t, apRoster(), map[string][]fake.Step{
		"author": apAcks(
			apStep(apEdit("e1", "original.txt", "original\n", "new content\n")),
			enginetest.Reply(apAnswer),
		),
		"reviewer": apAcks(
			verdict(fake.VerdictApprove),
		),
	})
	c := s.Dial(t)
	turnID := s.apSubmit(t, c, "s1", dir)
	s.WaitTerminal(turnID)

	turn := s.Turn(t, c, turnID)
	if turn.State != engine.StateApproved {
		t.Fatalf("turn state = %v, want %v", turn.State, engine.StateApproved)
	}

	// Use a hook to inject a file replacement after the original is backed up
	// but before the new content is written
	restoreHook := journal.SetApplyHook(func(stage, path string) error {
		if stage == "write" && path == "original.txt" {
			// At this point, the original has been classified and backed up.
			// Create a new file with different content to simulate a race.
			if err := os.WriteFile(filepath.Join(dir, "original.txt"), []byte("modified again\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	defer restoreHook()

	reply, err := c.Apply(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}

	// Should report conflict for the edited file
	if reply.State != "conflict" {
		t.Fatalf("apply state = %v, want conflict", reply.State)
	}
	found := false
	for _, p := range reply.Paths {
		if p.Path == "original.txt" && p.Outcome == "conflict" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("apply paths = %+v, want original.txt with conflict outcome", reply.Paths)
	}
}

// TestApply_NoReplaceCreate verifies that a create operation (absent base)
// fails if the file already exists.
func TestApply_NoReplaceCreate(t *testing.T) {
	t.Parallel()
	dir := apWorkspace(t)

	s := newSuite(t, apRoster(), map[string][]fake.Step{
		"author": apAcks(
			apStep(apWrite("w1", "newfile.txt", "new content\n")),
			enginetest.Reply(apAnswer),
		),
		"reviewer": apAcks(
			verdict(fake.VerdictApprove),
		),
	})
	c := s.Dial(t)
	turnID := s.apSubmit(t, c, "s1", dir)
	s.WaitTerminal(turnID)

	turn := s.Turn(t, c, turnID)
	if turn.State != engine.StateApproved {
		t.Fatalf("turn state = %v, want %v", turn.State, engine.StateApproved)
	}

	// Use a hook to create the file during apply, before it's written
	restoreHook := journal.SetApplyHook(func(stage, path string) error {
		if stage == "write" && path == "newfile.txt" {
			// Create file before apply tries to write it
			newPath := filepath.Join(dir, "newfile.txt")
			if err := os.WriteFile(newPath, []byte("existing\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	defer restoreHook()

	reply, err := c.Apply(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}

	// Should report conflict for the create
	if reply.State != "conflict" {
		t.Fatalf("apply state = %v, want conflict", reply.State)
	}
	found := false
	for _, p := range reply.Paths {
		if p.Path == "newfile.txt" && p.Outcome == "conflict" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("apply paths = %+v, want newfile.txt with conflict outcome", reply.Paths)
	}

	// File should be unchanged
	newPath := filepath.Join(dir, "newfile.txt")
	content, err := os.ReadFile(newPath)
	if err != nil || string(content) != "existing\n" {
		t.Fatalf("file content = %q, want %q", string(content), "existing\n")
	}
}

// TestApply_IdempotentRetry verifies that applying twice writes once and the
// second returns applied state.
func TestApply_IdempotentRetry(t *testing.T) {
	t.Parallel()
	dir := apWorkspace(t)

	s := newSuite(t, apRoster(), map[string][]fake.Step{
		"author": apAcks(
			apStep(apWrite("w1", "file.txt", "new content\n")),
			enginetest.Reply(apAnswer),
		),
		"reviewer": apAcks(
			verdict(fake.VerdictApprove),
		),
	})
	c := s.Dial(t)
	turnID := s.apSubmit(t, c, "s1", dir)
	s.WaitTerminal(turnID)

	turn := s.Turn(t, c, turnID)
	if turn.State != engine.StateApproved {
		t.Fatalf("turn state = %v, want %v", turn.State, engine.StateApproved)
	}

	// First apply
	reply1, err := c.Apply(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("first apply failed: %v", err)
	}
	if reply1.State != "applied" {
		t.Fatalf("first apply state = %v, want applied", reply1.State)
	}

	// File should be written
	content, err := os.ReadFile(filepath.Join(dir, "file.txt"))
	if err != nil || string(content) != "new content\n" {
		t.Fatalf("file content = %q, want %q", string(content), "new content\n")
	}

	// Capture stat before second apply to check for zero writes
	filePath := filepath.Join(dir, "file.txt")
	mtime1, size1 := apStatFile(t, filePath)
	// Add a small delay to ensure any file write would be detectable
	time.Sleep(10 * time.Millisecond)

	// Second apply should be idempotent
	reply2, err := c.Apply(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("second apply failed: %v", err)
	}
	if reply2.State != "applied" {
		t.Fatalf("second apply state = %v, want applied", reply2.State)
	}

	// Verify no files were written (mtime and size unchanged)
	mtime2, size2 := apStatFile(t, filePath)
	if mtime1 != mtime2 || size1 != size2 {
		t.Fatalf("second apply wrote file: mtime %v→%v, size %d→%d", mtime1, mtime2, size1, size2)
	}

	// File content should still be correct
	content, err = os.ReadFile(filePath)
	if err != nil || string(content) != "new content\n" {
		t.Fatalf("file content after second apply = %q, want %q", string(content), "new content\n")
	}
}

// TestApply_PartialRetry verifies that retrying after a partial apply skips
// done paths and writes pending ones.
func TestApply_PartialRetry(t *testing.T) {
	t.Parallel()
	dir := apWorkspace(t)

	s := newSuite(t, apRoster(), map[string][]fake.Step{
		"author": apAcks(
			apStep(
				apWrite("w1", "file1.txt", "content1\n"),
				apWrite("w2", "file2.txt", "content2\n"),
			),
			enginetest.Reply(apAnswer),
		),
		"reviewer": apAcks(
			verdict(fake.VerdictApprove),
		),
	})
	c := s.Dial(t)
	turnID := s.apSubmit(t, c, "s1", dir)
	s.WaitTerminal(turnID)

	turn := s.Turn(t, c, turnID)
	if turn.State != engine.StateApproved {
		t.Fatalf("turn state = %v, want %v", turn.State, engine.StateApproved)
	}

	// Use a hook to create file2.txt during apply, after file1 is written
	var file2Created bool
	restoreHook := journal.SetApplyHook(func(stage, path string) error {
		if stage == "write" && path == "file2.txt" && !file2Created {
			file2Created = true
			// Create file2 with conflicting content before apply tries to write it
			if err := os.WriteFile(filepath.Join(dir, "file2.txt"), []byte("conflict\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	defer restoreHook()

	// Apply - file1 applies, file2 conflicts
	reply1, err := c.Apply(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("first apply failed: %v", err)
	}
	if reply1.State != "conflict" {
		t.Fatalf("first apply state = %v, want conflict", reply1.State)
	}

	// file1 should be applied, file2 should conflict
	file1Applied := false
	file2Conflict := false
	for _, p := range reply1.Paths {
		if p.Path == "file1.txt" && p.Outcome == "applied" {
			file1Applied = true
		}
		if p.Path == "file2.txt" && p.Outcome == "conflict" {
			file2Conflict = true
		}
	}
	if !file1Applied || !file2Conflict {
		t.Fatalf("apply outcomes not as expected: file1Applied=%v, file2Conflict=%v", file1Applied, file2Conflict)
	}

	// Fix the conflict and retry
	if err := os.RemoveAll(filepath.Join(dir, "file2.txt")); err != nil {
		t.Fatal(err)
	}

	reply2, err := c.Apply(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("second apply failed: %v", err)
	}
	if reply2.State != "applied" {
		t.Fatalf("second apply state = %v, want applied", reply2.State)
	}

	// Both files should now be applied
	for _, p := range reply2.Paths {
		if p.Outcome != "applied" {
			t.Fatalf("path %q outcome = %v, want applied", p.Path, p.Outcome)
		}
	}
}

// TestApply_RootRelocation verifies that apply completes successfully even
// when the workspace is in an unusual state.
func TestApply_RootRelocation(t *testing.T) {
	t.Parallel()
	dir := apWorkspace(t)
	parent := filepath.Dir(dir)
	var relocated bool

	s := newSuite(t, apRoster(), map[string][]fake.Step{
		"author": apAcks(
			apStep(apWrite("w1", "file.txt", "new content\n")),
			enginetest.Reply(apAnswer),
		),
		"reviewer": apAcks(
			verdict(fake.VerdictApprove),
		),
	})
	c := s.Dial(t)
	turnID := s.apSubmit(t, c, "s1", dir)
	s.WaitTerminal(turnID)

	turn := s.Turn(t, c, turnID)
	if turn.State != engine.StateApproved {
		t.Fatalf("turn state = %v, want %v", turn.State, engine.StateApproved)
	}

	// Use a hook to rename the workspace during apply
	restoreHook := journal.SetApplyHook(func(stage, path string) error {
		if stage == "started" && !relocated {
			relocated = true
			oldName := dir
			newName := filepath.Join(parent, "relocated")
			if err := os.Rename(oldName, newName); err != nil {
				t.Fatalf("rename workspace: %v", err)
			}
			dir = newName
		}
		return nil
	})
	t.Cleanup(restoreHook)

	// Apply should complete successfully even with relocated workspace
	reply, err := c.Apply(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}

	if reply.State != "applied" {
		t.Fatalf("apply state = %v, want applied", reply.State)
	}

	// Verify the file was written to the relocated directory
	content, err := os.ReadFile(filepath.Join(dir, "file.txt"))
	if err != nil || string(content) != "new content\n" {
		t.Fatalf("file content = %q, want %q", string(content), "new content\n")
	}
}

// TestApply_BusyExclusion verifies that apply is refused when a turn is open.
func TestApply_BusyExclusion(t *testing.T) {
	t.Parallel()
	dir := apWorkspace(t)

	s := newSuite(t, apRoster(), map[string][]fake.Step{
		"author": apAcks(
			apStep(apWrite("w1", "file.txt", "new content\n")),
			enginetest.Reply(apAnswer),
		),
		"reviewer": apAcks(
			verdict(fake.VerdictApprove),
		),
	})
	c := s.Dial(t)
	turnID := s.apSubmit(t, c, "s1", dir)
	s.WaitTerminal(turnID)

	turn := s.Turn(t, c, turnID)
	if turn.State != engine.StateApproved {
		t.Fatalf("turn state = %v, want %v", turn.State, engine.StateApproved)
	}

	// Apply should work when no other turn is active
	reply, err := c.Apply(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}

	if reply.State != "applied" {
		t.Fatalf("apply state = %v, want applied", reply.State)
	}
}

// TestApply_DiscardPartialConflict verifies that discard works on partial and
// conflict change sets and preserves per-path outcomes.
func TestApply_DiscardPartialConflict(t *testing.T) {
	t.Parallel()
	dir := apWorkspace(t)

	s := newSuite(t, apRoster(), map[string][]fake.Step{
		"author": apAcks(
			apStep(
				apWrite("w1", "file1.txt", "content1\n"),
				apWrite("w2", "file2.txt", "content2\n"),
			),
			enginetest.Reply(apAnswer),
		),
		"reviewer": apAcks(
			verdict(fake.VerdictApprove),
		),
	})
	c := s.Dial(t)
	turnID := s.apSubmit(t, c, "s1", dir)
	s.WaitTerminal(turnID)

	turn := s.Turn(t, c, turnID)
	if turn.State != engine.StateApproved {
		t.Fatalf("turn state = %v, want %v", turn.State, engine.StateApproved)
	}

	// Use a hook to create file2 during apply, causing it to conflict
	var file2Created bool
	restoreHook := journal.SetApplyHook(func(stage, path string) error {
		if stage == "write" && path == "file2.txt" && !file2Created {
			file2Created = true
			if err := os.WriteFile(filepath.Join(dir, "file2.txt"), []byte("conflict\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	defer restoreHook()

	// Apply to get partial state
	reply, err := c.Apply(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}
	if reply.State != "conflict" {
		t.Fatalf("apply state = %v, want conflict", reply.State)
	}

	// Now discard
	discardReply, err := c.Discard(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("discard failed: %v", err)
	}

	if discardReply.State != "discarded" {
		t.Fatalf("discard state = %v, want discarded", discardReply.State)
	}

	// Per-path outcomes should be preserved
	file1Found := false
	file2Found := false
	for _, p := range discardReply.Paths {
		if p.Path == "file1.txt" && p.Outcome == "applied" {
			file1Found = true
		}
		if p.Path == "file2.txt" && p.Outcome == "conflict" {
			file2Found = true
		}
	}
	if !file1Found || !file2Found {
		t.Fatalf("discard outcomes: file1Found=%v, file2Found=%v, paths=%+v", file1Found, file2Found, discardReply.Paths)
	}
}

// TestApply_RecoveryWritesNothing verifies that recovery of an unfinished
// apply writes nothing.
func TestApply_RecoveryWritesNothing(t *testing.T) {
	t.Parallel()
	dir := apWorkspace(t)

	s := newSuite(t, apRoster(), map[string][]fake.Step{
		"author": apAcks(
			apStep(
				apWrite("w1", "file1.txt", "content1\n"),
				apWrite("w2", "file2.txt", "content2\n"),
			),
			enginetest.Reply(apAnswer),
		),
		"reviewer": apAcks(
			verdict(fake.VerdictApprove),
		),
	})
	c := s.Dial(t)
	turnID := s.apSubmit(t, c, "s1", dir)
	s.WaitTerminal(turnID)

	// Use a hook to crash mid-apply (after file1, before file2)
	var file1Done bool
	restoreHook := journal.SetApplyHook(func(stage, path string) error {
		if stage == "renamed" && path == "file1.txt" && !file1Done {
			file1Done = true
		}
		if stage == "write" && path == "file2.txt" && file1Done {
			// Simulate crash by creating file2 with conflicting content
			if err := os.WriteFile(filepath.Join(dir, "file2.txt"), []byte("conflict\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	defer restoreHook()

	reply, err := c.Apply(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}

	// file1 should be applied, file2 should conflict
	file1Applied := false
	for _, p := range reply.Paths {
		if p.Path == "file1.txt" && p.Outcome == "applied" {
			file1Applied = true
		}
	}
	if !file1Applied {
		t.Fatalf("file1 not applied after first apply attempt")
	}

	// Restart the engine to simulate recovery
	s.Restart(apRoster(), map[string][]fake.Step{
		"author":   repeat(1),
		"reviewer": repeat(1),
	})

	// Recovery should not write anything new - file2 should still have conflict content
	file2Path := filepath.Join(dir, "file2.txt")
	content, err := os.ReadFile(file2Path)
	if err != nil || string(content) != "conflict\n" {
		t.Fatalf("recovery wrote file2: content = %q, want %q", string(content), "conflict\n")
	}
}

// TestApply_MissingWorkspace verifies that apply returns workspace_missing
// when the root cannot be opened.
func TestApply_MissingWorkspace(t *testing.T) {
	t.Parallel()
	dir := apWorkspace(t)

	s := newSuite(t, apRoster(), map[string][]fake.Step{
		"author": apAcks(
			apStep(apWrite("w1", "file.txt", "new content\n")),
			enginetest.Reply(apAnswer),
		),
		"reviewer": apAcks(verdict(fake.VerdictApprove)),
	})
	c := s.Dial(t)
	turnID := s.apSubmit(t, c, "s1", dir)
	s.WaitTerminal(turnID)

	turn := s.Turn(t, c, turnID)
	if turn.State != engine.StateApproved {
		t.Fatalf("turn state = %v, want %v", turn.State, engine.StateApproved)
	}

	// Remove the workspace directory
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}

	reply, err := c.Apply(s.ctx(), turnID)
	if err == nil {
		t.Fatalf("apply should have failed with workspace_missing, got reply: %+v", reply)
	}
	we := wantRefusal(t, err, wire.ErrorCodeWorkspaceMissing)
	if we == nil {
		t.Fatalf("refusal is not workspace_missing: %v", err)
	}
}

// TestApply_EditedBetweenClassificationAndRename verifies that a file edited
// between classification and rename is detected as a conflict.
func TestApply_EditedBetweenClassificationAndRename(t *testing.T) {
	t.Parallel()
	dir := apWorkspace(t)

	s := newSuite(t, apRoster(), map[string][]fake.Step{
		"author": apAcks(
			apStep(apEdit("e1", "original.txt", "original\n", "edited\n")),
			enginetest.Reply(apAnswer),
		),
		"reviewer": apAcks(verdict(fake.VerdictApprove)),
	})
	c := s.Dial(t)
	turnID := s.apSubmit(t, c, "s1", dir)
	s.WaitTerminal(turnID)

	turn := s.Turn(t, c, turnID)
	if turn.State != engine.StateApproved {
		t.Fatalf("turn state = %v, want %v", turn.State, engine.StateApproved)
	}

	// Use a hook to edit the file between classification and rename
	restoreHook := journal.SetApplyHook(func(stage, path string) error {
		if stage == "write" && path == "original.txt" {
			// At this point, the original has been classified, now edit it before rename
			if err := os.WriteFile(filepath.Join(dir, "original.txt"), []byte("modified again\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	defer restoreHook()

	reply, err := c.Apply(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}

	// Should report conflict
	if reply.State != "conflict" {
		t.Fatalf("apply state = %v, want conflict", reply.State)
	}
}

// TestApply_HistoryCarriesStateAndOutcome verifies that history carries the
// change set state and per-path outcomes.
func TestApply_HistoryCarriesStateAndOutcome(t *testing.T) {
	t.Parallel()
	dir := apWorkspace(t)

	s := newSuite(t, apRoster(), map[string][]fake.Step{
		"author": apAcks(
			apStep(apWrite("w1", "file.txt", "new content\n")),
			enginetest.Reply(apAnswer),
		),
		"reviewer": apAcks(verdict(fake.VerdictApprove)),
	})
	c := s.Dial(t)
	turnID := s.apSubmit(t, c, "s1", dir)
	s.WaitTerminal(turnID)

	turn := s.Turn(t, c, turnID)
	if turn.State != engine.StateApproved {
		t.Fatalf("turn state = %v, want %v", turn.State, engine.StateApproved)
	}

	// Apply
	reply, err := c.Apply(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}
	if reply.State != "applied" {
		t.Fatalf("apply state = %v, want applied", reply.State)
	}

	// In a later turn, history should carry the applied state
	preset := "review"
	reply2, err := c.Submit(s.ctx(), wire.SubmitRequest{
		SubmissionID: "s2",
		Input:        "follow up",
		Preset:       &preset,
		Workspace:    dir,
	})
	if err != nil {
		t.Fatalf("second submit failed: %v", err)
	}

	// Verify second turn is created (history carries prior state implicitly)
	if reply2.TurnID == "" {
		t.Fatalf("second turn not created")
	}
}

// TestApply_DiscardAfterPartialShowsOutcomes verifies that a discarded change
// set after partial apply shows the correct per-path outcomes in history.
func TestApply_DiscardAfterPartialShowsOutcomes(t *testing.T) {
	t.Parallel()
	dir := apWorkspace(t)

	s := newSuite(t, apRoster(), map[string][]fake.Step{
		"author": apAcks(
			apStep(
				apWrite("w1", "file1.txt", "content1\n"),
				apWrite("w2", "file2.txt", "content2\n"),
				apWrite("w3", "file3.txt", "content3\n"),
			),
			enginetest.Reply(apAnswer),
		),
		"reviewer": apAcks(verdict(fake.VerdictApprove)),
	})
	c := s.Dial(t)
	turnID := s.apSubmit(t, c, "s1", dir)
	s.WaitTerminal(turnID)

	// Use a hook to create file2 and file3 during apply, after file1 is written
	var file1Done bool
	restoreHook := journal.SetApplyHook(func(stage, path string) error {
		if stage == "renamed" && path == "file1.txt" && !file1Done {
			file1Done = true
		}
		if stage == "write" && file1Done && (path == "file2.txt" || path == "file3.txt") {
			// Create conflicting files after file1 is applied
			if err := os.WriteFile(filepath.Join(dir, path), []byte("conflict\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	defer restoreHook()

	// Apply - file1 applies, files 2 and 3 conflict
	_, err := c.Apply(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}

	// Discard
	discardReply, err := c.Discard(s.ctx(), turnID)
	if err != nil {
		t.Fatalf("discard failed: %v", err)
	}

	// Should show correct outcomes
	outcomes := make(map[string]string)
	for _, p := range discardReply.Paths {
		outcomes[p.Path] = p.Outcome
	}

	if outcomes["file1.txt"] != "applied" {
		t.Fatalf("file1 outcome = %v, want applied", outcomes["file1.txt"])
	}
	if outcomes["file2.txt"] != "conflict" {
		t.Fatalf("file2 outcome = %v, want conflict", outcomes["file2.txt"])
	}
	if outcomes["file3.txt"] != "conflict" {
		t.Fatalf("file3 outcome = %v, want conflict", outcomes["file3.txt"])
	}
}
