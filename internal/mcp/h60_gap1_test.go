package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/mcp/wire"
)

// Current-revision requests carry the version, capabilities and client
// identity, and over HTTP the required headers.
func TestH60CurrentRequestsCarryMetaAndHeaders(t *testing.T) {
	for _, kind := range []string{"current/http", "current/stdio"} {
		t.Run(kind, func(t *testing.T) {
			r := newRig(t, kind, mcptest.Config{
				Tools: []json.RawMessage{mcptest.NewTool("echo", "d")},
				Calls: map[string][]mcptest.Reply{"echo": {mcptest.TextResult("hi")}},
			}, wire.Limits{})
			if _, err := mcp.ListTools(r.fetch, mcp.ListOptions{}); err != nil {
				t.Fatal(err)
			}
			if rep := r.call(context.Background(), "echo", mcp.CallOptions{}); rep.Kind != mcp.CallResult {
				t.Fatalf("reply = %+v", rep)
			}
			n := 0
			for _, q := range r.srv.Requests() {
				if q.Method != "tools/list" && q.Method != "tools/call" {
					continue
				}
				n++
				var p struct {
					Meta map[string]json.RawMessage `json:"_meta"`
				}
				if err := json.Unmarshal(q.Params, &p); err != nil {
					t.Fatal(err)
				}
				if string(p.Meta[mcptest.MetaVersion]) != `"`+mcptest.Current+`"` {
					t.Errorf("%s version = %s", q.Method, p.Meta[mcptest.MetaVersion])
				}
				if len(p.Meta[mcptest.MetaCapabilities]) == 0 || len(p.Meta[mcptest.MetaClientInfo]) == 0 {
					t.Errorf("%s lacks capabilities or client identity: %s", q.Method, q.Params)
				}
				if q.HTTP {
					if got := q.Header.Get("MCP-Protocol-Version"); got != mcptest.Current {
						t.Errorf("%s protocol header = %q", q.Method, got)
					}
					if got := q.Header.Get("Mcp-Method"); got != q.Method {
						t.Errorf("%s method header = %q", q.Method, got)
					}
				}
			}
			if n != 2 {
				t.Fatalf("saw %d list and call requests", n)
			}
		})
	}
}

// An initialize result naming another revision is not followed by initialized.
func TestH60OtherVersionNotInitialized(t *testing.T) {
	other := mcptest.Reply{Result: map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"serverInfo":      map[string]any{"name": "x", "version": "1"},
	}}
	srv := mcptest.New(mcptest.Config{Revisions: []string{mcptest.Legacy}, Initialize: &other})
	ts := srv.HTTP(t)
	_, err := client.OpenLegacyHTTP(context.Background(), client.LegacyHTTPConfig{
		URL: ts.URL, Transport: http.DefaultTransport, Info: client.DefaultClientInfo(),
	})
	if !errors.Is(err, client.ErrLegacyVersion) {
		t.Fatalf("err = %v", err)
	}
	if srv.Called("notifications/initialized") {
		t.Errorf("initialized sent: %v", srv.Methods())
	}
}

// A legacy HTTP server issuing a session identifier receives it on every
// request after initialize and a delete at the end; one issuing none is used
// with none sent.
func TestH60LegacySessionIdentifier(t *testing.T) {
	for _, id := range []string{"sess-1", ""} {
		srv := mcptest.New(mcptest.Config{
			Revisions: []string{mcptest.Legacy}, SessionID: id,
			Tools: []json.RawMessage{mcptest.NewTool("t", "d")},
		})
		ts := srv.HTTP(t)
		ctx := context.Background()
		l, err := client.OpenLegacyHTTP(ctx, client.LegacyHTTPConfig{
			URL: ts.URL, Transport: http.DefaultTransport, Info: client.DefaultClientInfo(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := l.Call(ctx, "tools/list", nil); err != nil {
			t.Fatal(err)
		}
		l.Close(ctx)
		reqs := srv.Requests()
		sawDelete := false
		for i, q := range reqs {
			got := q.Header.Get("Mcp-Session-Id")
			want := id
			if i == 0 {
				want = ""
			}
			if got != want {
				t.Errorf("session %q: request %d (%s %s) carried %q", id, i, q.HTTPMethod, q.Method, got)
			}
			if q.HTTPMethod == http.MethodDelete {
				sawDelete = true
			}
		}
		if sawDelete != (id != "") {
			t.Errorf("session %q: delete sent = %v", id, sawDelete)
		}
	}
}

// A request from the server to the client is answered with an error, and a
// message nested past the depth bound is not a result.
func TestH60ServerRequestAnsweredAndDepthBound(t *testing.T) {
	for _, kind := range rigKinds {
		t.Run(kind, func(t *testing.T) {
			r := newRig(t, kind, mcptest.Config{Calls: map[string][]mcptest.Reply{"t": {
				{ServerRequests: 1, Result: map[string]any{"content": []any{}}},
				{Body: mcptest.NestedJSON(wire.MaxDepth + 8)},
			}}}, wire.Limits{})
			if rep := r.call(context.Background(), "t", mcp.CallOptions{}); rep.Kind != mcp.CallResult {
				t.Fatalf("reply = %v", rep.Kind)
			}
			answered := kind == "current/http" // stateless: nothing to answer on
			if !answered {
				// The client does not wait for the server to take in its
				// answer, and over stdio the server records it on a reading
				// goroutine, so it may arrive after the call returns.
				deadline := time.Now().Add(5 * time.Second)
				for !hasAnswer(r.srv.Requests()) && time.Now().Before(deadline) {
					time.Sleep(5 * time.Millisecond)
				}
			}
			for _, q := range r.srv.Requests() {
				if q.Method == "" && q.ID != nil {
					var m struct {
						Error *struct{ Code int } `json:"error"`
					}
					if json.Unmarshal(q.Raw, &m) != nil || m.Error == nil {
						t.Errorf("answer = %s", q.Raw)
					}
					answered = true
				}
			}
			if !answered {
				t.Errorf("server's request not answered: %v", r.srv.Methods())
			}
			if rep := r.call(context.Background(), "t", mcp.CallOptions{}); rep.Kind != mcp.CallMalformed {
				t.Errorf("past the depth bound: reply = %v", rep.Kind)
			}
		})
	}
}

// hasAnswer reports whether reqs holds a response, a message with an id and no
// method.
func hasAnswer(reqs []mcptest.Request) bool {
	for _, q := range reqs {
		if q.Method == "" && q.ID != nil {
			return true
		}
	}
	return false
}
