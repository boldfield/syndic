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
