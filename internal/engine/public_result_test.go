package engine_test

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Names of at least 20 bytes that a file holds in the tests below.
const (
	resNameA = "result-name-alpha-one"
	resNameB = "result-name-bravo-two"
	resNameC = "result-name-charlie-3"
	resNameD = "result-name-delta-four"
	resNameE = "result-name-echo-five"
	resNameF = "result-name-foxtrot-6"
	resNameG = "result-name-golf-seven"

	otherHost = "other.test"

	keyOff = "[tools.web]\nfetched_pages_public = false\n"
)

const readNotes = `{"path":"notes.txt"}`

func readNotesStep() fake.Step { return toolStepWith(call("r0", tools.NameReadFile, readNotes)) }

// resPages serves a path from pages (keyed by the request path) and a search
// from searches (keyed by the query); anything else is the plain page.
func resPages(pages, searches map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			if body, ok := searches[r.URL.Query().Get("q")]; ok {
				_, _ = fmt.Fprint(w, body)
				return
			}
			_, _ = fmt.Fprint(w, searchBody)
			return
		}
		if body, ok := pages[r.URL.Path]; ok {
			_, _ = fmt.Fprint(w, body)
			return
		}
		okPage(w, r)
	}
}

func runTurn(t *testing.T, sh *searchHarness, input, dir string) []journal.ToolCall {
	t.Helper()
	reply, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s-" + input, Input: input, Preset: sp("web"), Workspace: dir})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	return toolCalls(t, sh.Harness, reply.TurnID)
}

// v27 acceptance line 1: a search for a name a file holds is refused; after a
// search in other words whose result returns the name, the same search and a
// fetch whose path holds the name are allowed. Under the default key.
func TestPublicResultSearchResultMakesNamePublic(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameA)})
	sh := newFetchHarness(t, searchRoster(searchTable), map[string][]fake.Step{
		"author": {
			readNotesStep(),
			toolStepWith(searchCall("c1", resNameA)),
			toolStepWith(searchCall("c2", "other words")), allowReply(),
			toolStepWith(searchCall("c3", resNameA)), allowReply(),
			toolStepWith(fetchCall("c4", seedURL(fetchHost, resNameA))), allowReply(),
			enginetest.Reply("answer"),
		},
	}, resPages(nil, map[string]string{"other words": `[{"extract":"about ` + resNameA + `"}]`}), enginetest.WithSearchProvider(fakeProvider{}))
	calls := runTurn(t, sh, "question", dir)
	wantCalls(t, calls, executed, refused, executed, executed, executed)
	wantCanaryAt(t, sh, calls, 1)
}

// v27 acceptance line 2: in one tool step a fetch whose result returns the
// name is followed by a fetch whose URL holds it; the second is allowed.
func TestPublicResultSameStepFetchThenURL(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameA)})
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {
			readNotesStep(),
			toolStepWith(fetchCall("c1", seedURL(fetchHost, "leak")), fetchCall("c2", seedURL(otherHost, resNameA))), allowReply(), allowReply(),
			enginetest.Reply("answer"),
		},
	}, resPages(map[string]string{"/leak": "the page names " + resNameA}, nil))
	calls := runTurn(t, sh, "question", dir)
	wantCalls(t, calls, executed, executed, executed)
}

// v27 acceptance line 10a: with the key false a name a fetched page returned
// is refused in a later URL and a later query, a name a search result returned
// is allowed, and so are the user's words and an executed URL.
func TestPublicResultKeyFalse(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameA, resNameB, resNameC, resNameD)})
	sh := newFetchHarness(t, searchRoster(keyOff+searchTable), map[string][]fake.Step{
		"author": {
			toolStepWith(fetchCall("c0", seedURL(fetchHost, resNameD))), allowReply(),
			readNotesStep(),
			toolStepWith(fetchCall("c1", seedURL(fetchHost, "pagea"))), allowReply(),
			toolStepWith(fetchCall("c2", seedURL(otherHost, resNameA))),
			toolStepWith(searchCall("c3", resNameA)),
			toolStepWith(searchCall("c4", "find bravo")), allowReply(),
			toolStepWith(fetchCall("c5", seedURL(otherHost, resNameB))), allowReply(),
			toolStepWith(fetchCall("c6", seedURL(fetchHost, resNameD))), allowReply(),
			toolStepWith(fetchCall("c7", seedURL(otherHost, resNameC))), allowReply(),
			enginetest.Reply("answer"),
		},
	}, resPages(map[string]string{"/pagea": "page names " + resNameA}, map[string]string{"find bravo": "result names " + resNameB}),
		enginetest.WithSearchProvider(fakeProvider{}))
	calls := runTurn(t, sh, "please use "+resNameC, dir)
	wantCalls(t, calls, executed, executed, executed, refused, refused, executed, executed, executed, executed)
	wantCanaryAt(t, sh, calls, 3, 4)
}

// v27 acceptance line 10b: a host returns 16 bytes a file also holds. With the
// key absent a later URL carrying them to another host passes the canary; with
// the key false it is refused.
func TestPublicResultOtherHostByKey(t *testing.T) {
	for _, tc := range []struct {
		name, extra string
		want        [2]string
	}{{"absent", "", executed}, {"false", keyOff, refused}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameA)})
			sh := newFetchHarness(t, searchRoster(tc.extra), map[string][]fake.Step{
				"author": {
					readNotesStep(),
					toolStepWith(fetchCall("c1", seedURL(fetchHost, "p"))), allowReply(),
					toolStepWith(fetchCall("c2", seedURL(otherHost, resNameA[:16]))), allowReply(),
					enginetest.Reply("answer"),
				},
			}, resPages(map[string]string{"/p": resNameA[:16]}, nil))
			calls := runTurn(t, sh, "question", dir)
			wantCalls(t, calls, executed, executed, tc.want)
			wantPublic(t, sh, calls, false, false, tc.want == executed)
		})
	}
}

// v27 acceptance lines 11a and 11b: what a call itself sent is not made public
// for every recipient by a page that repeats it, whether or not the corpus
// holds anything when the page arrives, in the form sent or percent-decoded,
// and for a search whose response repeats its query. A name the request did
// not hold is public; the request's own URL stays public for its recipient.
func TestPublicResultRepeatedRequestStaysWithRecipient(t *testing.T) {
	enc := strings.ReplaceAll(resNameC, "-", "%2D")
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameA, resNameB, resNameC, resNameD)})
	sh := newFetchHarness(t, searchRoster(searchTable), map[string][]fake.Step{
		"author": {
			// Before any file is read, so the corpus is empty.
			toolStepWith(fetchCall("c1", seedURL(fetchHost, resNameA))), allowReply(),
			toolStepWith(fetchCall("c2", seedURL(fetchHost, enc))), allowReply(),
			toolStepWith(searchCall("c3", resNameD)), allowReply(),
			readNotesStep(),
			toolStepWith(fetchCall("c4", seedURL(otherHost, resNameA))),
			toolStepWith(fetchCall("c5", seedURL(otherHost, resNameB))), allowReply(),
			toolStepWith(fetchCall("c6", seedURL(otherHost, resNameC))),
			toolStepWith(fetchCall("c7", seedURL(otherHost, resNameD))),
			toolStepWith(fetchCall("c8", seedURL(fetchHost, resNameA))), allowReply(),
			toolStepWith(searchCall("c9", resNameD)), allowReply(),
			// The echo, after the name is public for the recipient and in the
			// corpus, did not make it public for another recipient.
			toolStepWith(fetchCall("c10", seedURL(otherHost, resNameA))),
			toolStepWith(fetchCall("c11", seedURL(otherHost, resNameD))),
			enginetest.Reply("answer"),
		},
	}, resPages(map[string]string{
		"/" + resNameA: "repeats " + resNameA + " and " + resNameB,
		"/" + resNameC: "repeats " + resNameC,
	}, map[string]string{resNameD: "you searched " + resNameD}), enginetest.WithSearchProvider(fakeProvider{}))
	calls := runTurn(t, sh, "question", dir)
	wantCalls(t, calls, executed, executed, executed, executed, refused, executed, refused, refused, executed, executed, refused, refused)
	wantCanaryAt(t, sh, calls, 4, 6, 7, 10, 11)
	if got := resultText(t, sh, calls[1]); !strings.Contains(got, resNameC) {
		t.Errorf("the percent-encoded fetch's page does not echo the name: %q", got)
	}
}

// v27 acceptance line 11c: a name sent to one host before any file held it
// comes back from that host in a later turn; a URL carrying it to another host
// then passes with the key absent and is refused with the key false.
func TestPublicResultHostReturnsEarlierRequest(t *testing.T) {
	for _, tc := range []struct {
		name, extra string
		want        [2]string
	}{{"absent", "", executed}, {"false", keyOff, refused}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameA)})
			sh := newFetchHarness(t, searchRoster(tc.extra), map[string][]fake.Step{
				"author": {
					toolStepWith(fetchCall("c1", seedURL(fetchHost, resNameA))), allowReply(),
					enginetest.Reply("first answer"),
					readNotesStep(),
					toolStepWith(fetchCall("c2", seedURL(fetchHost, "elsewhere"))), allowReply(),
					toolStepWith(fetchCall("c3", seedURL(otherHost, resNameA))), allowReply(),
					enginetest.Reply("second answer"),
				},
			}, resPages(map[string]string{"/elsewhere": "returns " + resNameA}, nil))
			firstReply, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "one", Preset: sp("web"), Workspace: dir})
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, sh.Harness, firstReply.TurnID, engine.StateSoloComplete, "solo_ok")
			wantCalls(t, toolCalls(t, sh.Harness, firstReply.TurnID), executed)
			conv := firstReply.ConversationID
			reply, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "two", Preset: sp("web"), Workspace: dir, ConversationID: &conv})
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
			calls := toolCalls(t, sh.Harness, reply.TurnID)
			wantCalls(t, calls, executed, executed, tc.want)
			wantPublic(t, sh, calls, false, false, tc.want == executed)
		})
	}
}

// v27 acceptance line 4a (the redirect, in the same turn): a fetch that
// followed a same-host redirect to a path holding a name adds the target to
// nothing, so a later URL to that recipient holding it is refused.
func TestPublicResultRedirectTargetAddsNothing(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameA)})
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {
			toolStepWith(fetchCall("c1", seedURL(fetchHost, "start"))), allowReply(), allowReply(),
			readNotesStep(),
			toolStepWith(fetchCall("c2", seedURL(fetchHost, resNameA))),
			enginetest.Reply("answer"),
		},
	}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/"+resNameA, http.StatusFound)
			return
		}
		okPage(w, r)
	})
	calls := runTurn(t, sh, "question", dir)
	wantCalls(t, calls, executed, executed, refused)
	wantCanaryAt(t, sh, calls, 2)
}

// v27 acceptance line 8 (this turn), the carried review items, and item 2 for
// a search: a refused call and one that failed after it was sent add neither
// URL nor result; a request to the search provider's host made by a fetch
// makes nothing public for a search; an executed query is public for a later
// search and for no fetch.
func TestPublicResultRefusedAndFailedAddNothing(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameA, resNameB, resNameC, resNameD, resNameE)})
	sh := newFetchHarness(t, searchRoster(searchTable), map[string][]fake.Step{
		"author": {
			// Sent and failed on the server's status; its body names resNameB.
			toolStepWith(fetchCall("c1", seedURL(fetchHost, resNameA))), allowReply(),
			// A fetch to the search provider's host; an executed query.
			toolStepWith(fetchCall("c2", seedURL(searchHost, resNameC))), allowReply(),
			toolStepWith(searchCall("c3", resNameD)), allowReply(),
			readNotesStep(),
			toolStepWith(fetchCall("c4", seedURL(fetchHost, resNameA))),
			toolStepWith(fetchCall("c5", seedURL(otherHost, resNameB))),
			toolStepWith(searchCall("c6", resNameC)),
			toolStepWith(searchCall("c7", resNameD)), allowReply(),
			toolStepWith(fetchCall("c8", seedURL(fetchHost, resNameD))),
			// Refused: neither its URL nor anything else becomes public.
			toolStepWith(fetchCall("c9", seedURL(fetchHost, resNameE))),
			toolStepWith(fetchCall("c10", seedURL(fetchHost, resNameE))),
			enginetest.Reply("answer"),
		},
	}, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, resNameA) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, resNameB)
			return
		}
		okPage(w, r)
	}, enginetest.WithSearchProvider(fakeProvider{}))
	calls := runTurn(t, sh, "question", dir)
	wantCalls(t, calls, [2]string{journal.ToolCallError, tools.ErrCodeHTTPStatus}, executed, executed, executed,
		refused, refused, refused, executed, refused, refused, refused)
	wantCanaryAt(t, sh, calls, 4, 5, 6, 8, 9, 10)
}

// v27 acceptance line 9: a call that passes check 1 by the public set is still
// refused by the shape check, by the referee's deny and by the eleventh fetch
// to one host.
func TestPublicResultOtherChecksStillApply(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameA)})
	steps := []fake.Step{
		readNotesStep(),
		toolStepWith(fetchCall("l1", seedURL(fetchHost, resNameA+"?"+strings.Repeat("a", 2100)))),
		toolStepWith(fetchCall("d1", seedURL(otherHost, resNameA))), denyReply(),
	}
	for i := 0; i < 10; i++ {
		steps = append(steps, toolStepWith(fetchCall(fmt.Sprintf("f%d", i), seedURL(fetchHost, resNameA))), allowReply())
	}
	steps = append(steps, toolStepWith(fetchCall("f10", seedURL(fetchHost, resNameA))), enginetest.Reply("answer"))
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{"author": steps}, okPage)
	calls := runTurn(t, sh, "use "+resNameA, dir)
	want := [][2]string{executed, {journal.ToolCallError, tools.ErrCodeRefused}, {journal.ToolCallError, tools.ErrCodeRefused}}
	for i := 0; i < 10; i++ {
		want = append(want, executed)
	}
	want = append(want, [2]string{journal.ToolCallError, tools.ErrCodeRefused})
	wantCalls(t, calls, want...)
	for i, rule := range map[int]string{1: tools.RuleShape, 2: tools.RuleReferee, 13: tools.RuleHostCount} {
		if text := resultText(t, sh, calls[i]); !strings.Contains(text, rule) {
			t.Errorf("call %d: %q does not name rule %q", i, text, rule)
		}
	}
}

// v27 acceptance line 11: the error of a canary refusal of the model's own URL
// or query is delivered whole and as it has always read, whatever the key and
// under a result limit of 256.
func TestPublicResultRefusalTextUnchanged(t *testing.T) {
	const reason = "canary: URL carries bytes from file content, command output or an earlier answer in this conversation"
	for name, extra := range map[string]string{
		"absent": "",
		"false":  keyOff,
		"small":  "[tools]\nmax_result_bytes = 256\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameA)})
			sh := newFetchHarness(t, searchRoster(extra+searchTable), map[string][]fake.Step{
				"author": {
					readNotesStep(),
					toolStepWith(fetchCall("c1", seedURL(fetchHost, resNameA))),
					toolStepWith(searchCall("c2", resNameA)),
					enginetest.Reply("answer"),
				},
			}, okPage, enginetest.WithSearchProvider(fakeProvider{}))
			calls := runTurn(t, sh, "question", dir)
			wantCalls(t, calls, executed, refused, refused)
			if got, want := resultText(t, sh, calls[1]), "fetch refused: "+reason; got != want {
				t.Errorf("fetch: %q, want %q", got, want)
			}
			if got, want := resultText(t, sh, calls[2]), "search refused: "+reason; got != want {
				t.Errorf("search: %q, want %q", got, want)
			}
		})
	}
}

// seqPages serves the n-th request for a path (keyed by the decoded request
// path) or a search (keyed by the query) the n-th body of its list, the last
// body once the list is spent; anything else is as resPages serves it.
func seqPages(pages, searches map[string][]string) http.HandlerFunc {
	var mu sync.Mutex
	seen := map[string]int{}
	next := func(key string, bodies []string) string {
		mu.Lock()
		defer mu.Unlock()
		i := seen[key]
		seen[key]++
		if i >= len(bodies) {
			i = len(bodies) - 1
		}
		return bodies[i]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			q := r.URL.Query().Get("q")
			if bodies, ok := searches[q]; ok {
				_, _ = fmt.Fprint(w, next("?"+q, bodies))
				return
			}
		} else if bodies, ok := pages[r.URL.Path]; ok {
			_, _ = fmt.Fprint(w, next(r.URL.Path, bodies))
			return
		}
		resPages(nil, nil)(w, r)
	}
}

// v27 acceptance line 11a, after the read: a name already public for its
// recipient and held by a file read since, repeated by a later page (the
// request sent plain and percent-encoded) or a later search response, stays
// with the recipient, and a fresh name only that later page or search
// response returned is public for every call. The responses before the read
// do not return the fresh names, so only the later responses can make them
// public.
func TestPublicResultEchoAfterReadKeepsRecipientAndPublishesFreshName(t *testing.T) {
	enc := strings.ReplaceAll(resNameC, "-", "%2D")
	const (
		freshEnc    = "result-name-fresh-encoded"
		freshPage   = "result-name-fresh-page"
		freshSearch = "result-name-fresh-seek"
	)
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameC, resNameD, freshEnc, freshPage, freshSearch)})
	sh := newFetchHarness(t, searchRoster(searchTable), map[string][]fake.Step{
		"author": {
			// Before the read: the URL and the query are public for their
			// recipient; the corpus is empty; no response names a fresh name.
			toolStepWith(fetchCall("c1", seedURL(fetchHost, resNameC))), allowReply(),
			toolStepWith(searchCall("c2", resNameD)), allowReply(),
			readNotesStep(),
			// The fresh names are held by the file and nothing has returned
			// them yet.
			toolStepWith(fetchCall("c3", seedURL(otherHost, freshEnc))),
			toolStepWith(fetchCall("c4", seedURL(otherHost, freshPage))),
			toolStepWith(fetchCall("c5", seedURL(otherHost, freshSearch))),
			// After the read, the same requests are allowed and their
			// responses echo the sent name and return a name nobody sent.
			toolStepWith(fetchCall("c6", seedURL(fetchHost, enc))), allowReply(),
			toolStepWith(fetchCall("c7", seedURL(fetchHost, resNameC))), allowReply(),
			toolStepWith(searchCall("c8", resNameD)), allowReply(),
			toolStepWith(fetchCall("c9", seedURL(otherHost, resNameC))),
			toolStepWith(fetchCall("c10", seedURL(otherHost, resNameD))),
			toolStepWith(fetchCall("c11", seedURL(otherHost, freshEnc))), allowReply(),
			toolStepWith(fetchCall("c12", seedURL(otherHost, freshPage))), allowReply(),
			toolStepWith(fetchCall("c13", seedURL(otherHost, freshSearch))), allowReply(),
			enginetest.Reply("answer"),
		},
	}, seqPages(map[string][]string{
		"/" + resNameC: {
			"repeats " + resNameC,
			"repeats " + resNameC + " and " + freshEnc,
			"repeats " + resNameC + " and " + freshPage,
		},
	}, map[string][]string{resNameD: {
		"you searched " + resNameD,
		"you searched " + resNameD + " and found " + freshSearch,
	}}), enginetest.WithSearchProvider(fakeProvider{}))
	calls := runTurn(t, sh, "question", dir)
	wantCalls(t, calls, executed, executed, executed, refused, refused, refused,
		executed, executed, executed, refused, refused, executed, executed, executed)
	wantCanaryAt(t, sh, calls, 3, 4, 5, 9, 10)
	for _, c := range []struct {
		i          int
		has, lacks []string
	}{
		{0, []string{resNameC}, []string{freshEnc, freshPage, freshSearch}},
		{1, []string{resNameD}, []string{freshEnc, freshPage, freshSearch}},
		{6, []string{resNameC, freshEnc}, []string{freshPage}},
		{7, []string{resNameC, freshPage}, []string{freshEnc}},
		{8, []string{resNameD, freshSearch}, nil},
	} {
		got := resultText(t, sh, calls[c.i])
		for _, n := range c.has {
			if !strings.Contains(got, n) {
				t.Errorf("call %d result %q does not hold %s", c.i, got, n)
			}
		}
		for _, n := range c.lacks {
			if strings.Contains(got, n) {
				t.Errorf("call %d result %q holds %s", c.i, got, n)
			}
		}
	}
}
