package tui

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// The transcript of calls by index rebuilt after a restart (v13 delta,
// section 8), driven through a real engine and server: the fake adapter makes
// a call by index, a describe and a call that does not resolve, the engine is
// started again on the same journal, and the TUI attached to it draws what
// the evidence replay and the content it names give.

const byIndexE2ERoster = `
[mcp]
max_argument_bytes = 64
max_calls = 4

[mcp.docs]
transport = "http"
url = "https://mcp.example.com/mcp"
timeout_s = 1
[mcp.docs.tools]
alpha = "read"

[mcp.web]
transport = "http"
url = "https://web.example.com/mcp"
timeout_s = 1
[mcp.web.tools]
beta = "read"

[presets.mcpsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:docs", "mcp:web"]
mcp_deferred = ["docs"]

[tools]
max_result_bytes = 1000
`

func TestTranscriptRebuiltAfterARestartShowsCallsByIndex(t *testing.T) {
	transcriptRebuiltAfterARestart(t, false)
}

// TestTranscriptOfAJournalWithoutResolvedEventsShowsCallsByIndex is the same
// for a journal written before tool_call_resolved was emitted: it holds the
// resolved records and no such event, and the evidence reply gives the
// records in its place.
func TestTranscriptOfAJournalWithoutResolvedEventsShowsCallsByIndex(t *testing.T) {
	transcriptRebuiltAfterARestart(t, true)
}

// transcriptRebuiltAfterARestart runs the turn, restarts the engine on its
// journal and checks the transcript the TUI rebuilds. With withoutEvents the
// journal's tool_call_resolved events are removed before the restart.
func transcriptRebuiltAfterARestart(t *testing.T, withoutEvents bool) {
	asciiProfile(t)
	roster := strings.Replace(enginetest.RosterTOML, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1) + byIndexE2ERoster
	call := func(i int, name, args string) transport.ToolCall {
		return transport.ToolCall{ID: fmt.Sprintf("c%d", i), Type: "function", Function: transport.ToolCallFunction{Name: name, Arguments: args}}
	}
	toolStep := fake.Step{
		Kind:            fake.StepKindReply,
		Status:          transport.StatusToolCalls,
		TransportStatus: transport.TransportStatusOK,
		ToolCalls: []transport.ToolCall{
			call(0, "mcp_call", `{"server":"docs","tool":"alpha","arguments":{"q":"x"}}`),
			call(1, "mcp_describe", `{"server":"docs","tool":"alpha"}`),
			call(2, "mcp_call", `{"server":"nope","tool":"alpha"}`),
		},
		Build: func(transport.CompleteRequest) string { return "using tools" },
	}
	allow := enginetest.Reply("allow the page serves the question")
	h := whereStart(t, roster, map[string][]fake.Step{
		"author": {toolStep, allow, allow, allow, enginetest.Reply(answerText)},
	}, nil)
	dir := t.TempDir()
	preset := "mcpsolo"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "look it up", Preset: &preset, Workspace: dir})
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(reply.TurnID, engine.StateSoloComplete)
	if withoutEvents {
		h.Crash()
		dropResolvedEvents(t, h)
	}

	h2 := whereStart(t, roster, nil, h)
	paths := newPaths(t)
	stop := serveNames(t, paths, h2.Engine, h2, nil)
	defer stop()
	evidencePagesOfOneItemAreTheWhole(t, paths, reply.TurnID)
	d := attachDriver(t, paths, dir, WithConversation(reply.ConversationID, []string{reply.TurnID}))

	// The arguments and the definition load as content after the events, so
	// the wait is for every line the test asserts.
	wants := []string{
		"docs/alpha by index",
		"describe docs/alpha",
		`"name":"alpha"`,
		"mcp_call error mcp_not_offered",
	}
	var got string
	rebuilt := func() bool {
		got = ""
		for id, ai := range d.app.state.Attempts {
			if ai.TurnID == reply.TurnID && ai.Phase == "author" {
				got += strings.Join(attemptToolLines(d.app.state, reply.TurnID, id, 200), "\n")
			}
		}
		for _, want := range wants {
			if !strings.Contains(got, want) {
				return false
			}
		}
		return true
	}
	d.until("the transcript rebuilt from the journal", func(string) bool { return rebuilt() })
	// The one call by index draws two lines, as a direct call does: the call
	// and the call event it made.
	if strings.Count(got, "by index") != 2 || strings.Contains(got, "nope") {
		t.Errorf("rebuilt transcript marks calls wrongly:\n%s", got)
	}
}

// evidencePagesOfOneItemAreTheWhole pages the turn's evidence one item at a
// time and checks the pages hold one item each and, together, the items of
// one page holding all of them, the resolved records included. On a journal
// without the events a call and its resolved record share a seq, so the
// cursor between them must not skip the record.
func evidencePagesOfOneItemAreTheWhole(t *testing.T, paths lockfile.Paths, turnID string) {
	t.Helper()
	cl, err := client.Dial(t.Context(), paths.Socket, "test", "0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	whole, err := cl.Evidence(t.Context(), turnID, "", 1000)
	if err != nil || whole.NextCursor != nil {
		t.Fatalf("whole evidence: next %v, %v", whole.NextCursor, err)
	}
	resolved := 0
	for _, it := range whole.Items {
		if it.Kind == wire.EventKindToolCallResolved {
			resolved++
		}
	}
	if resolved == 0 {
		t.Fatalf("whole evidence has no %s item", wire.EventKindToolCallResolved)
	}
	var paged []wire.EvidenceItem
	cursor := ""
	for range len(whole.Items) + 1 {
		page, err := cl.Evidence(t.Context(), turnID, cursor, 1)
		if err != nil {
			t.Fatalf("evidence after %q: %v", cursor, err)
		}
		if len(page.Items) != 1 {
			t.Fatalf("evidence after %q at limit 1 has %d items", cursor, len(page.Items))
		}
		paged = append(paged, page.Items...)
		if page.NextCursor == nil {
			break
		}
		cursor = *page.NextCursor
	}
	if !reflect.DeepEqual(paged, whole.Items) {
		t.Errorf("evidence paged one at a time:\n%v\nwant\n%v", paged, whole.Items)
	}
}

// dropResolvedEvents removes the tool_call_resolved events from the journal,
// leaving the resolved records, as a journal written before the event was.
func dropResolvedEvents(t *testing.T, h *enginetest.Harness) {
	t.Helper()
	conn := h.DB.Conn()
	var records int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM tool_call_resolutions`).Scan(&records); err != nil || records == 0 {
		t.Fatalf("resolved records = %d, %v; want some", records, err)
	}
	for _, stmt := range []string{
		`DROP TRIGGER events_delete_prevented`,
		`DELETE FROM events WHERE event_type = 'tool_call_resolved'`,
		`CREATE TRIGGER events_delete_prevented BEFORE DELETE ON events
		BEGIN
			SELECT RAISE(ABORT, 'events table is immutable');
		END`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
}
