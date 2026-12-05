package acceptance

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// A client that does not know the members the v18 delta adds to a tool result
// attaches, follows a turn with tool calls and reads its record. The decoder
// here is the shape of a client from before the delta: it names the members
// the tool result carried then and ignores the rest.
func TestV18_ClientWithoutTheNewMembersAttachesAndRunsATurn(t *testing.T) {
	t.Parallel()
	s := newSuite(t, tlRoster(0, 3, 3, `"read"`, ""), map[string][]fake.Step{
		"author": tlAcks(
			tlStep(tlNote, tlRead("a1", "a.txt"), tlRead("a2", "b.txt")),
			enginetest.Reply(tlAnswer),
		),
		"reviewer": tlAcks(tlApprove()),
	})
	c := s.Dial(t)
	turnID, turn := s.tlRun(t, c, "s1", tlWorkspace(t))
	wantTurn(t, turn, engine.StateApproved, "all_approved")

	type oldToolResult struct {
		ResultID  string `json:"result_id"`
		CallID    string `json:"call_id"`
		Status    string `json:"status"`
		ByteLen   int64  `json:"byte_len"`
		ErrorCode string `json:"error_code"`
	}
	results := 0
	for _, ev := range s.Events() {
		if ev.Kind != wire.EventKindToolResult {
			continue
		}
		results++
		var members map[string]json.RawMessage
		if err := json.Unmarshal(ev.Body, &members); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"entered", "result_limit", "limit_source"} {
			if _, ok := members[k]; !ok {
				t.Errorf("tool_result event %d lacks %q: %s", ev.Seq, k, ev.Body)
			}
		}
		var old oldToolResult
		if err := json.Unmarshal(ev.Body, &old); err != nil || old.CallID == "" || old.Status != "executed" {
			t.Errorf("tool_result event %d, as a client without the members reads it: %+v, %v", ev.Seq, old, err)
		}
	}
	if results != 2 {
		t.Fatalf("%d tool_result events, want 2", results)
	}
	got := s.Turn(t, c, turnID)
	if got.State != engine.StateApproved {
		t.Errorf("turn reply %+v", got)
	}
	// The reply to a turn request is what it was: it names none of the members.
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"entered", "result_limit", "limit_source", "max_output_bytes_effective"} {
		if bytes.Contains(raw, []byte(`"`+k+`"`)) {
			t.Errorf("the turn reply names %q: %s", k, raw)
		}
	}
}

// A journal written before the delta, with tool results in it, is replayed
// and its turn read without the new members: the rows are rewritten as the
// previous release wrote them (the append-only triggers dropped for the
// rewrite, which no engine does), and a client attaching afterwards is sent
// every event from the start and reads the turn.
func TestV18_JournalWrittenBeforeTheDeltaReplaysAndItsTurnReads(t *testing.T) {
	t.Parallel()
	s := newSuite(t, tlRoster(0, 3, 3, `"read"`, ""), map[string][]fake.Step{
		"author": tlAcks(
			tlStep(tlNote, tlRead("a1", "a.txt")),
			enginetest.Reply(tlAnswer),
		),
		"reviewer": tlAcks(tlApprove()),
	})
	c := s.Dial(t)
	turnID, _ := s.tlRun(t, c, "s1", tlWorkspace(t))

	conn := s.DB.Conn()
	for _, stmt := range []string{
		`DROP TRIGGER tool_results_update_prevented`,
		`DROP TRIGGER events_update_prevented`,
		`UPDATE tool_results SET entered = NULL, result_limit = NULL, limit_source = NULL`,
		`UPDATE events SET data = json_remove(data, '$.entered', '$.result_limit', '$.limit_source') WHERE event_type = 'tool_result'`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	late := s.Dial(t)
	if _, err := late.Subscribe(s.ctx(), 0); err != nil {
		t.Fatal(err)
	}
	results := 0
	for results < 1 {
		frame, err := late.NextEvent(s.ctx())
		if err != nil {
			t.Fatalf("replaying the journal: %v", err)
		}
		if frame.Kind != wire.EventKindToolResult {
			continue
		}
		results++
		var members map[string]json.RawMessage
		if err := json.Unmarshal(frame.Body, &members); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"entered", "result_limit", "limit_source"} {
			if _, ok := members[k]; ok {
				t.Errorf("a replayed tool_result of the old journal carries %q: %s", k, frame.Body)
			}
		}
	}
	reply := s.Turn(t, late, turnID)
	if reply.State != engine.StateApproved {
		t.Errorf("the old journal's turn reads %q, want approved", reply.State)
	}
	calls, err := s.Store.ToolCallsByTurn(turnID, "author")
	if err != nil || len(calls) != 1 || calls[0].Result == nil || calls[0].Result.Entered != nil || calls[0].Result.ResultLimit != nil || calls[0].Result.LimitSource != nil {
		t.Errorf("the old row reads back as %+v, %v", calls, err)
	}
}

// v18LedgerLines is the number of acceptance lines in section 9 of the v18
// delta: its bullets.
const v18LedgerLines = 49

// TestV18LedgerNamesExist keeps docs/acceptance/v18.md honest: it has one row
// for every line of section 9 of the v18 delta, in order, quoting the line
// verbatim; every row not marked open names tests, and every test a row names
// exists.
func TestV18LedgerNamesExist(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := moduleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v18-delta-tool-room.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 9. Acceptance"):]
	section = section[:strings.Index(section, "\n## 10.")]
	var lines []string
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "- ") {
			lines = append(lines, strings.TrimPrefix(l, "- "))
		}
	}
	if len(lines) != v18LedgerLines {
		t.Fatalf("section 9 has %d lines, want %d: the ledger must be revised with it", len(lines), v18LedgerLines)
	}

	ledger, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v18.md"))
	if err != nil {
		t.Fatal(err)
	}
	cache := map[string]map[string]bool{}
	ref := regexp.MustCompile("`((?:cmd|internal)/[a-z/]+)\\.(Test[A-Za-z0-9_]+)`")
	rows := 0
	for _, line := range strings.Split(string(ledger), "\n") {
		if !strings.HasPrefix(line, "| ") {
			continue
		}
		cells := strings.SplitN(strings.TrimSuffix(strings.TrimPrefix(line, "| "), " |"), " | ", 2)
		if len(cells) != 2 || cells[0] == "Line" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		rows++
		if rows <= len(lines) && cells[0] != lines[rows-1] {
			t.Errorf("row %d does not quote line %d of section 9 verbatim:\n got %q\nwant %q", rows, rows, cells[0], lines[rows-1])
		}
		found := ref.FindAllStringSubmatch(cells[1], -1)
		if len(found) == 0 && !strings.HasPrefix(cells[1], "Open:") {
			t.Errorf("row %d names no test and is not open", rows)
		}
		for _, m := range found {
			dir := m[1]
			if cache[dir] == nil {
				cache[dir] = v16TestFuncs(t, filepath.Join(root, filepath.FromSlash(dir)))
			}
			if !cache[dir][m[2]] {
				t.Errorf("row %d: %s has no test %s", rows, dir, m[2])
			}
		}
	}
	if rows != len(lines) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(lines))
	}
}
