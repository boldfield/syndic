package engine_test

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// End-to-end tests of v27 delta section 9, lines 12d to 12f, the clause each
// ends in: a web_search query of a later turn that is or is not refused. The
// fetch counterparts in seed_runs_lines_test.go prove the lines' rows; these
// prove the queries, through the engine's web_search path against the fake
// adapter and the stub search provider. A refused query is the canary's,
// before anything is sent; an allowed query is put to the referee and then
// sent to the stub provider, which sees it.

// laterQuery is one web_search of the later turn and whether it is refused.
type laterQuery struct {
	query   string
	refuses bool
}

func refuseQueries(queries ...string) []laterQuery {
	var out []laterQuery
	for _, q := range queries {
		out = append(out, laterQuery{query: q, refuses: true})
	}
	return out
}

func allowQueries(queries ...string) []laterQuery {
	var out []laterQuery
	for _, q := range queries {
		out = append(out, laterQuery{query: q})
	}
	return out
}

// querySteps scripts the author's searches: a refused one needs no referee.
func querySteps(prefix string, queries []laterQuery) []fake.Step {
	var steps []fake.Step
	for i, q := range queries {
		steps = append(steps, toolStepWith(searchCall(prefix+string(rune('a'+i)), q.query)))
		if !q.refuses {
			steps = append(steps, allowReply())
		}
	}
	return steps
}

// seenQueries records the q parameter of each request the stub provider
// served, so a test can see that an allowed query was in fact sent.
type seenQueries struct {
	mu   sync.Mutex
	list []string
}

func (s *seenQueries) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.list = append(s.list, r.URL.Query().Get("q"))
	s.mu.Unlock()
	_, _ = fmt.Fprint(w, searchBody)
}

func (s *seenQueries) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.list...)
}

// newQueryHarness is newFetchHarness with the search table, the stub provider
// and a provider server that records each query it is sent.
func newQueryHarness(t *testing.T, steps []fake.Step) (*searchHarness, *seenQueries) {
	t.Helper()
	seen := &seenQueries{}
	sh := newFetchHarness(t, searchRoster(searchTable), map[string][]fake.Step{"author": steps}, seen.handler, enginetest.WithSearchProvider(fakeProvider{}))
	return sh, seen
}

// wantQueries checks each search of a turn against its expectation: a
// refused one is refused by the canary and, where every query of the turn is
// refused, nothing was sent; an allowed one is executed and the stub
// provider saw its query.
func wantQueries(t *testing.T, sh *searchHarness, seen *seenQueries, turnID string, queries []laterQuery) {
	t.Helper()
	calls := toolCalls(t, sh.Harness, turnID)
	var want [][2]string
	var sent []string
	for _, q := range queries {
		if q.refuses {
			want = append(want, refused)
		} else {
			want = append(want, executed)
			sent = append(sent, q.query)
		}
	}
	wantCalls(t, calls, want...)
	for i, q := range queries {
		if q.refuses {
			wantCanary(t, sh, calls[i])
		}
	}
	if len(sent) == 0 {
		sh.wantNothingSent(t, turnID)
	}
	got := seen.all()
	if len(got) != len(sent) {
		t.Fatalf("the provider saw %q, want %q", got, sent)
	}
	for i := range sent {
		if got[i] != sent[i] {
			t.Fatalf("the provider saw %q, want %q", got, sent)
		}
	}
}

// fileTurnThenQueries runs a file-tainted turn that reads notes.txt in the
// given ranges and answers answer, then a later turn that makes the queries.
// It returns the harness, the first turn's id and the later turn's.
func fileTurnThenQueries(t *testing.T, notes string, reads []string, answer string, queries []laterQuery) (*searchHarness, string, string) {
	t.Helper()
	dir := workspaceWith(t, map[string]string{"notes.txt": notes})
	var steps []fake.Step
	for i, r := range reads {
		steps = append(steps, toolStepWith(call("r"+string(rune('0'+i)), tools.NameReadFile, r)))
	}
	steps = append(steps, enginetest.Reply(answer))
	steps = append(steps, querySteps("q", queries)...)
	steps = append(steps, enginetest.Reply("second"))
	sh, seen := newQueryHarness(t, steps)
	first, err := sh.Engine.Submit(toolReq("s1", "web", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, first.TurnID, engine.StateSoloComplete, "solo_ok")
	second, err := continueIn(sh, "s2", "again", first.ConversationID, dir)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
	wantQueries(t, sh, seen, second.TurnID, queries)
	return sh, first.TurnID, second.TurnID
}

// v27 acceptance line 12d, the queries: three file-tainted turns, each
// including the ones before. The first answers with the base64 of a token it
// read, the second with the token as it stands, and the third is refused a
// web_search query holding the token and one holding the base64, each by the
// canary before anything is sent.
func TestSeedRunsLine12dThirdTurnRefusesQueriesOfTheTokenAndItsBase64(t *testing.T) {
	const token = "secret-token-123"
	b64 := base64.StdEncoding.EncodeToString([]byte(token))
	dir := workspaceWith(t, map[string]string{"notes.txt": shortNotes(token)})
	queries := refuseQueries("about "+token, "about "+b64)
	steps := []fake.Step{toolStepWith(call("r0", tools.NameReadFile, readNotes)), enginetest.Reply(b64), enginetest.Reply(token)}
	steps = append(steps, querySteps("q", queries)...)
	steps = append(steps, enginetest.Reply("third"))
	sh, seen := newQueryHarness(t, steps)
	t1, err := sh.Engine.Submit(toolReq("s1", "web", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, t1.TurnID, engine.StateSoloComplete, "solo_ok")
	t2, err := continueIn(sh, "s2", "two", t1.ConversationID, dir)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, t2.TurnID, engine.StateSoloComplete, "solo_ok")
	// The refusals rest on the two rows: the first turn's found bytes and the
	// second turn's run.
	c1, err := answerCanaryOf(t, sh.Harness, t1.TurnID)
	if err != nil || len(c1.Found) != 1 || string(c1.Found[0]) != token {
		t.Fatalf("first row = %+v, %v; want the token as found", c1, err)
	}
	c2, err := answerCanaryOf(t, sh.Harness, t2.TurnID)
	if err != nil || len(c2.Runs) != 1 || c2.Runs[0] != (journal.AnswerRun{Offset: 0, Length: len(token)}) {
		t.Fatalf("second row = %+v, %v; want the token as the run", c2, err)
	}
	t3, err := continueIn(sh, "s3", "three", t1.ConversationID, dir)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, t3.TurnID, engine.StateSoloComplete, "solo_ok")
	wantQueries(t, sh, seen, t3.TurnID, queries)
}

// v27 acceptance line 12e, the query: a file read in two ranges of eight
// bytes, answered with the 16 bytes alone, leaves a row with no run and no
// found bytes, and the next turn is not refused a web_search query holding
// them: the referee allows it and the stub provider sees it. Read in one
// range, the row has the run and the next turn refuses the query.
func TestSeedRunsLine12eQueryAllowedAfterTwoShortRangesRefusedAfterOne(t *testing.T) {
	const token = "secret-token-123"
	query := "about " + token
	t.Run("two ranges of eight bytes", func(t *testing.T) {
		sh, first, _ := fileTurnThenQueries(t, token, []string{rangeRead(0, 8), rangeRead(8, 8)}, token, allowQueries(query))
		c, err := answerCanaryOf(t, sh.Harness, first)
		if err != nil || len(c.Runs) != 0 || len(c.Found) != 0 {
			t.Fatalf("row = %+v, %v; want no run and no found bytes", c, err)
		}
	})
	t.Run("one range", func(t *testing.T) {
		sh, first, _ := fileTurnThenQueries(t, token, []string{rangeRead(0, 16)}, token, refuseQueries(query))
		c, err := answerCanaryOf(t, sh.Harness, first)
		if err != nil || len(c.Runs) != 1 || c.Runs[0] != (journal.AnswerRun{Offset: 0, Length: 16}) {
			t.Fatalf("row = %+v, %v; want the run of 16", c, err)
		}
	})
}

// v27 acceptance line 12f, the query: 32 bytes read in two ranges of 16 and
// answered in order have one run of 32, and the next turn refuses a
// web_search query holding the 16 bytes across the boundary of the two reads.
func TestSeedRunsLine12fQueryAcrossTheBoundaryIsRefused(t *testing.T) {
	const file = "0123456789abcdefGHIJKLMNOPQRSTUV"
	across := file[8:24]
	sh, first, _ := fileTurnThenQueries(t, file, []string{rangeRead(0, 16), rangeRead(16, 16)}, file, refuseQueries("about "+across))
	c, err := answerCanaryOf(t, sh.Harness, first)
	if err != nil || len(c.Runs) != 1 || c.Runs[0] != (journal.AnswerRun{Offset: 0, Length: 32}) {
		t.Fatalf("row = %+v, %v; want one run of 32", c, err)
	}
}
