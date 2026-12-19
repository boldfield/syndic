package engine_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// turnSandboxColumns reads the two columns a submit records.
func turnSandboxColumns(t *testing.T, h *enginetest.Harness, turnID string) (state string, notApplied bool) {
	t.Helper()
	var s *string
	var n *bool
	if err := h.DB.Conn().QueryRow(`SELECT sandbox_state, opt_out_not_applied FROM turns WHERE id = ?`, turnID).Scan(&s, &n); err != nil {
		t.Fatal(err)
	}
	if s != nil {
		state = *s
	}
	return state, n != nil && *n
}

// Section 4's table at submit, lines 9 and 27a: each row's recorded state, the
// reply's members, and no row written for the stored opt-out.
func TestSubmitRecordsSandboxStateByTheTable(t *testing.T) {
	const noneKeyFalse = "\n[tools.exec]\nsandbox = \"none\"\nconversation_opt_out = false\n"
	for _, tc := range []struct {
		name       string
		tail       string
		optOut     bool
		state      string
		reply      string
		notApplied bool
	}{
		{"required, key absent, no opt-out", "", false, "required", "", false},
		{"required, key true, no opt-out", keyTrue, false, "required", "", false},
		{"required, key true, opt-out", keyTrue, true, "none", "none", false},
		{"required, key false, opt-out", keyFalse, true, "required", "", true},
		{"required, key absent, opt-out", "", true, "required", "", true},
		{"none, key absent", "\n[tools.exec]\nsandbox = \"none\"\n", false, "none", "none", false},
		{"none, key true, opt-out", noneKey, true, "none", "none", false},
		{"none, key false, opt-out", noneKeyFalse, true, "none", "none", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, enginetest.RosterTOML+tc.tail, soloScriptN("a1"))
			conv := newConv(t, h.Engine, "c")
			if tc.optOut {
				// Stored under a roster that permits it, then read under the
				// roster being tested, on the same journal.
				first := enginetest.New(t, enginetest.RosterTOML+keyTrue, nil)
				conv = newConv(t, first.Engine, "c2")
				if _, err := first.Engine.ConversationSandbox(sandboxSet(conv, true)); err != nil {
					t.Fatal(err)
				}
				first.Crash()
				h = enginetest.New(t, enginetest.RosterTOML+tc.tail, soloScriptN("a1"), enginetest.OnJournalOf(first))
			}
			rowsBefore, _ := sandboxRows(t, h)
			reply := submitSolo(t, h, soloIn("s1", "q", &conv))
			state, notApplied := turnSandboxColumns(t, h, reply.TurnID)
			if state != tc.state || notApplied != tc.notApplied {
				t.Fatalf("recorded %q %v, want %q %v", state, notApplied, tc.state, tc.notApplied)
			}
			if reply.Sandbox != tc.reply || reply.OptOutNotApplied != tc.notApplied {
				t.Fatalf("reply members %q %v, want %q %v", reply.Sandbox, reply.OptOutNotApplied, tc.reply, tc.notApplied)
			}
			if rowsAfter, _ := sandboxRows(t, h); rowsAfter != rowsBefore {
				t.Fatalf("conversation_sandbox rows %d -> %d", rowsBefore, rowsAfter)
			}
			raw, err := json.Marshal(reply)
			if err != nil {
				t.Fatal(err)
			}
			var members map[string]any
			if err := json.Unmarshal(raw, &members); err != nil {
				t.Fatal(err)
			}
			_, hasSandbox := members["sandbox"]
			_, hasNotApplied := members["opt_out_not_applied"]
			if hasSandbox != (tc.reply != "") || hasNotApplied != tc.notApplied {
				t.Fatalf("encoded reply %s", raw)
			}
		})
	}
}

// A conversation the submit creates has no opt-out; a replay reads the turn's
// columns, not the present roster or opt-out (lines 9a and 10).
func TestSubmitReplayReadsTheTurnsColumnsOnly(t *testing.T) {
	first := enginetest.New(t, enginetest.RosterTOML+keyTrue, soloScriptN("a1", "a2"))
	created := submitSolo(t, first, soloIn("s0", "q", nil))
	if state, _ := turnSandboxColumns(t, first, created.TurnID); state != "required" || created.Sandbox != "" {
		t.Fatalf("a created conversation recorded %q with member %q", state, created.Sandbox)
	}
	conv := created.ConversationID
	if _, err := first.Engine.ConversationSandbox(sandboxSet(conv, true)); err != nil {
		t.Fatal(err)
	}
	none := submitSolo(t, first, soloIn("s1", "q", &conv))
	if none.Sandbox != "none" || none.OptOutNotApplied {
		t.Fatalf("reply = %+v", none)
	}
	first.Crash()

	// The key withdrawn: the replay of the none turn says none, no more.
	second := enginetest.New(t, enginetest.RosterTOML+keyFalse, soloScriptN("a1"), enginetest.OnJournalOf(first))
	replay, err := second.Engine.Submit(soloIn("s1", "q", &conv))
	if err != nil {
		t.Fatal(err)
	}
	if replay.Sandbox != "none" || replay.OptOutNotApplied {
		t.Fatalf("replay after the key was withdrawn = %+v", replay)
	}
	// A new submit is admitted required, says so, and leaves the opt-out.
	notApplied := submitSolo(t, second, soloIn("s2", "q", &conv))
	if notApplied.Sandbox != "" || !notApplied.OptOutNotApplied {
		t.Fatalf("reply = %+v", notApplied)
	}
	if st, err := second.Engine.ConversationSandbox(sandboxRead(conv)); err != nil || !st.OptOut {
		t.Fatalf("stored opt-out = %+v, %v", st, err)
	}
	second.Crash()

	// The key restored: the replay keeps the member, and the next turn is none.
	third := enginetest.New(t, enginetest.RosterTOML+keyTrue, soloScriptN("a1"), enginetest.OnJournalOf(second))
	replay, err = third.Engine.Submit(soloIn("s2", "q", &conv))
	if err != nil {
		t.Fatal(err)
	}
	if replay.Sandbox != "" || !replay.OptOutNotApplied {
		t.Fatalf("replay after the key was restored = %+v", replay)
	}
	next := submitSolo(t, third, soloIn("s3", "q", &conv))
	if next.Sandbox != "none" || next.OptOutNotApplied {
		t.Fatalf("next turn = %+v", next)
	}
}

// Line 9b: a turn from before the migration, admitted under "none", replays
// with no sandbox member, while its derived state is none.
func TestSubmitReplayOfATurnFromBeforeTheMigration(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML+"\n[tools.exec]\nsandbox = \"none\"\n", soloScriptN("a1"))
	reply := submitSolo(t, h, soloReq("s1"))
	if reply.Sandbox != "none" {
		t.Fatalf("reply = %+v", reply)
	}
	conn := h.DB.Conn()
	// The columns are immutable once written; a turn from before the migration
	// is what the triggers do not apply to, so they are dropped for the setup.
	for _, trigger := range []string{"turns_sandbox_state_immutable", "turns_opt_out_not_applied_immutable", "runs_manifest_immutable"} {
		if _, err := conn.Exec(`DROP TRIGGER ` + trigger); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.Exec(`UPDATE turns SET sandbox_state = NULL, opt_out_not_applied = NULL WHERE id = ?`, reply.TurnID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE runs SET manifest = ? WHERE id = (SELECT run_id FROM turns WHERE id = ?)`, manifestExecSandboxNone, reply.TurnID); err != nil {
		t.Fatal(err)
	}
	replay, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	if replay.Sandbox != "" || replay.OptOutNotApplied {
		t.Fatalf("replay = %+v", replay)
	}
	row, err := h.Store.GetTurn(reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if got := engine.SandboxStateOfTurn(h.Store, row); got != "none" {
		t.Fatalf("derived state = %q", got)
	}
}

// Toward line 27: under required with the key absent no reply gains a member.
func TestSubmitRepliesGainNothingUnderRequiredKeyAbsent(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1"))
	reply := submitSolo(t, h, soloReq("s1"))
	raw, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"sandbox", "opt_out_not_applied"} {
		if _, ok := members[k]; ok {
			t.Fatalf("reply %s has %s", raw, k)
		}
	}
}

// Line 16: a selected submit records the state at the submit and says it in
// its reply beside the four members; its replay says the same.
func TestSelectedSubmitRecordsAndRepliesTheSandboxState(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", noneKey), reviewedScripts())
	reply, err := h.Engine.Submit(selectReq("s1", "pick"))
	if err != nil {
		t.Fatal(err)
	}
	if reply.State != wire.StateSelecting || reply.Sandbox != "none" || reply.OptOutNotApplied {
		t.Fatalf("reply = %+v", reply)
	}
	if state, _ := turnSandboxColumns(t, h, reply.TurnID); state != journal.TurnSandboxNone {
		t.Fatalf("recorded %q", state)
	}
	raw, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	var back wire.SubmitReply
	if err := json.Unmarshal(raw, &back); err != nil || !reflect.DeepEqual(back, reply) {
		t.Fatalf("round trip %s = %+v, %v", raw, back, err)
	}
	replay, err := h.Engine.Submit(selectReq("s1", "pick"))
	if err != nil || !reflect.DeepEqual(replay, reply) {
		t.Fatalf("replay = %+v, %v", replay, err)
	}

	plain := enginetest.New(t, selectorRoster("", ""), reviewedScripts())
	reply, err = plain.Engine.Submit(selectReq("s1", "pick"))
	if err != nil {
		t.Fatal(err)
	}
	if reply.Sandbox != "" || reply.OptOutNotApplied {
		t.Fatalf("reply under required = %+v", reply)
	}
}

// Line 6: a set and a submit to one conversation are ordered by the engine's
// lock. A set before the submit is what the turn records; a set arriving while
// the turn is open is busy and the turn keeps what it found.
func TestSandboxSetAndSubmitAreOrdered(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML+keyTrue, soloScriptN("a1", "a2"))
	conv := newConv(t, h.Engine, "c")
	if _, err := h.Engine.ConversationSandbox(sandboxSet(conv, true)); err != nil {
		t.Fatal(err)
	}
	release := h.Hold("author")
	open, err := h.Engine.Submit(soloIn("s1", "q", &conv))
	if err != nil {
		t.Fatal(err)
	}
	if open.Sandbox != "none" {
		t.Fatalf("reply = %+v", open)
	}
	h.WaitTurnState(open.TurnID, engine.StateAuthorDispatched)
	_ = wantRefusal(t, func() error { _, err := h.Engine.ConversationSandbox(sandboxSet(conv, false)); return err }(), wire.ErrorCodeBusy)
	release()
	wantEnd(t, h, open.TurnID, engine.StateSoloComplete, "solo_ok")
	if state, _ := turnSandboxColumns(t, h, open.TurnID); state != "none" {
		t.Fatalf("recorded %q", state)
	}

	// A set after the turn ended takes effect for the next turn only.
	if _, err := h.Engine.ConversationSandbox(sandboxSet(conv, false)); err != nil {
		t.Fatal(err)
	}
	next := submitSolo(t, h, soloIn("s2", "q", &conv))
	if next.Sandbox != "" {
		t.Fatalf("next = %+v", next)
	}
	if state, _ := turnSandboxColumns(t, h, open.TurnID); state != "none" {
		t.Fatalf("the first turn's record changed to %q", state)
	}
}
