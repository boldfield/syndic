package enginetest

import (
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
)

// turnNames names turns for the turn scripts and holds of a harness. A turn's
// name is the registered name its submitted input carries. The input is read
// from the journal by the request's turn id, so every request of the turn has
// the same name, whatever its messages hold: a later request that omits the
// input, and a later turn whose history quotes it, are named by their own
// turn's input. A retry turn's submit supplies no input (the engine refuses
// one), and the input the journal stores for it is its source's, so a retry
// turn has no name. A test chooses the name before it submits, so a script or
// hold for a turn is in place before the engine can send the turn's first
// request.
type turnNames struct {
	t     *testing.T
	store *journal.Store

	mu     sync.Mutex
	names  map[string]bool
	inputs map[string]string // stored input by turn id
}

func newTurnNames(t *testing.T, store *journal.Store) *turnNames {
	return &turnNames{t: t, store: store, names: map[string]bool{}, inputs: map[string]string{}}
}

func (n *turnNames) add(name string) {
	if name == "" {
		n.t.Fatal("enginetest: a turn name must not be empty")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.names[name] = true
}

// input returns the input the turn's own submit supplied, as the journal
// stores it, and false when the journal has none. A retry turn's stored input
// is its source's, so its own is empty.
func (n *turnNames) input(turnID string) (string, bool) {
	n.mu.Lock()
	in, ok := n.inputs[turnID]
	n.mu.Unlock()
	if ok {
		return in, true
	}
	row, err := n.store.GetTurn(turnID)
	if err != nil || row.Input == nil {
		return "", false
	}
	in = *row.Input
	if row.RetryOf != "" {
		in = ""
	}
	n.mu.Lock()
	n.inputs[turnID] = in
	n.mu.Unlock()
	return in, true
}

// of returns the name of the turn, and false when it has none. A turn whose
// input carries more than one name fails the test and has none.
func (n *turnNames) of(turnID string) (string, bool) {
	n.mu.Lock()
	none := len(n.names) == 0
	n.mu.Unlock()
	if none || turnID == "" {
		return "", false
	}
	in, ok := n.input(turnID)
	if !ok {
		return "", false
	}
	n.mu.Lock()
	var found []string
	for name := range n.names {
		if strings.Contains(in, name) {
			found = append(found, name)
		}
	}
	n.mu.Unlock()
	switch len(found) {
	case 0:
		return "", false
	case 1:
		return found[0], true
	}
	sort.Strings(found)
	n.t.Errorf("enginetest: turn %s input carries the names %q; a turn carries at most one", turnID, found)
	return "", false
}

// key is the fake adapters' TurnKey: the name of the request's turn.
func (n *turnNames) key(req transport.CompleteRequest) (string, bool) {
	return n.of(req.Envelope.TurnID)
}
