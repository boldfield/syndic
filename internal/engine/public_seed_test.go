package engine_test

import (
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
	seedNameA = "alpha-bravo-charlie-delta"
	seedNameB = "echo-foxtrot-golf-hotel"
	seedNameC = "india-juliet-kilo-lima"
	seedNameD = "mike-november-oscar-papa"
	seedNameE = "quebec-romeo-sierra-tango"
	seedNameF = "uniform-victor-whiskey-xray"
	seedNameG = "yankee-zulu-amber-bishop"
	seedNameQ = "cobalt-dune-ember-fjord"
)

func seedNotes(names ...string) string {
	out := ""
	for _, n := range names {
		out += n + "\n"
	}
	return out
}

func seedURL(host, path string) string { return "https://" + host + "/" + path }

// v27 acceptance line 3: the user's words, in this submit and in an included
// earlier turn, are public for every call; an attachment is not.
func TestPublicSeedUserInputAllowedAttachmentRefused(t *testing.T) {
	dir := workspaceWith(t, map[string]string{
		"notes.txt": seedNotes(seedNameA, seedNameB, seedNameC),
		"att.txt":   seedNotes(seedNameD),
	})
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {
			enginetest.Reply("first answer"),
			toolStepWith(call("c1", tools.NameReadFile, `{"path":"notes.txt"}`)),
			toolStepWith(fetchCall("c2", seedURL(fetchHost, seedNameA))), allowReply(),
			toolStepWith(fetchCall("c3", seedURL(fetchHost, seedNameB))), allowReply(),
			toolStepWith(fetchCall("c4", seedURL(fetchHost, seedNameC))),
			toolStepWith(fetchCall("c5", seedURL(fetchHost, seedNameD))),
			enginetest.Reply("second answer"),
		},
	}, okPage)
	first, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "look at " + seedNameA, Preset: sp("web"), Workspace: dir})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, first.TurnID, engine.StateSoloComplete, "solo_ok")
	second, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "and " + seedNameB, Preset: sp("web"), Workspace: dir,
		ConversationID: &first.ConversationID, Attachments: []string{"att.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, second.TurnID)
	wantCalls(t, calls,
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallError, tools.ErrCodeRefused},
		[2]string{journal.ToolCallError, tools.ErrCodeRefused})
	wantCanaryAt(t, sh, calls, 3, 4)
}

// v27 acceptance lines 4, 4a (earlier turns) and 8: an executed URL of an
// earlier turn is public for its recipient only, a refused call and a denied
// one add nothing, and the fragment adds nothing.
func TestPublicSeedEarlierFetches(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(seedNameA, seedNameE, seedNameF, seedNameG)})
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {
			// Turn 1: an executed fetch, a fragment, one denied by the referee,
			// then the file read and a fetch the canary refuses.
			toolStepWith(fetchCall("a1", seedURL(fetchHost, seedNameA))), allowReply(),
			toolStepWith(fetchCall("a2", seedURL(fetchHost, "x#"+seedNameG))), allowReply(),
			toolStepWith(fetchCall("a3", seedURL(fetchHost, seedNameF))), denyReply(),
			toolStepWith(call("a4", tools.NameReadFile, `{"path":"notes.txt"}`)),
			toolStepWith(fetchCall("a5", seedURL(fetchHost, seedNameE))),
			enginetest.Reply("first answer"),
			// Turn 2.
			toolStepWith(call("b0", tools.NameReadFile, `{"path":"notes.txt"}`)),
			toolStepWith(fetchCall("b1", "https://PUB.test:443/"+seedNameA)), allowReply(),
			toolStepWith(fetchCall("b2", seedURL("other.test", seedNameA))),
			toolStepWith(fetchCall("b3", "https://"+fetchHost+":8443/"+seedNameA)),
			toolStepWith(fetchCall("b4", "http://"+fetchHost+"/"+seedNameA)),
			toolStepWith(fetchCall("b5", seedURL(fetchHost, seedNameE))),
			toolStepWith(fetchCall("b6", seedURL(fetchHost, seedNameF))),
			toolStepWith(fetchCall("b7", seedURL(fetchHost, seedNameG))),
			// The first URL whole, windows across scheme and host included.
			toolStepWith(fetchCall("b8", seedURL(fetchHost, seedNameA))), allowReply(),
			enginetest.Reply("second answer"),
		},
	}, okPage)
	first, err := sh.Engine.Submit(toolReq("s1", "web", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, first.TurnID, engine.StateSoloComplete, "solo_ok")
	wantCalls(t, toolCalls(t, sh.Harness, first.TurnID),
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallError, tools.ErrCodeRefused},
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallError, tools.ErrCodeRefused})
	second, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "again", Preset: sp("web"), Workspace: dir, ConversationID: &first.ConversationID})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, second.TurnID)
	wantCalls(t, calls,
		[2]string{journal.ToolCallExecuted, ""}, // the read
		[2]string{journal.ToolCallExecuted, ""}, // same recipient, other spelling
		refused, refused, refused,               // other host, other port, other scheme
		refused, refused, refused, // refused, denied and fragment-only bytes
		[2]string{journal.ToolCallExecuted, ""})
	wantCanaryAt(t, sh, calls, 2, 3, 4, 5, 6, 7)
}

// v27 acceptance lines 4a and 8, queries: an earlier query is public for a
// later query and for no fetch, and not after the engine is started again
// with another provider host.
func TestPublicSeedEarlierQueries(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(seedNameQ)})
	scripts := map[string][]fake.Step{
		"author": {
			toolStepWith(searchCall("a1", seedNameQ)), allowReply(),
			toolStepWith(call("a2", tools.NameReadFile, `{"path":"notes.txt"}`)),
			enginetest.Reply("first answer"),
			toolStepWith(call("b0", tools.NameReadFile, `{"path":"notes.txt"}`)),
			toolStepWith(searchCall("b1", seedNameQ)), allowReply(),
			toolStepWith(fetchCall("b2", seedURL(fetchHost, seedNameQ))),
			enginetest.Reply("second answer"),
		},
	}
	sh := newSearchHarness(t, searchRoster(searchTable), scripts)
	first := submitSolo(t, sh.Harness, toolReq("s1", "web", dir))
	second, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "again", Preset: sp("web"), Workspace: dir, ConversationID: &first.ConversationID})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, second.TurnID)
	wantCalls(t, calls,
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallError, tools.ErrCodeRefused})
	wantCanaryAt(t, sh, calls, 2)

	// Started again with another provider host: the earlier query is refused.
	sh.Crash()
	other := newSearchHarness(t, searchRoster(`
[tools.web.search]
provider = "fake"
host = "other-search.test"
auth = { source = "env", name = "SEARCH_KEY" }
`), map[string][]fake.Step{
		"author": {
			toolStepWith(call("c0", tools.NameReadFile, `{"path":"notes.txt"}`)),
			toolStepWith(searchCall("c1", seedNameQ)),
			enginetest.Reply("third answer"),
		},
	}, enginetest.OnJournalOf(sh.Harness))
	third, err := other.Engine.Submit(wire.SubmitRequest{SubmissionID: "s3", Input: "once more", Preset: sp("web"), Workspace: dir, ConversationID: &first.ConversationID})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, other.Harness, third.TurnID, engine.StateSoloComplete, "solo_ok")
	calls = toolCalls(t, other.Harness, third.TurnID)
	wantCalls(t, calls,
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallError, tools.ErrCodeRefused})
	wantCanaryAt(t, other, calls, 1)
}
