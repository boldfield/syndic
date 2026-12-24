package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
)

// Tests of the transcript and the chat's progress line for calls by index
// (v13 delta, section 8).

const (
	byIndexArgs     = `{"server":"docs","tool":"alpha","arguments":{"q":"x"}}`
	describeArgs    = `{"server":"docs","tool":"alpha"}`
	describeResult  = "{\"name\":\"alpha\",\"description\":\"line\x1b[31m\"}"
	unresolvedArgs  = `{"server":"nope","tool":"alpha"}`
	byIndexEventArg = `{"q":"x"}`
)

func byIndexFrames(t *testing.T) []wire.Frame {
	t.Helper()
	f := func(seq int64, kind string, body any) wire.Frame { return chatFrame(t, seq, kind, body) }
	return []wire.Frame{
		// A resolved read call, whose own call event follows it.
		f(30, wire.EventKindToolCallAccepted, map[string]any{"call_id": "c1", "attempt_id": "att-author", "participant": "auth", "name": "mcp_call", "class": "read", "args_sha256": sum(byIndexArgs)}),
		f(31, wire.EventKindToolCallResolved, map[string]any{"call_id": "c1", "server": "docs", "tool": "alpha", "by_index": true}),
		f(32, wire.EventKindMCPCall, map[string]any{"call_id": "m1", "attempt_id": "att-author", "participant": "auth", "server": "docs", "tool": "alpha", "args_sha256": sum(byIndexEventArg), "referee_decision": "allow"}),
		f(33, wire.EventKindMCPResult, map[string]any{"call_id": "m1", "byte_len": 5}),
		f(34, wire.EventKindToolResult, map[string]any{"result_id": "r1", "call_id": "c1", "status": "executed", "journal_seq": 34}),
		// A describe, with the definition as its result.
		f(35, wire.EventKindToolCallAccepted, map[string]any{"call_id": "c2", "attempt_id": "att-author", "participant": "auth", "name": "mcp_describe", "class": "none", "args_sha256": sum(describeArgs)}),
		f(36, wire.EventKindToolResult, map[string]any{"result_id": "r2", "call_id": "c2", "status": "executed", "journal_seq": 36, "sha256": sum(describeResult), "byte_len": len(describeResult)}),
		// A call that did not resolve.
		f(37, wire.EventKindToolCallAccepted, map[string]any{"call_id": "c3", "attempt_id": "att-author", "participant": "auth", "name": "mcp_call", "class": "none", "args_sha256": sum(unresolvedArgs)}),
		f(38, wire.EventKindToolResult, map[string]any{"result_id": "r3", "call_id": "c3", "status": "error", "journal_seq": 38, "error_code": "mcp_not_offered"}),
	}
}

func loadByIndexContent(a *App) {
	for _, body := range []string{byIndexArgs, describeArgs, describeResult, unresolvedArgs, byIndexEventArg} {
		a.Update(contentMsg{ref: wire.ContentRef(sum(body)), data: body})
	}
}

func byIndexTranscript(a *App) string {
	return strings.Join(attemptToolLines(a.state, "t1", "att-author", 200), "\n")
}

func TestTranscriptShowsACallByIndexAsTheCallOfItsTool(t *testing.T) {
	asciiProfile(t)
	a := toolApp(t, "reviewing")
	feed(a, byIndexFrames(t)...)
	loadByIndexContent(a)
	got := byIndexTranscript(a)
	for _, want := range []string{
		"author docs/alpha by index executed",
		"author describe docs/alpha executed",
		"author mcp_call error mcp_not_offered",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("transcript lacks %q:\n%s", want, got)
		}
	}
	// An unresolved call is the mcp_call it was, not a call of a tool.
	if strings.Contains(got, "nope") || strings.Count(got, "by index") != 2 {
		t.Errorf("transcript marks calls wrongly:\n%s", got)
	}
}

func TestTranscriptShowsTheDefinitionOfADescribeAsSafeText(t *testing.T) {
	asciiProfile(t)
	a := toolApp(t, "reviewing")
	feed(a, byIndexFrames(t)...)
	loadByIndexContent(a)
	got := byIndexTranscript(a)
	if !strings.Contains(got, `"name":"alpha"`) {
		t.Errorf("transcript lacks the definition:\n%s", got)
	}
	if strings.ContainsRune(got, 0x1b) {
		t.Errorf("an escape from the definition reached the transcript: %q", got)
	}
}

// A call by index is counted once, as the direct call it stands for is: its
// own call event is the line, marked by index, and the tool row is not drawn
// again.
func TestProgressLineCountsAResolvedCallOnceAndShowsNoDescribeLookup(t *testing.T) {
	asciiProfile(t)
	a := toolApp(t, "reviewing")
	a.state.Status = &wire.StatusReply{MCPServers: []wire.MCPServerStatus{{Name: "docs", Classes: map[string]string{"alpha": "read"}}}}
	feed(a, byIndexFrames(t)...)
	loadByIndexContent(a)
	texts := toolEntryTexts(a.state, "t1")
	if len(texts) != 3 {
		t.Fatalf("%d entries %q, want the call event, the describe and the unresolved call", len(texts), texts)
	}
	if !strings.Contains(texts[0], "docs/alpha by index") {
		t.Errorf("first entry %q is not the call by index", texts[0])
	}

	// A verdict that received the describe's result and the call's: only the
	// call is a lookup.
	feed(a, chatFrame(t, 40, wire.EventKindVerdictEvidence, map[string]any{"verdict_id": "v1", "attempt_id": "att-r1", "participant": "rev-a", "result_ids": []string{"r1", "r2"}}))
	if n := lookupCount(a.state, "t1"); n != 1 {
		t.Errorf("lookupCount = %d, want 1", n)
	}
}

// The transcript rebuilt from the journal's events after a restart is the one
// the live frames drew.
func TestTranscriptRebuiltFromEvidenceMatchesTheLiveOne(t *testing.T) {
	asciiProfile(t)
	live := toolApp(t, "reviewing")
	feed(live, byIndexFrames(t)...)
	loadByIndexContent(live)

	rebuilt := toolApp(t, "reviewing")
	for _, fr := range byIndexFrames(t) {
		body := fr.Body
		rebuilt.state = applyEvidence(rebuilt.state, "t1", fr.Seq, fr.Kind, body)
	}
	loadByIndexContent(rebuilt)
	if a, b := byIndexTranscript(live), byIndexTranscript(rebuilt); a != b {
		t.Errorf("rebuilt transcript differs:\nlive:\n%s\nrebuilt:\n%s", a, b)
	}
}

func TestParticipantsTabShowsTheDeferredServersPerPreset(t *testing.T) {
	asciiProfile(t)
	p := ParticipantInfo{ID: "auth", State: "idle", MCPByIndex: []wire.MCPByIndex{
		{Preset: "mcpreview", Servers: []string{"docs", "wiki"}},
		{Preset: "mcpsolo", Servers: []string{"docs"}},
	}}
	got := strings.Join(participantDetail(State{}, p, time.Now()), "\n")
	for _, want := range []string{"mcp by index (mcpreview): docs, wiki", "mcp by index (mcpsolo): docs"} {
		if !strings.Contains(got, want) {
			t.Errorf("detail lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(strings.Join(participantDetail(State{}, ParticipantInfo{ID: "x"}, time.Now()), "\n"), "mcp by index") {
		t.Error("a participant with none shows the line")
	}
}
