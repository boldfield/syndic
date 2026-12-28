package enginetest

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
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

func approve() fake.Step {
	return ReplyFunc(func(req transport.CompleteRequest) string {
		return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
	})
}

// candidates returns the contents of the turn's candidates, the author's
// answers, in round order.
func candidates(h *Harness, turnID string) []string {
	h.T.Helper()
	rows, err := h.DB.Conn().Query(`SELECT CAST(content AS TEXT) FROM candidates WHERE turn_id = ? ORDER BY round`, turnID)
	if err != nil {
		h.T.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			h.T.Fatal(err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		h.T.Fatal(err)
	}
	return out
}

// waitUntil polls cond until it holds, and fails the test if it does not
// within WaitTimeout.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(WaitTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// waitDelivered waits until the turn's terminal delivery has been sent to the
// author and the reviewer, which happens after the turn reaches its terminal
// state; each delivery has taken its step once its call is recorded.
func waitDelivered(t *testing.T, h *Harness, turnID string) {
	t.Helper()
	for _, p := range []string{"author", "reviewer"} {
		waitUntil(t, "the turn's delivery to "+p+" is sent", func() bool {
			for _, c := range h.Adapters[p].Calls() {
				if c.Request.Envelope.TurnID == turnID && c.Request.Envelope.Phase == "terminal_delivery" {
					return true
				}
			}
			return false
		})
	}
}

func submit(t *testing.T, h *Harness, id, input string, conv *string) wire.SubmitReply {
	t.Helper()
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: id, Input: input, ConversationID: conv})
	if err != nil {
		t.Fatalf("submit %s: %v", id, err)
	}
	return reply
}

func carries(c fake.CompleteCall, s string) bool {
	for _, m := range c.Request.Messages {
		if strings.Contains(m.Content, s) {
			return true
		}
	}
	return false
}

// Through the engine, a named turn's requests take its own script and its own
// hold. A later turn in the same conversation, whose history quotes an
// earlier turn's name, takes neither that turn's steps nor its hold: a marked
// one takes its own, an unmarked one the sequential script and the
// participant's hold.
func TestNamedTurnsTakeTheirOwnScriptsAndHoldsThroughTheEngine(t *testing.T) {
	// An approved turn sends each participant its answer request and then
	// its terminal delivery, which omits the input.
	h := New(t, RosterTOML, map[string][]fake.Step{
		"author":   {Reply("S1"), Reply("ack")},
		"reviewer": {approve(), Reply("ack"), approve(), Reply("ack"), approve(), Reply("ack")},
	},
		WithTurnScript("author", "mark-A", Reply("A1"), Reply("ack")),
		WithTurnScript("author", "mark-B", Reply("B1"), Reply("ack")),
	)

	// The turn's terminal delivery to the author omits the input, and is
	// still held as the turn's.
	releaseA := h.HoldTurn("author", "mark-A")
	a := submit(t, h, "a", "first question mark-A", nil)
	waitUntil(t, "the turn named mark-A takes its hold", func() bool { return !h.HoldTurnPending("author", "mark-A") })
	releaseDelivery := h.HoldTurn("author", "mark-A")
	releaseA()
	waitUntil(t, "the terminal delivery takes the turn's second hold", func() bool { return !h.HoldTurnPending("author", "mark-A") })
	releaseDelivery()
	h.WaitNamedTurnState("mark-A", engine.StateApproved)
	waitDelivered(t, h, a.TurnID)
	if id := h.TurnID("mark-A"); id != a.TurnID {
		t.Fatalf("TurnID(mark-A) = %s, want %s", id, a.TurnID)
	}

	// Both holds are armed before the second turn is submitted.
	h.HoldTurn("author", "mark-A")
	releaseB := h.HoldTurn("author", "mark-B")
	b := submit(t, h, "b", "second question mark-B", &a.ConversationID)
	waitUntil(t, "the turn named mark-B takes its hold", func() bool { return !h.HoldTurnPending("author", "mark-B") })
	for _, s := range h.TurnStates(b.TurnID) {
		if s == engine.StateApproved {
			t.Fatal("the held turn ended")
		}
	}
	releaseB()
	h.WaitTurnState(b.TurnID, engine.StateApproved)
	waitDelivered(t, h, b.TurnID)

	releaseC := h.Hold("author")
	c := submit(t, h, "c", "third question, unmarked", &a.ConversationID)
	waitUntil(t, "the unmarked turn takes the participant's hold", func() bool { return !h.HoldPending("author") })
	releaseC()
	h.WaitTurnState(c.TurnID, engine.StateApproved)

	if !h.HoldTurnPending("author", "mark-A") {
		t.Fatal("a later turn took the hold of the turn its history quotes")
	}
	var calls []fake.CompleteCall
	for _, c := range h.Adapters["author"].Calls() {
		if c.Request.Envelope.Phase == "author" {
			calls = append(calls, c)
		}
	}
	if len(calls) != 3 || !carries(calls[1], "mark-A") || !carries(calls[2], "mark-B") {
		t.Fatalf("the later turns' requests do not quote the earlier names: %d calls", len(calls))
	}
	for _, p := range []string{"author", "reviewer"} {
		for _, c := range h.Adapters[p].Calls() {
			if c.Request.Envelope.Phase == "terminal_delivery" && carries(c, "mark-") {
				t.Fatalf("a terminal delivery to %s carries a name, so it does not show a request without one keeps its turn", p)
			}
		}
	}
	for _, c := range []struct {
		turn string
		want string
	}{{a.TurnID, "A1"}, {b.TurnID, "B1"}, {c.TurnID, "S1"}} {
		if got := candidates(h, c.turn); len(got) != 1 || got[0] != c.want {
			t.Fatalf("turn %s answers %v, want [%s]", c.turn, got, c.want)
		}
	}
}

// A retry turn's submit supplies no input; the journal stores its source's.
// A retry of a named turn is unnamed: it takes neither the source's next steps
// nor the source's hold, but the sequential script and the participant's hold.
func TestRetryOfANamedTurnTakesNeitherItsScriptNorItsHold(t *testing.T) {
	block := ReplyFunc(func(req transport.CompleteRequest) string {
		return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high", "evidence", "remedy", "reason")
	})
	// The round limit is zero, so the reviewer's block ends the source
	// incomplete with a candidate, which a retry may name.
	h := New(t, RosterTOML, map[string][]fake.Step{
		"author":   {Reply("S1"), Reply("ack")},
		"reviewer": {approve(), Reply("ack")},
	},
		WithTurnScript("author", "mark-A", Reply("A1"), Reply("ack"), Reply("A2"), Reply("ack")),
		WithTurnScript("reviewer", "mark-A", block, Reply("ack")),
	)
	a := submit(t, h, "a", "question mark-A", nil)
	h.WaitTurnState(a.TurnID, engine.StateIncomplete)
	waitDelivered(t, h, a.TurnID)

	// Both holds are armed before the retry is submitted.
	h.HoldTurn("author", "mark-A")
	releaseR := h.Hold("author")
	r, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "r", RetryOf: a.TurnID})
	if err != nil {
		t.Fatalf("retry submit: %v", err)
	}
	if r.TurnID == a.TurnID {
		t.Fatal("the retry has its source's turn id")
	}
	if row, err := h.Store.GetTurn(r.TurnID); err != nil || row.Input == nil || !strings.Contains(*row.Input, "mark-A") {
		t.Fatalf("the retry's stored input does not carry its source's name (err %v)", err)
	}
	waitUntil(t, "the retry takes the participant's hold", func() bool { return !h.HoldPending("author") })
	releaseR()
	h.WaitTurnState(r.TurnID, engine.StateApproved)
	waitDelivered(t, h, r.TurnID)

	if !h.HoldTurnPending("author", "mark-A") {
		t.Fatal("the retry took its source's hold")
	}
	if id := h.TurnID("mark-A"); id != a.TurnID {
		t.Fatalf("TurnID(mark-A) = %s, want the source %s", id, a.TurnID)
	}
	for _, c := range []struct {
		turn string
		want string
	}{{a.TurnID, "A1"}, {r.TurnID, "S1"}} {
		if got := candidates(h, c.turn); len(got) != 1 || got[0] != c.want {
			t.Fatalf("turn %s answers %v, want [%s]", c.turn, got, c.want)
		}
	}
}

// twoNamedTurns runs a turn named mark-A, then one named mark-B in the same
// conversation, each answered and delivered to by its own scripts' first
// steps, and returns the harness with the turns' ids.
func twoNamedTurns(t *testing.T) (*Harness, string, string) {
	t.Helper()
	h := New(t, RosterTOML, map[string][]fake.Step{
		"author": {Reply("S1")},
	},
		WithTurnScript("author", "mark-A", Reply("A1"), Reply("ack"), Reply("A2"), Reply("A3")),
		WithTurnScript("author", "mark-B", Reply("B1"), Reply("ack"), Reply("B2"), Reply("B3")),
		WithTurnScript("reviewer", "mark-A", approve(), Reply("ack")),
		WithTurnScript("reviewer", "mark-B", approve(), Reply("ack")),
	)
	a := submit(t, h, "a", "question mark-A", nil)
	h.WaitTurnState(a.TurnID, engine.StateApproved)
	waitDelivered(t, h, a.TurnID)
	b := submit(t, h, "b", "question mark-B", &a.ConversationID)
	h.WaitTurnState(b.TurnID, engine.StateApproved)
	waitDelivered(t, h, b.TurnID)
	return h, a.TurnID, b.TurnID
}

type answered struct {
	text string
	err  error
}

// call sends a request of the turn to the participant's gated adapter, as the
// engine would, and returns a channel that receives its answer.
func call(h *Harness, participant, turnID string) <-chan answered {
	out := make(chan answered, 1)
	go func() {
		res, err := h.gated[participant].Complete(context.Background(), transport.CompleteRequest{
			Envelope: transport.AttemptEnvelope{Participant: participant, TurnID: turnID},
		})
		out <- answered{res.Text, err}
	}()
	return out
}

func receive(t *testing.T, ch <-chan answered, want string) {
	t.Helper()
	select {
	case got := <-ch:
		if got.err != nil || got.text != want {
			t.Fatalf("answer %q (err %v), want %q", got.text, got.err, want)
		}
	case <-time.After(WaitTimeout):
		t.Fatalf("no answer; want %q", want)
	}
}

func notYet(t *testing.T, ch <-chan answered) {
	t.Helper()
	select {
	case got := <-ch:
		t.Fatalf("a held request answered %q", got.text)
	default:
	}
}

// Two named turns whose requests interleave in either order each take their
// own steps and their own holds, released independently; a request of no
// named turn passes both pending holds, and once a turn's hold is taken its
// next request falls to the participant's hold while the other turn's stays
// pending. The engine admits one turn at a time, so the turns' later requests
// are sent to the gated adapter directly, under the turns' real ids.
func TestTwoNamedTurnsInterleaveInEitherOrder(t *testing.T) {
	for _, first := range []string{"mark-A", "mark-B"} {
		t.Run(first+" first", func(t *testing.T) {
			h, a, b := twoNamedTurns(t)
			ids := map[string]string{"mark-A": a, "mark-B": b}
			step := map[string]string{"mark-A": "A", "mark-B": "B"}
			second := "mark-B"
			if first == "mark-B" {
				second = "mark-A"
			}

			releaseFirst := h.HoldTurn("author", first)
			releaseSecond := h.HoldTurn("author", second)

			// A request of no named turn is held by neither.
			receive(t, call(h, "author", ""), "S1")
			if !h.HoldTurnPending("author", first) || !h.HoldTurnPending("author", second) {
				t.Fatal("a request of no named turn took a turn's hold")
			}

			one := call(h, "author", ids[first])
			waitUntil(t, first+" takes its hold", func() bool { return !h.HoldTurnPending("author", first) })
			if !h.HoldTurnPending("author", second) {
				t.Fatalf("a request of %s took the hold of %s", first, second)
			}
			two := call(h, "author", ids[second])
			waitUntil(t, second+" takes its hold", func() bool { return !h.HoldTurnPending("author", second) })

			// The later request is released first and answers at once.
			releaseSecond()
			receive(t, two, step[second]+"2")
			notYet(t, one)
			releaseFirst()
			receive(t, one, step[first]+"2")

			// The first turn's hold is spent: its next request is held by the
			// participant's hold, and the second turn's new hold waits on.
			releaseAll := h.Hold("author")
			releaseSecond = h.HoldTurn("author", second)
			three := call(h, "author", ids[first])
			waitUntil(t, "the participant's hold is taken", func() bool { return !h.HoldPending("author") })
			if !h.HoldTurnPending("author", second) {
				t.Fatalf("a request of %s took the hold of %s", first, second)
			}
			notYet(t, three)
			releaseAll()
			receive(t, three, step[first]+"3")

			four := call(h, "author", ids[second])
			waitUntil(t, second+" takes its new hold", func() bool { return !h.HoldTurnPending("author", second) })
			notYet(t, four)
			releaseSecond()
			receive(t, four, step[second]+"3")
		})
	}
}

// eventsOfTurn keeps exactly the turn's events, in the order given.
func TestEventsOfTurnKeepsTheTurnsEventsInOrder(t *testing.T) {
	seeded := []Event{
		{Seq: 1, Kind: "engine_started"},
		{Seq: 2, TurnID: "A", Kind: "turn_submitted"},
		{Seq: 3, TurnID: "B", Kind: "turn_submitted"},
		{Seq: 4, TurnID: "A", Kind: "attempt_begun"},
		{Seq: 5, TurnID: "B", Kind: "attempt_begun"},
		{Seq: 6, TurnID: "B", Kind: "turn_state"},
		{Seq: 7, TurnID: "A", Kind: "turn_state"},
	}
	for turn, want := range map[string][]int64{"A": {2, 4, 7}, "B": {3, 5, 6}, "C": nil} {
		var got []int64
		for _, ev := range eventsOfTurn(seeded, turn) {
			got = append(got, ev.Seq)
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("events of %s = %v, want %v", turn, got, want)
		}
	}

	// The engine may still be committing a turn's delivery outcomes, so the
	// turn's events are compared with a snapshot taken after them: they are
	// its first events there, in the same order.
	h, a, b := twoNamedTurns(t)
	for _, turn := range []string{a, b} {
		got := h.EventsOfTurn(turn)
		var want []Event
		for _, ev := range h.Events() {
			if ev.TurnID == turn {
				want = append(want, ev)
			}
		}
		if len(got) == 0 || got[0].Kind != wire.EventKindTurnSubmitted {
			t.Fatalf("events of %s do not begin with its submission: %v", turn, got)
		}
		if len(got) > len(want) {
			t.Fatalf("events of %s: %d, more than the %d of a later snapshot", turn, len(got), len(want))
		}
		for i := range got {
			if got[i].Seq != want[i].Seq || got[i].TurnID != turn {
				t.Fatalf("event %d of %s is seq %d of turn %s, want seq %d", i, turn, got[i].Seq, got[i].TurnID, want[i].Seq)
			}
		}
	}
}

// A turn held in selecting is named before it has a turn_submitted event: by
// the turn_state that commits with it.
func TestNamedTurnIsFoundWhileSelecting(t *testing.T) {
	roster := RosterTOML + `
[selector]
model = "llama3"
endpoint = "local"
candidates = ["solo", "review"]
fallback = "review"
`
	// The selector shares the author's adapter, the first on its endpoint, so
	// the author's hold holds the selector's request.
	h := New(t, roster, map[string][]fake.Step{
		"author": {Reply(`{"preset":"solo","reason":"short"}`), Reply("S1")},
	})
	release := h.Hold("author")
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "sel", Input: "question mark-select", Select: true})
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the selector's request is held", func() bool { return !h.HoldPending("author") })
	h.WaitNamedTurnState("mark-select", wire.StateSelecting)
	if got := h.TurnID("mark-select"); got != reply.TurnID {
		t.Fatalf("turn named mark-select = %s, want %s", got, reply.TurnID)
	}
	for _, ev := range h.EventsOfTurn(reply.TurnID) {
		if ev.Kind == wire.EventKindTurnSubmitted {
			t.Fatalf("the held turn has left selecting: %v", ev)
		}
	}
	release()
	h.WaitTurnState(reply.TurnID, engine.StateSoloComplete)
}
