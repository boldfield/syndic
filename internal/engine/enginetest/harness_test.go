package enginetest

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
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

func reply(text string) fake.Step { return fake.Step{Kind: fake.StepKindReply, Text: text} }

func completeFor(g *gatedAdapter, turnID string) (string, error) {
	res, err := g.Complete(context.Background(), transport.CompleteRequest{
		Envelope: transport.AttemptEnvelope{Participant: "author", TurnID: turnID},
	})
	return res.Text, err
}

// TestTurnScriptsAnswerEachTurnWhateverTheInterleaving drives the gated
// adapter with two turns' requests in both orders; each turn's requests take
// that turn's own steps.
func TestTurnScriptsAnswerEachTurnWhateverTheInterleaving(t *testing.T) {
	for _, tc := range []struct {
		name      string
		heldFirst string // the turn whose first request is held
	}{
		{"A held, B first", "turnA"},
		{"B held, A first", "turnB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := New(t, RosterTOML, nil,
				WithTurnScript("author", "turnA", reply("A1"), reply("A2")),
				WithTurnScript("author", "turnB", reply("B1"), reply("B2")),
			)
			g := h.gated["author"]
			other := "turnB"
			if tc.heldFirst == "turnB" {
				other = "turnA"
			}
			prefix := func(turn string) string { return turn[len(turn)-1:] }

			release := h.HoldTurn("author", tc.heldFirst)
			heldDone := make(chan string, 1)
			go func() {
				text, _ := completeFor(g, tc.heldFirst)
				heldDone <- text
			}()
			// Wait until the held call has taken its gate.
			for h.HoldTurnPending("author", tc.heldFirst) {
				runtime.Gosched()
			}

			// The other turn's requests are not held by the first's gate.
			for _, want := range []string{prefix(other) + "1", prefix(other) + "2"} {
				got, err := completeFor(g, other)
				if err != nil || got != want {
					t.Fatalf("turn %s got %q, %v; want %q", other, got, err, want)
				}
			}
			select {
			case text := <-heldDone:
				t.Fatalf("held request answered before release: %q", text)
			default:
			}
			release()
			if got, want := <-heldDone, prefix(tc.heldFirst)+"1"; got != want {
				t.Fatalf("held turn first request got %q, want %q", got, want)
			}
			got, _ := completeFor(g, tc.heldFirst)
			if want := prefix(tc.heldFirst) + "2"; got != want {
				t.Fatalf("held turn second request got %q, want %q", got, want)
			}
			if got, _ := completeFor(g, tc.heldFirst); got != "" {
				t.Fatalf("exhausted turn script answered %q", got)
			}
		})
	}
}

// TestTurnScriptLeavesSequentialScriptAlone checks a request of a turn with
// no script of its own still takes the participant's sequential script.
func TestTurnScriptLeavesSequentialScriptAlone(t *testing.T) {
	h := New(t, RosterTOML, map[string][]fake.Step{"author": {reply("S1"), reply("S2")}},
		WithTurnScript("author", "turnA", reply("A1")))
	g := h.gated["author"]
	for _, c := range []struct{ turn, want string }{{"other", "S1"}, {"turnA", "A1"}, {"", "S2"}} {
		if got, _ := completeFor(g, c.turn); got != c.want {
			t.Fatalf("turn %q got %q, want %q", c.turn, got, c.want)
		}
	}
}

func TestEventsOfTurnFiltersByTurn(t *testing.T) {
	h := New(t, RosterTOML, nil)
	if got := h.EventsOfTurn("no-such-turn"); len(got) != 0 {
		t.Fatalf("events of an unknown turn = %v", got)
	}
	for _, ev := range h.EventsOfTurn("") {
		if ev.TurnID != "" {
			t.Fatalf("event %d has turn %q", ev.Seq, ev.TurnID)
		}
	}
}
