package engine_test

import (
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const (
	seedRunSentence = "mysentenceaboutnothinginanyfile"
	seedRunQuote    = "quoted-line-from-the-file-0123456789-abcdef"
)

// dropAnswerCanaryTriggers lets a test change a row the engine wrote, to
// stand for a row the engine would never write.
func dropAnswerCanaryTriggers(t *testing.T, sh *searchHarness) {
	t.Helper()
	for _, trigger := range []string{"answer_canary_update_prevented", "answer_canary_delete_prevented"} {
		if _, err := sh.DB.Conn().Exec(`DROP TRIGGER ` + trigger); err != nil {
			t.Fatal(err)
		}
	}
}

func seedRunScripts() map[string][]fake.Step {
	return map[string][]fake.Step{"author": {
		toolStepWith(call("r0", tools.NameReadFile, `{"path":"notes.txt"}`)),
		enginetest.Reply(seedRunSentence + " " + seedRunQuote + " end"),
		// Turn 2: the quote is corpus (found bytes and kept run); the
		// sentence is not, when the row stands in for the answer.
		toolStepWith(fetchCall("b1", seedURL(fetchHost, seedRunQuote[3:19]))),
		toolStepWith(fetchCall("b2", seedURL(fetchHost, seedRunSentence[2:20]))), allowReply(),
		enginetest.Reply("second"),
	}}
}

// v27 delta section 5 and acceptance lines 12 to 13: a later turn seeds its
// corpus from an earlier file-tainted answer's kept runs and found bytes, not
// from the whole answer: 16 bytes of the quoted line are refused, 16 bytes of
// the model's own sentence are not.
func TestSeedHistoryCorpusUsesKeptRunsNotWholeAnswer(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedRunQuote + "\n"})
	sh := newFetchHarness(t, searchRoster(""), seedRunScripts(), okPage)
	first, err := sh.Engine.Submit(toolReq("s1", "web", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, first.TurnID, engine.StateSoloComplete, "solo_ok")
	second, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "again", Preset: sp("web"), Workspace: dir, ConversationID: &first.ConversationID})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, second.TurnID)
	wantCalls(t, calls, refused, [2]string{"executed", ""})
	wantCanaryAt(t, sh, calls, 0)
}

// v27 delta section 8: a turn with no row has its whole answer as corpus.
func TestSeedHistoryCorpusNoRowAddsWholeAnswer(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedRunQuote + "\n"})
	sh := newFetchHarness(t, searchRoster(""), seedRunScripts(), okPage)
	first, err := sh.Engine.Submit(toolReq("s1", "web", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, first.TurnID, engine.StateSoloComplete, "solo_ok")
	dropAnswerCanaryTriggers(t, sh)
	if _, err := sh.DB.Conn().Exec(`DELETE FROM answer_canary WHERE turn_id = ?`, first.TurnID); err != nil {
		t.Fatal(err)
	}
	second, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "again", Preset: sp("web"), Workspace: dir, ConversationID: &first.ConversationID})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, second.TurnID)
	wantCalls(t, calls, refused, refused)
	wantCanaryAt(t, sh, calls, 0, 1)
}

// A row that cannot be read, or a run beyond the answer, is no row.
func TestSeedHistoryCorpusUnreadableRowAddsWholeAnswer(t *testing.T) {
	for name, runs := range map[string]string{"malformed": `{`, "beyond answer": `[[0,9999]]`} {
		t.Run(name, func(t *testing.T) {
			dir := workspaceWith(t, map[string]string{"notes.txt": seedRunQuote + "\n"})
			sh := newFetchHarness(t, searchRoster(""), seedRunScripts(), okPage)
			first, err := sh.Engine.Submit(toolReq("s1", "web", dir))
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, sh.Harness, first.TurnID, engine.StateSoloComplete, "solo_ok")
			dropAnswerCanaryTriggers(t, sh)
			if _, err := sh.DB.Conn().Exec(`UPDATE answer_canary SET runs = ? WHERE turn_id = ?`, runs, first.TurnID); err != nil {
				t.Fatal(err)
			}
			second, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "again", Preset: sp("web"), Workspace: dir, ConversationID: &first.ConversationID})
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
			calls := toolCalls(t, sh.Harness, second.TurnID)
			wantCalls(t, calls, refused, refused)
		})
	}
}
