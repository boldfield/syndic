package engine_test

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// End-to-end tests of v27 delta section 9, the lines CP-07 owns: an earlier
// file-tainted answer seeds the corpus of a later turn by its kept runs and
// found bytes. Each runs two or three real submits against the fake adapter
// and an httptest page; a refusal is the canary's, before anything is sent.

// laterFetch is one web_fetch of the later turn and whether it is refused.
type laterFetch struct {
	url     string
	refuses bool
}

func refuse(urls ...string) []laterFetch {
	var out []laterFetch
	for _, u := range urls {
		out = append(out, laterFetch{url: u, refuses: true})
	}
	return out
}

func allow(urls ...string) []laterFetch {
	var out []laterFetch
	for _, u := range urls {
		out = append(out, laterFetch{url: u})
	}
	return out
}

// fetchSteps scripts the author's fetches: a refused one needs no referee.
func fetchSteps(prefix string, fetches []laterFetch) []fake.Step {
	var steps []fake.Step
	for i, f := range fetches {
		steps = append(steps, toolStepWith(fetchCall(prefix+string(rune('a'+i)), f.url)))
		if !f.refuses {
			steps = append(steps, allowReply())
		}
	}
	return steps
}

// wantFetches checks each fetch of a turn against its expectation.
func wantFetches(t *testing.T, sh *searchHarness, turnID string, fetches []laterFetch) {
	t.Helper()
	calls := toolCalls(t, sh.Harness, turnID)
	var want [][2]string
	for _, f := range fetches {
		if f.refuses {
			want = append(want, refused)
		} else {
			want = append(want, executed)
		}
	}
	wantCalls(t, calls, want...)
	for i, f := range fetches {
		if f.refuses {
			wantCanary(t, sh, calls[i])
		}
	}
}

func continueIn(sh *searchHarness, id, input string, conv string, dir string) (wire.SubmitReply, error) {
	return sh.Engine.Submit(wire.SubmitRequest{SubmissionID: id, Input: input, Preset: sp("web"), Workspace: dir, ConversationID: &conv})
}

// fileTurnThenFetches runs a file-tainted turn that reads notes.txt (in the
// given reads, or whole) and answers answer, then a later turn that makes the
// fetches. It returns the harness, the first turn's id and the later turn's.
func fileTurnThenFetches(t *testing.T, notes string, reads []string, answer string, fetches []laterFetch) (*searchHarness, string, string) {
	t.Helper()
	dir := workspaceWith(t, map[string]string{"notes.txt": notes})
	if reads == nil {
		reads = []string{readNotes}
	}
	var steps []fake.Step
	for i, r := range reads {
		steps = append(steps, toolStepWith(call("r"+string(rune('0'+i)), tools.NameReadFile, r)))
	}
	steps = append(steps, enginetest.Reply(answer))
	steps = append(steps, fetchSteps("f", fetches)...)
	steps = append(steps, enginetest.Reply("second"))
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{"author": steps}, okPage)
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
	wantFetches(t, sh, second.TurnID, fetches)
	return sh, first.TurnID, second.TurnID
}

// wantRunCovers checks that one run of the turn's row covers token in answer.
func wantRunCovers(t *testing.T, sh *searchHarness, turnID, answer, token string) {
	t.Helper()
	c, err := answerCanaryOf(t, sh.Harness, turnID)
	if err != nil {
		t.Fatal(err)
	}
	at := strings.Index(answer, token)
	if at < 0 {
		t.Fatalf("answer lacks %q", token)
	}
	for _, r := range c.Runs {
		if r.Offset <= at && r.Offset+r.Length >= at+len(token) {
			return
		}
	}
	t.Fatalf("runs %+v cover no part %q at %d", c.Runs, token, at)
}

func pctPlus(s string) string { return strings.ReplaceAll(s, " ", "+") }

// v27 acceptance line 12a, end to end: an answer holding a URL whose value is
// 26 bytes of a file in one of the forms has a row covering the value, and in
// the next turn a fetch of the URL is refused. A value three levels deep is
// not kept and the fetch is not refused.
func TestSeedRunsLine12aEncodedValuesAreRefusedInTheNextTurn(t *testing.T) {
	const secret = "File-secret-bytes-0123456!"
	if len(secret) != 26 {
		t.Fatalf("fixture is %d bytes", len(secret))
	}
	b64 := base64.StdEncoding.EncodeToString([]byte(secret))
	b64Hex := base64.StdEncoding.EncodeToString([]byte(hex.EncodeToString([]byte(secret))))
	value := map[string]string{
		"padded base64 in a query": "?q=" + b64,
		"after a path segment":     "/path/" + b64,
		"base64url":                "?q=" + base64.RawURLEncoding.EncodeToString([]byte(secret)),
		"hex":                      "?q=" + hex.EncodeToString([]byte(secret)),
		"base64 of the hex":        "?q=" + b64Hex,
	}
	for name, tail := range value {
		t.Run(name, func(t *testing.T) {
			url := "https://" + fetchHost + "/" + strings.TrimPrefix(tail, "/")
			if strings.HasPrefix(tail, "?") {
				url = "https://" + fetchHost + "/" + tail
			}
			answer := "see " + url + " for it"
			sh, first, _ := fileTurnThenFetches(t, secret+"\n", nil, answer, refuse(url))
			wantRunCovers(t, sh, first, answer, url[len("https://"+fetchHost+"/"):])
		})
	}
	t.Run("broken by a line feed after its twentieth byte", func(t *testing.T) {
		url := "https://" + fetchHost + "/?q=" + b64
		head := "https://" + fetchHost + "/?q=" + b64[:20]
		answer := "see " + head + "\n" + b64[20:] + " for it"
		sh, first, _ := fileTurnThenFetches(t, secret+"\n", nil, answer, refuse(url))
		wantRunCovers(t, sh, first, answer, b64[:20])
		wantRunCovers(t, sh, first, answer, strings.TrimRight(b64[20:], "="))
	})
	t.Run("plus for each space", func(t *testing.T) {
		const spaced = "alpha beta gamma dee"
		url := "https://" + fetchHost + "/?q=" + pctPlus(spaced)
		answer := "see " + url + " for it"
		sh, first, _ := fileTurnThenFetches(t, spaced+"\n", nil, answer, refuse(url))
		wantRunCovers(t, sh, first, answer, pctPlus(spaced))
	})
	t.Run("three levels deep is not kept", func(t *testing.T) {
		const short = "secret-token-123"
		enc := short
		for i := 0; i < 3; i++ {
			enc = base64.StdEncoding.EncodeToString([]byte(enc))
		}
		url := "https://" + fetchHost + "/?q=" + enc
		answer := "see " + url + " for it"
		sh, first, _ := fileTurnThenFetches(t, shortNotes(short), nil, answer, allow(url))
		c, err := answerCanaryOf(t, sh.Harness, first)
		if err != nil || len(c.Runs) != 0 || len(c.Found) != 0 {
			t.Fatalf("row = %+v, %v; want nothing kept", c, err)
		}
	})
}

func shortNotes(s string) string { return s + "\n" }

// v27 acceptance line 12b, end to end: a value whose last group is short, and
// a token whose `+` stands for a space after its first `?`, are kept and
// refused in the next turn.
func TestSeedRunsLine12bShortGroupAndPlusAfterQuery(t *testing.T) {
	t.Run("base64 with padding of a 16-byte token", func(t *testing.T) {
		url := "https://" + fetchHost + "/?q=c2VjcmV0LXRva2VuLTEyMw=="
		answer := "see " + url + " for it"
		sh, first, _ := fileTurnThenFetches(t, shortNotes("secret-token-123"), nil, answer, refuse(url))
		wantRunCovers(t, sh, first, answer, "c2VjcmV0LXRva2VuLTEyMw==")
	})
	t.Run("plus after the first question mark", func(t *testing.T) {
		url := "https://" + fetchHost + "/ab+cd?q=ef+ghijk"
		answer := "see " + url + " for it"
		sh, first, _ := fileTurnThenFetches(t, shortNotes("ab+cd?q=ef ghijk"), nil, answer, refuse(url))
		wantRunCovers(t, sh, first, answer, "ab+cd?q=ef+ghijk")
	})
}

// v27 acceptance line 12d: three file-tainted turns, each including the ones
// before. The first answers with the base64 of a token it read, the second
// with the token as it stands, and the third is refused a query holding the
// token and one holding the base64.
func TestSeedRunsLine12dThreeTurnChain(t *testing.T) {
	const token = "secret-token-123"
	b64 := base64.StdEncoding.EncodeToString([]byte(token))
	dir := workspaceWith(t, map[string]string{"notes.txt": shortNotes(token)})
	fetches := refuse(seedURL(fetchHost, "x?q="+token), seedURL(fetchHost, "x?q="+b64))
	steps := []fake.Step{toolStepWith(call("r0", tools.NameReadFile, readNotes)), enginetest.Reply(b64), enginetest.Reply(token)}
	steps = append(steps, fetchSteps("f", fetches)...)
	steps = append(steps, enginetest.Reply("third"))
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{"author": steps}, okPage)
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
	c1, err := answerCanaryOf(t, sh.Harness, t1.TurnID)
	if err != nil || len(c1.Runs) != 1 || c1.Runs[0] != (journal.AnswerRun{Offset: 0, Length: len(b64)}) || len(c1.Found) != 1 || string(c1.Found[0]) != token {
		t.Fatalf("first row = %+v, %v; want the base64 as the run and the token as found", c1, err)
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
	wantFetches(t, sh, t3.TurnID, fetches)
}

func rangeRead(offset, limit int) string {
	return `{"path":"notes.txt","offset":` + itoa(offset) + `,"limit":` + itoa(limit) + `}`
}

// v27 acceptance line 12e: a file read in two ranges of eight bytes, answered
// with the 16 bytes alone, leaves no run and no found bytes, and the next
// turn is not refused a query holding them; read in one range, the row has
// the run and the next turn refuses the query.
func TestSeedRunsLine12eTwoShortRangesGiveNoWindow(t *testing.T) {
	const token = "secret-token-123"
	query := seedURL(fetchHost, "x?q="+token)
	t.Run("two ranges of eight bytes", func(t *testing.T) {
		sh, first, _ := fileTurnThenFetches(t, token, []string{rangeRead(0, 8), rangeRead(8, 8)}, token, allow(query))
		c, err := answerCanaryOf(t, sh.Harness, first)
		if err != nil || len(c.Runs) != 0 || len(c.Found) != 0 {
			t.Fatalf("row = %+v, %v; want no run and no found bytes", c, err)
		}
	})
	t.Run("one range", func(t *testing.T) {
		sh, first, _ := fileTurnThenFetches(t, token, []string{rangeRead(0, 16)}, token, refuse(query))
		c, err := answerCanaryOf(t, sh.Harness, first)
		if err != nil || len(c.Runs) != 1 || c.Runs[0] != (journal.AnswerRun{Offset: 0, Length: 16}) {
			t.Fatalf("row = %+v, %v; want the run of 16", c, err)
		}
	})
}

// v27 acceptance line 12f: 32 bytes read in two ranges of 16 and answered in
// order have one run of 32, and the next turn refuses a query holding the 16
// bytes across the boundary.
func TestSeedRunsLine12fRunAcrossTwoReads(t *testing.T) {
	const file = "0123456789abcdefGHIJKLMNOPQRSTUV"
	across := file[8:24]
	sh, first, _ := fileTurnThenFetches(t, file, []string{rangeRead(0, 16), rangeRead(16, 16)}, file, refuse(seedURL(fetchHost, "x?q="+across)))
	c, err := answerCanaryOf(t, sh.Harness, first)
	if err != nil || len(c.Runs) != 1 || c.Runs[0] != (journal.AnswerRun{Offset: 0, Length: 32}) {
		t.Fatalf("row = %+v, %v; want one run of 32", c, err)
	}
}

const (
	cp7Name  = "zq-unknown-name-0042"                     // 20 bytes, in no file
	cp7Quote = "quoted-line-from-the-file-0123456789-abc" // 40 bytes
	cp7B64In = "base64 source bytes of file 30"           // 30 bytes
	cp7PctIn = "pct source of file 2"                     // 20 bytes
)

// v27 acceptance line 13, and the line carried from review: before any tool
// call a search for the name in the sentence is allowed; a URL holding 16
// bytes of the quoted line, one holding the base64 token and one holding the
// percent-encoded token are refused. In a turn where the user writes 16 bytes
// of the quoted line, the fetch of them is allowed (v27 section 3, item 1), so
// the refusals are read as being without such input.
func TestSeedRunsLine13SentenceAllowedQuotedFormsRefused(t *testing.T) {
	if len(cp7Name) != 20 || len(cp7Quote) != 40 || len(cp7B64In) != 30 || len(cp7PctIn) != 20 {
		t.Fatal("fixture sizes")
	}
	b64 := base64.StdEncoding.EncodeToString([]byte(cp7B64In))
	pct := percentEncoded(cp7PctIn)
	answer := "My own words name " + cp7Name + " and nothing more, then the file says: " + cp7Quote +
		" -- my own commentary on the matter at hand -- " + b64 + " -- more of my own commentary -- " + pct + " end."
	notes := cp7Quote + "\n" + cp7B64In + "\n" + cp7PctIn + "\n"
	dir := workspaceWith(t, map[string]string{"notes.txt": notes})
	run := func(t *testing.T, laterInput string, fetches []laterFetch, search bool) (*searchHarness, string) {
		steps := []fake.Step{toolStepWith(call("r0", tools.NameReadFile, readNotes)), enginetest.Reply(answer)}
		if search {
			steps = append(steps, toolStepWith(searchCall("q1", cp7Name)), allowReply())
		}
		steps = append(steps, fetchSteps("f", fetches)...)
		steps = append(steps, enginetest.Reply("second"))
		sh := newFetchHarness(t, searchRoster(searchTable), map[string][]fake.Step{"author": steps}, okPage, enginetest.WithSearchProvider(fakeProvider{}))
		first, err := sh.Engine.Submit(toolReq("s1", "web", dir))
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, sh.Harness, first.TurnID, engine.StateSoloComplete, "solo_ok")
		second, err := continueIn(sh, "s2", laterInput, first.ConversationID, dir)
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
		return sh, second.TurnID
	}
	t.Run("without the user's bytes", func(t *testing.T) {
		fetches := refuse(seedURL(fetchHost, "x?q="+cp7Quote[3:19]), seedURL(fetchHost, "x?q="+b64), seedURL(fetchHost, "x?q="+pct))
		sh, turn := run(t, "again", fetches, true)
		calls := toolCalls(t, sh.Harness, turn)
		wantCalls(t, calls, append([][2]string{executed}, refused, refused, refused)...)
		wantCanaryAt(t, sh, calls, 1, 2, 3)
	})
	t.Run("the user writes 16 bytes of the quoted line", func(t *testing.T) {
		sh, turn := run(t, "about "+cp7Quote[3:19], allow(seedURL(fetchHost, "x?q="+cp7Quote[3:19])), false)
		wantFetches(t, sh, turn, allow(seedURL(fetchHost, "x?q="+cp7Quote[3:19])))
	})
}

// v27 acceptance line 14: an answer with no kept byte stores [] and the next
// turn's corpus holds nothing of it.
func TestSeedRunsLine14NothingKeptSeedsNothing(t *testing.T) {
	const answer = "plainwordsfromthemodelnothingfromafile"
	sh, first, _ := fileTurnThenFetches(t, "notes with other bytes entirely\n", nil, answer, allow(seedURL(fetchHost, "x?q="+answer[2:30])))
	c, err := answerCanaryOf(t, sh.Harness, first)
	if err != nil || len(c.Runs) != 0 || len(c.Found) != 0 {
		t.Fatalf("row = %+v, %v; want []", c, err)
	}
}

// v27 acceptance line 16, a change field: it is corpus in the next turn
// whether or not the earlier turn has a row.
func TestSeedRunsLine16ChangeFieldIsCorpusWithAndWithoutARow(t *testing.T) {
	for _, hasRow := range []bool{true, false} {
		name := "no row"
		if hasRow {
			name = "row"
		}
		t.Run(name, func(t *testing.T) {
			sh := newSearchHarness(t, searchRoster(searchTable), map[string][]fake.Step{
				"author": {
					toolStepWith(call("r0", tools.NameReadFile, readNotes)), toolStepWith(writeCall("c1", "n.txt", "x")), enginetest.Reply(canaryAnswer()),
					toolStepWith(searchCall("c2", "not applied n.txt")), enginetest.Reply("second answer"),
				},
				"reviewer": {approveStep()},
			})
			dir := workspaceWith(t, canaryNotes())
			first, err := sh.Engine.Submit(toolReq("s1", "webreview", dir))
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, sh.Harness, first.TurnID, engine.StateApproved, "all_approved")
			if _, err := answerCanaryOf(t, sh.Harness, first.TurnID); err != nil {
				t.Fatalf("first turn has no row: %v", err)
			}
			if !hasRow {
				dropAnswerCanaryTriggers(t, &searchHarness{Harness: sh.Harness})
				if _, err := sh.DB.Conn().Exec(`DELETE FROM answer_canary WHERE turn_id = ?`, first.TurnID); err != nil {
					t.Fatal(err)
				}
			}
			second, err := continueIn(sh, "s2", "search it", first.ConversationID, dir)
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
			wantCalls(t, toolCalls(t, sh.Harness, second.TurnID), refused)
			sh.wantNothingSent(t, second.TurnID)
		})
	}
}

// v27 acceptance line 17: a child conversation forked after a turn with a row
// seeds its corpus from that row: the quoted line is refused, a sentence of
// the answer is not.
func TestSeedRunsLine17ForkedChildReadsTheParentRow(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedRunQuote + "\n"})
	sh := newFetchHarness(t, searchRoster(""), seedRunScripts(), okPage)
	first, err := sh.Engine.Submit(toolReq("s1", "web", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, first.TurnID, engine.StateSoloComplete, "solo_ok")
	if _, err := answerCanaryOf(t, sh.Harness, first.TurnID); err != nil {
		t.Fatal(err)
	}
	child := forkOf(t, sh.Harness, "fork-1", first.TurnID)
	reply, err := continueIn(sh, "s2", "child", child, dir)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, reply.TurnID)
	wantCalls(t, calls, refused, executed)
	wantCanaryAt(t, sh, calls, 0)
}

// v27 acceptance line 18: a retry of a file-tainted turn seeds the corpus with
// the whole retry context, as v23 has it: a sentence of the source's candidate,
// which no run keeps, is refused in the retry turn.
func TestSeedRunsLine18RetrySeedsTheWholeContext(t *testing.T) {
	roster := searchRoster(searchTable + `
[presets.webtainted]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["web"]
allow_web_with_read = true
`)
	answer := seedRunSentence + " " + seedRunQuote + " end"
	sh := newSearchHarness(t, roster, map[string][]fake.Step{
		"author": {
			readNotesStep(), enginetest.Reply(answer),
			toolStepWith(searchCall("c1", seedRunSentence[2:24])), enginetest.Reply("final answer"),
		},
		"reviewer": {blockStep("b1")},
	})
	zero := 0
	req := toolReq("s1", "webreview", workspaceWith(t, map[string]string{"notes.txt": seedRunQuote + "\n"}))
	req.MaxRounds = &zero
	src := submitReply(t, sh.Harness, req)
	row := waitEnded(t, sh.Harness, src.TurnID)
	if row.CandidateID == "" || !row.FileTainted {
		t.Fatalf("source ended %q %q, candidate %q, tainted %v", row.TerminalState, row.TerminalReason, row.CandidateID, row.FileTainted)
	}
	preset := "webtainted"
	retry := retryReq("r1", src.TurnID)
	retry.Preset = &preset
	reply, err := sh.Engine.Submit(retry)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, reply.TurnID)
	wantCalls(t, calls, refused)
	wantCanary(t, sh, calls[0])
	sh.wantNothingSent(t, reply.TurnID)
}

// v27 acceptance line 19a: an incomplete file-tainted turn overridden after
// the engine was started again has no row, and the next turn refuses a URL
// holding 16 bytes of any sentence of its answer.
func TestSeedRunsLine19aOverriddenAfterRestartSeedsTheWholeAnswer(t *testing.T) {
	roster := searchRoster("")
	dir := workspaceWith(t, map[string]string{"notes.txt": seedRunQuote + "\n"})
	answer := seedRunSentence + " " + seedRunQuote + " end"
	sh := newFetchHarness(t, roster, map[string][]fake.Step{
		"author":   {readNotesStep(), enginetest.Reply(answer)},
		"reviewer": {blockStep("b1")},
	}, okPage)
	zero := 0
	req := toolReq("s1", "webreview", dir)
	req.MaxRounds = &zero
	first, err := sh.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	if row := waitEnded(t, sh.Harness, first.TurnID); row.TerminalState != engine.StateIncomplete || !row.FileTainted {
		t.Fatalf("turn ended %q, tainted %v; want incomplete and tainted", row.TerminalState, row.FileTainted)
	}
	sh.Crash()
	again := newFetchHarness(t, roster, map[string][]fake.Step{
		"author": {
			toolStepWith(fetchCall("b1", seedURL(fetchHost, seedRunSentence[2:20]))),
			enginetest.Reply("second"),
		},
	}, okPage, enginetest.OnJournalOf(sh.Harness))
	if err := again.Engine.Override(first.TurnID, "go ahead"); err != nil {
		t.Fatal(err)
	}
	if row := waitEnded(t, again.Harness, first.TurnID); row.TerminalState != engine.StateOverridden {
		t.Fatalf("turn is %q, want overridden", row.TerminalState)
	}
	wantNoAnswerCanary(t, again.Harness, first.TurnID)
	second, err := continueIn(again, "s2", "next", first.ConversationID, dir)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, again.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, again.Harness, second.TurnID)
	wantCalls(t, calls, refused)
	wantCanary(t, again, calls[0])
}
