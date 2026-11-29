package mcp

import (
	"context"
	"errors"
	"testing"
)

// The marks are journaled before a process starts with a workspace copy; a
// failure to mark starts nothing, and a start without a copy marks nothing,
// whether or not it holds a persistent directory.
func TestInstancesBeforeStartMarksWorkspaceStarts(t *testing.T) {
	var order []string
	marked := error(nil)
	m := &Instances{
		Journal: &fakeJournal{},
		Start: func(context.Context, InstanceRequest) (ServerProcess, error) {
			order = append(order, "start")
			return fakeProc{}, nil
		},
		Terminate: func(ServerProcess) bool { return true },
		BeforeStart: func(req InstanceRequest) error {
			order = append(order, "mark:"+req.StateKey)
			return marked
		},
	}
	open := func(ws, key string) error {
		_, err := m.Open(context.Background(), InstanceRequest{InstanceRecord: InstanceRecord{Server: "s", Kind: TurnInstance, Owner: "p", WorkspaceDir: ws, StateKey: key}})
		return err
	}
	if err := open("/copy", "k"); err != nil {
		t.Fatal(err)
	}
	if len(order) != 2 || order[0] != "mark:k" || order[1] != "start" {
		t.Fatalf("order %v", order)
	}
	order = nil
	if err := open("", "k"); err != nil || len(order) != 1 || order[0] != "start" {
		t.Fatalf("a persistent directory alone is no exposure: %v %v", err, order)
	}
	order = nil
	if err := open("", ""); err != nil || len(order) != 1 || order[0] != "start" {
		t.Fatalf("neither copy nor directory: %v %v", err, order)
	}
	order, marked = nil, errors.New("journal full")
	if err := open("/copy", "k"); err == nil || len(order) != 1 {
		t.Fatalf("a failed mark starts nothing: %v %v", err, order)
	}
}

// The key of the persistent directory acquired for an instance reaches
// BeforeStart: StateDir.For carries it into the request with the path.
func TestInstancesBeforeStartGetsTheAcquiredKey(t *testing.T) {
	dirs := &StateDirs{Root: t.TempDir()}
	state, err := dirs.Acquire(StateRequest{Server: "s", Kind: RunInstance, State: StatePersistent})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.Release() }()
	want, err := StateKey(StateRequest{Server: "s", Kind: RunInstance})
	if err != nil {
		t.Fatal(err)
	}
	var got InstanceRequest
	m := &Instances{
		Journal:     &fakeJournal{},
		Start:       func(context.Context, InstanceRequest) (ServerProcess, error) { return fakeProc{}, nil },
		Terminate:   func(ServerProcess) bool { return true },
		BeforeStart: func(req InstanceRequest) error { got = req; return nil },
	}
	rec := state.For(InstanceRecord{Server: "s", Kind: RunInstance, Owner: "run", WorkspaceDir: "/copy"})
	if _, err := m.Open(context.Background(), InstanceRequest{InstanceRecord: rec}); err != nil {
		t.Fatal(err)
	}
	if got.StateKey != want || got.StateDir != state.Path {
		t.Fatalf("BeforeStart got key %q dir %q, want %q %q", got.StateKey, got.StateDir, want, state.Path)
	}
}
