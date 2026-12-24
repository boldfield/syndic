package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/charmbracelet/x/exp/teatest"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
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
	for _, want := range []string{`rev\x1b[2J: sus\x0apended, cause bad\x1b[31m, member\u202e row`, `slow: cooling, cause c\x1b[31m`, `name:k\x1b[2J m\x07, cause c\xc2\x9b`, `identity i\x9b`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing the escaped %q in:\n%s", want, out)
		}
	}
	// A name the display escapes is shown safely, but gets no command line:
	// the escaped text is not the name, so no line could resume the row
	// (OQ-23). The cooling participant's name is plain, so its line stays.
	for _, bad := range []string{`/resume rev`, `/resume scope`, "resume:", "\n\n"} {
		if strings.Contains(out, bad) {
			t.Errorf("holds %q:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, "  clear: /resume slow clear-cooldown") {
		t.Errorf("the plain name lost its clear line:\n%s", out)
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
		"/resume scope x":              "usage: /resume",
		"/resume scope x y":            "usage: /resume",
		"/resume endpoint":             "usage: /resume",
		"/resume endpoint x y":         "usage: /resume",
		"/resume scope":                "usage: /resume",
		"/resume scope clear-cooldown": "usage: /resume",
		"/resume participant":          "usage: /resume",
		"/resume participant x y":      "usage: /resume",
		"/resume participant x clear-cooldown clear-cooldown": "usage: /resume",
		"/resume a b":   "usage: /resume",
		"/resume a b c": "usage: /resume",
		"/resume a clear-cooldown clear-cooldown":  "usage: /resume",
		"/resume endpoint cloud clear-cooldown":    "clear-cooldown is accepted with a participant or a scope",
		"/resume endpoint endpoint clear-cooldown": "clear-cooldown is accepted with a participant or a scope",
		"/suspend":                 "usage: /suspend",
		"/suspend rev":             "usage: /suspend",
		"/suspend endpoint cloud":  "usage: /suspend",
		"/suspend endpoint":        "usage: /suspend",
		"/suspend participant":     "usage: /suspend",
		"/suspend participant rev": "usage: /suspend",
		// A scope cannot be suspended, and "scope" is a target word, so the
		// bare form cannot name a participant called scope.
		"/suspend scope k because": "usage: /suspend",
		"/suspend scope because":   "usage: /suspend",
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
	for _, line := range []string{
		"/suspend rev because", "/suspend participant rev because", "/suspend endpoint cloud because",
		"/resume rev", "/resume rev clear-cooldown", "/resume participant rev", "/resume participant rev clear-cooldown",
		"/resume endpoint cloud", "/resume scope k clear-cooldown",
		// The word after a target word is a name, whatever it is, and a
		// first word that is not a target word is a participant's id.
		"/resume clear-cooldown", "/resume clear-cooldown clear-cooldown",
		"/resume endpoint clear-cooldown", "/resume endpoint endpoint", "/resume endpoint scope", "/resume endpoint participant",
		"/resume participant endpoint", "/resume participant scope clear-cooldown", "/resume participant participant", "/resume participant clear-cooldown",
		"/resume scope scope clear-cooldown", "/resume scope endpoint clear-cooldown", "/resume scope participant clear-cooldown", "/resume scope clear-cooldown clear-cooldown",
		"/suspend endpoint endpoint because", "/suspend endpoint clear-cooldown because", "/suspend endpoint scope because", "/suspend endpoint participant because",
		"/suspend clear-cooldown because", "/suspend participant endpoint because", "/suspend participant scope back soon", "/suspend participant participant because",
	} {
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
		{"participant rev", wire.ResumeRequest{Participant: strp("rev")}, wire.ResumeReply{Rows: rows}, `resumed participant rev: cloud/*: trial, cloud/m\x1b: trial`},
		{"participant rev", wire.ResumeRequest{Participant: strp("rev"), ClearCooldown: true}, wire.ResumeReply{Rows: rows[:1], CooldownsCleared: 1}, "resumed participant rev: cloud/*: trial; 1 cooldown cleared"},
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
	untilView(t, r, "Suspend participant reviewer? (y/n)", "reason: maintenance window")
	if suspended(t, r, "reviewer") {
		t.Fatal("suspended before the confirmation")
	}
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	untilView(t, r, "suspend cancelled; nothing sent")
	if suspended(t, r, "reviewer") {
		t.Fatal("suspended after answering no")
	}
	r.typeLine("/suspend reviewer maintenance window")
	untilView(t, r, "Suspend participant reviewer? (y/n)")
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
	untilView(t, r, "Suspend participant reviewer? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "suspended participant reviewer: local/llama3: suspended")
	if !suspended(t, r, "reviewer") {
		t.Fatal("not suspended after yes")
	}
	r.typeLine("/participants")
	untilView(t, r, "reviewer: suspended, cause operator, member row, since ", "next check ", "; last result none", "resume: /resume reviewer")
	r.typeLine("/resume reviewer")
	untilView(t, r, "resumed participant reviewer: local/llama3: trial")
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
	untilView(t, r, "resume participant reviewer and clear the cooldowns that stop it?", "Clear the cooldown? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	untilView(t, r, "resume cancelled; nothing sent")
	r.typeLine("/resume reviewer clear-cooldown")
	untilView(t, r, "Clear the cooldown? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "resumed participant reviewer: no rows changed; 0 cooldowns cleared")
	// A scope the roster does not name is the engine's refusal, shown as sent.
	r.typeLine("/resume scope nowhere clear-cooldown")
	untilView(t, r, "clear every cooldown of scope nowhere?")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "no_such_scope")
}

// The roster reserves no participant id, endpoint name or scope name, so
// "participant", "endpoint", "scope" and "clear-cooldown" are each a valid
// name of any of the three. The grammar is positional and does not consult
// the roster (OQ-21): a participant whose id is a target word is named
// "participant <id>", and the participants tab prints that form for it.

func TestTabNamesAKeywordParticipantWithTheParticipantWord(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	for _, id := range []string{"participant", "endpoint", "scope", "clear-cooldown", "rev"} {
		want := "/resume " + id
		if id == "participant" || id == "endpoint" || id == "scope" {
			want = "/resume participant " + id
		}
		p := ParticipantInfo{ID: id, State: "suspended", Endpoint: "local",
			Health:  &wire.ParticipantHealth{Row: "member", Cause: "operator", Since: "2026-11-19T23:00:00Z"},
			Cooling: &wire.ParticipantCooling{Unbounded: true, Cause: "throttled"},
		}
		out := strings.Join(healthEntry(p, now), "\n")
		for _, line := range []string{"  resume: " + want + "\n", "  clear: " + want + " clear-cooldown"} {
			if !strings.Contains(out, line) {
				t.Errorf("%s: no %q in\n%s", id, line, out)
			}
		}
		// Each printed line is read as that participant's.
		for _, c := range []struct {
			line  string
			clear bool
		}{{want, false}, {want + " clear-cooldown", true}} {
			req, what, refusal := parseResume(strings.Fields(c.line)[1:])
			if refusal != "" || resumeKey(req) != wantResume(id, "", "", c.clear) || what != "participant "+id {
				t.Errorf("%s: parsed as %s, what %q, refusal %q", c.line, resumeKey(req), what, refusal)
			}
		}
		// The endpoint row's line names the endpoint, whatever the id.
		p.Health.Row = "endpoint"
		if got, ok := resumeLine(p); !ok || got != "/resume endpoint local" {
			t.Errorf("%s: endpoint row line %q, ok %v", id, got, ok)
		}
	}
}

// TestTabPrintsNoCommandLineForANameWithWhitespace: a participant id, an
// endpoint name or a scope name that holds whitespace gets no /resume line
// and nothing in its place; the row's state, cause and times are shown as
// for any other row (OQ-22).
func TestTabPrintsNoCommandLineForANameWithWhitespace(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	for _, ws := range []struct{ name, char string }{{"space", " "}, {"tab", "\t"}} {
		t.Run(ws.name, func(t *testing.T) {
			id := "two" + ws.char + "words"
			endpoint := "gpu" + ws.char + "box"
			scope := "shared" + ws.char + "key"
			s := NewState()
			// A member row, and the same participant cooling.
			s.Participants[id] = ParticipantInfo{ID: id, State: "suspended", Endpoint: "local",
				Health:  &wire.ParticipantHealth{Row: "member", Cause: "operator", Since: "2026-11-19T23:00:00Z", NextCheck: strp("2026-11-20T00:10:00Z")},
				Cooling: &wire.ParticipantCooling{Unbounded: true, Cause: "throttled"},
			}
			// An endpoint row of a participant whose own id has no whitespace.
			s.Participants["rev"] = ParticipantInfo{ID: "rev", State: "quota", Endpoint: endpoint,
				Health: &wire.ParticipantHealth{Row: "endpoint", Cause: "quota", Since: "2026-11-19T23:00:00Z",
					LastResult: &wire.LastResult{Class: "quota", TransportStatus: "429", At: "2026-11-19T23:30:00Z"}},
			}
			// A cooldown record of a named scope.
			s.Status = &wire.StatusReply{Cooldowns: []wire.CooldownRecord{
				{ScopeKey: "name:" + scope, Identity: "origin:https://api.example|cred:key", Model: "m1", NotBefore: strp("2026-11-20T00:05:00Z"), Cause: "throttled"},
			}}
			out := renderParticipants(s, 120, 60, "rev", now)
			// Each row's state, cause and times are shown.
			for _, want := range []string{
				"rev: quota, cause quota, endpoint row, since 2026-11-19 23:00:00Z (1h0m ago)",
				"  next check none; last result quota 429 at 2026-11-19 23:30:00Z (30m0s ago)",
				plain(id) + ": suspended, cause operator, member row, since 2026-11-19 23:00:00Z (1h0m ago)",
				"  next check 2026-11-20 00:10:00Z (in 10m0s); last result none",
				plain(id) + ": cooling, cause throttled, until cleared",
				"cooldowns:",
				"  " + plain("name:"+scope) + " m1, cause throttled, until 2026-11-20 00:05:00Z (in 5m0s)",
				"    identity origin:https://api.example|cred:key",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in:\n%s", want, out)
				}
			}
			// No command line is printed for any of them, and nothing is drawn
			// in its place: no label, no blank line, and no /resume at all.
			for _, bad := range []string{"resume:", "clear:", "/resume", "\n\n"} {
				if strings.Contains(out, bad) {
					t.Errorf("holds %q:\n%s", bad, out)
				}
			}
			// The rows follow one another directly: the endpoint row's last
			// line is followed by the member row, the member row's by its
			// cooling line, and the cooldown record's identity ends it.
			for _, want := range []string{
				"(30m0s ago)\n" + plain(id) + ": suspended",
				"last result none\n" + plain(id) + ": cooling",
				"until cleared\ncooldowns:",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("rows do not follow directly (%q) in:\n%s", want, out)
				}
			}
			// The member row's and the cooling entry's lines, on their own.
			p := s.Participants[id]
			if got := healthEntry(p, now); len(got) != 3 {
				t.Errorf("member entry has %d lines, want 3 (no command lines):\n%s", len(got), strings.Join(got, "\n"))
			}
			if line, ok := resumeLine(p); ok {
				t.Errorf("a participant named %q has a resume line %q", id, line)
			}
			if line, ok := resumeLine(s.Participants["rev"]); ok {
				t.Errorf("an endpoint named %q has a resume line %q", endpoint, line)
			}
			// At a narrow width the rows are wrapped, still with no command line.
			narrow := renderParticipants(s, 24, 200, "rev", now)
			for _, bad := range []string{"resume:", "clear:", "/resume"} {
				if strings.Contains(narrow, bad) {
					t.Errorf("narrow holds %q:\n%s", bad, narrow)
				}
			}
			joined := strings.ReplaceAll(strings.ReplaceAll(narrow, "\n", ""), " ", "")
			for _, want := range []string{"rev:quota,causequota,endpointrow", "suspended,causeoperator,memberrow", "cooling,causethrottled,untilcleared", "m1,causethrottled,until"} {
				if !strings.Contains(joined, want) {
					t.Errorf("narrow lost %q in:\n%s", want, narrow)
				}
			}
		})
	}
	// A name without whitespace keeps its lines, so the rule is only about
	// whitespace: the same rows, with plain names, print all three.
	s := NewState()
	s.Participants["two-words"] = ParticipantInfo{ID: "two-words", State: "suspended", Endpoint: "local",
		Health:  &wire.ParticipantHealth{Row: "member", Cause: "operator", Since: "2026-11-19T23:00:00Z"},
		Cooling: &wire.ParticipantCooling{Unbounded: true, Cause: "throttled"},
	}
	s.Participants["rev"] = ParticipantInfo{ID: "rev", State: "quota", Endpoint: "gpu-box", Health: &wire.ParticipantHealth{Row: "endpoint", Cause: "quota", Since: "2026-11-19T23:00:00Z"}}
	s.Status = &wire.StatusReply{Cooldowns: []wire.CooldownRecord{{ScopeKey: "name:shared-key", Model: "m1", Unbounded: true, Cause: "throttled"}}}
	out := renderParticipants(s, 120, 60, "rev", now)
	for _, want := range []string{"  resume: /resume endpoint gpu-box", "  resume: /resume two-words", "  clear: /resume two-words clear-cooldown", "    clear: /resume scope shared-key clear-cooldown"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// TestTabPrintsNoCommandLineForANameTheDisplayEscapes: a participant id, an
// endpoint name or a scope name that the safe-text path escapes gets no
// /resume or clear line and nothing in its place; the row's state, cause and
// times are shown with the name escaped as everywhere else (OQ-23). A plain
// name keeps its lines.
func TestTabPrintsNoCommandLineForANameTheDisplayEscapes(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	for _, esc := range []struct{ name, char string }{
		{"DEL", "\x7f"},
		{"C0 control", "\x01"},
		{"bidi override", "\u202e"},
		{"C1 control", "\u0085"},
		{"invalid UTF-8", "\xff"},
	} {
		t.Run(esc.name, func(t *testing.T) {
			id := "rev" + esc.char
			endpoint := "gpu" + esc.char
			scope := "shared" + esc.char + "key"
			if plain(id) == id || plain(endpoint) == endpoint || plain(scope) == scope {
				t.Fatalf("the display does not escape %q", esc.char)
			}
			s := NewState()
			// A member row, and the same participant cooling.
			s.Participants[id] = ParticipantInfo{ID: id, State: "suspended", Endpoint: "local",
				Health:  &wire.ParticipantHealth{Row: "member", Cause: "operator", Since: "2026-11-19T23:00:00Z", NextCheck: strp("2026-11-20T00:10:00Z")},
				Cooling: &wire.ParticipantCooling{Unbounded: true, Cause: "throttled"},
			}
			// An endpoint row of a participant whose own id is plain.
			s.Participants["other"] = ParticipantInfo{ID: "other", State: "quota", Endpoint: endpoint,
				Health: &wire.ParticipantHealth{Row: "endpoint", Cause: "quota", Since: "2026-11-19T23:00:00Z",
					LastResult: &wire.LastResult{Class: "quota", TransportStatus: "429", At: "2026-11-19T23:30:00Z"}},
			}
			// A cooldown record of a named scope.
			s.Status = &wire.StatusReply{Cooldowns: []wire.CooldownRecord{
				{ScopeKey: "name:" + scope, Identity: "origin:https://api.example|cred:key", Model: "m1", NotBefore: strp("2026-11-20T00:05:00Z"), Cause: "throttled"},
			}}
			out := renderParticipants(s, 120, 60, "other", now)
			if strings.Contains(out, esc.char) {
				t.Fatalf("the character reached the screen: %q", out)
			}
			// Each row's state, cause and times are shown, with the name escaped.
			for _, want := range []string{
				"other: quota, cause quota, endpoint row, since 2026-11-19 23:00:00Z (1h0m ago)",
				"  next check none; last result quota 429 at 2026-11-19 23:30:00Z (30m0s ago)",
				plain(id) + ": suspended, cause operator, member row, since 2026-11-19 23:00:00Z (1h0m ago)",
				"  next check 2026-11-20 00:10:00Z (in 10m0s); last result none",
				plain(id) + ": cooling, cause throttled, until cleared",
				"cooldowns:",
				"  " + plain("name:"+scope) + " m1, cause throttled, until 2026-11-20 00:05:00Z (in 5m0s)",
				"    identity origin:https://api.example|cred:key",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in:\n%s", want, out)
				}
			}
			// No command line is printed for any of them, and nothing is drawn
			// in its place: no label, no blank line, and no /resume at all,
			// in particular none holding the escaped text.
			for _, bad := range []string{"resume:", "clear:", "/resume", plain(id) + " clear-cooldown", "\n\n"} {
				if strings.Contains(out, bad) {
					t.Errorf("holds %q:\n%s", bad, out)
				}
			}
			// The rows follow one another directly.
			for _, want := range []string{
				"(30m0s ago)\n" + plain(id) + ": suspended",
				"last result none\n" + plain(id) + ": cooling",
				"until cleared\ncooldowns:",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("rows do not follow directly (%q) in:\n%s", want, out)
				}
			}
			// The member row's and the cooling entry's lines, on their own.
			p := s.Participants[id]
			if got := healthEntry(p, now); len(got) != 3 {
				t.Errorf("member entry has %d lines, want 3 (no command lines):\n%s", len(got), strings.Join(got, "\n"))
			}
			if line, ok := resumeLine(p); ok {
				t.Errorf("a participant named %q has a resume line %q", id, line)
			}
			if line, ok := resumeLine(s.Participants["other"]); ok {
				t.Errorf("an endpoint named %q has a resume line %q", endpoint, line)
			}
			// At a narrow width the rows are wrapped, still with no command line.
			narrow := renderParticipants(s, 24, 200, "other", now)
			for _, bad := range []string{"resume:", "clear:", "/resume"} {
				if strings.Contains(narrow, bad) {
					t.Errorf("narrow holds %q:\n%s", bad, narrow)
				}
			}
			joined := strings.ReplaceAll(strings.ReplaceAll(narrow, "\n", ""), " ", "")
			for _, want := range []string{"other:quota,causequota,endpointrow", "suspended,causeoperator,memberrow", "cooling,causethrottled,untilcleared", "m1,causethrottled,until"} {
				if !strings.Contains(joined, want) {
					t.Errorf("narrow lost %q in:\n%s", want, narrow)
				}
			}
		})
	}
	// A name the display shows as it is keeps its lines, including one that
	// holds a backslash (the display does not escape a backslash, and the
	// grammar has no escapes, so the line read back names the row) and one
	// with letters outside ASCII.
	s := NewState()
	s.Participants[`rev\x7f`] = ParticipantInfo{ID: `rev\x7f`, State: "suspended", Endpoint: "local",
		Health:  &wire.ParticipantHealth{Row: "member", Cause: "operator", Since: "2026-11-19T23:00:00Z"},
		Cooling: &wire.ParticipantCooling{Unbounded: true, Cause: "throttled"},
	}
	s.Participants["other"] = ParticipantInfo{ID: "other", State: "quota", Endpoint: "gpu-\u00e9", Health: &wire.ParticipantHealth{Row: "endpoint", Cause: "quota", Since: "2026-11-19T23:00:00Z"}}
	s.Status = &wire.StatusReply{Cooldowns: []wire.CooldownRecord{{ScopeKey: "name:shared-key", Model: "m1", Unbounded: true, Cause: "throttled"}}}
	out := renderParticipants(s, 120, 60, "other", now)
	for _, want := range []string{"  resume: /resume endpoint gpu-\u00e9", `  resume: /resume rev\x7f`, `  clear: /resume rev\x7f clear-cooldown`, "    clear: /resume scope shared-key clear-cooldown"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// typedResume reads a command line the way a typed one is read, with the
// words dispatch splits it into and parseResume, and returns the request it
// names. ok is false when the line is not a /resume with a target that the
// parser accepts.
func typedResume(line string) (key string, ok bool) {
	words := strings.Fields(line)
	if len(words) < 2 || words[0] != "/resume" {
		return "", false
	}
	req, _, refusal := parseResume(words[1:])
	return resumeKey(req), refusal == ""
}

// commandLines is the text after each "resume: " or "clear: " label in a
// rendering of the participants tab, trailing padding removed.
func commandLines(out string) []string {
	var cmds []string
	for _, l := range strings.Split(out, "\n") {
		for _, label := range []string{"resume: ", "clear: "} {
			if i := strings.Index(l, label); i >= 0 {
				cmds = append(cmds, strings.TrimRight(l[i+len(label):], " "))
			}
		}
	}
	return cmds
}

// TestCommandName: the participants tab prints a command line for a row only
// when that exact line, read as a typed line is read, is the row's own
// request (OQ-24). For every kind of name, at each of the four sites (the
// member row's resume line, the endpoint row's, the cooling participant's
// clear line and the named scope's), whenever a line is printed, feeding
// the exact printed text to the parser yields the row's request, and
// dispatching it reaches the send; when none is printed there is no
// "resume:" or "clear:" line, no /resume at all and no blank line in its
// place, and the row's state, cause and times are shown as for any other.
func TestCommandName(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	const since = "2026-11-19T23:00:00Z"
	names := []struct {
		label, name string
		prints      bool
	}{
		{"plain", "rev", true},
		{"space", "two words", false},
		{"tab", "a\tb", false},
		{"DEL", "gpu\x7f", false},
		{"C0 control", "rev\x01", false},
		{"C1 control", "a\u0085b", false},
		{"bidi override", "a\u202eb", false},
		{"invalid UTF-8", "a\xffb", false},
		{"empty", "", false},
		{"the word participant", "participant", true},
		{"the word endpoint", "endpoint", true},
		{"the word scope", "scope", true},
		{"the word clear-cooldown", "clear-cooldown", true},
		{"backslash", `a\x1b`, true},
		{"non-ASCII letter", "gpu-\u00e9", true},
	}
	sites := []struct {
		label string
		state func(name string) (State, string) // the state, and the selected participant
		head  func(name string) string          // the row's first line, as shown
		want  func(name string) string          // the row's own request
	}{
		{"member row",
			func(n string) (State, string) {
				s := NewState()
				s.Participants[n] = ParticipantInfo{ID: n, State: "suspended", Endpoint: "local",
					Health: &wire.ParticipantHealth{Row: "member", Cause: "operator", Since: since, NextCheck: strp("2026-11-20T00:10:00Z")}}
				return s, n
			},
			func(n string) string {
				return plain(n) + ": suspended, cause operator, member row, since 2026-11-19 23:00:00Z (1h0m ago)"
			},
			func(n string) string { return wantResume(n, "", "", false) }},
		{"endpoint row",
			func(n string) (State, string) {
				s := NewState()
				s.Participants["other"] = ParticipantInfo{ID: "other", State: "quota", Endpoint: n,
					Health: &wire.ParticipantHealth{Row: "endpoint", Cause: "quota", Since: since,
						LastResult: &wire.LastResult{Class: "quota", TransportStatus: "429", At: "2026-11-19T23:30:00Z"}}}
				return s, "other"
			},
			func(string) string {
				return "other: quota, cause quota, endpoint row, since 2026-11-19 23:00:00Z (1h0m ago)"
			},
			func(n string) string { return wantResume("", n, "", false) }},
		{"cooling participant",
			func(n string) (State, string) {
				s := NewState()
				s.Participants[n] = ParticipantInfo{ID: n, State: "ready", Endpoint: "local",
					Cooling: &wire.ParticipantCooling{Unbounded: true, Cause: "throttled"}}
				return s, n
			},
			func(n string) string { return plain(n) + ": cooling, cause throttled, until cleared" },
			func(n string) string { return wantResume(n, "", "", true) }},
		{"named scope",
			func(n string) (State, string) {
				s := NewState()
				s.Status = &wire.StatusReply{Cooldowns: []wire.CooldownRecord{
					{ScopeKey: "name:" + n, Model: "m1", NotBefore: strp("2026-11-20T00:05:00Z"), Cause: "throttled"}}}
				return s, ""
			},
			func(n string) string {
				return "  " + plain("name:"+n) + " m1, cause throttled, until 2026-11-20 00:05:00Z (in 5m0s)"
			},
			func(n string) string { return wantResume("", "", n, true) }},
	}
	for _, c := range names {
		for _, site := range sites {
			t.Run(site.label+"/"+c.label, func(t *testing.T) {
				s, selected := site.state(c.name)
				out := renderParticipants(s, 120, 60, selected, now)
				if head := site.head(c.name); !strings.Contains(out, head) {
					t.Errorf("missing %q in:\n%s", head, out)
				}
				cmds := commandLines(out)
				if len(cmds) > 1 {
					t.Fatalf("%d command lines, want at most 1:\n%s", len(cmds), out)
				}
				if printed := len(cmds) == 1; printed != c.prints {
					t.Errorf("printed = %v, want %v:\n%s", printed, c.prints, out)
				}
				narrow := renderParticipants(s, 24, 200, selected, now)
				if len(cmds) == 1 {
					line := cmds[0]
					// The exact printed text, read as typed, is the row's
					// own request, and dispatched it reaches the send.
					if got, ok := typedResume(line); !ok || got != site.want(c.name) {
						t.Errorf("%q reads as %s (ok %v), want %s", line, got, ok, site.want(c.name))
					}
					a := NewApp(context.Background(), "/nonexistent")
					if cmd := dispatch(a, line); cmd != nil || a.question != nil || a.refusal != "engine: not connected" {
						t.Errorf("%q dispatched: refusal %q, question %v", line, a.refusal, a.question)
					}
					if !strings.Contains(narrow, "resume:") && !strings.Contains(narrow, "clear:") {
						t.Errorf("narrow lost the command line:\n%s", narrow)
					}
					return
				}
				// Nothing is printed, and nothing in its place.
				for _, bad := range []string{"resume:", "clear:", "/resume", "\n\n"} {
					if strings.Contains(out, bad) {
						t.Errorf("holds %q:\n%s", bad, out)
					}
					if bad != "\n\n" && strings.Contains(narrow, bad) {
						t.Errorf("narrow holds %q:\n%s", bad, narrow)
					}
				}
			})
		}
	}
}

// TestResumeReading: the reader the tab checks a line with is dispatch's own
// reading of a typed line: only a /resume with a target the grammar accepts
// is a request; the bare /resume (a reconnect), another command, the /name
// form and a refused line are not.
func TestResumeReading(t *testing.T) {
	for line, want := range map[string]string{
		"/resume rev":                         wantResume("rev", "", "", false),
		"/resume rev clear-cooldown":          wantResume("rev", "", "", true),
		"/resume participant scope":           wantResume("scope", "", "", false),
		"/resume endpoint gpu":                wantResume("", "gpu", "", false),
		"/resume scope k clear-cooldown":      wantResume("", "", "k", true),
		"/resume  rev ":                       wantResume("rev", "", "", false),
		"/resume":                             "",
		"/resume ":                            "",
		"/resume  clear-cooldown":             wantResume("clear-cooldown", "", "", false),
		"/resume endpoint gpu clear-cooldown": "",
		"/resume scope k":                     "",
		"/resume two words":                   "",
		"/resumes rev":                        "",
		"/suspend rev because":                "",
		"/name rev":                           "",
		"resume rev":                          "",
		"":                                    "",
	} {
		req, ok := resumeReading(line)
		if ok != (want != "") || ok && resumeKey(req) != want {
			t.Errorf("resumeReading(%q) = %s, %v; want %q", line, resumeKey(req), ok, want)
		}
	}
}

// TestEmptyParticipantIDRowPrintsNoLine: the roster accepts an empty
// participant id; the line the tab would print for its row is the bare
// /resume, which reconnects, so no line is printed and nothing in its
// place, while the row itself is shown (OQ-24).
func TestEmptyParticipantIDRowPrintsNoLine(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	s := NewState()
	s.Participants[""] = ParticipantInfo{ID: "", State: "suspended", Endpoint: "local",
		Health:  &wire.ParticipantHealth{Row: "member", Cause: "operator", Since: "2026-11-19T23:00:00Z"},
		Cooling: &wire.ParticipantCooling{Unbounded: true, Cause: "throttled"},
	}
	out := renderParticipants(s, 120, 60, "", now)
	for _, want := range []string{": suspended, cause operator, member row, since 2026-11-19 23:00:00Z (1h0m ago)", "  next check none; last result none", ": cooling, cause throttled, until cleared"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	for _, bad := range []string{"resume:", "clear:", "/resume", "\n\n"} {
		if strings.Contains(out, bad) {
			t.Errorf("holds %q:\n%s", bad, out)
		}
	}
	if got := healthEntry(s.Participants[""], now); len(got) != 3 {
		t.Errorf("entry has %d lines, want 3 (no command lines):\n%s", len(got), strings.Join(got, "\n"))
	}
	if line, ok := resumeLine(s.Participants[""]); ok {
		t.Errorf("an empty id has a resume line %q", line)
	}
	if line, ok := clearLine(""); ok {
		t.Errorf("an empty id has a clear line %q", line)
	}
	// What the tab would have printed is the bare reconnect, not a request.
	if name, args := commandWords("/resume "); name != "/resume" || len(args) != 0 {
		t.Errorf("commandWords(%q) = %q %q", "/resume ", name, args)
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
	// The bare form cannot name it: "endpoint" is the target word, so this
	// is the endpoint form with no name, and the next an endpoint called
	// maintenance with the reason "window".
	r.typeLine("/resume endpoint")
	untilView(t, r, "usage: /resume")
	r.typeLine("/suspend endpoint maintenance window")
	untilView(t, r, "Suspend endpoint maintenance? (y/n)", "reason: window")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	untilView(t, r, "suspend cancelled; nothing sent")
	if suspended(t, r, "endpoint") {
		t.Fatal("the participant endpoint was suspended")
	}
	// The participant form names it, and the confirmation says so.
	r.typeLine("/suspend participant endpoint maintenance window")
	untilView(t, r, "Suspend participant endpoint? (y/n)", "reason: maintenance window")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "suspended participant endpoint: local/llama3: suspended")
	if !suspended(t, r, "endpoint") {
		t.Fatal("the participant endpoint is not suspended")
	}
	r.typeLine("/participants")
	untilView(t, r, "endpoint: suspended, cause operator, member row", "resume: /resume participant endpoint")
	// The line the tab prints resumes it.
	r.typeLine("/resume participant endpoint")
	untilView(t, r, "resumed participant endpoint: local/llama3: trial")
	if suspended(t, r, "endpoint") {
		t.Fatal("the participant endpoint is still suspended")
	}
	r.typeLine("/resume participant endpoint clear-cooldown")
	untilView(t, r, "resume participant endpoint and clear the cooldowns that stop it?", "Clear the cooldown? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "resumed participant endpoint: no rows changed; 0 cooldowns cleared")
	// The endpoint forms are what they always are.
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
	untilView(t, r, "usage: /resume")
	r.typeLine("/resume participant scope")
	untilView(t, r, "resumed participant scope: no rows changed")
	r.typeLine("/resume participant scope clear-cooldown")
	untilView(t, r, "resume participant scope and clear the cooldowns that stop it?", "Clear the cooldown? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "resumed participant scope: no rows changed; 0 cooldowns cleared")
	// The scope form is what it always is.
	r.typeLine("/resume scope nowhere clear-cooldown")
	untilView(t, r, "clear every cooldown of scope nowhere?")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	untilView(t, r, "resume cancelled; nothing sent")
	// A scope cannot be suspended; the participant called scope can.
	r.typeLine("/suspend scope maintenance")
	untilView(t, r, "usage: /suspend")
	if suspended(t, r, "scope") {
		t.Fatal("the participant scope was suspended by the bare form")
	}
	r.typeLine("/suspend participant scope maintenance")
	untilView(t, r, "Suspend participant scope? (y/n)")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "suspended participant scope: local/llama3: suspended")
	r.typeLine("/participants")
	untilView(t, r, "scope: suspended, cause operator, member row", "resume: /resume participant scope")
}

// resumeKey is a resume request as one comparable line.
func resumeKey(req wire.ResumeRequest) string {
	return fmt.Sprintf("participant=%q endpoint=%q scope=%q clear=%v", deref(req.Participant), deref(req.Endpoint), deref(req.Scope), req.ClearCooldown)
}

func wantResume(participant, endpoint, scope string, clear bool) string {
	return fmt.Sprintf("participant=%q endpoint=%q scope=%q clear=%v", participant, endpoint, scope, clear)
}

// The /resume grammar (OQ-21): the target is read by position, the word
// after a target word is always the name, one clear-cooldown may follow a
// participant, must follow a scope and may not follow an endpoint (OQ-20),
// and the roster changes nothing.
func TestResumeGrammar(t *testing.T) {
	const usage, refused = "usage: /resume", "clear-cooldown is accepted with a participant or a scope"
	cases := []struct {
		line    string
		want    string // the request, or the refusal
		refusal bool
	}{
		{"rev", wantResume("rev", "", "", false), false},
		{"rev clear-cooldown", wantResume("rev", "", "", true), false},
		{"participant rev", wantResume("rev", "", "", false), false},
		{"participant rev clear-cooldown", wantResume("rev", "", "", true), false},
		{"endpoint cloud", wantResume("", "cloud", "", false), false},
		{"scope k clear-cooldown", wantResume("", "", "k", true), false},
		{"endpoint cloud clear-cooldown", refused, true},
		// The word after a target word is the name, whatever it is.
		{"endpoint clear-cooldown", wantResume("", "clear-cooldown", "", false), false},
		{"endpoint endpoint", wantResume("", "endpoint", "", false), false},
		{"endpoint scope", wantResume("", "scope", "", false), false},
		{"endpoint participant", wantResume("", "participant", "", false), false},
		{"participant endpoint", wantResume("endpoint", "", "", false), false},
		{"participant scope clear-cooldown", wantResume("scope", "", "", true), false},
		{"participant participant", wantResume("participant", "", "", false), false},
		{"participant clear-cooldown", wantResume("clear-cooldown", "", "", false), false},
		{"participant clear-cooldown clear-cooldown", wantResume("clear-cooldown", "", "", true), false},
		{"scope clear-cooldown clear-cooldown", wantResume("", "", "clear-cooldown", true), false},
		{"scope scope clear-cooldown", wantResume("", "", "scope", true), false},
		{"scope endpoint clear-cooldown", wantResume("", "", "endpoint", true), false},
		{"scope participant clear-cooldown", wantResume("", "", "participant", true), false},
		{"endpoint clear-cooldown clear-cooldown", refused, true},
		{"endpoint endpoint clear-cooldown", refused, true},
		// A first word that is not a target word is a participant's id.
		{"clear-cooldown", wantResume("clear-cooldown", "", "", false), false},
		{"clear-cooldown clear-cooldown", wantResume("clear-cooldown", "", "", true), false},
		// A target word with no name, a scope without clear-cooldown, and
		// any word that is not clear-cooldown after the target.
		{"participant", usage, true},
		{"endpoint", usage, true},
		{"scope", usage, true},
		{"scope clear-cooldown", usage, true},
		{"scope k", usage, true},
		{"participant k x", usage, true},
		{"endpoint k x", usage, true},
		{"scope k x", usage, true},
		{"scope k clear-cooldown x", usage, true},
		{"rev x", usage, true},
		{"rev x clear-cooldown", usage, true},
		{"rev clear-cooldown clear-cooldown", usage, true},
	}
	for _, c := range cases {
		words := strings.Fields(c.line)
		req, what, refusal := parseResume(words)
		if c.refusal {
			if !strings.Contains(refusal, c.want) || what != "" {
				t.Errorf("/resume %s: refusal %q, what %q; want refusal %q", c.line, refusal, what, c.want)
			}
		} else {
			kind, name, _, _ := target(words)
			if refusal != "" || resumeKey(req) != c.want || what != kind+" "+name {
				t.Errorf("/resume %s: %s, what %q, refusal %q; want %s", c.line, resumeKey(req), what, refusal, c.want)
			}
		}
		// Dispatched with a roster whose participants are called by every
		// one of the words, the reading is the same: a well-formed line
		// reaches the connection check, the rest show their refusal.
		a := NewApp(context.Background(), "/nonexistent")
		for _, id := range []string{"participant", "endpoint", "scope", "clear-cooldown", "rev"} {
			a.state.Participants[id] = ParticipantInfo{ID: id, Endpoint: "clear-cooldown"}
		}
		want := "engine: not connected"
		if c.refusal {
			want = c.want
		}
		if cmd := dispatch(a, "/resume "+c.line); cmd != nil || a.question != nil || !strings.Contains(a.refusal, want) {
			t.Errorf("/resume %s with a keyword roster: refusal %q, want %q", c.line, a.refusal, want)
		}
	}
}

// collisionRoster is the enginetest roster with its reviewer called name, on
// an endpoint called name whose rate-limit scope is called name too.
func collisionRoster(name string) string {
	roster := strings.Replace(enginetest.RosterTOML, "[[participants]]\nid = \"reviewer\"\nmodel = \"llama3\"\nroute = \"api\"\nendpoint = \"local\"",
		"[[participants]]\nid = \""+name+"\"\nmodel = \"llama3\"\nroute = \"api\"\nendpoint = \""+name+"\"", 1)
	roster = strings.Replace(roster, `required_reviewers = ["reviewer"]`, `required_reviewers = ["`+name+`"]`, 1)
	return strings.Replace(roster, "[presets.review]", `[[endpoints]]
name = "`+name+`"
base_url = "http://localhost:11435/v1"
rate_limit_scope = "`+name+`"
declared_location = "local"
declared_execution = "local"
declared_billing = "none"
network_dependency = "none"
dialect = "chat_completions_v1"
models = ["llama3"]
tokens_per_byte_max = 1.0

[presets.review]`, 1)
}

// mixedRoster is the enginetest roster with its reviewer called endpoint, on
// the endpoint local, and its author moved to a second endpoint called
// clear-cooldown: the two names for which "/resume endpoint clear-cooldown"
// once had two readings (OQ-21).
func mixedRoster() string {
	roster := strings.Replace(enginetest.RosterTOML, "id = \"author\"\nmodel = \"llama2\"\nroute = \"api\"\nendpoint = \"local\"",
		"id = \"author\"\nmodel = \"llama2\"\nroute = \"api\"\nendpoint = \"clear-cooldown\"", 1)
	roster = strings.NewReplacer(`id = "reviewer"`, `id = "endpoint"`, `required_reviewers = ["reviewer"]`, `required_reviewers = ["endpoint"]`).Replace(roster)
	return strings.Replace(roster, "[presets.review]", `[[endpoints]]
name = "clear-cooldown"
base_url = "http://localhost:11435/v1"
declared_location = "local"
declared_execution = "local"
declared_billing = "none"
network_dependency = "none"
dialect = "chat_completions_v1"
models = ["llama2"]
tokens_per_byte_max = 1.0

[presets.review]`, 1)
}

// proxyRig runs an App on the harness's engine through a recording proxy,
// so a test can read the requests the App sent.
func proxyRig(t *testing.T, h *enginetest.Harness) (*rig, *enginetest.RequestLog) {
	t.Helper()
	paths := newPaths(t)
	r := &rig{h: h, paths: paths, seen: &seen{}}
	r.srv = startServer(t, paths, h.Engine, h)
	socket, log := enginetest.RecordingProxy(t, paths.Socket)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r.app = NewApp(ctx, socket)
	r.tm = teatest.NewTestModel(t, &probe{app: r.app}, teatest.WithInitialTermSize(80, 60))
	t.Cleanup(func() { quitRig(t, r.tm, r.app) })
	r.waitConnected(t)
	return r, log
}

// collisionRig is a proxyRig on an engine with the collisionRoster of name,
// whose scope has two cooldowns on record before the App connects: one on
// every model, which stops the participant, and one on a model no
// participant uses, which only the scope's clear removes.
func collisionRig(t *testing.T, name string) (*rig, *enginetest.RequestLog) {
	t.Helper()
	h := enginetest.New(t, collisionRoster(name), map[string][]fake.Step{"author": {enginetest.Reply(answerText)}, name: {approve()}})
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		for _, model := range []string{journal.WholeScopeModel, "llama2"} {
			c := journal.Cooldown{ScopeKey: "name:" + name, Identity: "name:" + name, Model: model, Unbounded: true, Cause: "throttled", ObservedAt: h.Clock.Now()}
			if err := tx.RecordCooldown(c); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return proxyRig(t, h)
}

// untilTabCommand waits for the participants tab to print the exact command
// want after a "resume: " or "clear: " label, and returns it as printed.
func untilTabCommand(t *testing.T, r *rig, label, want string) string {
	t.Helper()
	return r.until(t, fmt.Sprintf("the tab to print %q after %q", want, label), func(a *App) (string, bool) {
		v := a.View()
		for _, l := range strings.Split(v, "\n") {
			if i := strings.Index(l, label); i >= 0 && strings.TrimSpace(l[i+len(label):]) == want {
				return want, true
			}
		}
		return v, false
	})
}

// sentRequest decodes the one request of type typ the proxy saw since mark into
// into, and fails when there is none or more than one.
func sentRequest(t *testing.T, log *enginetest.RequestLog, mark int, typ string, into any) {
	t.Helper()
	n := 0
	for _, s := range log.Since(mark) {
		if s.Type != typ {
			continue
		}
		n++
		var f wire.Frame
		if err := json.Unmarshal(s.Line, &f); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(f.Body, into); err != nil {
			t.Fatal(err)
		}
	}
	if n != 1 {
		t.Fatalf("%d %s requests sent since the mark, want 1", n, typ)
	}
}

func noneSent(t *testing.T, log *enginetest.RequestLog, mark int, typ string) {
	t.Helper()
	if n := log.Count(mark, typ); n != 0 {
		t.Fatalf("%d %s requests sent, want none", n, typ)
	}
}

// For a participant, an endpoint and a scope each called rev (a plain name),
// participant, endpoint, scope and clear-cooldown, the exact /resume line the
// participants tab prints for the row, entered as printed, sends the request
// that names that row (OQ-21, OQ-24); the matching /suspend forms do the
// same, and each confirmation and answer names the kind of target with its
// name.
func TestTabResumeLinesForKeywordNamesSend(t *testing.T) {
	for _, name := range []string{"rev", "participant", "endpoint", "scope", "clear-cooldown"} {
		t.Run(name, func(t *testing.T) {
			r, log := collisionRig(t, name)
			// How the participant is named: the bare id, or "participant
			// <id>" when the id is a target word.
			pt := name
			if isTargetWord(name) {
				pt = "participant " + name
			}
			// The participant: /suspend <participant> <reason>, then the
			// member row's line.
			mark := log.Mark()
			r.typeLine("/suspend " + pt + " maintenance window")
			untilView(t, r, "Suspend participant "+name+"? (y/n)", "reason: maintenance window")
			send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
			untilView(t, r, "suspended participant "+name+": "+name+"/llama3: suspended")
			var sus wire.SuspendRequest
			sentRequest(t, log, mark, wire.RequestSuspend, &sus)
			if deref(sus.Participant) != name || sus.Endpoint != nil || sus.Reason != "maintenance window" {
				t.Fatalf("suspend sent %+v", sus)
			}
			r.typeLine("/participants")
			untilView(t, r, name+": suspended, cause operator, member row")
			line := untilTabCommand(t, r, "resume: ", "/resume "+pt)
			mark = log.Mark()
			r.typeLine(line)
			untilView(t, r, "resumed participant "+name+": "+name+"/llama3: trial")
			var res wire.ResumeRequest
			sentRequest(t, log, mark, wire.RequestResume, &res)
			if got := resumeKey(res); got != wantResume(name, "", "", false) {
				t.Fatalf("%s sent %s", line, got)
			}
			// The endpoint: /suspend endpoint <name> <reason>, then the
			// endpoint row's line.
			mark = log.Mark()
			r.typeLine("/suspend endpoint " + name + " maintenance")
			untilView(t, r, "Suspend endpoint "+name+"? (y/n)", "reason: maintenance")
			send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
			untilView(t, r, "suspended endpoint "+name+": "+name+"/*: suspended")
			sus = wire.SuspendRequest{}
			sentRequest(t, log, mark, wire.RequestSuspend, &sus)
			if deref(sus.Endpoint) != name || sus.Participant != nil || sus.Reason != "maintenance" {
				t.Fatalf("suspend sent %+v", sus)
			}
			untilView(t, r, name+": suspended, cause operator, endpoint row")
			line = untilTabCommand(t, r, "resume: ", "/resume endpoint "+name)
			mark = log.Mark()
			r.typeLine(line)
			untilView(t, r, "resumed endpoint "+name+": "+name+"/*: trial")
			res = wire.ResumeRequest{}
			sentRequest(t, log, mark, wire.RequestResume, &res)
			if got := resumeKey(res); got != wantResume("", name, "", false) {
				t.Fatalf("%s sent %s", line, got)
			}
			// The endpoint takes no clear-cooldown (OQ-20): nothing is sent.
			mark = log.Mark()
			r.typeLine(line + " clear-cooldown")
			untilView(t, r, "clear-cooldown is accepted with a participant or a scope")
			noneSent(t, log, mark, wire.RequestResume)
			// The participant's cooldown: the clear line under its cooling
			// entry, confirmed.
			untilView(t, r, name+": cooling, cause throttled, until cleared")
			line = untilTabCommand(t, r, "clear: ", "/resume "+pt+" clear-cooldown")
			scopeLine := untilTabCommand(t, r, "clear: ", "/resume scope "+name+" clear-cooldown")
			mark = log.Mark()
			r.typeLine(line)
			untilView(t, r, "resume participant "+name+" and clear the cooldowns that stop it?", "Clear the cooldown? (y/n)")
			noneSent(t, log, mark, wire.RequestResume)
			send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
			untilView(t, r, "resumed participant "+name+": no rows changed; 1 cooldown cleared")
			res = wire.ResumeRequest{}
			sentRequest(t, log, mark, wire.RequestResume, &res)
			if got := resumeKey(res); got != wantResume(name, "", "", true) {
				t.Fatalf("%s sent %s", line, got)
			}
			// The scope's cooldown: its clear line, confirmed.
			mark = log.Mark()
			r.typeLine(scopeLine)
			untilView(t, r, "clear every cooldown of scope "+name+"?")
			noneSent(t, log, mark, wire.RequestResume)
			send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
			untilView(t, r, "scope "+name+"; 1 cooldown cleared")
			res = wire.ResumeRequest{}
			sentRequest(t, log, mark, wire.RequestResume, &res)
			if got := resumeKey(res); got != wantResume("", "", name, true) {
				t.Fatalf("%s sent %s", scopeLine, got)
			}
		})
	}
}

// With a participant called endpoint and a different participant on an
// endpoint called clear-cooldown, "/resume endpoint clear-cooldown" once had
// two readings. Under OQ-21 the tab prints "/resume participant endpoint"
// for the participant's row and "/resume endpoint clear-cooldown" for the
// endpoint's, each line run exactly as printed sends the request for the
// row it was printed for, and the confirmations name the kind of target.
func TestMixedKeywordRosterLinesResumeTheirOwnRows(t *testing.T) {
	h := enginetest.New(t, mixedRoster(), map[string][]fake.Step{"author": {enginetest.Reply(answerText)}, "endpoint": {approve()}})
	r, log := proxyRig(t, h)
	// The participant called endpoint, by the participant form.
	mark := log.Mark()
	r.typeLine("/suspend participant endpoint maintenance window")
	untilView(t, r, "Suspend participant endpoint? (y/n)", "reason: maintenance window")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "suspended participant endpoint: local/llama3: suspended")
	var sus wire.SuspendRequest
	sentRequest(t, log, mark, wire.RequestSuspend, &sus)
	if deref(sus.Participant) != "endpoint" || sus.Endpoint != nil {
		t.Fatalf("suspend sent %+v", sus)
	}
	// The endpoint called clear-cooldown.
	mark = log.Mark()
	r.typeLine("/suspend endpoint clear-cooldown maintenance")
	untilView(t, r, "Suspend endpoint clear-cooldown? (y/n)", "reason: maintenance")
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "suspended endpoint clear-cooldown: clear-cooldown/*: suspended")
	sus = wire.SuspendRequest{}
	sentRequest(t, log, mark, wire.RequestSuspend, &sus)
	if deref(sus.Endpoint) != "clear-cooldown" || sus.Participant != nil {
		t.Fatalf("suspend sent %+v", sus)
	}
	if !suspended(t, r, "endpoint") || !suspended(t, r, "author") {
		t.Fatal("not both suspended")
	}
	// The tab prints one line per row, each naming its own row.
	r.typeLine("/participants")
	untilView(t, r, "endpoint: suspended, cause operator, member row", "author: suspended, cause operator, endpoint row")
	participantLine := untilTabCommand(t, r, "resume: ", "/resume participant endpoint")
	endpointLine := untilTabCommand(t, r, "resume: ", "/resume endpoint clear-cooldown")
	// The endpoint row's line, exactly as printed, resumes the endpoint and
	// leaves the participant called endpoint suspended.
	mark = log.Mark()
	r.typeLine(endpointLine)
	untilView(t, r, "resumed endpoint clear-cooldown: clear-cooldown/*: trial")
	var res wire.ResumeRequest
	sentRequest(t, log, mark, wire.RequestResume, &res)
	if got := resumeKey(res); got != wantResume("", "clear-cooldown", "", false) {
		t.Fatalf("%s sent %s", endpointLine, got)
	}
	if suspended(t, r, "author") {
		t.Fatal("the endpoint row is still suspended")
	}
	if !suspended(t, r, "endpoint") {
		t.Fatal("the endpoint's line resumed the participant called endpoint")
	}
	// The participant row's line resumes the participant.
	mark = log.Mark()
	r.typeLine(participantLine)
	untilView(t, r, "resumed participant endpoint: local/llama3: trial")
	res = wire.ResumeRequest{}
	sentRequest(t, log, mark, wire.RequestResume, &res)
	if got := resumeKey(res); got != wantResume("endpoint", "", "", false) {
		t.Fatalf("%s sent %s", participantLine, got)
	}
	if suspended(t, r, "endpoint") {
		t.Fatal("the participant endpoint is still suspended")
	}
	// With clear-cooldown the confirmation names the participant, and the
	// request is the participant's.
	mark = log.Mark()
	r.typeLine(participantLine + " clear-cooldown")
	untilView(t, r, "resume participant endpoint and clear the cooldowns that stop it?", "Clear the cooldown? (y/n)")
	noneSent(t, log, mark, wire.RequestResume)
	send(r, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	untilView(t, r, "resumed participant endpoint: no rows changed; 0 cooldowns cleared")
	res = wire.ResumeRequest{}
	sentRequest(t, log, mark, wire.RequestResume, &res)
	if got := resumeKey(res); got != wantResume("endpoint", "", "", true) {
		t.Fatalf("%s clear-cooldown sent %s", participantLine, got)
	}
	// The endpoint's line takes no clear-cooldown (OQ-20): nothing is sent.
	mark = log.Mark()
	r.typeLine(endpointLine + " clear-cooldown")
	untilView(t, r, "clear-cooldown is accepted with a participant or a scope")
	noneSent(t, log, mark, wire.RequestResume)
}
