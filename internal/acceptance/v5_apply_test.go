package acceptance

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// applyPara is the part of the design's Tools paragraph about apply, discard
// and recovery. Its tests are named TestApply_*.
const applyPara = "Apply and discard"

// The items below are the design's own text. Those whose scenario needs a
// filesystem hook inside the journal's apply (an edit or an atomic save after
// classification, a crash between a rename and its record, a root renamed
// after it is opened) are proved by the journal package's tests of the same
// hooks, which only that package can install; the others run here against the
// engine.
func init() {
	cover(applyPara, "`apply` with a changed base writes nothing and the change set stays `appliable`", "TestApply_ChangedBaseWritesNothing")
	cover(applyPara, "`apply` twice writes once and the second returns `state: \"applied\"`", "TestApply_TwiceWritesOnce")
	cover(applyPara, "a retry after a partial apply writes the pending files, skips the done ones and reports a conflicting one by name, leaving the state `conflict`", "TestApply_PartialRetry")
	cover(applyPara, "a crash between two renames is recovered with each file reported done, pending or `conflict` and the state recorded `partial`", "TestApply_CrashRecoveredPartial")
	cover(applyPara, "a second `apply` while one runs, an `apply` while a turn is open and a `submit` while an apply runs are each refused `busy`", "TestApply_BusyRefusals")
	cover(applyPara, "a missing workspace root returns `workspace_missing` and writes nothing", "TestApply_WorkspaceMissing")
	cover(applyPara, "`discard` moves a `partial` and a `conflict` change set to `discarded`", "TestApply_DiscardPartialAndConflict")
	cover(applyPara, "recovery of an unfinished apply writes nothing", "TestApply_RecoveryWritesNothing")
	cover(applyPara, "an apply whose workspace directory is renamed after the root is opened completes against the renamed directory", "internal/journal.TestApplyFollowsRelocatedRootAndRefusesSpecialFile")
	cover(applyPara, "a file edited between classification and rename is caught by the pre-rename re-verification and reported `conflict`", "internal/journal.TestApplyEditAfterClassificationDetectedAsConflict")
	cover(applyPara, "history carries the change set's state and each path's own outcome", "TestApply_HistoryCarriesStateAndOutcomes")
	cover(applyPara, "a change set discarded after two of three files were applied shows state `discarded` with two paths `applied` and one `not applied`, in history and in the `changes` tab", "TestApply_DiscardAfterTwoOfThreeShowsOutcomes")
	cover(applyPara, "a target replaced by an atomic save (new inode, different content) between classification and the write is caught by the re-open and reported `conflict`, and the old descriptor is not consulted", "internal/journal.TestApplyAtomicSaveReplacementDetectedAsConflict")
	cover(applyPara, "a path with base `absent` whose name appears before the write is a `conflict` and the existing file is untouched", "internal/journal.TestApplyConcurrentCreateAtTempStageDetectedAsConflict")
	cover(applyPara, "`discard` leaves the change set, bases and diffs in the journal", "TestApply_DiscardKeepsJournalEvidence")
	cover(applyPara, "a later turn staging the same path leaves the earlier change set appliable", "internal/journal.TestApplyOldProposalSurvivesOverlappingStaging")
}

const apAnswer = "the answer is 42"

// apRoster gives the harness roster two presets with file tools: stage
// (review; the author reads and writes) and look (solo; the author reads).
func apRoster() string {
	return enginetest.RosterTOML + `
[presets.stage]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "write"]

[presets.look]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["read"]

[tools]
max_calls_per_turn = 10
`
}

// apFiles are the three files a staged turn creates.
var apFiles = []string{"n1.txt", "n2.txt", "n3.txt"}

func apContent(name string) string { return "content of " + name + "\n" }

// apStaged runs one `stage` turn that stages a creation of each of n1, n2 and
// n3 (a.txt exists in the workspace and is never staged), and returns the
// suite, the workspace and the approved turn. followUps are further author
// replies, for turns submitted later.
func apStaged(t *testing.T, opts ...enginetest.Option) (*suite, string, wire.SubmitReply) {
	t.Helper()
	var calls []transport.ToolCall
	for i, name := range apFiles {
		calls = append(calls, snapCall("w"+string(rune('1'+i)), "write_file", "path", name, "content", apContent(name)))
	}
	scripts := map[string][]fake.Step{
		"author":   {snapStep(nil, calls...), enginetest.Reply(apAnswer), enginetest.Reply("follow-up answer"), enginetest.Reply("follow-up answer")},
		"reviewer": {snapApprove()},
	}
	s := newSuite(t, apRoster(), scripts, opts...)
	dir := t.TempDir()
	snapWrite(t, dir, "a.txt", "hello from a\n")
	reply, err := s.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "question", Preset: sp("stage"), Workspace: dir})
	if err != nil {
		t.Fatal(err)
	}
	if end := s.WaitTerminal(reply.TurnID); end.State != engine.StateApproved {
		t.Fatalf("turn ended %q %v, want approved", end.State, end.Reason)
	}
	return s, dir, reply
}

func sp(v string) *string { return &v }

// apHalf leaves the change set as a crash between renames does: apply
// started, n1 written and recorded, n2 not yet written and n3 holding another
// author's content. Only the journal's records and those two files are
// written, never the engine.
func apHalf(t *testing.T, s *suite, dir, turnID string) journal.ChangeSet {
	t.Helper()
	cs := apChangeSet(t, s, turnID)
	snapWrite(t, dir, "n1.txt", apContent("n1.txt"))
	snapWrite(t, dir, "n3.txt", "someone else's\n")
	if err := s.Store.Tx(func(tx *journal.Tx) error {
		if err := tx.BeginApply(cs.ID, false); err != nil {
			return err
		}
		return tx.RecordApplyFile(cs.ID, "n1.txt", journal.PathApplied)
	}); err != nil {
		t.Fatal(err)
	}
	return cs
}

func apChangeSet(t *testing.T, s *suite, turnID string) journal.ChangeSet {
	t.Helper()
	cs, err := s.Store.ChangeSetForTurn(turnID)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

func apOutcomes(paths []journal.ChangeSetPath) map[string]string {
	m := map[string]string{}
	for _, p := range paths {
		m[p.Path] = p.Outcome
	}
	return m
}

func apWireOutcomes(paths []wire.ChangePath) map[string]string {
	m := map[string]string{}
	for _, p := range paths {
		m[p.Path] = p.Outcome
	}
	return m
}

func apWantOutcomes(t *testing.T, got, want map[string]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("outcomes %v, want %v", got, want)
	}
	for p, o := range want {
		if got[p] != o {
			t.Fatalf("outcomes %v, want %v", got, want)
		}
	}
}

// apRefusal requires err to be the engine's refusal code, and returns it.
func apRefusal(t *testing.T, err error, code string) *wire.Error {
	t.Helper()
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != code {
		t.Fatalf("err = %v, want refusal %q", err, code)
	}
	return we
}

func apDetail(t *testing.T, we *wire.Error, want string) {
	t.Helper()
	if we.Detail == nil || *we.Detail != want {
		t.Fatalf("refusal %q detail = %v, want %q", we.Code, we.Detail, want)
	}
}

func apIs(t *testing.T, dir, name, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(got) != want {
		t.Fatalf("%s = %q, err %v; want %q", name, got, err, want)
	}
}

func apAbsent(t *testing.T, dir, name string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
		t.Fatalf("%s exists or errors: %v", name, err)
	}
}

// apTree lists the workspace: every name with its content, and the
// modification time and identity of each file, so a rewrite shows even when
// it writes the same bytes.
func apTree(t *testing.T, dir string) string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, e := range ents {
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		body, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, e.Name()+"="+string(body)+"@"+info.ModTime().String()+apIdentity(info))
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func apOps(t *testing.T, s *suite, csID string) int {
	t.Helper()
	ops, err := s.Store.ApplyOps(csID)
	if err != nil {
		t.Fatal(err)
	}
	return len(ops)
}

// A first apply whose base moved on refuses naming exactly the changed path,
// writes none of the other paths, and leaves the set appliable.
func TestApply_ChangedBaseWritesNothing(t *testing.T) {
	s, dir, reply := apStagedModify(t)
	apIs(t, dir, "m.txt", "base\n")
	snapWrite(t, dir, "m.txt", "edited meanwhile\n")
	before := apTree(t, dir)

	_, err := s.Engine.Apply(reply.TurnID)
	we := apRefusal(t, err, wire.ErrorCodeBaseChanged)
	if len(we.Paths) != 1 || we.Paths[0] != "m.txt" {
		t.Fatalf("refusal names %v, want exactly [m.txt]", we.Paths)
	}
	if got := apTree(t, dir); got != before {
		t.Fatalf("a refused apply changed the workspace:\n%s\nwas\n%s", got, before)
	}
	apAbsent(t, dir, "n1.txt")
	cs := apChangeSet(t, s, reply.TurnID)
	if cs.State != journal.ChangeSetAppliable {
		t.Fatalf("state %q, want appliable", cs.State)
	}
	if n := apOps(t, s, cs.ID); n != 0 {
		t.Fatalf("a refused apply journaled %d operations", n)
	}
}

// apStagedModify runs a stage turn modifying the existing m.txt and creating
// n1.txt.
func apStagedModify(t *testing.T) (*suite, string, wire.SubmitReply) {
	t.Helper()
	scripts := map[string][]fake.Step{
		"author": {snapStep(nil,
			snapRead("r1", "m.txt"),
			snapCall("w1", "write_file", "path", "m.txt", "content", "modified\n"),
			snapCall("w2", "write_file", "path", "n1.txt", "content", apContent("n1.txt"))),
			enginetest.Reply(apAnswer)},
		"reviewer": {snapApprove()},
	}
	s := newSuite(t, apRoster(), scripts)
	dir := t.TempDir()
	snapWrite(t, dir, "m.txt", "base\n")
	reply, err := s.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "question", Preset: sp("stage"), Workspace: dir})
	if err != nil {
		t.Fatal(err)
	}
	if end := s.WaitTerminal(reply.TurnID); end.State != engine.StateApproved {
		t.Fatalf("turn ended %q %v, want approved", end.State, end.Reason)
	}
	return s, dir, reply
}

// A completed apply written once leaves every file as it is: the second apply
// reports applied and the workspace, down to each file's identity and
// modification time, is the same even after a file was edited since.
func TestApply_TwiceWritesOnce(t *testing.T) {
	s, dir, reply := apStaged(t)
	for _, name := range apFiles {
		apAbsent(t, dir, name)
	}
	first, err := s.Engine.Apply(reply.TurnID)
	if err != nil || first.State != journal.ChangeSetApplied {
		t.Fatalf("first apply = %+v, err %v", first, err)
	}
	apWantOutcomes(t, apWireOutcomes(first.Paths), map[string]string{"n1.txt": "applied", "n2.txt": "applied", "n3.txt": "applied"})
	for _, name := range apFiles {
		apIs(t, dir, name, apContent(name))
	}

	// An edit after the apply must survive a repeat: the repeat writes zero.
	snapWrite(t, dir, "n2.txt", "edited after the apply\n")
	cs := apChangeSet(t, s, reply.TurnID)
	ops := apOps(t, s, cs.ID)
	before := apTree(t, dir)

	second, err := s.Engine.Apply(reply.TurnID)
	if err != nil || second.State != journal.ChangeSetApplied {
		t.Fatalf("second apply = %+v, err %v", second, err)
	}
	apWantOutcomes(t, apWireOutcomes(second.Paths), map[string]string{"n1.txt": "applied", "n2.txt": "applied", "n3.txt": "applied"})
	if got := apTree(t, dir); got != before {
		t.Fatalf("the second apply wrote:\n%s\nwas\n%s", got, before)
	}
	if n := apOps(t, s, cs.ID); n != ops {
		t.Fatalf("the second apply journaled %d new operations", n-ops)
	}
}

// After a crash residue (n1 done, n2 pending, n3 another author's), a retry
// writes n2, skips n1 and names n3 as the conflict, leaving the set conflict.
func TestApply_PartialRetry(t *testing.T) {
	s, dir, reply := apStaged(t)
	apHalf(t, s, dir, reply.TurnID)
	info1, err := os.Stat(filepath.Join(dir, "n1.txt"))
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.Engine.Apply(reply.TurnID)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if res.State != journal.ChangeSetConflict {
		t.Fatalf("state %q, want conflict", res.State)
	}
	apWantOutcomes(t, apWireOutcomes(res.Paths), map[string]string{"n1.txt": "applied", "n2.txt": "applied", "n3.txt": "conflict"})
	apIs(t, dir, "n2.txt", apContent("n2.txt"))
	apIs(t, dir, "n3.txt", "someone else's\n")
	info2, err := os.Stat(filepath.Join(dir, "n1.txt"))
	if err != nil || !os.SameFile(info1, info2) || !info1.ModTime().Equal(info2.ModTime()) {
		t.Fatalf("the done path n1.txt was rewritten (err %v)", err)
	}
}

// A crash between renames, then a restart: the unfinished apply is recovered
// with each path done, pending or conflict, and the state recorded partial.
func TestApply_CrashRecoveredPartial(t *testing.T) {
	s, dir, reply := apStaged(t)
	apHalf(t, s, dir, reply.TurnID)

	s.Restart("", nil)
	cs := apChangeSet(t, s, reply.TurnID)
	if cs.State != journal.ChangeSetPartial {
		t.Fatalf("state %q, want partial", cs.State)
	}
	apWantOutcomes(t, apOutcomes(cs.Paths), map[string]string{"n1.txt": "applied", "n2.txt": "pending", "n3.txt": "conflict"})
	ops, err := s.Store.ApplyOps(cs.ID)
	if err != nil || len(ops) == 0 || ops[len(ops)-1].OpType != "recovered" {
		t.Fatalf("apply ops %+v, err %v; want a recovered entry last", ops, err)
	}
}

// Recovery classifies and records; it writes no file, creates no temporary
// and changes no modification time, and leaves the pending path pending.
func TestApply_RecoveryWritesNothing(t *testing.T) {
	s, dir, reply := apStaged(t)
	apHalf(t, s, dir, reply.TurnID)
	before := apTree(t, dir)

	s.Restart("", nil)
	if got := apTree(t, dir); got != before {
		t.Fatalf("recovery changed the workspace:\n%s\nwas\n%s", got, before)
	}
	apAbsent(t, dir, "n2.txt")
	apIs(t, dir, "n3.txt", "someone else's\n")
	if state := apChangeSet(t, s, reply.TurnID).State; state != journal.ChangeSetPartial {
		t.Fatalf("state %q, want partial", state)
	}
	// Only a human's apply writes the pending file.
	if res, err := s.Engine.Apply(reply.TurnID); err != nil || res.State != journal.ChangeSetConflict {
		t.Fatalf("apply after recovery = %+v, err %v", res, err)
	}
	apIs(t, dir, "n2.txt", apContent("n2.txt"))
}

// Each of the three overlaps is refused busy at once, naming what is running,
// and writes nothing: an apply while a later turn is open, then a second apply
// and a submit while an apply runs.
func TestApply_BusyRefusals(t *testing.T) {
	entered, release := make(chan string), make(chan struct{})
	s, dir, reply := apStaged(t, enginetest.WithBeforeApply(func(turnID string) {
		entered <- turnID
		<-release
	}))

	// An apply while a later turn of the conversation is open names that turn.
	releaseAuthor := s.h.Hold("author")
	second, err := s.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "more", Preset: sp("look"), Workspace: dir, ConversationID: &reply.ConversationID})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Engine.Apply(reply.TurnID)
	we := apRefusal(t, err, wire.ErrorCodeBusy)
	apDetail(t, we, "turn")
	if we.TurnID == nil || *we.TurnID != second.TurnID {
		t.Fatalf("busy names turn %v, want %s", we.TurnID, second.TurnID)
	}
	apAbsent(t, dir, "n1.txt")
	releaseAuthor()
	s.WaitTerminal(second.TurnID)

	type result struct {
		reply wire.ApplyReply
		err   error
	}
	done := make(chan result, 1)
	go func() {
		r, err := s.Engine.Apply(reply.TurnID)
		done <- result{r, err}
	}()
	if got := <-entered; got != reply.TurnID {
		t.Fatalf("apply opened for %q, want %q", got, reply.TurnID)
	}

	// A submit during the apply, then a second apply, and a discard.
	_, err = s.Engine.Submit(wire.SubmitRequest{SubmissionID: "s3", Input: "more", Preset: sp("look"), Workspace: dir, ConversationID: &reply.ConversationID})
	we = apRefusal(t, err, wire.ErrorCodeBusy)
	apDetail(t, we, "apply")
	if we.TurnID == nil || *we.TurnID != reply.TurnID {
		t.Fatalf("busy names turn %v, want %s", we.TurnID, reply.TurnID)
	}
	_, err = s.Engine.Apply(reply.TurnID)
	apDetail(t, apRefusal(t, err, wire.ErrorCodeBusy), "apply")
	_, err = s.Engine.Discard(reply.TurnID)
	apDetail(t, apRefusal(t, err, wire.ErrorCodeBusy), "apply")
	apAbsent(t, dir, "n1.txt")

	close(release)
	r := <-done
	if r.err != nil || r.reply.State != journal.ChangeSetApplied {
		t.Fatalf("apply = %+v, err %v", r.reply, r.err)
	}
}

// A workspace that cannot be opened is refused workspace_missing, nothing is
// written or journaled, and the set stays appliable for when it is back.
func TestApply_WorkspaceMissing(t *testing.T) {
	s, dir, reply := apStaged(t)
	moved := dir + "-gone"
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	_, err := s.Engine.Apply(reply.TurnID)
	_ = apRefusal(t, err, wire.ErrorCodeWorkspaceMissing)
	cs := apChangeSet(t, s, reply.TurnID)
	if cs.State != journal.ChangeSetAppliable || apOps(t, s, cs.ID) != 0 {
		t.Fatalf("state %q after a refused apply", cs.State)
	}
	if ents, err := os.ReadDir(moved); err != nil || len(ents) != 1 {
		t.Fatalf("workspace has %d entries (err %v), want only a.txt", len(ents), err)
	}
	if err := os.Rename(moved, dir); err != nil {
		t.Fatal(err)
	}
	if res, err := s.Engine.Apply(reply.TurnID); err != nil || res.State != journal.ChangeSetApplied {
		t.Fatalf("apply with the workspace back = %+v, err %v", res, err)
	}
}

// Discard moves a partial set, and a conflict set, to discarded.
func TestApply_DiscardPartialAndConflict(t *testing.T) {
	s, dir, first := apStaged(t)
	apHalf(t, s, dir, first.TurnID)
	if state := apChangeSet(t, s, first.TurnID).State; state != journal.ChangeSetPartial {
		t.Fatalf("state %q, want partial", state)
	}
	if _, err := s.Engine.Discard(first.TurnID); err != nil {
		t.Fatal(err)
	}
	if state := apChangeSet(t, s, first.TurnID).State; state != journal.ChangeSetDiscarded {
		t.Fatalf("a partial set is %q after discard, want discarded", state)
	}

	// A conflict set: the retry that leaves n3 conflicting, on a second set.
	s2, dir2, second := apStaged(t)
	apHalf(t, s2, dir2, second.TurnID)
	if res, err := s2.Engine.Apply(second.TurnID); err != nil || res.State != journal.ChangeSetConflict {
		t.Fatalf("retry = %+v, err %v", res, err)
	}
	if _, err := s2.Engine.Discard(second.TurnID); err != nil {
		t.Fatal(err)
	}
	if state := apChangeSet(t, s2, second.TurnID).State; state != journal.ChangeSetDiscarded {
		t.Fatalf("a conflict set is %q after discard, want discarded", state)
	}
	apIs(t, dir2, "n1.txt", apContent("n1.txt"))
	apIs(t, dir2, "n2.txt", apContent("n2.txt"))
	apIs(t, dir2, "n3.txt", "someone else's\n")
}

// apHistory submits a tool-free later turn in the conversation and returns the
// history document its author was given.
func apHistory(t *testing.T, s *suite, dir string, first wire.SubmitReply) string {
	t.Helper()
	next, err := s.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "more", Preset: sp("look"), Workspace: dir, ConversationID: &first.ConversationID})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := s.Store.HistoryDocument(next.ContextHash)
	if err != nil {
		t.Fatal(err)
	}
	return string(doc)
}

func apWantHistory(t *testing.T, doc string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(doc, w) {
			t.Fatalf("history lacks %q:\n%s", w, doc)
		}
	}
}

// A later turn's history carries a change set's state and each path's own
// outcome: after a retry that conflicts on one path, applied and conflict
// paths appear as such, under the state conflict.
func TestApply_HistoryCarriesStateAndOutcomes(t *testing.T) {
	s, dir, first := apStaged(t)
	apHalf(t, s, dir, first.TurnID)
	if res, err := s.Engine.Apply(first.TurnID); err != nil || res.State != journal.ChangeSetConflict {
		t.Fatalf("retry = %+v, err %v", res, err)
	}
	doc := apHistory(t, s, dir, first)
	apWantHistory(t, doc, "\nconflict\n", "applied n1.txt\n", "applied n2.txt\n", "conflict n3.txt\n")
	if strings.Contains(doc, "not applied") {
		t.Fatalf("history shows a path as not applied after a full retry:\n%s", doc)
	}
}

// A set discarded after two of its three files were applied is discarded in
// history with two paths applied and the third not applied. The `changes` tab
// renders the same record, which internal/tui's changes and apply-form tests
// check against this wording.
func TestApply_DiscardAfterTwoOfThreeShowsOutcomes(t *testing.T) {
	s, dir, first := apStaged(t)
	cs := apChangeSet(t, s, first.TurnID)
	snapWrite(t, dir, "n1.txt", apContent("n1.txt"))
	snapWrite(t, dir, "n2.txt", apContent("n2.txt"))
	if err := s.Store.Tx(func(tx *journal.Tx) error {
		if err := tx.BeginApply(cs.ID, false); err != nil {
			return err
		}
		for _, name := range []string{"n1.txt", "n2.txt"} {
			if err := tx.RecordApplyFile(cs.ID, name, journal.PathApplied); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reply, err := s.Engine.Discard(first.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if reply.State != journal.ChangeSetDiscarded {
		t.Fatalf("discard state %q", reply.State)
	}
	apWantOutcomes(t, apWireOutcomes(reply.Paths), map[string]string{"n1.txt": "applied", "n2.txt": "applied", "n3.txt": "pending"})
	if got := apOutcomes(apChangeSet(t, s, first.TurnID).Paths); got["n3.txt"] != journal.PathPending {
		t.Fatalf("n3.txt outcome %q in the journal, want pending", got["n3.txt"])
	}

	doc := apHistory(t, s, dir, first)
	apWantHistory(t, doc, "\ndiscarded\n", "applied n1.txt\n", "applied n2.txt\n", "not applied n3.txt\n")
	apAbsent(t, dir, "n3.txt")
}

// Discard changes no file and deletes nothing: the set, each path's base and
// the staged content (the diff's source) are still in the journal.
func TestApply_DiscardKeepsJournalEvidence(t *testing.T) {
	s, dir, reply := apStaged(t)
	before := apChangeSet(t, s, reply.TurnID)
	tree := apTree(t, dir)
	if _, err := s.Engine.Discard(reply.TurnID); err != nil {
		t.Fatal(err)
	}
	if got := apTree(t, dir); got != tree {
		t.Fatalf("discard changed the workspace:\n%s\nwas\n%s", got, tree)
	}
	after := apChangeSet(t, s, reply.TurnID)
	if after.ID != before.ID || after.State != journal.ChangeSetDiscarded || len(after.Paths) != len(apFiles) {
		t.Fatalf("change set after discard = %+v, before %+v", after, before)
	}
	for i, p := range after.Paths {
		if p.Path != before.Paths[i].Path || p.Op != before.Paths[i].Op || p.BaseSHA256 != before.Paths[i].BaseSHA256 || p.NewSHA256 != before.Paths[i].NewSHA256 {
			t.Fatalf("path %d changed by discard: %+v, was %+v", i, p, before.Paths[i])
		}
		body, err := s.Store.Content(p.NewSHA256)
		if err != nil || string(body) != apContent(p.Path) {
			t.Fatalf("staged content of %s = %q, err %v", p.Path, body, err)
		}
	}
	// A discarded set cannot be applied.
	_, err := s.Engine.Apply(reply.TurnID)
	_ = apRefusal(t, err, wire.ErrorCodeNotAppliable)
	apAbsent(t, dir, "n1.txt")
}

// apIdentity names a file's inode, which changes when a file is replaced.
func apIdentity(info fs.FileInfo) string {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("#%d", st.Ino)
	}
	return ""
}
