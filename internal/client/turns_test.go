package client

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

// A client that declares turns, dialled to an engine whose reply lacks it,
// closes the connection having sent nothing but its hello (v17 delta, section 6).
func TestDialRefusesEngineWithoutTurns(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	got := make(chan wire.HelloRequest, 1)
	rest := make(chan int, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		r, w := wire.NewReader(conn), wire.NewWriter(conn)
		f, err := r.Read()
		if err != nil {
			return
		}
		var req wire.HelloRequest
		_ = json.Unmarshal(f.Body, &req)
		got <- req
		reply, _ := wire.NewReply(f.ID, wire.HelloReply{Protocol: wire.ProtocolVersion})
		_ = w.Write(reply)
		n := 0
		for {
			if _, err := r.Read(); err != nil {
				break
			}
			n++
		}
		rest <- n
	}()
	_, err = Dial(context.Background(), sock, "test", "1")
	if !errors.Is(err, ErrEngineOlder) {
		t.Fatalf("Dial error = %v, want ErrEngineOlder", err)
	}
	if req := <-got; len(req.Features) != 1 || req.Features[0] != wire.FeatureTurns {
		t.Fatalf("hello features = %v", req.Features)
	}
	if n := <-rest; n != 0 {
		t.Fatalf("%d requests after hello", n)
	}
}
