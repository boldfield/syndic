package server_test

import (
	"testing"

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
