package engine_test

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// A fetch is journaled with its URL before the request is sent: when the
// server receives the request, the call is already in the journal, still
// accepted (no result yet), and its recorded arguments name the URL.
func TestWebFetchURLJournaledBeforeRequestIsSent(t *testing.T) {
	const url = "https://" + fetchHost + "/page"
	var (
		sh      *searchHarness
		turn    = make(chan string, 1)
		mu      sync.Mutex
		seen    []journal.ToolCall
		argText string
	)
	handler := func(w http.ResponseWriter, r *http.Request) {
		id := <-turn
		turn <- id
		calls, err := sh.Store.ToolCallsByTurn(id, "author")
		mu.Lock()
		defer mu.Unlock()
		if err == nil {
			seen = calls
		}
		if len(calls) == 1 {
			if b, err := sh.Store.Content(calls[0].ArgsSHA256); err == nil {
				argText = string(b)
			}
		}
		okPage(w, r)
	}
	sh = newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {toolStepWith(fetchCall("c1", url)), allowReply(), enginetest.Reply("final answer")},
	}, handler)
	reply, err := sh.Engine.Submit(toolReq("s1", "webonly", ""))
	if err != nil {
		t.Fatal(err)
	}
	turn <- reply.TurnID
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 {
		t.Fatalf("%d calls in the journal when the request arrived, want 1", len(seen))
	}
	if c := seen[0]; c.Name != "web_fetch" || c.Status != journal.ToolCallAccepted || c.Result != nil {
		t.Fatalf("call at send time = %+v, want web_fetch accepted with no result", c)
	}
	if !strings.Contains(argText, url) {
		t.Fatalf("arguments journaled at send time = %q, want the URL %s", argText, url)
	}
}
