package server_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/wire"
)

// A reload reaches the engine: the harness's executable is the test binary,
// which does not know -check, so the engine answers reload_unavailable with
// check_error. (Before K-09 the placeholder answered no_executable.) hello
// carries the roster file hash and no reload_id.
func TestReloadIsAnsweredByTheEngine(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	r.send("rl", wire.RequestReload, wire.ReloadRequest{Force: true})
	e := r.wantError(wire.ErrorCodeReloadUnavailable)
	if e.Detail == nil || *e.Detail != wire.ReloadDetailCheckError {
		t.Fatalf("detail = %v, want %s", e.Detail, wire.ReloadDetailCheckError)
	}

	hello := h.Engine.Hello()
	if hello.RosterFileSHA256 == "" {
		t.Fatalf("hello has no roster_file_sha256")
	}
	if hello.ReloadID != "" {
		t.Fatalf("reload_id = %q, want none", hello.ReloadID)
	}
}

// With StopClients set, the engine's stop does not end the clients or the
// listener: until StopClients is closed, a connection made after the stop
// is answered as the stopping state answers it, and the socket file is
// there. Closing it sends the stopping notice, closes the connections and
// the listener, and removes the socket file (v12 delta, section 4, steps 1
// and 2).
func TestStopClientsHoldsTheListenerUntilClosed(t *testing.T) {
	h := newHarness(t)
	stopClients := make(chan struct{})
	s := serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) { o.StopClients = stopClients })
	before := s.raw()
	before.hello()

	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.done:
		t.Fatal("Serve returned on the engine's stop")
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := os.Lstat(s.paths.Socket); err != nil {
		t.Fatalf("the socket file is gone before StopClients: %v", err)
	}
	after := s.raw()
	after.hello()
	after.send("s", wire.RequestSubmit, soloReq("sub-after-stop"))
	after.wantError(wire.ErrorCodeStopping)

	close(stopClients)
	for _, r := range []*rawConn{before, after} {
		r.wantError(wire.ErrorCodeStopping)
		r.wantClosed()
	}
	select {
	case <-s.done:
	case <-time.After(15 * time.Second):
		t.Fatal("Serve did not return once StopClients closed")
	}
	if _, err := os.Lstat(s.paths.Socket); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the socket file remains: %v", err)
	}
}
