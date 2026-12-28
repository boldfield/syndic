package enginetest

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// TestOpenJournalSyncIsOptIn checks that OpenJournal keeps the per-commit
// sync of journal.Open until a test binary opts out with UnsyncedJournals,
// so suites that never call it run on journals exactly as production opens
// them.
func TestOpenJournalSyncIsOptIn(t *testing.T) {
	t.Cleanup(func() { unsynced.Store(false) })
	synchronous := func(db *journal.DB) int {
		t.Helper()
		var v int
		if err := db.Conn().QueryRow("PRAGMA synchronous").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	open := func() *journal.DB {
		t.Helper()
		db, err := OpenJournal(filepath.Join(t.TempDir(), "journal.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	if got := synchronous(open()); got != 2 {
		t.Fatalf("synchronous = %d before UnsyncedJournals, want 2 (FULL)", got)
	}
	UnsyncedJournals()
	if got := synchronous(open()); got != 0 {
		t.Fatalf("synchronous = %d after UnsyncedJournals, want 0 (OFF)", got)
	}
}

// completeFor sends one request to the gated adapter, as the engine would:
// the key is the turn ID, or a marker in a message.
func completeFor(g *gatedAdapter, turnID, marker string) (string, error) {
	req := transport.CompleteRequest{Envelope: transport.AttemptEnvelope{Participant: "author", TurnID: turnID}}
	if marker != "" {
		req.Messages = []transport.Message{{Role: "user", Content: "question " + marker}}
	}
	res, err := g.Complete(context.Background(), req)
	return res.Text, err
}

// answer runs one request in its own goroutine and returns the channel its
// text arrives on.
func answer(g *gatedAdapter, marker string) <-chan string {
	ch := make(chan string, 1)
	go func() {
		text, _ := completeFor(g, "", marker)
		ch <- text
	}()
	return ch
}

func wantText(t *testing.T, ch <-chan string, want string) {
	t.Helper()
	select {
	case got := <-ch:
		if got != want {
			t.Fatalf("answer = %q, want %q", got, want)
		}
	case <-time.After(WaitTimeout):
		t.Fatalf("no answer; want %q", want)
	}
}

func wantHeld(t *testing.T, ch <-chan string) {
	t.Helper()
	select {
	case got := <-ch:
		t.Fatalf("held request answered before release: %q", got)
	default:
	}
}

func waitTaken(t *testing.T, h *Harness, participant, key string) {
	t.Helper()
	deadline := time.Now().Add(WaitTimeout)
	for h.HoldTurnPending(participant, key) {
		if time.Now().After(deadline) {
			t.Fatalf("gate %q never taken", key)
		}
		runtime.Gosched()
	}
}

// TestTurnScriptsAnswerEachTurnWhateverTheInterleaving drives the gated
// adapter with two turns' requests in both orders, with a gate on each; each
// turn's requests take that turn's own steps and only that turn's gate.
func TestTurnScriptsAnswerEachTurnWhateverTheInterleaving(t *testing.T) {
	for _, tc := range []struct {
		name         string
		first, other string // the turn released first, and the other
	}{
		{"A released first", "mark-A", "mark-B"},
		{"B released first", "mark-B", "mark-A"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := New(t, RosterTOML, nil,
				WithTurnScript("author", "mark-A", Reply("A1"), Reply("A2")),
				WithTurnScript("author", "mark-B", Reply("B1"), Reply("B2")),
			)
			g := h.gated["author"]
			relA := h.HoldTurn("author", "mark-A")
			relB := h.HoldTurn("author", "mark-B")
			rel := map[string]func(){"mark-A": relA, "mark-B": relB}
			prefix := func(m string) string { return m[len(m)-1:] }

			// A request of neither turn goes through while both gates wait.
			if got, err := completeFor(g, "", "unrelated"); err != nil || got != "" {
				t.Fatalf("unrelated request got %q, %v", got, err)
			}
			if !h.HoldTurnPending("author", "mark-A") || !h.HoldTurnPending("author", "mark-B") {
				t.Fatal("an unrelated request took a turn's gate")
			}
			firstCh, otherCh := answer(g, tc.first), answer(g, tc.other)
			waitTaken(t, h, "author", tc.first)
			waitTaken(t, h, "author", tc.other)
			wantHeld(t, firstCh)
			wantHeld(t, otherCh)

			// Releasing one turn leaves the other held.
			rel[tc.first]()
			wantText(t, firstCh, prefix(tc.first)+"1")
			wantHeld(t, otherCh)
			rel[tc.other]()
			wantText(t, otherCh, prefix(tc.other)+"1")

			for _, m := range []string{tc.other, tc.first} {
				if got, err := completeFor(g, "", m); err != nil || got != prefix(m)+"2" {
					t.Fatalf("turn %s second request got %q, %v", m, got, err)
				}
			}
			if got, _ := completeFor(g, "", tc.first); got != "" {
				t.Fatalf("exhausted turn script answered %q", got)
			}
		})
	}
}

// TestTurnScriptLeavesSequentialScriptAlone checks a request of a turn with
// no script of its own still takes the participant's sequential script, and
// that an empty turn ID matches no turn script.
func TestTurnScriptLeavesSequentialScriptAlone(t *testing.T) {
	h := New(t, RosterTOML, map[string][]fake.Step{"author": {Reply("S1"), Reply("S2")}},
		WithTurnScript("author", "turnA", Reply("A1"), Reply("A2")),
		WithTurnScript("author", "", Reply("E1")))
	g := h.gated["author"]
	for _, c := range []struct{ turn, want string }{{"other", "S1"}, {"turnA", "A1"}, {"", "S2"}, {"turnA", "A2"}} {
		if got, _ := completeFor(g, c.turn, ""); got != c.want {
			t.Fatalf("turn %q got %q, want %q", c.turn, got, c.want)
		}
	}
}

// TestSubmittedTurnTakesItsMarkerScriptAndGate runs a real turn through the
// engine: the script and the gate are keyed by a marker in the submit's input,
// known before the submit, so the first request takes both.
func TestSubmittedTurnTakesItsMarkerScriptAndGate(t *testing.T) {
	h := New(t, RosterTOML, nil, WithTurnScript("author", "mark-solo", Reply("scripted")))
	release := h.HoldTurn("author", "mark-solo")
	preset := "solo"
	r, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "question mark-solo", Preset: &preset})
	if err != nil {
		t.Fatal(err)
	}
	waitTaken(t, h, "author", "mark-solo")
	for _, s := range h.TurnStates(r.TurnID) {
		if s == "solo_complete" {
			t.Fatal("turn finished while its request was held")
		}
	}
	release()
	h.WaitTurnState(r.TurnID, "solo_complete")
	texts, err := h.Store.AttemptTexts(r.TurnID)
	if err != nil || len(texts) != 1 {
		t.Fatalf("attempt texts = %v, %v", texts, err)
	}
	for _, text := range texts {
		if text != "scripted" {
			t.Fatalf("attempt text = %q, want the marker script's step", text)
		}
	}
}

// TestEventsOfTurnFiltersByTurn runs two real turns one after the other and
// checks each turn's events come back whole, in journal order, apart from the
// other's.
func TestEventsOfTurnFiltersByTurn(t *testing.T) {
	h := New(t, RosterTOML, map[string][]fake.Step{"author": {Reply("one"), Reply("two")}})
	preset := "solo"
	var ids [2]string
	for i := range ids {
		r, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: fmt.Sprintf("s%d", i), Input: "question", Preset: &preset})
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = r.TurnID
		h.WaitTurnState(r.TurnID, "solo_complete")
	}
	all := h.Events()
	for _, id := range ids {
		var want []int64
		for _, ev := range all {
			if ev.TurnID == id {
				want = append(want, ev.Seq)
			}
		}
		got := h.EventsOfTurn(id)
		if len(want) == 0 || len(got) != len(want) {
			t.Fatalf("turn %s: %d events, want %d", id, len(got), len(want))
		}
		for i, ev := range got {
			if ev.TurnID != id || ev.Seq != want[i] || (i > 0 && ev.Seq <= got[i-1].Seq) {
				t.Fatalf("turn %s event %d = seq %d turn %s; want seq %d", id, i, ev.Seq, ev.TurnID, want[i])
			}
		}
	}
	if got := h.EventsOfTurn("no-such-turn"); len(got) != 0 {
		t.Fatalf("events of an unknown turn = %v", got)
	}
}

// TestLaterTurnIgnoresEarlierMarkerInHistory runs two turns of one
// conversation: the second's request carries the first's marker in its history
// and still takes its own script.
func TestLaterTurnIgnoresEarlierMarkerInHistory(t *testing.T) {
	h := New(t, RosterTOML, nil,
		WithTurnScript("author", "mark-A", Reply("a1"), Reply("a2")),
		WithTurnScript("author", "mark-B", Reply("b1")))
	preset := "solo"
	var texts [2]string
	for i, in := range []string{"question mark-A", "question mark-B"} {
		r, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: fmt.Sprintf("h%d", i), Input: in, Preset: &preset})
		if err != nil {
			t.Fatal(err)
		}
		h.WaitTurnState(r.TurnID, "solo_complete")
		got, err := h.Store.AttemptTexts(r.TurnID)
		if err != nil || len(got) != 1 {
			t.Fatalf("attempt texts = %v, %v", got, err)
		}
		for _, text := range got {
			texts[i] = text
		}
	}
	if texts != [2]string{"a1", "b1"} {
		t.Fatalf("texts = %v, want [a1 b1]", texts)
	}
}

// TestTurnKeepsItsKeyWhenALaterRequestOmitsTheMarker sends a turn's second
// request without the marker: the turn's ID binds it to the same script.
func TestTurnKeepsItsKeyWhenALaterRequestOmitsTheMarker(t *testing.T) {
	a := fake.New(nil, fake.Options{TurnScripts: map[string][]fake.Step{"mark-A": {Reply("one"), Reply("two")}}})
	mk := func(content string) transport.CompleteRequest {
		return transport.CompleteRequest{
			Envelope: transport.AttemptEnvelope{TurnID: "t1"},
			Messages: []transport.Message{{Role: "user", Content: content}},
		}
	}
	for _, c := range []struct{ in, want string }{{"go mark-A", "one"}, {"deliver", "two"}} {
		res, err := a.Complete(context.Background(), mk(c.in))
		if err != nil || res.Text != c.want {
			t.Fatalf("Complete(%q) = %q, %v; want %q", c.in, res.Text, err, c.want)
		}
	}
}
