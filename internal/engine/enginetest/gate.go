package enginetest

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// gatedAdapter wraps a fake adapter so a test can hold its next Complete
// call, or the next one of a named turn, until released.
type gatedAdapter struct {
	inner *fake.Adapter
	dead  *atomic.Bool // set by Harness.Crash
	names *turnNames

	mu        sync.Mutex
	gate      chan struct{}
	turnGates map[string]chan struct{} // by turn name
}

func (a *gatedAdapter) hold() (release func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	gate := make(chan struct{})
	a.gate = gate
	return closer(gate)
}

func (a *gatedAdapter) holdTurn(name string) (release func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	gate := make(chan struct{})
	if a.turnGates == nil {
		a.turnGates = map[string]chan struct{}{}
	}
	a.turnGates[name] = gate
	return closer(gate)
}

func closer(gate chan struct{}) func() {
	var once sync.Once
	return func() { once.Do(func() { close(gate) }) }
}

func (a *gatedAdapter) pending() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.gate != nil
}

func (a *gatedAdapter) turnPending(name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.turnGates[name] != nil
}

// take removes and returns the gate the request is held at: its turn's, when
// one is pending, and otherwise the participant's.
func (a *gatedAdapter) take(req transport.CompleteRequest) chan struct{} {
	a.mu.Lock()
	waiting := len(a.turnGates) > 0
	a.mu.Unlock()
	name, named := "", false
	if waiting {
		name, named = a.names.key(req)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if gate := a.turnGates[name]; named && gate != nil {
		delete(a.turnGates, name)
		return gate
	}
	gate := a.gate
	a.gate = nil
	return gate
}

func (a *gatedAdapter) Probe(ctx context.Context, endpoint, model string, opts transport.ProbeOptions) (transport.CapabilityRecord, error) {
	return a.inner.Probe(ctx, endpoint, model, opts)
}

func (a *gatedAdapter) Complete(ctx context.Context, req transport.CompleteRequest) (transport.CompleteResult, error) {
	gate := a.take(req)
	if a.dead.Load() {
		return a.inert(ctx)
	}
	if gate != nil {
		<-gate
	}
	if a.dead.Load() {
		return a.inert(ctx)
	}
	return a.inner.Complete(ctx, req)
}

func (a *gatedAdapter) Cancel(ctx context.Context, attemptID string) (transport.CancelStatus, error) {
	return a.inner.Cancel(ctx, attemptID)
}

func (a *gatedAdapter) Usage(ctx context.Context) (*transport.Usage, error) {
	return a.inner.Usage(ctx)
}

func (a *gatedAdapter) CheckModels(ctx context.Context) (transport.ModelsCheck, error) {
	return a.inner.CheckModels(ctx)
}

// inert is what a call on a crashed engine's adapter does: it never answers,
// so the dead engine writes nothing, until its own context ends.
func (a *gatedAdapter) inert(ctx context.Context) (transport.CompleteResult, error) {
	<-ctx.Done()
	return transport.CompleteResult{}, ctx.Err()
}

// crashClock wraps a clock so timers set by a crashed engine never fire.
type crashClock struct {
	inner *FakeClock
	dead  *atomic.Bool
}

func (c crashClock) Now() time.Time { return c.inner.Now() }

func (c crashClock) AfterFunc(d time.Duration, f func()) func() bool {
	return c.inner.AfterFunc(d, func() {
		if !c.dead.Load() {
			f()
		}
	})
}
