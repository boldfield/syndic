package server_test

import (
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

// Until a later task registers the handler, reload is answered
// reload_unavailable with detail no_executable, and hello carries the roster
// file hash and no reload_id.
func TestReloadUnavailableUntilHandlerRegistered(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	r.send("rl", wire.RequestReload, wire.ReloadRequest{Force: true})
	e := r.wantError(wire.ErrorCodeReloadUnavailable)
	if e.Detail == nil || *e.Detail != wire.ReloadDetailNoExecutable {
		t.Fatalf("detail = %v, want %s", e.Detail, wire.ReloadDetailNoExecutable)
	}

	hello := h.Engine.Hello()
	if hello.RosterFileSHA256 == "" {
		t.Fatalf("hello has no roster_file_sha256")
	}
	if hello.ReloadID != "" {
		t.Fatalf("reload_id = %q, want none", hello.ReloadID)
	}
}
