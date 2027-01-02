package engine

import (
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
)

// A queued dispatch whose turn is past its deadline, but whose terminal
// transaction could not commit, does not stop kick: the turn is still open
// and kick returns with e.mu held.
func TestKickReturnsWhenAnExpiredTurnCannotBeEnded(t *testing.T) {

	e := &Engine{
		roster:          &config.Roster{Participants: []config.Participant{{ID: "author", Endpoint: "ep"}}},
		clock:           realClock{},
		pools:           map[string]*pool{},
		attemptDispatch: map[string]*dispatch{},
		closed:          true, // the journal transaction refuses
	}
	tr := &openTurn{turnDeadline: time.Now().Add(-time.Hour)}
	e.openLocked(tr)
	p := e.poolState(e.poolOf("author"))
	e.enqueue(p, &dispatch{t: tr, participant: "author", start: func(*dispatch) {}})
	done := make(chan struct{})
	go func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.kick(e.poolOf("author"))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("kick did not return")
	}
}
