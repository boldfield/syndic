package mcp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// lockJournal records whether the supervisor lock existed when the instance
// was journaled.
type lockJournal struct {
	fakeJournal
	lock   string
	seen   []bool
	refuse error
}

func (j *lockJournal) Started(r InstanceRecord) (string, error) {
	_, err := os.Stat(j.lock)
	j.seen = append(j.seen, err == nil)
	if j.refuse != nil {
		return "", j.refuse
	}
	return j.fakeJournal.Started(r)
}

// An instance's supervisor lock exists, empty, before the instance is
// journaled, so recovery can tell a start it can account for from one
// journaled before locks existed. A journal that refuses the start leaves no
// lock.
func TestInstanceLockExistsBeforeTheStartIsJournaled(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "mcp-listing-1")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	j := &lockJournal{lock: InstanceLock(tmp)}
	m := &Instances{
		Journal:   j,
		Start:     func(context.Context, InstanceRequest) (ServerProcess, error) { return fakeProc{}, nil },
		Terminate: func(ServerProcess) bool { return true },
	}
	req := InstanceRequest{InstanceRecord: InstanceRecord{Server: "s", Kind: ListingInstance, Owner: "listing", TempDir: tmp}}
	inst, err := m.Open(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(j.seen) != 1 || !j.seen[0] {
		t.Fatalf("lock present at journaling: %v", j.seen)
	}
	if b, err := os.ReadFile(j.lock); err != nil || len(b) != 0 {
		t.Fatalf("lock %q, %v: want an empty file", b, err)
	}
	if err := inst.End(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(j.lock); err != nil {
		t.Fatal(err)
	}

	j.refuse = errors.New("journal full")
	if _, err := m.Open(context.Background(), req); err == nil {
		t.Fatal("a refused journal started the instance")
	}
	if _, err := os.Stat(j.lock); !os.IsNotExist(err) {
		t.Fatalf("lock after a refused start: %v", err)
	}
}
