package tui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// These tests cover the participants tab's health and cooldown lines, the
// waiting retry on an attempt, and /resume and /suspend (v10 delta, sections
// 4, 9 and 10; I-31).

func strp(s string) *string { return &s }

// healthState has a participant suspended on its endpoint row, one that is
// healthy but cooling under an unbounded cooldown, a healthy one, and two
// cooldown records: one of a named scope and one of a derived identity.
func healthState() State {
	s := NewState()
	s.Participants["author"] = ParticipantInfo{ID: "author", State: "idle", Endpoint: "local"}
	s.Participants["rev"] = ParticipantInfo{
		ID: "rev", State: "quota", Endpoint: "cloud",
		Health: &wire.ParticipantHealth{
			Row: "endpoint", Cause: "quota", Since: "2026-11-19T23:00:00Z", NextCheck: strp("2026-11-20T00:10:00Z"), Streak: 1,
			LastResult: &wire.LastResult{Class: "quota", TransportStatus: "429", At: "2026-11-19T23:30:00Z"},
		},
	}
	s.Participants["slow"] = ParticipantInfo{
		ID: "slow", State: "rate_limited", Endpoint: "cloud",
		Cooling: &wire.ParticipantCooling{Unbounded: true, Cause: "throttled"},
	}
	s.Status = &wire.StatusReply{Cooldowns: []wire.CooldownRecord{
		{ScopeKey: "name:cloud-key", Identity: "origin:https://api.example|cred:key", Model: "m1", NotBefore: strp("2026-11-20T00:05:00Z"), Cause: "throttled"},
		{ScopeKey: "origin:https://other.example|cred:k2", Identity: "origin:https://other.example|cred:k2", Model: "*", Unbounded: true, Cause: "unrepresentable_wait"},
	}}
	return s
}

func TestParticipantsShowsHealthAndCooldowns(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	out := renderParticipants(healthState(), 120, 60, "author", now)
	for _, want := range []string{
		"rev: quota, cause quota, endpoint row, since 2026-11-19 23:00:00Z (1h0m ago)",
		"  next check 2026-11-20 00:10:00Z (in 10m0s); last result quota 429 at 2026-11-19 23:30:00Z (30m0s ago)",
		"  resume: /resume endpoint cloud",
		"slow: cooling, cause throttled, until cleared",
		"  clear: /resume slow clear-cooldown",
		"cooldowns:",
		"  name:cloud-key m1, cause throttled, until 2026-11-20 00:05:00Z (in 5m0s)",
		"    identity origin:https://api.example|cred:key",
		"    clear: /resume scope cloud-key clear-cooldown",
		"  origin:https://other.example|cred:k2 *, cause unrepresentable_wait, until cleared",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "author: ") {
		t.Errorf("a healthy participant is listed as unhealthy:\n%s", out)
	}
	// A derived identity names no scope, so no /resume scope line is offered
	// for it; its identity equals its key, so it is not repeated.
	if strings.Contains(out, "/resume scope origin") || strings.Contains(out, "identity origin:https://other") {
		t.Errorf("a derived-identity record is offered a scope resume or repeats its identity:\n%s", out)
	}
}

func TestParticipantsHealthMemberRowAndMissingParts(t *testing.T) {
	s := NewState()
	s.Participants["rev"] = ParticipantInfo{ID: "rev", State: "suspended", Endpoint: "local", Health: &wire.ParticipantHealth{Row: "member", Cause: "operator", Since: "2026-11-20T00:00:00Z"}}
	out := renderParticipants(s, 100, 30, "", time.Date(2026, 11, 20, 0, 0, 30, 0, time.UTC))
	for _, want := range []string{
		"rev: suspended, cause operator, member row, since 2026-11-20 00:00:00Z (30s ago)",
		"  next check none; last result none",
		"  resume: /resume rev",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	// A trial row keeps the cause it recovers from and is still listed.
	s.Participants["rev"] = ParticipantInfo{ID: "rev", State: "trial", Endpoint: "local", Health: &wire.ParticipantHealth{Row: "member", Cause: "server_error", Since: "nonsense"}}
	out = renderParticipants(s, 100, 30, "", time.Now())
	if !strings.Contains(out, "rev: trial, cause server_error, member row, since nonsense") {
		t.Errorf("trial row:\n%s", out)
	}
}

func TestParticipantsCoolingParticipantWithAnEnd(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	s := NewState()
	s.Participants["slow"] = ParticipantInfo{ID: "slow", State: "rate_limited", Endpoint: "cloud", Cooling: &wire.ParticipantCooling{Until: strp("2026-11-20T00:02:00Z"), Cause: "throttled"}}
	out := renderParticipants(s, 100, 30, "", now)
	if !strings.Contains(out, "slow: cooling, cause throttled, until 2026-11-20 00:02:00Z (in 2m0s)") {
		t.Errorf("cooling line:\n%s", out)
	}
}

func TestParticipantsHealthNarrowFitsAndKeepsEveryLine(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	for _, width := range []int{1, 8, 20, 30, 40} {
		out := renderParticipants(healthState(), width, 200, "rev", now)
		for _, l := range strings.Split(out, "\n") {
			if w := runewidth.StringWidth(l); w > width {
				t.Fatalf("width %d: line of %d cells: %q", width, w, l)
			}
		}
	}
	// At 40 cells the lines are wrapped, not cut: every word survives, and a
	// continuation keeps its indent.
	out := renderParticipants(healthState(), 40, 200, "rev", now)
	joined := strings.ReplaceAll(strings.ReplaceAll(out, "\n", ""), " ", "")
	for _, want := range []string{"/resumeendpointcloud", "/resumescopecloud-keyclear-cooldown", "lastresultquota429at2026-11-1923:30:00Z(30m0sago)"} {
		if !strings.Contains(joined, want) {
			t.Errorf("lost at width 40: %q in:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "\n  next check 2026-11-20 00:10:00Z (in 10\n  m0s); last result quota 429 at 2026-11\n  -19 23:30:00Z (30m0s ago)\n") {
		t.Errorf("a continuation line does not keep its indent:\n%s", out)
	}
}

func TestParticipantsHealthTextIsSafe(t *testing.T) {
	s := NewState()
	s.Participants["rev"] = ParticipantInfo{ID: "rev\x1b[2J", State: "sus\npended", Endpoint: "ep\x07", Health: &wire.ParticipantHealth{Row: "member\u202e", Cause: "bad\x1b[31m", Since: "x\x07", LastResult: &wire.LastResult{Class: "c\x1b", TransportStatus: "5\x0000", At: "t\x1b"}}}
	s.Participants["slow"] = ParticipantInfo{ID: "slow", Cooling: &wire.ParticipantCooling{Cause: "c\x1b[31m", Until: strp("u\x1b")}}
	s.Status = &wire.StatusReply{Cooldowns: []wire.CooldownRecord{{ScopeKey: "name:k\x1b[2J", Identity: "i\x9b", Model: "m\x07", Cause: "c\u009b"}}}
	out := renderParticipants(s, 80, 60, "", time.Now())
	if strings.ContainsAny(out, "\x1b\x07\u009b\u202e\x00") {
		t.Fatalf("a control character reached the screen: %q", out)
	}
	for _, want := range []string{`rev\x1b[2J: sus\x0apended`, `/resume rev\x1b[2J`, `/resume scope k\x1b[2J clear-cooldown`, `identity i\x9b`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing the escaped %q in:\n%s", want, out)
		}
	}
	// The escaping happens once: a backslash the engine sent is kept as is.
	s = NewState()
	s.Participants["rev"] = ParticipantInfo{ID: `a\x1b`, Health: &wire.ParticipantHealth{Row: "member", Cause: "operator"}}
	if out := renderParticipants(s, 80, 20, "", time.Now()); !strings.Contains(out, `a\x1b: -, cause operator`) {
		t.Errorf("an escape the engine sent was escaped again:\n%s", out)
	}
}

func TestMergeStatusCarriesHealthCoolingAndEndpoint(t *testing.T) {
	h := &wire.ParticipantHealth{Row: "member", Cause: "operator"}
	c := &wire.ParticipantCooling{Cause: "throttled"}
	s := MergeStatus(NewState(), &wire.StatusReply{Participants: []wire.Participant{{ID: "rev", Endpoint: "cloud", Health: h, Cooling: c}, {ID: "ok", Endpoint: "cloud"}}})
	if p := s.Participants["rev"]; p.Health != h || p.Cooling != c || p.Endpoint != "cloud" {
		t.Fatalf("participant = %+v", p)
	}
	if p := s.Participants["ok"]; p.Health != nil || p.Cooling != nil {
		t.Fatalf("a healthy participant has health: %+v", p)
	}
}

// attemptWait is an attempt_wait frame for the attempt at the time.
func attemptWait(id string, n int, delay time.Duration, at time.Time) wire.Frame {
	body, _ := json.Marshal(wire.EvAttemptWait{AttemptID: id, N: n, DelayMs: delay.Milliseconds(), Class: "throttled", TransportStatus: "429"})
	return wire.Frame{Type: "event", Kind: wire.EventKindAttemptWait, Seq: 1, At: at.Format(time.RFC3339Nano), Body: body}
}

func TestAttemptWaitShowsRetryOnTheAttempt(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := NewState()
	s.Attempts["a1"] = AttemptInfo{ID: "a1", Participant: "rev", Phase: "review", Status: "in_progress"}
	s = apply(s, attemptWait("a1", 2, 1500*time.Millisecond, at))
	hdr := func(now time.Time) string {
		return strings.Join(headerParts(s, transcriptInput{now: now}, wire.TranscriptItem{Ref: "attempt:a1"}), "|")
	}
	if got := hdr(at); !strings.Contains(got, "|retry 2 in 2s|") {
		t.Fatalf("header = %q", got)
	}
	if got := hdr(at.Add(time.Second)); !strings.Contains(got, "retry 2 in 1s") {
		t.Fatalf("no count down: %q", got)
	}
	if got := hdr(at.Add(1500 * time.Millisecond)); strings.Contains(got, "retry") {
		t.Fatalf("a wait that is over still shows: %q", got)
	}
	// A second attempt_wait, as a cooldown extended during the wait sends,
	// replaces the first.
	s = apply(s, attemptWait("a1", 2, 10*time.Second, at.Add(time.Second)))
	if got := hdr(at.Add(time.Second)); !strings.Contains(got, "retry 2 in 10s") {
		t.Fatalf("the new wait is not shown: %q", got)
	}
	done, _ := json.Marshal(wire.EvAttemptCompleted{AttemptID: "a1", Status: "completed", TransportStatus: "ok"})
	s = apply(s, wire.Frame{Type: "event", Kind: wire.EventKindAttemptCompleted, Seq: 2, Body: done})
	if got := hdr(at.Add(time.Second)); strings.Contains(got, "retry") || s.Attempts["a1"].RetryN != 0 {
		t.Fatalf("a finished attempt still shows a retry: %q", got)
	}
}

func TestAttemptWaitWithoutATimeOrAttemptChangesNothing(t *testing.T) {
	s := NewState()
	s.Attempts["a1"] = AttemptInfo{ID: "a1", Status: "in_progress"}
	f := attemptWait("a1", 1, time.Second, time.Time{})
	f.At = ""
	if got := apply(s, f).Attempts["a1"]; got.RetryN != 0 {
		t.Fatalf("a frame with no time set a wait: %+v", got)
	}
	if got := apply(s, attemptWait("unknown", 1, time.Second, time.Now())); len(got.Attempts) != 1 {
		t.Fatalf("an unknown attempt was added: %+v", got.Attempts)
	}
}

// waitingApp is an App on the transcript tab, at the injected clock, showing
// one attempt that has just been told to wait.
func waitingApp(t *testing.T, now *time.Time, delay time.Duration) *App {
	t.Helper()
	a := transcriptApp(100, 30)
	a.now = func() time.Time { return *now }
	a.state.Attempts["a1"] = AttemptInfo{ID: "a1", TurnID: "t1", Participant: "rev", Phase: "review", Status: "in_progress"}
	a.tItems = []wire.TranscriptItem{{ID: "a1", Ref: "attempt:a1"}}
	a.Update(eventMsg{frame: attemptWait("a1", 1, delay, *now)})
	return a
}

func TestRetryWaitCountsDownOnTicksInTheApp(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := at
	a := waitingApp(t, &now, 10*time.Second)
	if v := a.View(); !strings.Contains(v, "retry 1 in 10s") {
		t.Fatalf("no retry line:\n%s", v)
	}
	now = at.Add(5 * time.Second)
	a.Update(tickMsg{})
	if v := a.View(); !strings.Contains(v, "retry 1 in 5s") {
		t.Fatalf("no count down on the tick:\n%s", v)
	}
	now = at.Add(30 * time.Second)
	a.Update(tickMsg{})
	if v := a.View(); strings.Contains(v, "retry 1 in") {
		t.Fatalf("a wait that is over still shows:\n%s", v)
	}
	if a.state.Attempts["a1"].RetryN != 0 {
		t.Fatal("the ended wait is still recorded")
	}
}

// A wait that ends before the first tick after attempt_wait is taken off the
// transcript by that tick.
func TestRetryWaitEndedBeforeFirstTickIsRemoved(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := at
	a := waitingApp(t, &now, 500*time.Millisecond)
	if v := a.View(); !strings.Contains(v, "retry 1 in 1s") {
		t.Fatalf("no retry line:\n%s", v)
	}
	now = at.Add(time.Second)
	a.Update(tickMsg{})
	if v := a.View(); strings.Contains(v, "retry 1 in") {
		t.Fatalf("an ended wait still shows after the first tick:\n%s", v)
	}
}

func TestResumeAndSuspendUsageSendsNothing(t *testing.T) {
	for line, want := range map[string]string{
		"/resume scope x":                       "usage: /resume",
		"/resume endpoint":                      "usage: /resume",
		"/resume scope":                         "usage: /resume",
		"/resume a b":                           "usage: /resume",
		"/resume clear-cooldown":                "usage: /resume",
		"/resume endpoint cloud clear-cooldown": "clear-cooldown is accepted with a participant or a scope",
		"/suspend":                              "usage: /suspend",
		"/suspend rev":                          "usage: /suspend",
		"/suspend endpoint cloud":               "usage: /suspend",
		"/suspend endpoint":                     "usage: /suspend",
	} {
		a := NewApp(context.Background(), "/nonexistent")
		if cmd := dispatch(a, line); cmd != nil || a.question != nil {
			t.Errorf("%s: sent something or asked", line)
		}
		if !strings.Contains(a.refusal, want) {
			t.Errorf("%s: refusal = %q", line, a.refusal)
		}
	}
	// Well-formed, but not connected: refused before any confirmation.
	for _, line := range []string{"/suspend rev because", "/suspend endpoint cloud because", "/resume rev", "/resume rev clear-cooldown", "/resume endpoint cloud", "/resume scope k clear-cooldown"} {
		a := NewApp(context.Background(), "/nonexistent")
		if cmd := dispatch(a, line); cmd != nil || a.refusal != "engine: not connected" || a.question != nil {
			t.Errorf("%s: refusal %q, question %v", line, a.refusal, a.question)
		}
	}
}

func TestResumeAndSuspendReplyText(t *testing.T) {
	rows := []wire.HealthRowRef{{Endpoint: "cloud", Model: "*", State: "trial"}, {Endpoint: "cloud", Model: "m\x1b", State: "trial"}}
	for _, c := range []struct {
		what  string
		req   wire.ResumeRequest
		reply wire.ResumeReply
		want  string
	}{
		{"rev", wire.ResumeRequest{Participant: strp("rev")}, wire.ResumeReply{Rows: rows}, `resumed rev: cloud/*: trial, cloud/m\x1b: trial`},
		{"rev", wire.ResumeRequest{Participant: strp("rev"), ClearCooldown: true}, wire.ResumeReply{Rows: rows[:1], CooldownsCleared: 1}, "resumed rev: cloud/*: trial; 1 cooldown cleared"},
		{"endpoint cloud", wire.ResumeRequest{Endpoint: strp("cloud")}, wire.ResumeReply{}, "resumed endpoint cloud: no rows changed"},
		{"scope k", wire.ResumeRequest{Scope: strp("k"), ClearCooldown: true}, wire.ResumeReply{CooldownsCleared: 2}, "scope k; 2 cooldowns cleared"},
	} {
		if got := resumeText(c.what, c.req, c.reply); got != c.want {
			t.Errorf("resumeText(%q) = %q, want %q", c.what, got, c.want)
		}
	}
}

// suspended reads from the engine whether the participant is suspended.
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
	untilView(t, r, "Suspend reviewer? (y/n)", "reason: maintenance window")
	if suspended(t, r, "reviewer") {
		t.Fatal("suspended before the confirmation")
	}
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	untilView(t, r, "suspend cancelled; nothing sent")
	if suspended(t, r, "reviewer") {
		t.Fatal("suspended after answering no")
	}
	r.typeLine("/suspend reviewer maintenance window")
	untilView(t, r, "Suspend reviewer? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyEsc})
	untilView(t, r, "suspend cancelled; nothing sent")
	if suspended(t, r, "reviewer") {
		t.Fatal("suspended after Esc")
	}
}

func TestSuspendThenResumeShowsOnTheParticipantsTab(t *testing.T) {
	r := newRig(t)
	r.waitConnected(t)
	r.typeLine("/suspend reviewer maintenance")
	untilView(t, r, "Suspend reviewer? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "suspended reviewer: local/llama3: suspended")
	if !suspended(t, r, "reviewer") {
		t.Fatal("not suspended after yes")
	}
	r.typeLine("/participants")
	untilView(t, r, "reviewer: suspended, cause operator, member row, since ", "next check ", "; last result none", "resume: /resume reviewer")
	r.typeLine("/resume reviewer")
	untilView(t, r, "resumed reviewer: local/llama3: trial")
	if suspended(t, r, "reviewer") {
		t.Fatal("still suspended after resume")
	}
	r.until(t, "the tab to show the trial", func(a *App) (string, bool) {
		return "", strings.Contains(a.View(), "reviewer: trial, cause operator, member row")
	})
}

func TestSuspendAndResumeEndpoint(t *testing.T) {
	r := newRig(t)
	r.waitConnected(t)
	r.typeLine("/suspend endpoint local maintenance")
	untilView(t, r, "Suspend endpoint local? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "suspended endpoint local: local/*: suspended")
	r.typeLine("/participants")
	// Both participants are on the endpoint; each shows the endpoint row.
	untilView(t, r, "author: suspended, cause operator, endpoint row", "reviewer: suspended, cause operator, endpoint row", "resume: /resume endpoint local")
	r.typeLine("/resume endpoint local")
	untilView(t, r, "resumed endpoint local: local/*: trial")
	if suspended(t, r, "author") {
		t.Fatal("still suspended after the endpoint resume")
	}
}

func TestResumeClearCooldownAsksFirst(t *testing.T) {
	r := newRig(t)
	r.waitConnected(t)
	r.typeLine("/resume reviewer clear-cooldown")
	untilView(t, r, "resume reviewer and clear the cooldowns that stop it?", "Clear the cooldown? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	untilView(t, r, "resume cancelled; nothing sent")
	r.typeLine("/resume reviewer clear-cooldown")
	untilView(t, r, "Clear the cooldown? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "resumed reviewer: no rows changed; 0 cooldowns cleared")
	// A scope the roster does not name is the engine's refusal, shown as sent.
	r.typeLine("/resume scope nowhere clear-cooldown")
	untilView(t, r, "clear every cooldown of scope nowhere?")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "no_such_scope")
}

// The roster reserves no participant id, so a participant may be called
// "endpoint", "scope" or "clear-cooldown". /resume and /suspend read the
// participant forms first when the roster names the word, so the /resume
// line the participants tab prints for such a participant sends.

func TestKeywordParticipantIDsAreReadFromTheRoster(t *testing.T) {
	keyworded := func() *App {
		a := NewApp(context.Background(), "/nonexistent")
		a.state.Participants["endpoint"] = ParticipantInfo{ID: "endpoint", Endpoint: "local"}
		a.state.Participants["scope"] = ParticipantInfo{ID: "scope", Endpoint: "local"}
		a.state.Participants["clear-cooldown"] = ParticipantInfo{ID: "clear-cooldown", Endpoint: "local"}
		return a
	}
	// Each is a participant's or an endpoint's form, so it reaches the
	// connection check instead of the usage line.
	for _, line := range []string{
		"/resume endpoint", "/resume endpoint clear-cooldown",
		"/resume scope", "/resume scope clear-cooldown",
		"/resume clear-cooldown", "/resume clear-cooldown clear-cooldown",
		"/resume endpoint local", "/resume scope k clear-cooldown",
		"/suspend endpoint maintenance", "/suspend endpoint back soon", "/suspend endpoint local maintenance",
	} {
		a := keyworded()
		if cmd := dispatch(a, line); cmd != nil || a.refusal != "engine: not connected" || a.question != nil {
			t.Errorf("%s: refusal %q, question %v", line, a.refusal, a.question)
		}
	}
	// Without such a participant the words are still the incomplete keyword
	// forms.
	for _, line := range []string{"/resume endpoint", "/resume scope clear-cooldown", "/suspend endpoint maintenance"} {
		a := NewApp(context.Background(), "/nonexistent")
		a.state.Participants["rev"] = ParticipantInfo{ID: "rev", Endpoint: "local"}
		if cmd := dispatch(a, line); cmd != nil || !strings.Contains(a.refusal, "usage: ") {
			t.Errorf("%s: refusal %q", line, a.refusal)
		}
	}
	// The endpoint's clear-cooldown is still refused, even with a participant
	// of that name, when the line is the endpoint form.
	a := keyworded()
	if cmd := dispatch(a, "/resume endpoint local clear-cooldown"); cmd != nil || !strings.Contains(a.refusal, "clear-cooldown is accepted with a participant or a scope") {
		t.Errorf("refusal %q", a.refusal)
	}
}

// keywordRig is a rig whose reviewer is called id instead.
func keywordRig(t *testing.T, id string) *rig {
	t.Helper()
	roster := strings.NewReplacer(`id = "reviewer"`, `id = "`+id+`"`, `required_reviewers = ["reviewer"]`, `required_reviewers = ["`+id+`"]`).Replace(enginetest.RosterTOML)
	h := enginetest.New(t, roster, map[string][]fake.Step{"author": {enginetest.Reply(answerText)}, id: {approve()}})
	return startAnswerRig(t, h)
}

func TestParticipantNamedEndpointIsSuspendedAndResumed(t *testing.T) {
	r := keywordRig(t, "endpoint")
	r.typeLine("/suspend endpoint maintenance window")
	untilView(t, r, "Suspend endpoint? (y/n)", "reason: maintenance window")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "suspended endpoint: local/llama3: suspended")
	if !suspended(t, r, "endpoint") {
		t.Fatal("the participant endpoint is not suspended")
	}
	r.typeLine("/participants")
	untilView(t, r, "endpoint: suspended, cause operator, member row", "resume: /resume endpoint")
	// The line the tab prints resumes it.
	r.typeLine("/resume endpoint")
	untilView(t, r, "resumed endpoint: local/llama3: trial")
	if suspended(t, r, "endpoint") {
		t.Fatal("the participant endpoint is still suspended")
	}
	r.typeLine("/resume endpoint clear-cooldown")
	untilView(t, r, "resume endpoint and clear the cooldowns that stop it?", "Clear the cooldown? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "resumed endpoint: no rows changed; 0 cooldowns cleared")
	// A name the roster has as an endpoint is still the endpoint form.
	r.typeLine("/suspend endpoint local maintenance")
	untilView(t, r, "Suspend endpoint local? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	untilView(t, r, "suspend cancelled; nothing sent")
	r.typeLine("/resume endpoint local")
	untilView(t, r, "resumed endpoint local: no rows changed")
}

func TestParticipantNamedScopeIsResumed(t *testing.T) {
	r := keywordRig(t, "scope")
	r.typeLine("/resume scope")
	untilView(t, r, "resumed scope: no rows changed")
	r.typeLine("/resume scope clear-cooldown")
	untilView(t, r, "resume scope and clear the cooldowns that stop it?", "Clear the cooldown? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "resumed scope: no rows changed; 0 cooldowns cleared")
	// A named scope is still the scope form.
	r.typeLine("/resume scope nowhere clear-cooldown")
	untilView(t, r, "clear every cooldown of scope nowhere?")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	untilView(t, r, "resume cancelled; nothing sent")
	r.typeLine("/suspend scope maintenance")
	untilView(t, r, "Suspend scope? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "suspended scope: local/llama3: suspended")
	r.typeLine("/participants")
	untilView(t, r, "scope: suspended, cause operator, member row", "resume: /resume scope")
}
