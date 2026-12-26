package engine_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/server"
)

// socketLimit bounds a wait on the daemon in real time; it guards a hung test
// and is never a way to pass the time.
const socketLimit = 90 * time.Second

// dialDaemon puts the harness's engine behind the daemon's Unix socket in a
// temporary directory and returns a client connected to it, so that a test
// submits and applies as the TUI does. The client is closed, then the server
// stopped, when the test ends.
func dialDaemon(t *testing.T, h *enginetest.Harness) (*client.Client, context.Context) {
	t.Helper()
	// A socket path must fit in 108 bytes; the test's temp directory may not.
	dir, err := os.MkdirTemp("", "e2e")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	paths := lockfile.Paths{Dir: dir, Socket: filepath.Join(dir, "engine.sock"), Lock: filepath.Join(dir, "engine.lock")}
	srv := server.New(server.Options{Paths: paths, Engine: h.Engine, Store: h.Store, Hub: h.Hub})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	serveCtx, stop := context.WithCancel(context.Background())
	served := make(chan struct{})
	go func() {
		defer close(served)
		if err := srv.Serve(serveCtx); err != nil {
			t.Errorf("server.Serve: %v", err)
		}
	}()
	t.Cleanup(func() {
		stop()
		<-served
		_ = srv.Close()
	})
	ctx, cancel := context.WithTimeout(context.Background(), socketLimit)
	t.Cleanup(cancel)
	c, err := client.Dial(ctx, paths.Socket, "e2e", "0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, ctx
}
