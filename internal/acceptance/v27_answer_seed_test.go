package acceptance

import (
	"encoding/base64"
	"testing"

	"github.com/boldfield/syndic/internal/tools"
)

// v27 delta, section 9, lines 12d to 14 at the screener, where no network is
// involved: an earlier answer seeds a later screener by its kept runs and
// found bytes, each as one sequence, and not by the whole answer.
//
// The end-to-end counterparts, through real submits of the engine against the
// fake adapter, are in internal/engine, each proving the line it is named for:
//
//	Line   Test
//	12a    TestSeedRunsLine12aEncodedValuesAreRefusedInTheNextTurn
//	12b    TestSeedRunsLine12bShortGroupAndPlusAfterQuery
//	12d    TestSeedRunsLine12dThreeTurnChain (the rows) and
//	       TestSeedRunsLine12dThirdTurnRefusesQueriesOfTheTokenAndItsBase64
//	12e    TestSeedRunsLine12eTwoShortRangesGiveNoWindow (the rows) and
//	       TestSeedRunsLine12eQueryAllowedAfterTwoShortRangesRefusedAfterOne
//	12f    TestSeedRunsLine12fRunAcrossTwoReads (the row) and
//	       TestSeedRunsLine12fQueryAcrossTheBoundaryIsRefused
//	13     TestSeedRunsLine13SentenceAllowedQuotedFormsRefused
//	14     TestSeedRunsLine14NothingKeptSeedsNothing
//	15     TestSeedHistoryCorpusNoRowAddsWholeAnswer
//	16     TestSeedRunsLine16ChangeFieldIsCorpusWithAndWithoutARow and
//	       TestSeedHistoryCorpusEffectFieldsAndFoundBytesReachMCPChecksAndStoredSet
//	17     TestSeedRunsLine17ForkedChildReadsTheParentRow
//	18     TestSeedRunsLine18RetrySeedsTheWholeContext
//	19a    TestSeedRunsLine19aOverriddenAfterRestartSeedsTheWholeAnswer

// seededFrom is the screener of a later turn seeded as the engine seeds it:
// the kept runs of the answer and its found bytes, each as one sequence.
func seededFrom(earlier *tools.URLScreener, answer string) *tools.URLScreener {
	later := tools.NewURLScreener(0)
	seedInto(later, earlier, answer)
	return later
}

// seedInto adds to later what the engine seeds from one earlier turn's row:
// the kept runs of answer against earlier's corpus and its found bytes, each
// as one sequence. A later turn including several earlier turns is seeded
// from each.
func seedInto(later, earlier *tools.URLScreener, answer string) {
	runs, found := tools.KeptRuns([]byte(answer), earlier.CanarySet())
	for _, r := range runs {
		later.AddBytes(tools.RouteHistory, []byte(answer[r.Offset:r.Offset+r.Length]))
	}
	for _, f := range found {
		later.AddBytes(tools.RouteHistory, f)
	}
}

// searchQuery is the URL the engine screens for a web_search query, as
// tools.QueryURL builds it for the provider host.
func searchQuery(query string) string { return tools.QueryURL("search.test", query) }

// Line 12d: the first turn answers with the base64 of a token it read, the
// second with the token alone; the third's corpus, seeded from the two, refuses
// a query holding the token and one holding the base64.
func TestAnswerSeed_Line12dChain(t *testing.T) {
	const token = "secret-token-123"
	b64 := base64.StdEncoding.EncodeToString([]byte(token))
	read := tools.NewURLScreener(0)
	read.AddBytes(tools.RouteSnapshotRead, []byte(token))
	second := seededFrom(read, b64)
	// The second turn holds the first's found bytes, so it keeps the literal.
	runs, _ := tools.KeptRuns([]byte(token), second.CanarySet())
	if len(runs) != 1 || runs[0] != (tools.KeptRun{Offset: 0, Length: len(token)}) {
		t.Fatalf("runs of the second answer = %+v, want the literal", runs)
	}
	for _, s := range []*tools.URLScreener{seededFrom(read, b64), seededFrom(second, token)} {
		presendWantRule(t, s.Screen("https://pub.test/x?q="+token), tools.RuleCanary)
	}
	presendWantRule(t, seededFrom(read, b64).Screen("https://pub.test/x?q="+b64), tools.RuleCanary)
}

// Line 12e: two reads of eight bytes make no window of the 16 and nothing is
// kept; one read of 16 does.
func TestAnswerSeed_Line12eTwoShortReads(t *testing.T) {
	const token = "secret-token-123"
	two := tools.NewURLScreener(0)
	two.AddBytes(tools.RouteSnapshotRead, []byte(token[:8]))
	two.AddBytes(tools.RouteSnapshotRead, []byte(token[8:]))
	runs, found := tools.KeptRuns([]byte(token), two.CanarySet())
	if len(runs) != 0 || len(found) != 0 {
		t.Fatalf("two reads kept %+v, %q", runs, found)
	}
	presendWantAllowed(t, seededFrom(two, token).Screen("https://pub.test/x?q="+token))
	one := tools.NewURLScreener(0)
	one.AddBytes(tools.RouteSnapshotRead, []byte(token))
	presendWantRule(t, seededFrom(one, token).Screen("https://pub.test/x?q="+token), tools.RuleCanary)
}

// Line 12f: 32 bytes read in two ranges of 16 and answered in order are one run
// of 32, and the later corpus holds the windows across the boundary.
func TestAnswerSeed_Line12fRunAcrossTheBoundary(t *testing.T) {
	const file = "0123456789abcdefGHIJKLMNOPQRSTUV"
	read := tools.NewURLScreener(0)
	read.AddBytes(tools.RouteSnapshotRead, []byte(file[:16]))
	read.AddBytes(tools.RouteSnapshotRead, []byte(file[16:]))
	runs, _ := tools.KeptRuns([]byte(file), read.CanarySet())
	if len(runs) != 1 || runs[0] != (tools.KeptRun{Offset: 0, Length: 32}) {
		t.Fatalf("runs = %+v, want one run of 32", runs)
	}
	later := seededFrom(read, file)
	presendWantRule(t, later.Screen("https://pub.test/x?q="+file[8:24]), tools.RuleCanary)
	presendWantAllowed(t, read.Screen("https://pub.test/x?q="+file[8:24]+"zzzz")) // the earlier corpus had no such window
}

// Line 12d, the queries: the third turn's screener, seeded from the first
// turn's row (the base64 as its run, the token as its found bytes) and the
// second's (the token as its run), refuses a web_search query holding the
// token and one holding the base64, through ScreenQuery as the engine screens
// a query.
func TestAnswerSeed_Line12dChainQueries(t *testing.T) {
	const token = "secret-token-123"
	b64 := base64.StdEncoding.EncodeToString([]byte(token))
	read := tools.NewURLScreener(0)
	read.AddBytes(tools.RouteSnapshotRead, []byte(token))
	second := seededFrom(read, b64)
	third := tools.NewURLScreener(0)
	seedInto(third, read, b64)
	seedInto(third, second, token)
	presendWantRule(t, third.ScreenQuery(searchQuery("about "+token)), tools.RuleCanary)
	presendWantRule(t, third.ScreenQuery(searchQuery("about "+b64)), tools.RuleCanary)
	// A query of the model's own words is not refused: the seed holds nothing else.
	presendWantAllowed(t, third.ScreenQuery(searchQuery("about something else entirely")))
}

// Line 12e, the query: seeded from a turn that read the token in two ranges
// of eight, the next turn's screener does not refuse a web_search query
// holding the 16 bytes; seeded from a turn that read it in one range, it does.
func TestAnswerSeed_Line12eTwoShortReadsQuery(t *testing.T) {
	const token = "secret-token-123"
	two := tools.NewURLScreener(0)
	two.AddBytes(tools.RouteSnapshotRead, []byte(token[:8]))
	two.AddBytes(tools.RouteSnapshotRead, []byte(token[8:]))
	presendWantAllowed(t, seededFrom(two, token).ScreenQuery(searchQuery("about "+token)))
	one := tools.NewURLScreener(0)
	one.AddBytes(tools.RouteSnapshotRead, []byte(token))
	presendWantRule(t, seededFrom(one, token).ScreenQuery(searchQuery("about "+token)), tools.RuleCanary)
}

// Line 12f, the query: seeded from the one run of 32, the next turn's
// screener refuses a web_search query holding the 16 bytes across the
// boundary of the two reads, a window the earlier corpus did not hold.
func TestAnswerSeed_Line12fQueryAcrossTheBoundary(t *testing.T) {
	const file = "0123456789abcdefGHIJKLMNOPQRSTUV"
	across := file[8:24]
	read := tools.NewURLScreener(0)
	read.AddBytes(tools.RouteSnapshotRead, []byte(file[:16]))
	read.AddBytes(tools.RouteSnapshotRead, []byte(file[16:]))
	presendWantAllowed(t, read.ScreenQuery(searchQuery("about "+across))) // the earlier corpus had no such window
	presendWantRule(t, seededFrom(read, file).ScreenQuery(searchQuery("about "+across)), tools.RuleCanary)
}

// Lines 13 and 14: the model's sentence is not corpus, and an answer with no
// kept byte seeds nothing.
func TestAnswerSeed_Lines13And14SentenceIsNotCorpus(t *testing.T) {
	const quote, sentence = "quoted-line-from-the-file-0123456789-abc", "my-own-sentence-in-the-models-words"
	read := tools.NewURLScreener(0)
	read.AddBytes(tools.RouteSnapshotRead, []byte(quote))
	later := seededFrom(read, sentence+" "+quote)
	presendWantRule(t, later.Screen("https://pub.test/x?q="+quote[3:19]), tools.RuleCanary)
	presendWantAllowed(t, later.Screen("https://pub.test/x?q="+sentence[3:19]))
	none := seededFrom(read, sentence)
	presendWantAllowed(t, none.Screen("https://pub.test/x?q="+sentence[3:19]))
	if len(none.CanarySet()) != 0 {
		t.Fatalf("an answer with no kept byte seeded %d windows", len(none.CanarySet()))
	}
}
