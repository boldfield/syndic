package engine_test

import (
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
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
		t.Fatal("reading changed the hidden state")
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
			if _, err := h.Store.ChangeWorkspaceHidden(&ws, true, nil); err != nil {
				t.Fatal(err)
			}
			submitSolo(t, h, adopt)
			if isHidden(t, h, conv) {
				t.Fatal("hiding then submit left it hidden")
			}
		} else {
			submitSolo(t, h, adopt)
			if isHidden(t, h, conv) {
				t.Fatal("submit did not show it")
			}
			if _, err := h.Store.ChangeWorkspaceHidden(&ws, true, nil); err != nil {
				t.Fatal(err)
			}
			if !isHidden(t, h, conv) {
				t.Fatal("submit then hiding left it shown")
			}
		}
	}
}

// Two journals that differ only in conversation_hidden rows give the model
// the same context.
func TestHiddenStateDoesNotChangeContextHash(t *testing.T) {
	hashes := make([]string, 2)
	for i, hide := range []bool{false, true} {
		// Identifiers are part of the history a model sees, so both
		// journals draw the same ones.
		restore := journal.SetIDReaderForTest(&countingReader{})
		defer restore()
		h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
		conv := submitSolo(t, h, soloIn("s1", "q1", nil)).ConversationID
		if hide {
			mustHide(t, h, conv, true)
		}
		r := submitSolo(t, h, soloIn("s2", "q2", &conv))
		if err := h.DB.Conn().QueryRow(`SELECT context_hash FROM turns WHERE id = ?`, r.TurnID).Scan(&hashes[i]); err != nil {
			t.Fatal(err)
		}
	}
	if hashes[0] == "" || hashes[0] != hashes[1] {
		t.Fatalf("context hashes differ: %q vs %q", hashes[0], hashes[1])
	}
}

// countingReader yields the same endless byte sequence on every fresh value.
type countingReader struct{ n byte }

func (r *countingReader) Read(p []byte) (int, error) {
	for i := range p {
		r.n++
		p[i] = r.n
	}
	return len(p), nil
}
