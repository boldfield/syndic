package client

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
)

func TestRemoteCallerEndTurnBetweenOpenAndSend(t *testing.T) {
	srv := legacyServer(mcptest.Config{})
	ts := srv.HTTP(t)
	c := &RemoteCaller{Lister: &RemoteLister{}}
	c.afterSession = func() { c.EndTurn("7") }
	cfg := config.MCPServer{Transport: "http", URL: ts.URL}
	reply := c.Call(context.Background(), "s", cfg, mcp.LegacyRevision, "t", json.RawMessage(`{}`), "turn:7/author")
	if reply.Kind != mcp.CallNotSent || !errors.Is(reply.Err, errTurnEnded) {
		t.Fatalf("reply = %+v", reply)
	}
	if srv.Count("tools/call") != 0 {
		t.Errorf("tools/call sent after the turn ended")
	}
}

func TestRemoteCallerEndedIsBounded(t *testing.T) {
	c := &RemoteCaller{}
	for i := 0; i < maxEndedTurns+10; i++ {
		c.EndTurn(string(rune('a'+i%26)) + string(rune(i)))
	}
	if len(c.ended) > maxEndedTurns {
		t.Errorf("ended holds %d turns", len(c.ended))
	}
}

func TestRemoteCallerEndTurnBeforeOpen(t *testing.T) {
	srv := legacyServer(mcptest.Config{})
	ts := srv.HTTP(t)
	c := &RemoteCaller{Lister: &RemoteLister{}}
	c.beforeOpen = func() { c.EndTurn("7") }
	cfg := config.MCPServer{Transport: "http", URL: ts.URL}
	reply := c.Call(context.Background(), "s", cfg, mcp.LegacyRevision, "t", json.RawMessage(`{}`), "turn:7/author")
	if reply.Kind != mcp.CallNotSent || !errors.Is(reply.Err, errTurnEnded) {
		t.Fatalf("reply = %+v", reply)
	}
	if srv.Count("tools/call") != 0 || srv.Count("initialize") != 0 {
		t.Errorf("the server was reached after the turn ended")
	}
	if len(c.sessions) != 0 {
		t.Errorf("sessions = %d, want 0", len(c.sessions))
	}
}
