package engine_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const (
	moreZoneName   = "zone-only-bytes-here"
	moreFirstName  = "first-request-path-name"
	moreTargetName = "redirect-target-only-name"
	moreInputName  = "retry-source-input-name"
	moreFileName   = "only-a-file-holds-this"
)

func wantCanary(t *testing.T, sh *searchHarness, c journal.ToolCall) {
	t.Helper()
	if c.Status != journal.ToolCallError || c.Result == nil || c.Result.ErrorCode != tools.ErrCodeRefused {
		t.Fatalf("call %s: status %q, want a refusal", c.Name, c.Status)
	}
	if text := resultText(t, sh, c); !strings.Contains(text, tools.RuleCanary) {
		t.Fatalf("call %s refused without rule %q: %s", c.Name, tools.RuleCanary, text)
	}
}

// wantCanaryAt checks that each call at the given indexes was refused by the
// canary rule.
func wantCanaryAt(t *testing.T, sh *searchHarness, calls []journal.ToolCall, at ...int) {
	t.Helper()
	for _, i := range at {
		wantCanary(t, sh, calls[i])
	}
}

// v27 acceptance line 4a: bytes that stood only in the zone of an address
// literal of an executed URL are not public, so a file's copy of them is
// refused in a later URL to the same recipient. An IPv4-mapped literal loses
// its zone when the transport unmaps it, so the call is sent and executed.
func TestPublicSeedZoneOfAddressLiteralAddsNothing(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(moreZoneName)})
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {
			toolStepWith(fetchCall("a1", "https://[::ffff:93.184.216.34%25"+moreZoneName+"]/first")), allowReply(),
			enginetest.Reply("first answer"),
			toolStepWith(call("b0", tools.NameReadFile, `{"path":"notes.txt"}`)),
			toolStepWith(fetchCall("b1", "https://[::ffff:93.184.216.34]/"+moreZoneName)),
			enginetest.Reply("second answer"),
		},
	}, okPage)
	first := submitSolo(t, sh.Harness, toolReq("s1", "web", dir))
	wantCalls(t, toolCalls(t, sh.Harness, first.TurnID), executed)
	second, err := sh.Engine.Submit(inLine("s2", "again", &first.ConversationID, nil, dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, second.TurnID)
	wantCalls(t, calls, executed, refused)
	wantCanary(t, sh, calls[1])
}

// v27 section 3, item 2: a call that followed a redirect adds its first
// request and no redirect target. A later URL holding a name from the first
// request, which a file also holds, is allowed; one holding a name that stood
// only in the target is refused by the canary. The server saw the target.
func TestPublicSeedRedirectFirstRequestPublicTargetNot(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(moreFirstName, moreTargetName)})
	var sent []string
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {
			toolStepWith(fetchCall("a1", seedURL(fetchHost, moreFirstName))), allowReply(), allowReply(),
			enginetest.Reply("first answer"),
			toolStepWith(call("b0", tools.NameReadFile, `{"path":"notes.txt"}`)),
			toolStepWith(fetchCall("b1", seedURL(fetchHost, "again/"+moreFirstName))), allowReply(),
			toolStepWith(fetchCall("b2", seedURL(fetchHost, "again/"+moreTargetName))),
			enginetest.Reply("second answer"),
		},
	}, func(w http.ResponseWriter, r *http.Request) {
		sent = append(sent, r.URL.Path)
		if r.URL.Path == "/"+moreFirstName {
			http.Redirect(w, r, "/"+moreTargetName, http.StatusFound)
			return
		}
		okPage(w, r)
	})
	first := submitSolo(t, sh.Harness, toolReq("s1", "web", dir))
	wantCalls(t, toolCalls(t, sh.Harness, first.TurnID), executed)
	if got := strings.Join(sent, " "); !strings.Contains(got, "/"+moreTargetName) {
		t.Fatalf("the redirect target was never requested: %v", sent)
	}
	second, err := sh.Engine.Submit(inLine("s2", "again", &first.ConversationID, nil, dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, second.TurnID)
	wantCalls(t, calls, executed, executed, refused)
	wantCanary(t, sh, calls[2])
}

// v27 section 3, item 2, queries, and deliverable 5: the same provider host
// after the engine is started again keeps an earlier query public as a query.
func TestPublicSeedEarlierQuerySameHostAfterRestart(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(seedNameQ)})
	sh := newSearchHarness(t, searchRoster(searchTable), map[string][]fake.Step{
		"author": {toolStepWith(searchCall("a1", seedNameQ)), allowReply(), enginetest.Reply("first answer")},
	})
	first := submitSolo(t, sh.Harness, toolReq("s1", "web", dir))
	wantCalls(t, toolCalls(t, sh.Harness, first.TurnID), executed)
	sh.Crash()
	again := newSearchHarness(t, searchRoster(searchTable), map[string][]fake.Step{
		"author": {
			toolStepWith(call("b0", tools.NameReadFile, `{"path":"notes.txt"}`)),
			toolStepWith(searchCall("b1", seedNameQ)), allowReply(),
			enginetest.Reply("second answer"),
		},
	}, enginetest.OnJournalOf(sh.Harness))
	second, err := again.Engine.Submit(inLine("s2", "again", &first.ConversationID, nil, dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, again.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
	wantCalls(t, toolCalls(t, again.Harness, second.TurnID), executed, executed)
}

// v27 deliverable 3: an executed query of a run whose manifest records no
// search provider host adds nothing, even when the present run has one. The
// earlier turn is recorded under a run whose manifest has no search host, the
// engine is started again on the configured host, and the file's copy of the
// query is refused by the canary.
func TestPublicSeedEarlierQueryOfHostlessRunAddsNothing(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(seedNameQ)})
	sh := newSearchHarness(t, searchRoster(searchTable), map[string][]fake.Step{
		"author": {toolStepWith(searchCall("a1", seedNameQ)), allowReply(), enginetest.Reply("first answer")},
	})
	first := submitSolo(t, sh.Harness, toolReq("s1", "web", dir))
	wantCalls(t, toolCalls(t, sh.Harness, first.TurnID), executed)
	sh.Crash()
	again := newSearchHarness(t, searchRoster(searchTable), map[string][]fake.Step{
		"author": {
			toolStepWith(call("b0", tools.NameReadFile, `{"path":"notes.txt"}`)),
			toolStepWith(searchCall("b1", seedNameQ)),
			enginetest.Reply("second answer"),
		},
	}, enginetest.OnJournalOf(sh.Harness))
	// A run's manifest is immutable, so the fixture records a hostless run
	// beside the first and moves the earlier turn onto it.
	conn := again.DB.Conn()
	if _, err := conn.Exec(`INSERT INTO runs (id, created_at, manifest, manifest_hash, kind, state)
		SELECT 'hostless-run', r.created_at, json_remove(r.manifest, '$.roster.tools.web.search.host'), 'hostless', r.kind, r.state
		FROM runs r JOIN turns t ON t.run_id = r.id WHERE t.id = ?`, first.TurnID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE turns SET run_id = 'hostless-run' WHERE id = ?`, first.TurnID); err != nil {
		t.Fatal(err)
	}
	var host string
	if err := conn.QueryRow(`SELECT COALESCE(json_extract(r.manifest, '$.roster.tools.web.search.host'), '')
		FROM runs r JOIN turns t ON t.run_id = r.id WHERE t.id = ?`, first.TurnID).Scan(&host); err != nil || host != "" {
		t.Fatalf("earlier run's search host = %q, %v; want none", host, err)
	}
	second, err := again.Engine.Submit(inLine("s2", "again", &first.ConversationID, nil, dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, again.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, again.Harness, second.TurnID)
	wantCalls(t, calls, executed, refused)
	wantCanary(t, again, calls[1])
}

// v27 deliverable 5 and section 3, item 2 ("by any role"): a later submit and
// each retry seed the same public set. A URL a reviewer executed in an earlier
// turn is public, so the attachment's copy of it is allowed; the input of the
// retry's source is public; a name only the attachment holds is refused by the
// canary, which is the attachment adding nothing. The first retry's URL holds
// both public names, so it executes only if both sources seed the retry.
func TestPublicSeedRetrySubmitAfterReviewerFetch(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"att.txt": seedNotes(seedNameA, moreInputName, moreFileName)})
	sh := newFetchHarness(t, reviewerSearchRoster(t), map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), enginetest.Reply(authorText), enginetest.Reply(authorText), enginetest.Reply(authorText)},
		"reviewer": {
			// A reviewer's tool step is one call, so each turn makes one.
			toolStepWith(fetchCall("r1", seedURL(fetchHost, seedNameA))), allowReply(), blockStep("b1"),
			toolStepWith(fetchCall("r2", seedURL(fetchHost, seedNameA))), allowReply(), blockStep("b2"),
			// The retry sends both: a name public only by an earlier
			// reviewer's executed URL, and one only by the source's input.
			toolStepWith(fetchCall("r3", seedURL(fetchHost, seedNameA+"/"+moreInputName))), allowReply(), blockStep("b3"),
			toolStepWith(fetchCall("r4", seedURL(fetchHost, moreFileName))), blockStep("b4"),
		},
	}, okPage)
	submit := func(req wire.SubmitRequest, want string) string {
		t.Helper()
		reply, err := sh.Engine.Submit(req)
		if err != nil {
			t.Fatal(err)
		}
		if row := waitEnded(t, sh.Harness, reply.TurnID); row.TerminalState != engine.StateIncomplete || row.CandidateID == "" {
			t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
		}
		calls := reviewerCallsOf(t, sh.Harness, reply.TurnID, "reviewer")
		if want == "refused" {
			wantCalls(t, calls, refused)
			wantCanary(t, sh, calls[0])
		} else {
			wantCalls(t, calls, executed)
		}
		return reply.TurnID
	}
	first := inLine("s1", "plain", nil, nil, dir)
	first.Preset = sp("revweb")
	conv := wire.SubmitRequest{}
	reply, err := sh.Engine.Submit(first)
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, sh.Harness, reply.TurnID)
	conv.ConversationID = &reply.ConversationID

	second := inLine("s2", "q "+moreInputName, conv.ConversationID, nil, dir)
	second.Preset = sp("revweb")
	second.Attachments = []string{"att.txt"}
	turn := submit(second, "executed")
	turn = submit(wire.SubmitRequest{SubmissionID: "rt1", RetryOf: turn}, "executed")
	submit(wire.SubmitRequest{SubmissionID: "rt2", RetryOf: turn}, "refused")
}

// v27 deliverable 3: a query whose run's manifest records no search provider
// host adds nothing.
func TestManifestSearchHostEmptyWhenNoneRecorded(t *testing.T) {
	for _, m := range []string{"", "{}", `{"roster":{"tools":{"web":{}}}}`, "not json", `{"roster":{"tools":{"web":{"search":{"host":""}}}}}`} {
		if got := engine.ManifestSearchHostForTest(m); got != "" {
			t.Errorf("manifest %q gave host %q", m, got)
		}
	}
	if got := engine.ManifestSearchHostForTest(`{"roster":{"tools":{"web":{"search":{"host":"Search.TEST."}}}}}`); got != "search.test" {
		t.Errorf("host = %q, want search.test", got)
	}
}
