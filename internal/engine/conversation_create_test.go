package engine_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

func wantCreateRefusal(t *testing.T, err error, code string) *wire.Error {
	t.Helper()
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != code {
		t.Fatalf("create = %v, want refusal %q", err, code)
	}
	return we
}

// CreationHash encodes each of from_turn, name and workspace as a presence
// byte and, when present, a length prefix and the bytes, so that no two
// different triples have one encoding (v24 delta, section 3, "The order of the
// tests, and replay").
func TestCreationHashSeparatesEveryTriple(t *testing.T) {
	values := []*string{nil, sp(""), sp("a"), sp("b"), sp("ab"), sp("a\x00"), sp("\x00a"), sp("café"), sp("café")}
	seen := map[string][3]*string{}
	for _, f := range values {
		for _, n := range values {
			for _, w := range values {
				h := engine.CreationHash(f, n, w)
				if prior, ok := seen[h]; ok {
					t.Fatalf("triples %v and %v hash alike", deref(prior), deref([3]*string{f, n, w}))
				}
				seen[h] = [3]*string{f, n, w}
			}
		}
	}
	if engine.CreationHash(nil, nil, nil) == engine.CreationHash(sp(""), nil, nil) {
		t.Fatal("present and empty hashes as absent")
	}
	again := "x"
	if engine.CreationHash(sp("x"), nil, nil) != engine.CreationHash(&again, nil, nil) {
		t.Fatal("equal triples hash differently")
	}
}

func deref(v [3]*string) [3]string {
	var out [3]string
	for i, p := range v {
		if p == nil {
			out[i] = "<absent>"
		} else {
			out[i] = "\"" + *p + "\""
		}
	}
	return out
}

// The three steps in the delta's order, in each state of the engine (section
// 3, steps 2 and 3): a replay and a conflict are answered while the engine is
// probing and while it is stopping; an unused id is refused probing or
// stopping before its name is judged, and invalid_name otherwise.
func TestCreateConversationStatesAndOrder(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	stored := ""
	if err := env.store.Tx(func(tx *journal.Tx) (err error) {
		stored, err = tx.CreateConversationFor(journal.ConversationCreation{
			CreationID: "stored", CreationHash: engine.CreationHash(nil, sp("kept"), nil), Name: sp("kept")})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	conversations := func() int { return env.count(`SELECT COUNT(*) FROM conversations`) }
	rows := conversations()
	events := env.count(`SELECT COUNT(*) FROM events WHERE event_type = 'conversation_created'`)
	same := engine.ConversationCreation{CreationID: "stored", Name: sp("kept")}

	type outcome struct {
		replay, conflict, badName, badNameValid, removal error
		replayReply                                      wire.ConversationCreateReply
		conflictErr                                      error
		rowsAfter, eventsAfter                           int
	}
	probe := func(e *engine.Engine, suffix string) outcome {
		var o outcome
		o.replayReply, o.replay = e.CreateConversation(same)
		_, o.conflict = e.CreateConversation(engine.ConversationCreation{CreationID: "stored", Name: sp("other")})
		// A reused id with an invalid name is a conflict, not invalid_name.
		_, o.conflictErr = e.CreateConversation(engine.ConversationCreation{CreationID: "stored", Name: sp("line\nbreak")})
		_, o.badName = e.CreateConversation(engine.ConversationCreation{CreationID: "unused-bad" + suffix, Name: sp("line\nbreak")})
		_, o.removal = e.CreateConversation(engine.ConversationCreation{CreationID: "unused-removal" + suffix, Name: sp("   ")})
		_, o.badNameValid = e.CreateConversation(engine.ConversationCreation{CreationID: "unused-ok" + suffix, Name: sp("fine")})
		o.rowsAfter, o.eventsAfter = conversations(), env.count(`SELECT COUNT(*) FROM events WHERE event_type = 'conversation_created'`)
		return o
	}
	checkAnswered := func(state string, o outcome) {
		t.Helper()
		if o.replay != nil || o.replayReply.ConversationID != stored || o.replayReply.Created || o.replayReply.Parent != nil {
			t.Fatalf("%s: replay = %+v, %v; want %s with created false", state, o.replayReply, o.replay, stored)
		}
		we := wantCreateRefusal(t, o.conflict, wire.ErrorCodeCreationConflict)
		if we.ConversationID == nil || *we.ConversationID != stored {
			t.Fatalf("%s: creation_conflict names %v, want %s", state, we.ConversationID, stored)
		}
		_ = wantCreateRefusal(t, o.conflictErr, wire.ErrorCodeCreationConflict)
	}

	// Probing.
	first := env.newEngine(nil)
	var during outcome
	var ran bool
	env.spies["author"].onProbe = func(string) {
		if !ran {
			ran = true
			during = probe(first, "-p")
		}
	}
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	if !ran {
		t.Fatal("the probe hook never ran")
	}
	checkAnswered("probing", during)
	for _, err := range []error{during.badName, during.removal, during.badNameValid} {
		_ = wantCreateRefusal(t, err, wire.ErrorCodeProbing)
	}
	if during.rowsAfter != rows || during.eventsAfter != events {
		t.Fatalf("probing wrote: conversations %d then %d, events %d then %d", rows, during.rowsAfter, events, during.eventsAfter)
	}

	// Running: the name is judged, removal included; nothing is stored by a
	// refusal and the id stays free.
	running := probe(first, "-r")
	checkAnswered("running", running)
	we := wantCreateRefusal(t, running.badName, wire.ErrorCodeInvalidName)
	if we.Reason == nil || *we.Reason != wire.NameReasonControlCharacter {
		t.Fatalf("invalid_name reason = %v", we.Reason)
	}
	_ = wantCreateRefusal(t, running.removal, wire.ErrorCodeInvalidName)
	if running.badNameValid != nil {
		t.Fatalf("a valid name was refused: %v", running.badNameValid)
	}
	if running.rowsAfter != rows+1 {
		t.Fatalf("conversations = %d, want %d: only the valid creation writes", running.rowsAfter, rows+1)
	}

	// Stopping.
	if err := first.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows = conversations()
	events = env.count(`SELECT COUNT(*) FROM events WHERE event_type = 'conversation_created'`)
	stopping := probe(first, "-s")
	checkAnswered("stopping", stopping)
	for _, err := range []error{stopping.badName, stopping.removal, stopping.badNameValid} {
		_ = wantCreateRefusal(t, err, wire.ErrorCodeStopping)
	}
	if stopping.rowsAfter != rows || stopping.eventsAfter != events {
		t.Fatal("a stopping engine wrote")
	}
	// The valid replay of the creation made while running is answered too.
	if r, err := first.CreateConversation(engine.ConversationCreation{CreationID: "unused-ok-r", Name: sp("fine")}); err != nil || r.Created {
		t.Fatalf("replay of a creation made while running, after stop = %+v, %v", r, err)
	}
}

// Of two equal requests that arrive together one creates and the other is a
// replay, and neither is answered with an error of the store (section 3, "One
// result").
func TestCreateConversationTogetherCreatesOnce(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	eng := env.start(nil)
	for run := 0; run < 25; run++ {
		id := "together-" + string(rune('a'+run))
		var wg sync.WaitGroup
		replies := make([]wire.ConversationCreateReply, 2)
		errs := make([]error, 2)
		start := make(chan struct{})
		for i := range replies {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				replies[i], errs[i] = eng.CreateConversation(engine.ConversationCreation{CreationID: id, Name: sp("n")})
			}()
		}
		close(start)
		wg.Wait()
		if errs[0] != nil || errs[1] != nil {
			t.Fatalf("run %d: errors %v, %v", run, errs[0], errs[1])
		}
		if replies[0].Created == replies[1].Created || replies[0].ConversationID != replies[1].ConversationID {
			t.Fatalf("run %d: replies %+v and %+v; want one created and one replay of one id", run, replies[0], replies[1])
		}
		if n := env.count(`SELECT COUNT(*) FROM conversations WHERE creation_id = '` + id + `'`); n != 1 {
			t.Fatalf("run %d: %d conversations for the id", run, n)
		}
	}
}
