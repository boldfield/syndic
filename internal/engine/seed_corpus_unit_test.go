package engine

import (
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
)

// seedCorpusTurn is a file-tainted solo turn of a journal, with the row given
// (none when row is nil), answering answer and holding one effect.
func seedCorpusTurn(t *testing.T, store *journal.Store, row *journal.AnswerCanary, answer string, effect history.Effect) history.Turn {
	t.Helper()
	runID, _, err := store.CreateRun([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.CreateTurn(runID, "solo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if row != nil {
		if err := store.Tx(func(tx *journal.Tx) error { return tx.WriteAnswerCanary(id, *row, time.Now()) }); err != nil {
			t.Fatal(err)
		}
	}
	return history.Turn{
		ID: id, State: "solo_complete", Input: []byte("question"), Answer: []byte(answer), Label: "unreviewed (solo)",
		EffectsState: "applied", Effects: []history.Effect{effect},
	}
}

func openSeedJournal(t *testing.T) *journal.DB {
	t.Helper()
	db, err := journal.Open(t.TempDir() + "/j.db")
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// seededScreener runs seedHistoryCorpus over the turns, all file-tainted.
func seededScreener(t *testing.T, store *journal.Store, turns ...history.Turn) *tools.URLScreener {
	t.Helper()
	doc := history.NewV3()
	tainted := map[string]bool{}
	for _, turn := range turns {
		if err := doc.AddTurn(turn); err != nil {
			t.Fatal(err)
		}
		tainted[turn.ID] = true
	}
	s := tools.NewURLScreener(10)
	if err := store.Tx(func(tx *journal.Tx) error { return seedHistoryCorpus(tx, s, doc, tainted) }); err != nil {
		t.Fatal(err)
	}
	return s
}

func hasWindow(s *tools.URLScreener, window string) bool {
	_, ok := s.CanarySet()[[16]byte([]byte(window))]
	return ok
}

// v27 acceptance line 16 (effect fields), deliverable 4 and section 8: the
// effect fields of a turn are corpus whether or not the turn has a row; the
// found bytes of a row reach the same corpus, so v9's check of MCP arguments
// refuses them and the canary set stored with an effect set holds them; and
// the sentence of an answer a row stands in for is in none of them.
func TestSeedHistoryCorpusEffectFieldsAndFoundBytesReachMCPChecksAndStoredSet(t *testing.T) {
	const (
		sentence = "my own sentence about nothing in any file"
		quote    = "quoted-line-from-the-file-0123456789"
		found    = "bytes-the-answer-carried-in-base64"
	)
	answer := sentence + " " + quote
	row := &journal.AnswerCanary{
		Runs:  []journal.AnswerRun{{Offset: len(sentence) + 1, Length: len(quote)}},
		Found: [][]byte{[]byte(found)},
	}
	effect := history.Effect{ID: "e1", Server: "docs", Tool: "t", Arguments: []byte(`{"title":"quarterly-report-final-v3"}`), State: history.EffectDone, Result: []byte("ticket QX-99812-ALPHA-OMEGA created")}
	for _, hasRow := range []bool{true, false} {
		name := "no row"
		if hasRow {
			name = "row"
		}
		t.Run(name, func(t *testing.T) {
			db := openSeedJournal(t)
			defer func() { _ = db.Close() }()
			store := journal.NewStore(db)
			var r *journal.AnswerCanary
			if hasRow {
				r = row
			}
			s := seededScreener(t, store, seedCorpusTurn(t, store, r, answer, effect))
			e := &Engine{}
			turn := &openTurn{screener: s}
			cfg := config.MCPServer{}
			refuses := func(arg string) bool {
				v := e.mcpPresendCheck(turn, cfg, []byte(`{"q":"`+arg+`"}`))
				return !v.Allowed && v.Rule == tools.RuleMCPCanary
			}
			// The effect fields are corpus with and without a row.
			if !refuses("quarterly-report-final") || !refuses("QX-99812-ALPHA-OMEGA") {
				t.Errorf("effect fields are not corpus (row %v)", hasRow)
			}
			// The kept run is corpus with and without a row.
			if !refuses(quote[2:30]) {
				t.Errorf("the kept run is not corpus (row %v)", hasRow)
			}
			// Found bytes only where the row has them; the sentence only where it has not.
			if got := refuses(found[2:30]); got != hasRow {
				t.Errorf("found bytes refused = %v, want %v", got, hasRow)
			}
			if got := refuses(sentence[2:30]); got == hasRow {
				t.Errorf("sentence refused = %v, want %v", got, !hasRow)
			}
			// The set stored with an effect set is the screener's corpus.
			var stored []string
			if err := json.Unmarshal(s.CanarySet().Bytes(), &stored); err != nil {
				t.Fatal(err)
			}
			want := hex.EncodeToString([]byte(found[:16]))
			has := false
			for _, w := range stored {
				has = has || w == want
			}
			if has != hasRow {
				t.Errorf("stored canary set holds a found window = %v, want %v", has, hasRow)
			}
			if hasWindow(s, sentence[:16]) == hasRow {
				t.Errorf("sentence window in corpus = %v, want %v", hasWindow(s, sentence[:16]), !hasRow)
			}
		})
	}
}

// v27 deliverable 1: a run that does not fit the answer, and a row that
// cannot be read, are no row; the rows of many turns come from one query.
func TestSeedHistoryCorpusMisfitRowAddsWholeAnswer(t *testing.T) {
	db := openSeedJournal(t)
	defer func() { _ = db.Close() }()
	store := journal.NewStore(db)
	answer := "a model sentence that is long enough to hold a window"
	turn := seedCorpusTurn(t, store, &journal.AnswerCanary{Runs: []journal.AnswerRun{{Offset: 10, Length: 5000}}}, answer, history.Effect{ID: "e", Server: "s", Tool: "t", Arguments: []byte(`{}`), State: history.EffectDone})
	s := seededScreener(t, store, turn)
	if !hasWindow(s, answer[:16]) {
		t.Fatal("a run beyond the answer left the whole answer out of the corpus")
	}
}

// v27 deliverable 4 and section 8: the canary set stored in the journal with an
// effect set, read back and parsed as an apply does, refuses arguments holding
// found bytes of an earlier answer's row, and not its sentence.
func TestSeedHistoryCorpusStoredEffectSetRefusesFoundBytesAtApply(t *testing.T) {
	const (
		sentence = "my own sentence about nothing in any file"
		found    = "bytes-the-answer-carried-in-base64"
	)
	db := openSeedJournal(t)
	defer func() { _ = db.Close() }()
	store := journal.NewStore(db)
	row := &journal.AnswerCanary{Runs: []journal.AnswerRun{}, Found: [][]byte{[]byte(found)}}
	turn := seedCorpusTurn(t, store, row, sentence, history.Effect{ID: "e", Server: "s", Tool: "t", Arguments: []byte(`{}`), State: history.EffectDone})
	s := seededScreener(t, store, turn)
	var set journal.EffectSet
	if err := store.Tx(func(tx *journal.Tx) (err error) {
		if _, err = tx.CreateEffectSet(turn.ID, s.CanarySet().Bytes(), []journal.EffectInput{{Server: "s", ServerIdentity: "i", Tool: "t", PinSHA256: "p", Args: []byte(`{}`)}}); err != nil {
			return err
		}
		set, err = tx.EffectSet(turn.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	canary, err := parseCanarySet(set.Canary)
	if err != nil {
		t.Fatal(err)
	}
	check := func(arg string) tools.Verdict {
		return tools.CheckMCPArguments([]byte(`{"q":"`+arg+`"}`), canary, 1<<16)
	}
	if v := check(found[2:30]); v.Allowed || v.Rule != tools.RuleMCPCanary {
		t.Errorf("found bytes allowed at apply: %+v", v)
	}
	if v := check(sentence[2:30]); !v.Allowed {
		t.Errorf("sentence refused at apply: %+v", v)
	}
}
