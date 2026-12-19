package server

import (
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
)

// The engine stops on admitting a reload, before Reload returns its reply,
// so the stopping notice can be asked for while the reply is still to be
// queued. The reply goes first, and the notice after it (v12 delta, section
// 3, step 6). The interleaving is forced: the notice is asked for, and only
// then is the reply queued.
func TestReloadReplyGoesBeforeTheStoppingNotice(t *testing.T) {
	client, conn := net.Pipe()
	defer func() { _ = client.Close() }()
	c := (&Server{}).newConnection(conn)

	// A reload request is being handled: the engine has admitted it and
	// announced the stop, and has not returned.
	c.mu.Lock()
	c.reloads++
	c.mu.Unlock()
	stopped := make(chan struct{})
	go func() {
		c.stop(0)
		close(stopped)
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		c.mu.Lock()
		asked := !c.stopAt.IsZero()
		c.mu.Unlock()
		if asked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stopping notice was never asked for")
		}
	}

	// Reload returns, and the reply is queued as the handler queues it.
	c.sendReply("rl", wire.ReloadAcceptedReply{RunID: "run", ReloadID: "rid", RosterFileSHA256: "hash"})
	c.mu.Lock()
	c.reloads--
	c.mu.Unlock()

	_ = client.SetReadDeadline(time.Now().Add(10 * time.Second))
	r := wire.NewReader(client)
	first, err := r.Read()
	if err != nil {
		t.Fatal(err)
	}
	var accepted wire.ReloadAcceptedReply
	if first.Type != "reply" || first.ID != "rl" || json.Unmarshal(first.Body, &accepted) != nil || accepted.ReloadID != "rid" {
		t.Fatalf("first frame %+v, want the reload reply", first)
	}
	second, err := r.Read()
	if err != nil {
		t.Fatal(err)
	}
	var notice wire.Error
	if second.Type != "error" || json.Unmarshal(second.Body, &notice) != nil || notice.Code != wire.ErrorCodeStopping {
		t.Fatalf("second frame %+v, want the stopping notice", second)
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the connection did not finish")
	}
}

// A connection with no reload in hand is told at once.
func TestStoppingNoticeWithNoReloadInHand(t *testing.T) {
	client, conn := net.Pipe()
	defer func() { _ = client.Close() }()
	c := (&Server{}).newConnection(conn)
	go c.stop(0)
	_ = client.SetReadDeadline(time.Now().Add(10 * time.Second))
	f, err := wire.NewReader(client).Read()
	if err != nil {
		t.Fatal(err)
	}
	var notice wire.Error
	if f.Type != "error" || json.Unmarshal(f.Body, &notice) != nil || notice.Code != wire.ErrorCodeStopping {
		t.Fatalf("frame %+v, want the stopping notice", f)
	}
}
