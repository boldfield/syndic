package mcp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/sandbox"
)

// A server process starts inside the gate: a close that comes while the
// start is under way does not return until the start has finished, so no
// process begins after a close has returned, and a later open starts
// nothing.
func TestServerStartIsAtomicWithGateClose(t *testing.T) {
	gate := &sandbox.Gate{}
	inStart, release := make(chan struct{}), make(chan struct{})
	closed := make(chan struct{})
	starts := 0
	var closedDuringStart bool
	m := &Instances{
		Journal: &fakeJournal{},
		Gate:    gate,
		Start: func(context.Context, InstanceRequest) (ServerProcess, error) {
			starts++
			if starts == 1 {
				close(inStart)
				<-release
				select {
				case <-closed:
					closedDuringStart = true
				default:
				}
			}
			return fakeProc{}, nil
		},
		Terminate: func(ServerProcess) bool { return true },
	}
	req := InstanceRequest{InstanceRecord: InstanceRecord{Server: "s", Kind: ListingInstance, Owner: "listing"}}
	opened := make(chan error, 1)
	go func() {
		_, err := m.Open(context.Background(), req)
		opened <- err
	}()
	<-inStart
	go func() {
		gate.Close("containment unverified")
		close(closed)
	}()
	// Give a non-atomic gate the time to let the close return.
	time.Sleep(50 * time.Millisecond)
	close(release)
	if err := <-opened; err != nil {
		t.Fatalf("open under way at the close: %v", err)
	}
	<-closed
	if closedDuringStart {
		t.Fatal("the gate's close returned while a server process was starting")
	}
	_, err := m.Open(context.Background(), req)
	var gerr *sandbox.GateClosedError
	if !errors.As(err, &gerr) {
		t.Fatalf("open after the close: %v, want a closed gate", err)
	}
	if starts != 1 {
		t.Fatalf("starts = %d, want 1", starts)
	}
}
