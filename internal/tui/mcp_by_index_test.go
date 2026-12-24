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
		// The order the journal records them in: every call accepted, then the
		// resolved record, the call's own call event and the results.
		f(30, wire.EventKindToolCallAccepted, map[string]any{"call_id": "c1", "attempt_id": "att-author", "participant": "auth", "name": "mcp_call", "class": "none", "args_sha256": sum(byIndexArgs)}),
		f(31, wire.EventKindToolCallAccepted, map[string]any{"call_id": "c2", "attempt_id": "att-author", "participant": "auth", "name": "mcp_describe", "class": "none", "args_sha256": sum(describeArgs)}),
		f(32, wire.EventKindToolCallAccepted, map[string]any{"call_id": "c3", "attempt_id": "att-author", "participant": "auth", "name": "mcp_call", "class": "none", "args_sha256": sum(unresolvedArgs)}),
		f(33, wire.EventKindToolCallResolved, map[string]any{"call_id": "c1", "server": "docs", "tool": "alpha", "by_index": true}),
		f(34, wire.EventKindMCPCall, map[string]any{"call_id": "m1", "attempt_id": "att-author", "participant": "auth", "server": "docs", "tool": "alpha", "args_sha256": sum(byIndexEventArg), "referee_decision": "allow"}),
		f(35, wire.EventKindMCPResult, map[string]any{"call_id": "m1", "byte_len": 5}),
		f(36, wire.EventKindToolResult, map[string]any{"result_id": "r1", "call_id": "c1", "status": "executed", "journal_seq": 4}),
		f(37, wire.EventKindToolResult, map[string]any{"result_id": "r2", "call_id": "c2", "status": "executed", "journal_seq": 5, "sha256": sum(describeResult), "byte_len": len(describeResult)}),
		f(38, wire.EventKindToolResult, map[string]any{"result_id": "r3", "call_id": "c3", "status": "error", "journal_seq": 6, "error_code": "mcp_not_offered"}),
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
	if !strings.Contains(strings.Join(texts, "\n"), "docs/alpha by index") {
		t.Errorf("entries %q lack the call by index", texts)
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

// A describe the caller was not offered got only an answer of the step's own:
// it is an ordinary call, and a verdict that received its result counts it.
func TestProgressLineCountsAnUnofferedDescribeAsALookup(t *testing.T) {
	asciiProfile(t)
	a := toolApp(t, "reviewing")
	feed(a,
		chatFrame(t, 50, wire.EventKindToolCallAccepted, map[string]any{"call_id": "d1", "attempt_id": "att-r1", "participant": "rev-a", "name": "mcp_describe", "class": "none", "args_sha256": sum(describeArgs)}),
		chatFrame(t, 51, wire.EventKindToolResult, map[string]any{"result_id": "rd1", "call_id": "d1", "status": "error", "journal_seq": 1, "error_code": "not_offered"}),
		chatFrame(t, 52, wire.EventKindToolCallAccepted, map[string]any{"call_id": "d2", "attempt_id": "att-r1", "participant": "rev-a", "name": "mcp_describe", "class": "none", "args_sha256": sum(describeArgs)}),
		chatFrame(t, 53, wire.EventKindToolResult, map[string]any{"result_id": "rd2", "call_id": "d2", "status": "error", "journal_seq": 2, "error_code": "malformed_call"}),
		chatFrame(t, 54, wire.EventKindToolCallAccepted, map[string]any{"call_id": "d3", "attempt_id": "att-r1", "participant": "rev-a", "name": "mcp_describe", "class": "none", "args_sha256": sum(describeArgs)}),
		chatFrame(t, 55, wire.EventKindToolResult, map[string]any{"result_id": "rd3", "call_id": "d3", "status": "executed", "journal_seq": 3}),
		chatFrame(t, 56, wire.EventKindVerdictEvidence, map[string]any{"verdict_id": "v1", "attempt_id": "att-r1", "participant": "rev-a", "result_ids": []string{"rd1", "rd2", "rd3"}}),
	)
	if n := lookupCount(a.state, "t1"); n != 2 {
		t.Errorf("lookupCount = %d, want 2: the unoffered and the malformed describe", n)
	}
}

// The reply's per-preset lists, merged into the state, are what the tab shows.
func TestParticipantsTabShowsTheMergedReplyPerPreset(t *testing.T) {
	asciiProfile(t)
	s := MergeStatus(State{}, &wire.StatusReply{Participants: []wire.Participant{{ID: "auth", MCPByIndex: []wire.MCPByIndex{
		{Preset: "mcpreview", Servers: []string{"wiki"}},
		{Preset: "mcpsolo", Servers: []string{"docs"}},
	}}}})
	var info ParticipantInfo
	for _, p := range s.Participants {
		if p.ID == "auth" {
			info = p
		}
	}
	got := strings.Join(participantDetail(s, info, time.Now()), "\n")
	for _, want := range []string{"mcp by index (mcpreview): wiki", "mcp by index (mcpsolo): docs"} {
		if !strings.Contains(got, want) {
			t.Errorf("detail lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "wiki, docs") || strings.Contains(got, "docs, wiki") {
		t.Errorf("a preset shows another preset's servers:\n%s", got)
	}
}
