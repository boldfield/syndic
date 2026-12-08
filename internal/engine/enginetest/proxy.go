package enginetest

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// SentRequest is one request line a client wrote through a RecordingProxy.
type SentRequest struct {
	Type string
	ID   string
	Size int    // the line's length in bytes, line end included
	Line []byte // the request line as sent
}

// RequestLog is the requests that went through a RecordingProxy, in order.
type RequestLog struct {
	mu   sync.Mutex
	sent []SentRequest
	// before is called with each request after it is recorded and before it
	// is relayed to the engine.
	before func(SentRequest)
}

// Before sets f to be called with each request, after it is recorded and
// before it reaches the engine, so that a test can act between two requests
// of one client without waiting.
func (l *RequestLog) Before(f func(SentRequest)) {
	l.mu.Lock()
	l.before = f
	l.mu.Unlock()
}

func (l *RequestLog) add(r SentRequest) {
	l.mu.Lock()
	l.sent = append(l.sent, r)
	l.mu.Unlock()
}

// Mark is a position in the log; Since returns what came after it.
func (l *RequestLog) Mark() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.sent)
}

// Since returns the requests recorded after mark. A request is recorded before
// it reaches the engine, so every request whose reply has been read is here.
func (l *RequestLog) Since(mark int) []SentRequest {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]SentRequest(nil), l.sent[mark:]...)
}

// Count is how many requests of type typ were recorded after mark.
func (l *RequestLog) Count(mark int, typ string) int {
	n := 0
	for _, r := range l.Since(mark) {
		if r.Type == typ {
			n++
		}
	}
	return n
}

// RecordingProxy listens on a new socket and relays each connection to the
// engine's socket target, recording the type, id and size of every request
// line on the way. It returns the proxy's socket path.
func RecordingProxy(t *testing.T, target string) (string, *RequestLog) {
	t.Helper()
	dir, err := os.MkdirTemp("", "proxy") // a socket path has a length limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "p.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	log := &RequestLog{}
	var mu sync.Mutex
	var conns []net.Conn
	keep := func(c net.Conn) {
		mu.Lock()
		conns = append(conns, c)
		mu.Unlock()
	}
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		for _, c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			up, err := net.Dial("unix", target)
			if err != nil {
				_ = c.Close()
				continue
			}
			keep(c)
			keep(up)
			go func() { _, _ = io.Copy(c, up) }()
			go func() {
				r := bufio.NewReaderSize(c, 64*1024)
				for {
					line, err := r.ReadBytes('\n')
					if len(line) > 0 {
						var f struct {
							Type string `json:"type"`
							ID   string `json:"id"`
						}
						_ = json.Unmarshal(line, &f)
						req := SentRequest{Type: f.Type, ID: f.ID, Size: len(line), Line: append([]byte(nil), line...)}
						log.add(req)
						log.mu.Lock()
						before := log.before
						log.mu.Unlock()
						if before != nil {
							before(req)
						}
						if _, werr := up.Write(line); werr != nil {
							return
						}
					}
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	return path, log
}
