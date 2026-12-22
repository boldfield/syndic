package engine_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// v27 delta, section 6 and acceptance lines 20, 20a, 20b: the record of a web
// call carries canary_public when check 1 passed some URL or query of the call
// by the public set.

const (
	recName  = "record-name-alpha-01"
	recOther = "record-name-bravo-02"
)

// recordPublic is the call's canary_public as the journal's row has it.
func recordPublic(c journal.ToolCall) bool {
	return c.Result != nil && c.Result.CanaryPublic != nil && *c.Result.CanaryPublic
}

// eventPublic is the member of the call's tool_result event: present, true, or
// absent. Any other value fails the test.
func eventPublic(t *testing.T, sh *searchHarness, c journal.ToolCall) bool {
	t.Helper()
	events, err := sh.Store.EventsSince(0, 10000)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Kind != wire.EventKindToolResult {
			continue
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(ev.Data, &body); err != nil {
			t.Fatal(err)
		}
		var id string
		_ = json.Unmarshal(body["call_id"], &id)
		if id != c.ID {
			continue
		}
		raw, ok := body["canary_public"]
		if ok && string(raw) != "true" {
			t.Fatalf("call %s event carries canary_public %s, want true or absent", c.Name, raw)
		}
		return ok
	}
	t.Fatalf("no tool_result event for call %s", c.Name)
	return false
}

func wantPublic(t *testing.T, sh *searchHarness, calls []journal.ToolCall, want ...bool) {
	t.Helper()
	if len(calls) != len(want) {
		t.Fatalf("%d calls, want %d", len(calls), len(want))
	}
	for i, c := range calls {
		if got := recordPublic(c); got != want[i] {
			t.Errorf("call %d (%s): journal canary_public = %v, want %v", i, c.Name, got, want[i])
		}
		if got := eventPublic(t, sh, c); got != want[i] {
			t.Errorf("call %d (%s): event canary_public = %v, want %v", i, c.Name, got, want[i])
		}
	}
}

func recordPages(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/leak":
		_, _ = w.Write([]byte("the page names " + recName))
	case "/start":
		http.Redirect(w, r, "/go/"+recName, http.StatusFound)
	case "/both/" + recName:
		http.Redirect(w, r, "/next/"+recOther, http.StatusFound)
	default:
		okPage(w, r)
	}
}

// Lines 20 and 20b: a fetch and a search allowed by the rule carry the member;
// a call that held no corpus window, a call of another tool, and a call
// allowed by the rule and then denied by the referee, which does carry it.
func TestCanaryPublicRecordedOnWebCalls(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(recName)})
	sh := newFetchHarness(t, searchRoster(searchTable), map[string][]fake.Step{
		"author": {
			readNotesStep(),
			toolStepWith(fetchCall("c1", seedURL(fetchHost, "leak"))), allowReply(),
			toolStepWith(fetchCall("c2", seedURL(otherHost, recName))), allowReply(),
			toolStepWith(searchCall("c3", recName)), allowReply(),
			toolStepWith(fetchCall("c4", seedURL(otherHost, recName+"/denied"))), denyReply(),
			toolStepWith(searchCall("c5", "unrelated words")), allowReply(),
			enginetest.Reply("answer"),
		},
	}, recordPages, enginetest.WithSearchProvider(fakeProvider{}))
	calls := runTurn(t, sh, "question", dir)
	wantCalls(t, calls, executed, executed, executed, executed, refused, executed)
	wantPublic(t, sh, calls, false, false, true, true, true, false)
}

// Line 20a: a fetch whose own URL holds no corpus window and whose same-host
// redirect target passes check 1 by the rule carries the member.
func TestCanaryPublicRecordedOnRedirectTarget(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(recName)})
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {
			readNotesStep(),
			toolStepWith(fetchCall("c1", seedURL(fetchHost, "leak"))), allowReply(),
			toolStepWith(fetchCall("c2", seedURL(fetchHost, "start"))), allowReply(), allowReply(),
			enginetest.Reply("answer"),
		},
	}, recordPages)
	calls := runTurn(t, sh, "question", dir)
	wantCalls(t, calls, executed, executed, executed)
	wantPublic(t, sh, calls, false, false, true)
}

// Line 20a: a fetch whose first hop passes by the rule and whose second is
// refused by the canary carries the member, with the refusal journaled as
// today: the rule and the full URL.
func TestCanaryPublicStaysWhenALaterHopIsRefusedByTheCanary(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(recName, recOther)})
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {
			readNotesStep(),
			toolStepWith(fetchCall("c1", seedURL(fetchHost, "leak"))), allowReply(),
			toolStepWith(fetchCall("c2", seedURL(fetchHost, "both/"+recName))), allowReply(),
			enginetest.Reply("answer"),
		},
	}, recordPages)
	calls := runTurn(t, sh, "question", dir)
	wantCalls(t, calls, executed, executed, refused)
	wantCanary(t, sh, calls[2])
	if text := resultText(t, sh, calls[2]); !strings.Contains(text, seedURL(fetchHost, "next/"+recOther)) {
		t.Fatalf("refusal %q, want the full URL of the second hop", text)
	}
	wantPublic(t, sh, calls, false, false, true)
}

// A call refused by the canary at its first hop, with no earlier hop passed,
// carries nothing, though a public window was in the URL.
func TestCanaryPublicNotRecordedOnARefusedFirstHop(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(recOther)})
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {
			readNotesStep(),
			toolStepWith(fetchCall("c1", seedURL(fetchHost, recOther))),
			enginetest.Reply("answer"),
		},
	}, recordPages)
	calls := runTurn(t, sh, "question", dir)
	wantCalls(t, calls, executed, refused)
	wantPublic(t, sh, calls, false, false)
}

// A call that passed by the rule and was then abandoned carries the member.
func TestCanaryPublicRecordedOnAbandonedCall(t *testing.T) {
	turnCh := make(chan string, 1)
	var sh *searchHarness
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(recName)})
	sh = newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {
			readNotesStep(),
			toolStepWith(fetchCall("c1", seedURL(fetchHost, "leak"))), allowReply(),
			toolStepWith(fetchCall("c2", seedURL(otherHost, recName+"/abandon"))), allowReply(),
			enginetest.Reply("unused"),
		},
	}, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/abandon") {
			_ = sh.Engine.Cancel(<-turnCh)
		}
		recordPages(w, r)
	})
	reply, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "one", Preset: sp("web"), Workspace: dir})
	if err != nil {
		t.Fatal(err)
	}
	turnCh <- reply.TurnID
	if row := waitEnded(t, sh.Harness, reply.TurnID); row.TerminalState != engine.StateCancelled {
		t.Fatalf("turn ended %q %q, want cancelled", row.TerminalState, row.TerminalReason)
	}
	calls := toolCalls(t, sh.Harness, reply.TurnID)
	wantCalls(t, calls, executed, executed, [2]string{journal.ToolCallAbandoned, ""})
	wantPublic(t, sh, calls, false, false, true)
}

// The hello carries the one feature name.
func TestHelloCarriesCanaryPublic(t *testing.T) {
	sh := newFetchHarness(t, searchRoster(""), nil, okPage)
	for _, f := range sh.Engine.Hello().Features {
		if f == wire.FeatureCanaryPublic {
			if f != "canary_public" {
				t.Fatalf("feature named %q, want canary_public", f)
			}
			return
		}
	}
	t.Fatal("hello lacks the canary_public feature")
}

// The hello lists tip (v28 delta, section 5, line 18).
func TestHelloListsTip(t *testing.T) {
	sh := newFetchHarness(t, searchRoster(""), nil, okPage)
	for _, f := range sh.Engine.Hello().Features {
		if f == "tip" {
			return
		}
	}
	t.Fatal("hello lacks the tip feature")
}
