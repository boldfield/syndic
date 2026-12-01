package acceptance

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const v6AttachPara = "V6Attachments"

func init() {
	cover(v6AttachPara, "paths of a bad form, duplicates, missing files, directories, FIFOs, symlinks, protected paths, oversized files, non-text files, a ninth attachment and a total over the limit are refused with the exact path and reason", "TestV6Attachments_Refusals")
	cover(v6AttachPara, "a file that grows past its limit while it is read is refused as too_large", "internal/engine.TestReadAttachmentsGrowingFile")
	cover(v6AttachPara, "a refused submit leaves no turn, conversation, taint, observation, attachment or content, and the same submission id is then admitted fresh", "TestV6Attachments_FailedSubmitLeavesNothing")
	cover(v6AttachPara, "an identical retry after the attachment is deleted replays the stored turn, and a differing list conflicts before any file is read", "TestV6Attachments_RetryAfterDeletionAndConflict")
	cover(v6AttachPara, "the author, reviewer, revision and re-review requests all carry the bytes admitted at submit after the live file changes", "TestV6Attachments_EveryRoleAndRevisionUsesStoredBases")
	cover(v6AttachPara, "read, staged edit and unstage of an attached path return the attached base, the staged bytes and the attached base again, for a reviewed preset and for solo", "TestV6Attachments_StageReadUnstageOverlay")
}

const (
	v6aStored = "STORED-BASE\n"
	v6aLive   = "LIVE-CHANGED\n"
	v6aStaged = "STAGED-EDIT\n"
)

// v6aRoster is the revision roster with a one-round revision loop, the
// protected pattern .env*, and read and write tools for the author of the
// review preset, read for reviewers and for solo (solo cannot write).
func v6aRoster() string {
	r := revRoster(1, 1)
	r = strings.Replace(r, "[presets.review]\nmode = \"review\"\n",
		"[presets.review]\nmode = \"review\"\ntools = [\"read\", \"write\"]\nreviewer_tools = [\"read\"]\n", 1)
	r = strings.Replace(r, "[presets.solo]\nmode = \"solo\"\n",
		"[presets.solo]\nmode = \"solo\"\ntools = [\"read\"]\n", 1)
	return r + "\n[tools]\nprotected_paths = [\".env*\"]\nmax_calls_per_turn = 30\nmax_reviewer_calls = 30\n"
}

// v6aToolFree is the roster of the tests that give no participant a tool.
func v6aToolFree() string {
	return revRoster(1, 1) + "\n[tools]\nprotected_paths = [\".env*\"]\n"
}

func v6aWorkspace(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		snapWrite(t, dir, name, body)
	}
	return dir
}

func v6aReq(id, preset, dir string, conv *string, paths ...string) wire.SubmitRequest {
	return wire.SubmitRequest{SubmissionID: id, Input: "question " + id, Preset: &preset, ConversationID: conv, Workspace: dir, Attachments: paths}
}

// v6aWire returns err as the engine's refusal.
func v6aWire(t *testing.T, err error) *wire.Error {
	t.Helper()
	we, ok := err.(*wire.Error)
	if !ok || we == nil {
		t.Fatalf("err = %v (%T), want a refusal", err, err)
	}
	return we
}

// v6aWantAttachment requires an attachment refusal naming exactly path and
// reason.
func v6aWantAttachment(t *testing.T, err error, path, reason string) {
	t.Helper()
	we := v6aWire(t, err)
	if we.Code != wire.ErrorCodeAttachment {
		t.Fatalf("refusal = %+v, want code attachment", we)
	}
	if we.Path == nil || *we.Path != path {
		t.Fatalf("refusal path = %v, want %q", we.Path, path)
	}
	if we.Reason == nil || *we.Reason != reason {
		t.Fatalf("refusal reason = %v, want %q", we.Reason, reason)
	}
	if we.TurnID != nil {
		t.Fatalf("refusal names turn %s", *we.TurnID)
	}
}

// v6aTables are the records an admitted attachment submit writes.
var v6aTables = []string{"turns", "conversations", "turn_attachments", "observations", "tool_content", "events"}

func v6aCounts(t *testing.T, h *enginetest.Harness) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, table := range v6aTables {
		var n int
		if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		out[table] = n
	}
	return out
}

func v6aWantCounts(t *testing.T, h *enginetest.Harness, want map[string]int, what string) {
	t.Helper()
	if got := v6aCounts(t, h); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s changed the journal: before %v, after %v", what, want, got)
	}
}

// v6aWaitEnd waits for the turn to end and returns its row.
func v6aWaitEnd(t *testing.T, h *enginetest.Harness, turnID string) *journal.TurnRow {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for {
		row, err := h.Store.GetTurn(turnID)
		if err != nil {
			t.Fatal(err)
		}
		if row.TerminalState != "" {
			return row
		}
		if time.Now().After(deadline) {
			t.Fatalf("turn %s never ended; states %v", turnID, h.TurnStates(turnID))
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func v6aSubmit(t *testing.T, h *enginetest.Harness, req wire.SubmitRequest) wire.SubmitReply {
	t.Helper()
	reply, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatalf("submit %s: %v", req.SubmissionID, err)
	}
	return reply
}

func v6aAtts(t *testing.T, h *enginetest.Harness, turnID string) []journal.Attachment {
	t.Helper()
	atts, err := h.Store.TurnAttachments(turnID)
	if err != nil {
		t.Fatal(err)
	}
	return atts
}

func v6aSoloHarness(t *testing.T, roster string, author ...fake.Step) *enginetest.Harness {
	t.Helper()
	return enginetest.New(t, roster, map[string][]fake.Step{"author": author, "reviewer": {snapApprove()}})
}

func TestV6Attachments_Refusals(t *testing.T) {
	t.Parallel()
	h := v6aSoloHarness(t, v6aToolFree(), enginetest.Reply("unused"))
	dir := v6aWorkspace(t, map[string]string{
		"ok.txt":     "fine\n",
		".env":       "SECRET=1\n",
		".envrc":     "SECRET=2\n",
		"big.txt":    strings.Repeat("a", engine.MaxAttachmentFileSize+1),
		"binary.bin": "\xff\xfe\x00bad",
	})
	outside := v6aWorkspace(t, map[string]string{"secret.txt": "outside\n"})
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	snapWrite(t, dir, "sub/in.txt", "inner\n")
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"link-out.txt": filepath.Join(outside, "secret.txt"),
		"link-in.txt":  filepath.Join(dir, "ok.txt"),
		"link-dir":     outside,
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	// Four files at the per-file limit are exactly 1 MiB; one more byte is over.
	for i := 0; i < 4; i++ {
		snapWrite(t, dir, fmt.Sprintf("t%d.txt", i), strings.Repeat("a", engine.MaxAttachmentFileSize))
	}
	snapWrite(t, dir, "e.txt", "x")
	var nine []string
	for i := 0; i < engine.MaxAttachments+1; i++ {
		name := fmt.Sprintf("n%d.txt", i)
		snapWrite(t, dir, name, "n")
		nine = append(nine, name)
	}

	cases := []struct {
		name         string
		paths        []string
		path, reason string
	}{
		{"empty path", []string{""}, "", "form"},
		{"absolute", []string{"/etc/passwd"}, "/etc/passwd", "form"},
		{"dot dot", []string{"sub/../ok.txt"}, "sub/../ok.txt", "form"},
		{"dot", []string{"./ok.txt"}, "./ok.txt", "form"},
		{"empty component", []string{"sub//in.txt"}, "sub//in.txt", "form"},
		{"trailing separator", []string{"sub/"}, "sub/", "form"},
		{"control character", []string{"ok.txt", "a\x01b"}, "a\x01b", "form"},
		{"newline", []string{"a\nb"}, "a\nb", "form"},
		{"invalid utf-8", []string{"\xff.txt"}, "\xff.txt", "form"},
		{"duplicate", []string{"ok.txt", "sub/in.txt", "ok.txt"}, "ok.txt", "duplicate"},
		{"not found", []string{"nope.txt"}, "nope.txt", "not_found"},
		{"component is a file", []string{"ok.txt/x"}, "ok.txt/x", "not_found"},
		{"directory", []string{"sub"}, "sub", "not_regular"},
		{"fifo", []string{"pipe"}, "pipe", "not_regular"},
		{"symlink out", []string{"link-out.txt"}, "link-out.txt", "outside"},
		{"symlink in", []string{"link-in.txt"}, "link-in.txt", "outside"},
		{"symlink component", []string{"link-dir/secret.txt"}, "link-dir/secret.txt", "outside"},
		{"protected", []string{".env"}, ".env", "protected"},
		{"protected pattern", []string{"ok.txt", ".envrc"}, ".envrc", "protected"},
		{"too large", []string{"ok.txt", "big.txt"}, "big.txt", "too_large"},
		{"not text", []string{"binary.bin"}, "binary.bin", "not_text"},
		{"total too large", []string{"t0.txt", "t1.txt", "t2.txt", "t3.txt", "e.txt"}, "e.txt", "total_too_large"},
	}
	before := v6aCounts(t, h)
	for i, tc := range cases {
		_, err := h.Engine.Submit(v6aReq(fmt.Sprintf("s%d", i), "solo", dir, nil, tc.paths...))
		t.Run(tc.name, func(t *testing.T) { v6aWantAttachment(t, err, tc.path, tc.reason) })
		v6aWantCounts(t, h, before, tc.name)
	}

	// A ninth path is a malformed request, not an attachment refusal.
	_, err := h.Engine.Submit(v6aReq("nine", "solo", dir, nil, nine...))
	we := v6aWire(t, err)
	if we.Code != wire.ErrorCodeBadRequest || we.Detail == nil || !strings.Contains(*we.Detail, "at most 8") {
		t.Fatalf("nine attachments: %+v, want bad_request at most 8", we)
	}
	if _, found, err := h.Store.FindSubmission("nine"); err != nil || found {
		t.Fatalf("nine attachments recorded a submission: %v, %v", found, err)
	}
	if _, err := h.Engine.Submit(v6aReq("eight", "solo", dir, nil, nine[:engine.MaxAttachments]...)); err != nil {
		t.Fatalf("eight attachments: %v", err)
	}
}

func TestV6Attachments_FailedSubmitLeavesNothing(t *testing.T) {
	t.Parallel()
	h := v6aSoloHarness(t, v6aToolFree(), enginetest.Reply("a1"), enginetest.Reply("a2"), enginetest.Reply("a3"))
	dir := v6aWorkspace(t, map[string]string{"ok.txt": "fine\n", "second.txt": "two\n", ".env": "SECRET\n"})

	clean := v6aSubmit(t, h, v6aReq("clean", "solo", dir, nil))
	v6aWaitEnd(t, h, clean.TurnID)
	conv := clean.ConversationID
	if row, err := h.Store.GetTurn(clean.TurnID); err != nil || row.FileTainted {
		t.Fatalf("clean turn: %+v, %v", row, err)
	}
	before := v6aCounts(t, h)
	calls := len(h.Adapters["author"].Calls())

	refused := []struct {
		id    string
		paths []string
	}{
		{"first", []string{"missing.txt"}},
		// Earlier files were already read when the third is refused.
		{"partway", []string{"ok.txt", "second.txt", ".env"}},
		{"partway-missing", []string{"ok.txt", "second.txt", "missing.txt"}},
	}
	for _, r := range refused {
		_, err := h.Engine.Submit(v6aReq(r.id, "solo", dir, &conv, r.paths...))
		if we := v6aWire(t, err); we.Code != wire.ErrorCodeAttachment {
			t.Fatalf("%s: %+v, want an attachment refusal", r.id, we)
		}
		if _, found, err := h.Store.FindSubmission(r.id); err != nil || found {
			t.Fatalf("%s recorded a submission: %v, %v", r.id, found, err)
		}
		v6aWantCounts(t, h, before, r.id)
	}
	if got := len(h.Adapters["author"].Calls()); got != calls {
		t.Fatalf("author calls = %d after refusals, want %d", got, calls)
	}
	if turns, err := h.Store.GetConversationTurns(conv); err != nil || len(turns) != 1 {
		t.Fatalf("conversation turns = %d, %v, want the one clean turn", len(turns), err)
	}

	// The same ids are admitted fresh with a valid list, not replayed or
	// rejected as a conflict, and the conversation was never tainted by the
	// failures: the turn that follows has no taint from them.
	fresh := v6aSubmit(t, h, v6aReq("partway", "solo", dir, &conv, "ok.txt", "second.txt"))
	if fresh.TurnID == clean.TurnID || fresh.ConversationID != conv {
		t.Fatalf("fresh submit = %+v, want a new turn in %s", fresh, conv)
	}
	v6aWaitEnd(t, h, fresh.TurnID)
	atts := v6aAtts(t, h, fresh.TurnID)
	if len(atts) != 2 || atts[0].Path != "ok.txt" || atts[1].Path != "second.txt" {
		t.Fatalf("stored attachments = %+v", atts)
	}
	if row, err := h.Store.GetTurn(fresh.TurnID); err != nil || !row.FileTainted {
		t.Fatalf("an admitted attachment turn must taint: %+v, %v", row, err)
	}
	for _, a := range atts {
		if body, err := h.Store.Content(a.SHA256); err != nil || len(body) == 0 {
			t.Fatalf("content of %s: %q, %v", a.Path, body, err)
		}
	}
}

func TestV6Attachments_RetryAfterDeletionAndConflict(t *testing.T) {
	t.Parallel()
	h := v6aSoloHarness(t, v6aToolFree(), enginetest.Reply("a1"), enginetest.Reply("unused"))
	dir := v6aWorkspace(t, map[string]string{"data.txt": v6aStored})
	req := v6aReq("s1", "solo", dir, nil, "data.txt")
	first := v6aSubmit(t, h, req)
	v6aWaitEnd(t, h, first.TurnID)
	calls := len(h.Adapters["author"].Calls())
	counts := v6aCounts(t, h)

	if err := os.Remove(filepath.Join(dir, "data.txt")); err != nil {
		t.Fatal(err)
	}
	again, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatalf("retry after deletion: %v", err)
	}
	if !reflect.DeepEqual(again, first) {
		t.Fatalf("replayed reply = %+v, want %+v", again, first)
	}
	if got := len(h.Adapters["author"].Calls()); got != calls {
		t.Fatalf("author calls = %d after the replay, want %d", got, calls)
	}
	v6aWantCounts(t, h, counts, "the replay")
	atts := v6aAtts(t, h, first.TurnID)
	if len(atts) != 1 || string(atts[0].Content) != v6aStored {
		t.Fatalf("stored attachments = %+v, want the original bytes", atts)
	}

	// A differing list is a conflict decided before any file is read: these
	// lists name files that do not exist, and the conflict still wins.
	for name, paths := range map[string][]string{
		"added":   {"data.txt", "missing.txt"},
		"removed": nil,
		"renamed": {"gone.txt"},
	} {
		_, err := h.Engine.Submit(v6aReq("s1", "solo", dir, nil, paths...))
		we := v6aWire(t, err)
		if we.Code != wire.ErrorCodeSubmissionConflict || we.TurnID == nil || *we.TurnID != first.TurnID {
			t.Fatalf("%s: %+v, want submission_conflict naming %s", name, we, first.TurnID)
		}
	}
	v6aWantCounts(t, h, counts, "the conflicts")
}

var v6aDelimRE = regexp.MustCompile(`BEGIN ([0-9a-f]{32}) attachment `)

// v6aBlock is the attachment block of a request, or "" when it has none; the
// random delimiter is replaced so blocks of different requests compare equal.
func v6aBlock(req transport.CompleteRequest) string {
	for _, m := range req.Messages {
		i := strings.Index(m.Content, prompt.AttachmentNote)
		if i < 0 {
			continue
		}
		rest := m.Content[i:]
		d := v6aDelimRE.FindStringSubmatch(rest)
		if d == nil {
			return rest
		}
		if end := strings.LastIndex(rest, "END "+d[1]+" attachment "); end >= 0 {
			if nl := strings.Index(rest[end:], "\n"); nl >= 0 {
				rest = rest[:end+nl+1]
			}
		}
		return strings.ReplaceAll(rest, d[1], "D")
	}
	return ""
}

func TestV6Attachments_EveryRoleAndRevisionUsesStoredBases(t *testing.T) {
	t.Parallel()
	dir := v6aWorkspace(t, map[string]string{"a.txt": "STORED-A\n", "b.txt": "STORED-B\n"})
	mutate := func() {
		snapWrite(t, dir, "a.txt", "LIVE-A\n")
		snapWrite(t, dir, "b.txt", "LIVE-B\n")
	}
	firstBlock := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		mutate() // the files change while the first review is in flight
		return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high", "e", "r", "r")
	})
	h := enginetest.New(t, v6aToolFree(), map[string][]fake.Step{
		"author": revAuthor(revAnswer, revRevised),
		"reviewer": revAcks(
			firstBlock,
			revV2(1, "approve", "", "", "b1 withdrawn"),
		),
	})
	reply := v6aSubmit(t, h, v6aReq("s1", "review", dir, nil, "b.txt", "a.txt"))
	row := v6aWaitEnd(t, h, reply.TurnID)
	if row.TerminalState != engine.StateApproved || row.TerminalReason != "all_approved" {
		t.Fatalf("turn ended %q %q, want approved all_approved; states %v", row.TerminalState, row.TerminalReason, h.TurnStates(reply.TurnID))
	}

	// One request of each kind: the author's first draft and its revision,
	// the first review and the re-review.
	type call struct{ who, phase string }
	seen := map[call]int{}
	var want string
	for _, who := range []string{"author", "reviewer"} {
		for _, c := range h.Adapters[who].Calls() {
			phase := c.Request.Envelope.Phase
			block := v6aBlock(c.Request)
			if block == "" {
				continue // terminal deliveries carry no attachments
			}
			seen[call{who, phase}]++
			if want == "" {
				want = block
			}
			if block != want {
				t.Fatalf("%s %s block differs from the first:\n%s\n---\n%s", who, phase, block, want)
			}
			for _, m := range c.Request.Messages {
				if strings.Contains(m.Content, "LIVE-A") || strings.Contains(m.Content, "LIVE-B") {
					t.Fatalf("%s %s request carries live file content", who, phase)
				}
			}
		}
	}
	if !strings.Contains(want, "STORED-A") || !strings.Contains(want, "STORED-B") {
		t.Fatalf("block lacks the admitted bytes: %q", want)
	}
	total := map[string]int{}
	for c, n := range seen {
		total[c.who] += n
	}
	if total["author"] != 2 || total["reviewer"] != 2 {
		t.Fatalf("requests with the block: %v, want 2 author (draft, revision) and 2 reviewer (review, re-review)", seen)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.txt")); !bytes.Equal(got, []byte("LIVE-A\n")) {
		t.Fatalf("the live file was not changed during the turn: %q", got)
	}
	if atts := v6aAtts(t, h, reply.TurnID); len(atts) != 2 || string(atts[0].Content) != "STORED-A\n" || string(atts[1].Content) != "STORED-B\n" {
		t.Fatalf("stored attachments = %+v", atts)
	}
}

func TestV6Attachments_StageReadUnstageOverlay(t *testing.T) {
	t.Parallel()
	t.Run("review", func(t *testing.T) {
		t.Parallel()
		dir := v6aWorkspace(t, map[string]string{"a.txt": v6aStored})
		h := enginetest.New(t, v6aRoster(), map[string][]fake.Step{
			"author": {
				// The live file changes before the first read; the read returns the base.
				snapStep(snapMutator(t, dir, "a.txt", v6aLive), snapRead("r0", "a.txt")),
				snapStep(nil, snapCall("w1", tools.NameWriteFile, "path", "a.txt", "content", v6aStaged), snapRead("r1", "a.txt")),
				snapStep(nil, snapCall("u1", tools.NameUnstage, "path", "a.txt"), snapRead("r2", "a.txt")),
				enginetest.Reply(snapAnswer),
			},
			"reviewer": {snapStep(nil, snapRead("rr", "a.txt")), snapApprove()},
		})
		reply := v6aSubmit(t, h, v6aReq("s1", "review", dir, nil, "a.txt"))
		v6aWaitEnd(t, h, reply.TurnID)

		res := snapResults(t, h, reply.TurnID, "author")
		snapWantBody(t, res, "r0", v6aStored)
		if r := res["w1"]; r.Status != journal.ToolCallExecuted || r.Code != "" {
			t.Fatalf("write_file = %+v", r)
		}
		snapWantBody(t, res, "r1", v6aStaged)
		if r := res["u1"]; r.Status != journal.ToolCallExecuted || r.Code != "" {
			t.Fatalf("unstage = %+v", r)
		}
		snapWantBody(t, res, "r2", v6aStored)
		// The author left nothing staged, so the reviewer reads the base.
		snapWantBody(t, snapResults(t, h, reply.TurnID, "reviewer"), "rr", v6aStored)
		v6aWantBase(t, h, reply.TurnID, dir)
	})
	t.Run("solo", func(t *testing.T) {
		t.Parallel()
		dir := v6aWorkspace(t, map[string]string{"a.txt": v6aStored})
		h := v6aSoloHarness(t, v6aRoster(),
			snapStep(snapMutator(t, dir, "a.txt", v6aLive), snapRead("r0", "a.txt")),
			enginetest.Reply(snapAnswer))
		reply := v6aSubmit(t, h, v6aReq("s1", "solo", dir, nil, "a.txt"))
		v6aWaitEnd(t, h, reply.TurnID)
		snapWantBody(t, snapResults(t, h, reply.TurnID, "author"), "r0", v6aStored)
		v6aWantBase(t, h, reply.TurnID, dir)
	})
}

// v6aWantBase checks the turn's record of a.txt is the attached base while
// the live file kept the change made during the turn.
func v6aWantBase(t *testing.T, h *enginetest.Harness, turnID, dir string) {
	t.Helper()
	if got := snapReadLive(t, dir, "a.txt"); got != v6aLive {
		t.Fatalf("live file = %q, want the live change %q untouched by staging", got, v6aLive)
	}
	atts := v6aAtts(t, h, turnID)
	if len(atts) != 1 || string(atts[0].Content) != v6aStored {
		t.Fatalf("stored attachments = %+v, want the attached base", atts)
	}
}
