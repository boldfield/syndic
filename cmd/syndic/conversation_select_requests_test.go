package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/wire"
)

// noFeaturesEngine answers hello as an engine that has no feature to name.
type noFeaturesEngine struct{ server.Engine }

func (n noFeaturesEngine) Hello() wire.HelloReply {
	h := n.Engine.Hello()
	h.Features = []string{wire.FeatureTurns}
	return h
}

// serveRecorded serves the harness, with or without its features, and returns
// the socket of a proxy in front of it and the log of requests through it.
// directSockets maps a recording proxy's socket to the engine's own, for a
// test that needs a second client the proxy does not record.
var directSockets sync.Map

func serveRecorded(t *testing.T, h *enginetest.Harness, features bool) (string, *enginetest.RequestLog) {
	t.Helper()
	return serveRecordedWithholding(t, h, features, nil)
}

// serveRecordedWithholding is serveRecorded for a server that withholds the
// named features from hello, as an engine from before them would.
func serveRecordedWithholding(t *testing.T, h *enginetest.Harness, features bool, withhold []string) (string, *enginetest.RequestLog) {
	t.Helper()
	dir, err := os.MkdirTemp("", "run")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	paths := lockfile.Paths{Dir: dir, Socket: filepath.Join(dir, "engine.sock"), Lock: filepath.Join(dir, "engine.lock")}
	var eng server.Engine = h.Engine
	if !features {
		eng = noFeaturesEngine{h.Engine}
	}
	srv := server.New(server.Options{Paths: paths, Engine: eng, Store: h.Store, Hub: h.Hub, WithholdFeatures: withhold})
	if err := srv.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = srv.Serve(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		_ = srv.Close()
	})
	proxy, log := enginetest.RecordingProxy(t, paths.Socket)
	directSockets.Store(proxy, paths.Socket)
	t.Cleanup(func() { directSockets.Delete(proxy) })
	return proxy, log
}

// chooseWith is the command's own entry for the choice made at start: it
// connects, selects, and returns the exit code and what was written to stderr.
func chooseWith(t *testing.T, socket, selector string) (*openConversation, int, string) {
	t.Helper()
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// A message may carry a selector a megabyte long: read while it is written.
	read := make(chan []byte, 1)
	go func() {
		out, _ := io.ReadAll(rd)
		read <- out
	}()
	saved := os.Stderr
	os.Stderr = wr
	open, code := chooseConversation(context.Background(), socket, startupFlags{conversation: selector}, "/w/here")
	os.Stderr = saved
	_ = wr.Close()
	out := <-read
	_ = rd.Close()
	return open, code, string(out)
}

// onlyOf is the types of the requests after mark that are a lookup or a read of a conversation.
func onlyOf(log *enginetest.RequestLog, mark int) []string {
	var got []string
	for _, r := range log.Since(mark) {
		if r.Type == wire.RequestConversationSelect || r.Type == wire.RequestConversation {
			got = append(got, r.Type)
		}
	}
	return got
}

func wantTypes(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s: requests %v, want %v", what, got, want)
	}
}

func TestConversationFlagLookupWithTheFeature(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	a := namedConv(t, h, "/w/here", "fix")
	repaired := namedConv(t, h, "/w/here", "x�")
	foreign := namedConv(t, h, "/w/elsewhere", "far")
	// A name of this workspace that is also a prefix of another workspace's id.
	namedConv(t, h, "/w/here", foreign[:8])

	for sel, want := range map[string]string{"fix": a, a: a, "x\xff": repaired, "x�": repaired} {
		m := log.Mark()
		open, code, _ := chooseWith(t, sock, sel)
		if code != 0 || open == nil || open.id != want {
			t.Errorf("selector %q: %+v, code %d; want %s", sel, open, code, want)
		}
		if log.Count(m, wire.RequestConversationSelect) != 1 {
			t.Errorf("selector %q: the lookup was not sent once", sel)
		}
	}
	for sel, want := range map[string]string{"far": "not_found", foreign[:8]: "ambiguous"} {
		m := log.Mark()
		open, code, stderr := chooseWith(t, sock, sel)
		if open != nil || code != 2 || !strings.Contains(stderr, want) {
			t.Errorf("selector %q: %+v, code %d, %q; want exit 2 and %s", sel, open, code, stderr, want)
		}
		wantTypes(t, sel, onlyOf(log, m), wire.RequestConversationSelect)
	}
	namedConv(t, h, "/w/here", "fix")
	m := log.Mark()
	if open, code, stderr := chooseWith(t, sock, "fix"); open != nil || code != 2 || !strings.Contains(stderr, "ambiguous") {
		t.Errorf("two named fix: %+v, code %d, %q", open, code, stderr)
	}
	wantTypes(t, "two named fix", onlyOf(log, m), wire.RequestConversationSelect)
}

func TestConversationFlagWithoutTheFeatureReadsTheTextAsAnID(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, false)
	first := namedConv(t, h, "/w/here", "fix")
	second := namedConv(t, h, "/w/here", "")
	namedConv(t, h, "/w/here", second[:8]) // the name of one, a prefix of the other's id
	namedConv(t, h, "/w/here", "x�")

	m := log.Mark()
	for _, sel := range []string{"fix", "x\xff", "x�"} {
		if open, code, stderr := chooseWith(t, sock, sel); open != nil || code != 2 || !strings.Contains(stderr, "not_found") {
			t.Errorf("selector %q: %+v, code %d, %q; want not_found", sel, open, code, stderr)
		}
	}
	for sel, want := range map[string]string{first: first, first[:10]: first, second[:8]: second, second: second} {
		open, code, _ := chooseWith(t, sock, sel)
		if code != 0 || open == nil || open.id != want {
			t.Errorf("selector %q: %+v, code %d; want %s", sel, open, code, want)
		}
	}
	if n := log.Count(m, wire.RequestConversationSelect); n != 0 {
		t.Errorf("conversation_select was sent %d times", n)
	}
}

// A selector whose lookup request is one byte over the frame bound is refused
// without being printed, with exit code 2, and nothing further is sent. At the
// bound it is sent and answered. Every attempt dials afresh, so the request
// carries the same id, and the size of a request of a one-byte selector gives
// the room.
func TestConversationFlagSelectorTooLong(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	namedConv(t, h, "/w/here", "fix")

	m := log.Mark()
	chooseWith(t, sock, "x")
	sent := log.Since(m)
	var one enginetest.SentRequest
	for _, r := range sent {
		if r.Type == wire.RequestConversationSelect {
			one = r
		}
	}
	if one.Size == 0 {
		t.Fatalf("no lookup in %v", sent)
	}
	atBound := strings.Repeat("y", wire.MaxFrameBytes-one.Size+1)

	m = log.Mark()
	open, code, stderr := chooseWith(t, sock, atBound)
	if open != nil || code != 2 || !strings.Contains(stderr, "not_found") {
		t.Errorf("at the bound: %+v, code %d, %q; want the request sent and answered not_found", open, code, stderr)
	}
	for _, r := range log.Since(m) {
		if r.Type == wire.RequestConversationSelect && (r.Size != wire.MaxFrameBytes || r.ID != one.ID) {
			t.Errorf("at the bound the lookup was %d bytes with id %q, want %d with id %q", r.Size, r.ID, wire.MaxFrameBytes, one.ID)
		}
	}
	wantTypes(t, "at the bound", onlyOf(log, m), wire.RequestConversationSelect)

	m = log.Mark()
	open, code, stderr = chooseWith(t, sock, atBound+"y")
	if open != nil || code != 2 || !strings.Contains(stderr, "too long to send") || strings.Contains(stderr, "yyyy") {
		t.Errorf("one byte over: %+v, code %d, %q", open, code, stderr)
	}
	wantTypes(t, "one byte over", onlyOf(log, m))

	if open, code, _ := chooseWith(t, sock, "fix"); open == nil || code != 0 {
		t.Errorf("the next attempt: %+v, code %d", open, code)
	}
}
