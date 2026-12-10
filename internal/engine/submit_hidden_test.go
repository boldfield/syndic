package engine_test

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

func hiddenRowCount(t *testing.T, h *enginetest.Harness) int {
	t.Helper()
	var n int
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM conversation_hidden`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func mustHide(t *testing.T, h *enginetest.Harness, id string, hidden bool) {
	t.Helper()
	if _, err := h.Store.ChangeConversationHidden(id, hidden, nil); err != nil {
		t.Fatal(err)
	}
}

func isHidden(t *testing.T, h *enginetest.Harness, id string) bool {
	t.Helper()
	got, err := h.Store.ConversationHidden(id)
	if err != nil {
		t.Fatal(err)
	}
	return got.Hidden
}

// v22 section 6, "A submit": newly admitted to a hidden conversation, it
// leaves it not hidden with one new row.
func TestSubmitShowsHiddenConversationAgain(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2", "a3"))
	first := submitSolo(t, h, soloIn("s1", "q1", nil))
	conv := first.ConversationID
	if n := hiddenRowCount(t, h); n != 0 {
		t.Fatalf("creating submit stored %d rows", n)
	}
	mustHide(t, h, conv, true)
	// Opening, reading and naming leave it hidden.
	if _, err := h.Store.GetConversation(conv); err != nil {
		t.Fatal(err)
	}
	if !isHidden(t, h, conv) || hiddenRowCount(t, h) != 1 {
		t.Fatal("opening changed the hidden state")
	}
	if _, err := h.Store.GetConversationTurns(conv); err != nil {
		t.Fatal(err)
	}
	if !isHidden(t, h, conv) || hiddenRowCount(t, h) != 1 {
		t.Fatal("reading changed the hidden state")
	}
	name := "renamed"
	if _, err := h.Store.ChangeConversationName(conv, &name, nil); err != nil {
		t.Fatal(err)
	}
	if !isHidden(t, h, conv) || hiddenRowCount(t, h) != 1 {
		t.Fatal("naming changed the hidden state")
	}
	submitSolo(t, h, soloIn("s2", "q2", &conv))
	if isHidden(t, h, conv) || hiddenRowCount(t, h) != 2 {
		t.Fatalf("hidden = %v, rows = %d", isHidden(t, h, conv), hiddenRowCount(t, h))
	}
	// A conversation that is not hidden gets no row.
	submitSolo(t, h, soloIn("s3", "q3", &conv))
	if n := hiddenRowCount(t, h); n != 2 {
		t.Fatalf("rows = %d", n)
	}
}

func TestSubmitFaultInAdmissionLeavesConversationHidden(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
	conv := submitSolo(t, h, soloIn("s1", "q1", nil)).ConversationID
	mustHide(t, h, conv, true)
	if _, err := h.DB.Conn().Exec(`CREATE TRIGGER fail_show BEFORE INSERT ON conversation_hidden
		BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Engine.Submit(soloIn("s2", "q2", &conv)); err == nil {
		t.Fatal("submit succeeded despite the fault")
	}
	if !isHidden(t, h, conv) || hiddenRowCount(t, h) != 1 || turnCount(t, h, conv) != 1 {
		t.Fatal("fault left a row or a turn")
	}
}

func TestRefusedSubmitLeavesConversationHidden(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1"))
	req := soloIn("s1", "q1", nil)
	req.Workspace = "/work/a"
	conv := submitSolo(t, h, req).ConversationID
	mustHide(t, h, conv, true)
	bad := soloIn("s2", "q2", &conv)
	bad.Workspace = "/work/b"
	_, err := h.Engine.Submit(bad)
	_ = wantRefusal(t, err, wire.ErrorCodeWorkspaceMismatch)
	if !isHidden(t, h, conv) || hiddenRowCount(t, h) != 1 {
		t.Fatal("refused submit changed the hidden state")
	}
}

func TestReplayedSubmitDoesNotShowConversation(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1"))
	req := soloIn("s1", "q1", nil)
	first := submitSolo(t, h, req)
	mustHide(t, h, first.ConversationID, true)
	again, err := h.Engine.Submit(req)
	if err != nil || again.TurnID != first.TurnID {
		t.Fatalf("replay = %+v, %v", again, err)
	}
	if !isHidden(t, h, first.ConversationID) || hiddenRowCount(t, h) != 1 {
		t.Fatal("replay changed the hidden state")
	}
}

// A hiding of the workspace and an admission that adopts it, in each order of
// commit.
func TestSubmitAdoptionAndShowingAreOneTransaction(t *testing.T) {
	for _, hideFirst := range []bool{true, false} {
		h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
		conv := submitSolo(t, h, soloIn("s1", "q1", nil)).ConversationID
		mustHide(t, h, conv, true)
		ws := "/work/a"
		adopt := soloIn("s2", "q2", &conv)
		adopt.Workspace = ws
		if hideFirst {
			// The hiding commits first: it does not touch the conversation.
			change, err := h.Store.ChangeWorkspaceHidden(&ws, true, nil)
			if err != nil {
				t.Fatal(err)
			}
			if change.Changed != 0 || hiddenRowCount(t, h) != 1 || !isHidden(t, h, conv) {
				t.Fatalf("hiding first touched the conversation: %+v, rows %d", change, hiddenRowCount(t, h))
			}
			submitSolo(t, h, adopt)
			if isHidden(t, h, conv) || hiddenRowCount(t, h) != 2 {
				t.Fatal("hiding then submit left it hidden")
			}
		} else {
			submitSolo(t, h, adopt)
			if isHidden(t, h, conv) {
				t.Fatal("submit did not show it")
			}
			change, err := h.Store.ChangeWorkspaceHidden(&ws, true, nil)
			if err != nil {
				t.Fatal(err)
			}
			if change.Changed != 1 {
				t.Fatalf("hiding after the submit counted %d conversations", change.Changed)
			}
			if !isHidden(t, h, conv) {
				t.Fatal("submit then hiding left it shown")
			}
		}
		row, err := h.Store.GetConversation(conv)
		if err != nil {
			t.Fatal(err)
		}
		if row.Workspace == nil || *row.Workspace != ws {
			t.Fatalf("conversation did not adopt %s: %v", ws, row.Workspace)
		}
	}
}

// A hiding of the conversation and an admitted submit, in each order of commit.
func TestSubmitAndConversationHidingInEachOrder(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
	conv := submitSolo(t, h, soloIn("s1", "q1", nil)).ConversationID
	// The hiding commits first: the submit then shows it.
	mustHide(t, h, conv, true)
	submitSolo(t, h, soloIn("s2", "q2", &conv))
	if isHidden(t, h, conv) {
		t.Fatal("hide then submit left it hidden")
	}
	// The submit commits first: the hiding then leaves it hidden.
	h = enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
	conv = submitSolo(t, h, soloIn("s1", "q1", nil)).ConversationID
	submitSolo(t, h, soloIn("s2", "q2", &conv))
	mustHide(t, h, conv, true)
	if !isHidden(t, h, conv) {
		t.Fatal("submit then hide left it shown")
	}
}

// modelView is everything a participant receives or the journal derives from
// it for two review turns that read a file, with the rows of
// conversation_hidden left out: the requests, the candidates, the tool calls
// and their results, the verdicts, the review records, the history document,
// the run's manifest and every stored hash.
func modelView(t *testing.T, rosterDir, workspace string, hide bool) string {
	t.Helper()
	// Identifiers are part of the history a model sees, so both journals
	// draw the same ones.
	restore := journal.SetIDReaderForTest(&countingReader{})
	defer restore()
	scripts := map[string][]fake.Step{
		"author":   {toolStepWith(readCall("c1")), enginetest.Reply(authorText), toolStepWith(readCall("c2")), enginetest.Reply(authorText)},
		"reviewer": {approveStep(), approveStep()},
	}
	h := enginetest.New(t, toolRoster("1"), scripts, enginetest.WithRand(&countingReader{}), enginetest.WithRosterDir(rosterDir))
	first, err := h.Engine.Submit(toolReq("s1", "readreview", workspace))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, first.TurnID, engine.StateApproved, "all_approved")
	conv := first.ConversationID
	if hide {
		mustHide(t, h, conv, true)
	}
	req := toolReq("s2", "readreview", workspace)
	req.ConversationID = &conv
	second, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, second.TurnID, engine.StateApproved, "all_approved")
	// The tool calls of both turns have their results before they are read.
	toolCalls(t, h, first.TurnID)
	toolCalls(t, h, second.TurnID)

	var out strings.Builder
	for _, id := range []string{"author", "reviewer"} {
		for _, c := range h.Adapters[id].Calls() {
			b, err := json.Marshal([]any{c.Request.Messages, c.Request.Tools, c.Request.Envelope})
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&out, "%s request %s\n", id, b)
		}
	}
	tables := []string{
		"turns", "messages", "attempts", "candidates", "history_documents", "runs",
		"tool_calls", "tool_results", "tool_content",
		"verdicts", "verdict_evidence", "verdict_tool_results", "verdict_observations",
		"review_records", "review_content",
	}
	for _, table := range tables {
		probe, err := h.DB.Conn().Query(`SELECT * FROM ` + table + ` LIMIT 0`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := probe.Columns()
		_ = probe.Close()
		order := make([]string, len(cols))
		for i := range cols {
			order[i] = fmt.Sprint(i + 1)
		}
		rows, err := h.DB.Conn().Query(`SELECT * FROM ` + table + ` ORDER BY ` + strings.Join(order, ","))
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for rows.Next() {
			n++
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for i, v := range vals {
				// Wall-clock stamps are not what a model receives.
				if strings.HasSuffix(cols[i], "_at") {
					continue
				}
				if b, ok := v.([]byte); ok {
					v = string(b)
				}
				fmt.Fprintf(&out, "%s.%s=%v\n", table, cols[i], v)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
		fmt.Fprintf(&out, "%s rows=%d\n", table, n)
	}
	return out.String()
}

// Two journals that differ only in conversation_hidden rows give the model
// the same bytes, candidates, history document, manifest, hashes and outcome.
func TestHiddenStateDoesNotChangeWhatAModelReceives(t *testing.T) {
	dir := t.TempDir() // the manifest records the roster path
	ws := workspaceDir(t)
	plain, hidden := modelView(t, dir, ws, false), modelView(t, dir, ws, true)
	for _, want := range []string{"context_hash=", "runs.manifest=", "runs.manifest_hash=", "hello from a", "tool_results rows=2", "verdicts rows=2", "review_records rows="} {
		if !strings.Contains(plain, want) {
			t.Fatalf("the view lacks %q:\n%s", want, plain)
		}
	}
	if plain != hidden {
		pl, hl := strings.Split(plain, "\n"), strings.Split(hidden, "\n")
		for i := 0; i < len(pl) && i < len(hl); i++ {
			if pl[i] != hl[i] {
				j := 0
				for j < len(pl[i]) && j < len(hl[i]) && pl[i][j] == hl[i][j] {
					j++
				}
				t.Fatalf("a hidden conversation changed what a model receives, line %d at byte %d:\nshown:  %.200s\nhidden: %.200s", i, j, pl[i][j:], hl[i][j:])
			}
		}
		t.Fatalf("views differ in length: %d vs %d lines", len(pl), len(hl))
	}
}

// countingReader yields the same endless, non-repeating byte sequence on
// every fresh value.
type countingReader struct {
	n   uint64
	buf []byte
}

func (r *countingReader) Read(p []byte) (int, error) {
	for i := range p {
		if len(r.buf) == 0 {
			r.n++
			sum := sha256.Sum256(binary.BigEndian.AppendUint64(nil, r.n))
			r.buf = sum[:]
		}
		p[i], r.buf = r.buf[0], r.buf[1:]
	}
	return len(p), nil
}
