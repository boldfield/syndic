package tui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/boldfield/syndic/internal/wire"
)

func strp(s string) *string { return &s }

func healthState() State {
	s := NewState()
	s.Participants["author"] = ParticipantInfo{ID: "author", State: "idle", Endpoint: "local"}
	s.Participants["rev"] = ParticipantInfo{
		ID: "rev", State: "quota", Endpoint: "cloud",
		Health: &wire.ParticipantHealth{
			Row: "endpoint", Cause: "quota", Since: "2026-11-19T23:00:00Z", NextCheck: strp("2026-11-20T00:10:00Z"), Streak: 1,
			LastResult: &wire.LastResult{Class: "quota", TransportStatus: "429", At: "2026-11-19T23:00:00Z"},
		},
	}
	s.Participants["slow"] = ParticipantInfo{
		ID: "slow", State: "rate_limited", Endpoint: "cloud",
		Cooling: &wire.ParticipantCooling{Unbounded: true, Cause: "throttled"},
	}
	s.Status = &wire.StatusReply{Cooldowns: []wire.CooldownRecord{
		{ScopeKey: "cloud-key", Model: "m1", NotBefore: strp("2026-11-20T00:05:00Z"), Cause: "throttled"},
		{ScopeKey: "other", Model: "*", Unbounded: true, Cause: "quota"},
	}}
	return s
}

func TestParticipantsShowsHealthAndCooldowns(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	out := renderParticipants(healthState(), 120, 60, "author", now)
	for _, want := range []string{
		"rev: quota, cause quota, endpoint row, since 2026-11-19 23:00:00Z",
		"next check 2026-11-20 00:10:00Z (in 10m0s)",
		"last result quota 429 at 2026-11-19 23:00:00Z",
		"resume: /resume endpoint cloud",
		"slow: cooling, cause throttled, until cleared",
		"cooldowns:",
		"cloud-key m1, cause throttled, until 2026-11-20 00:05:00Z (in 5m0s)",
		"other *, cause quota, until cleared",
		"/resume scope cloud-key clear-cooldown",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "author: ") {
		t.Errorf("a healthy participant is listed as unhealthy:\n%s", out)
	}
}

func TestParticipantsHealthMemberRowResumeLine(t *testing.T) {
	s := NewState()
	s.Participants["rev"] = ParticipantInfo{ID: "rev", State: "suspended", Health: &wire.ParticipantHealth{Row: "member", Cause: "operator", Since: "2026-11-20T00:00:00Z"}}
	out := renderParticipants(s, 100, 30, "", time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC))
	for _, want := range []string{"member row", "next check none", "last result none", "resume: /resume rev"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestParticipantsHealthNarrowFitsAndKeepsResume(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	for _, width := range []int{1, 20, 30, 40} {
		out := renderParticipants(healthState(), width, 80, "rev", now)
		for _, l := range strings.Split(out, "\n") {
			if w := runewidth.StringWidth(l); w > width {
				t.Fatalf("width %d: line of %d cells: %q", width, w, l)
			}
		}
	}
	// At 40 cells the resume line is wrapped, not cut off.
	out := strings.ReplaceAll(renderParticipants(healthState(), 40, 80, "rev", now), "\n", "")
	if !strings.Contains(strings.ReplaceAll(out, " ", ""), "/resumeendpointcloud") {
		t.Errorf("resume line lost at width 40:\n%s", out)
	}
}

func TestParticipantsHealthTextIsSafe(t *testing.T) {
	s := NewState()
	s.Participants["rev"] = ParticipantInfo{ID: "rev\x1b[2J", State: "suspended", Health: &wire.ParticipantHealth{Row: "member", Cause: "bad\x1b[31m", Since: "x\x07"}}
	s.Status = &wire.StatusReply{Cooldowns: []wire.CooldownRecord{{ScopeKey: "k\x1b[2J", Cause: "c\u009b"}}}
	out := renderParticipants(s, 80, 30, "", time.Now())
	if strings.ContainsAny(out, "\x1b\x07\u009b") {
		t.Fatalf("control character reached the screen: %q", out)
	}
}

func TestAttemptWaitShowsRetryOnTheAttempt(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := NewState()
	s.Attempts["a1"] = AttemptInfo{ID: "a1", Participant: "rev", Phase: "review", Status: "in_progress"}
	body, _ := json.Marshal(wire.EvAttemptWait{AttemptID: "a1", N: 2, DelayMs: 1500, Class: "throttled", TransportStatus: "429"})
	s = apply(s, wire.Frame{Type: "event", Kind: wire.EventKindAttemptWait, Seq: 1, At: at.Format(time.RFC3339Nano), Body: body})
	hdr := func(now time.Time) string {
		return strings.Join(headerParts(s, transcriptInput{now: now}, wire.TranscriptItem{Ref: "attempt:a1"}), "|")
	}
	if !strings.Contains(hdr(at), "retry 2 in 2s") {
		t.Fatalf("header = %q", hdr(at))
	}
	if !strings.Contains(hdr(at.Add(1*time.Second)), "retry 2 in 1s") {
		t.Fatalf("no count down: %q", hdr(at.Add(time.Second)))
	}
	if strings.Contains(hdr(at.Add(2*time.Second)), "retry") {
		t.Fatalf("a finished wait still shows: %q", hdr(at.Add(2*time.Second)))
	}
	done, _ := json.Marshal(wire.EvAttemptCompleted{AttemptID: "a1", Status: "completed", TransportStatus: "ok"})
	s = apply(s, wire.Frame{Type: "event", Kind: wire.EventKindAttemptCompleted, Seq: 2, Body: done})
	if strings.Contains(strings.Join(headerParts(s, transcriptInput{now: at}, wire.TranscriptItem{Ref: "attempt:a1"}), "|"), "retry") {
		t.Fatal("a finished attempt still shows a retry")
	}
}

func TestMergeStatusCarriesHealth(t *testing.T) {
	h := &wire.ParticipantHealth{Row: "member", Cause: "operator"}
	s := MergeStatus(NewState(), &wire.StatusReply{Participants: []wire.Participant{{ID: "rev", Endpoint: "cloud", Health: h, Cooling: &wire.ParticipantCooling{Cause: "throttled"}}}})
	p := s.Participants["rev"]
	if p.Health != h || p.Cooling == nil || p.Endpoint != "cloud" {
		t.Fatalf("participant = %+v", p)
	}
}

func TestResumeAndSuspendUsage(t *testing.T) {
	for line, want := range map[string]string{
		"/resume scope x":                       "usage: /resume",
		"/resume endpoint":                      "usage: /resume",
		"/resume a b":                           "usage: /resume",
		"/resume clear-cooldown":                "usage: /resume",
		"/resume endpoint cloud clear-cooldown": "clear-cooldown is accepted with a participant or a scope",
		"/suspend":                              "usage: /suspend",
		"/suspend rev":                          "usage: /suspend",
		"/suspend endpoint cloud":               "usage: /suspend",
		"/suspend endpoint":                     "usage: /suspend",
	} {
		a := NewApp(context.Background(), "/nonexistent")
		dispatch(a, line)
		if !strings.Contains(a.refusal, want) {
			t.Errorf("%s: refusal = %q", line, a.refusal)
		}
	}
	a := NewApp(context.Background(), "/nonexistent")
	dispatch(a, "/suspend rev because")
	if a.refusal != "engine: not connected" || a.question != nil {
		t.Errorf("not connected: refusal %q, question %v", a.refusal, a.question)
	}
}

func suspended(t *testing.T, r *rig, id string) bool {
	t.Helper()
	st, err := dial(t, r.paths).Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range st.Participants {
		if p.ID == id {
			return p.State == "suspended"
		}
	}
	t.Fatalf("no participant %s", id)
	return false
}

func TestSuspendUnconfirmedSendsNothing(t *testing.T) {
	r := newRig(t)
	r.waitConnected(t)
	r.typeLine("/suspend reviewer maintenance window")
	untilView(t, r, "Suspend reviewer?", "maintenance window")
	if suspended(t, r, "reviewer") {
		t.Fatal("suspended before the confirmation")
	}
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	untilView(t, r, "suspend cancelled; nothing sent")
	if suspended(t, r, "reviewer") {
		t.Fatal("suspended after answering no")
	}
	r.typeLine("/suspend reviewer maintenance window")
	untilView(t, r, "Suspend reviewer?")
	send(r, tea.KeyMsg{Type: tea.KeyEsc})
	untilView(t, r, "suspend cancelled; nothing sent")
	if suspended(t, r, "reviewer") {
		t.Fatal("suspended after Esc")
	}
}

func TestSuspendThenResume(t *testing.T) {
	r := newRig(t)
	r.waitConnected(t)
	r.typeLine("/suspend reviewer maintenance")
	untilView(t, r, "Suspend reviewer?")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "suspended reviewer: ")
	if !suspended(t, r, "reviewer") {
		t.Fatal("not suspended after yes")
	}
	r.until(t, "the participants tab to know", func(a *App) (string, bool) {
		p := a.state.Participants["reviewer"]
		return "", p.Health != nil && p.Health.Cause == "operator"
	})
	r.typeLine("/participants")
	untilView(t, r, "reviewer: suspended, cause operator", "resume: /resume ")
	r.typeLine("/resume reviewer")
	untilView(t, r, "resumed reviewer: ", "trial")
	if suspended(t, r, "reviewer") {
		t.Fatal("still suspended after resume")
	}
}

func TestResumeClearCooldownAsksFirst(t *testing.T) {
	r := newRig(t)
	r.waitConnected(t)
	r.typeLine("/resume scope nowhere clear-cooldown")
	untilView(t, r, "Resume and clear the cooldown?")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	untilView(t, r, "resume cancelled; nothing sent")
	r.typeLine("/resume scope nowhere clear-cooldown")
	untilView(t, r, "Resume and clear the cooldown?")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "no_such_scope")
}

func TestRetryWaitCountsDownOnTicksInTheApp(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := at
	a := transcriptApp(100, 30)
	a.now = func() time.Time { return now }
	a.state.Attempts["a1"] = AttemptInfo{ID: "a1", Participant: "rev", Phase: "review", Status: "in_progress"}
	a.tItems = []wire.TranscriptItem{{ID: "a1", Ref: "attempt:a1"}}
	a.content.Store("attempt:a1", "body", nil)
	body, _ := json.Marshal(wire.EvAttemptWait{AttemptID: "a1", N: 1, DelayMs: 10000, Class: "throttled", TransportStatus: "429"})
	a.Update(eventMsg{frame: wire.Frame{Type: "event", Kind: wire.EventKindAttemptWait, Seq: 1, At: at.Format(time.RFC3339Nano), Body: body}})
	if v := a.View(); !strings.Contains(v, "retry 1 in 10s") {
		t.Fatalf("no retry line:\n%s", v)
	}
	now = at.Add(5 * time.Second)
	a.Update(tickMsg{})
	if v := a.View(); !strings.Contains(v, "retry 1 in 5s") {
		t.Fatalf("no count down:\n%s", v)
	}
	now = at.Add(30 * time.Second)
	a.Update(tickMsg{})
	if v := a.View(); strings.Contains(v, "retry 1 in") {
		t.Fatalf("a finished wait still shows:\n%s", v)
	}
}

// A wait that ends before the first tick after attempt_wait still leaves the
// transcript on that tick.
func TestRetryWaitEndedBeforeFirstTickIsRemoved(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := at
	a := transcriptApp(100, 30)
	a.now = func() time.Time { return now }
	a.state.Attempts["a1"] = AttemptInfo{ID: "a1", Participant: "rev", Phase: "review", Status: "in_progress"}
	a.tItems = []wire.TranscriptItem{{ID: "a1", Ref: "attempt:a1"}}
	a.content.Store("attempt:a1", "body", nil)
	body, _ := json.Marshal(wire.EvAttemptWait{AttemptID: "a1", N: 1, DelayMs: 500, Class: "throttled", TransportStatus: "429"})
	a.Update(eventMsg{frame: wire.Frame{Type: "event", Kind: wire.EventKindAttemptWait, Seq: 1, At: at.Format(time.RFC3339Nano), Body: body}})
	if v := a.View(); !strings.Contains(v, "retry 1 in 1s") {
		t.Fatalf("no retry line:\n%s", v)
	}
	now = at.Add(1 * time.Second)
	a.Update(tickMsg{})
	if v := a.View(); strings.Contains(v, "retry 1 in") {
		t.Fatalf("an ended wait still shows after the first tick:\n%s", v)
	}
}

func TestResumeEndpointClearCooldownIsRefusedAndSendsNothing(t *testing.T) {
	r := newRig(t)
	r.waitConnected(t)
	r.typeLine("/suspend reviewer maintenance")
	untilView(t, r, "Suspend reviewer?")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "suspended reviewer: ")
	r.typeLine("/resume endpoint local clear-cooldown")
	untilView(t, r, "clear-cooldown is accepted with a participant or a scope")
	r.until(t, "no confirmation", func(a *App) (string, bool) {
		return "", a.question == nil
	})
	if !suspended(t, r, "reviewer") {
		t.Fatal("resumed by a refused command")
	}
	r.typeLine("/resume reviewer clear-cooldown")
	untilView(t, r, "Resume and clear the cooldown?")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "resumed reviewer: ")
	if suspended(t, r, "reviewer") {
		t.Fatal("still suspended after resume with clear-cooldown")
	}
}
