package server_test

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// sandboxEngine records the requests it is asked and answers each as an
// engine in the state of err does.
type sandboxEngine struct {
	server.Engine
	err error

	mu   sync.Mutex
	asks []engine.ConversationSandboxChange
}

func (e *sandboxEngine) ConversationSandbox(req engine.ConversationSandboxChange) (wire.ConversationSandboxReply, error) {
	e.mu.Lock()
	e.asks = append(e.asks, req)
	e.mu.Unlock()
	return wire.ConversationSandboxReply{ConversationID: req.ID, RosterSandbox: "required", NextTurn: "required"}, e.err
}

func (e *sandboxEngine) asked() []engine.ConversationSandboxChange {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]engine.ConversationSandboxChange(nil), e.asks...)
}

func (r *rawConn) sandboxRequest(idJSON, body string) wire.Frame {
	r.t.Helper()
	r.sendRaw(idJSON, wire.RequestConversationSandbox, body)
	return r.read()
}

func (r *rawConn) wantSandboxBadRequest(idJSON, body, detail string) {
	r.t.Helper()
	f := r.sandboxRequest(idJSON, body)
	var e wire.Error
	if f.Type != "error" || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeBadRequest {
		r.t.Fatalf("conversation_sandbox %.100s answered %s %.200s, want bad_request", body, f.Type, f.Body)
	}
	got := ""
	if e.Detail != nil {
		got = *e.Detail
	}
	if got != detail {
		r.t.Fatalf("conversation_sandbox %.100s: detail %q, want %q", body, got, detail)
	}
}

// The form is judged before any state, in every state of the engine, and the
// engine is never asked about a body of bad form (v26 delta, section 3; line
// 6a). A body of good form reaches the engine as decoded.
func TestConversationSandboxFormBeforeState(t *testing.T) {
	forms := []struct{ name, body string }{
		{"not an object", `["a"]`},
		{"no id", `{}`},
		{"null id", `{"id":null}`},
		{"number id", `{"id":5}`},
		{"id with a lone surrogate", `{"id":"\ud800"}`},
		{"opt_out a string", `{"id":"c","opt_out":"true"}`},
		{"opt_out a number", `{"id":"c","opt_out":1}`},
		{"opt_out null", `{"id":"c","opt_out":null}`},
		{"opt_out twice, opposite", `{"id":"c","opt_out":true,"opt_out":false}`},
		{"opt_out in two spellings", `{"id":"c","opt_out":true,"\u006fpt_out":false}`},
		{"id twice", `{"id":"c","id":"c"}`},
		{"id in two spellings", `{"id":"c","\u0069d":"d"}`},
	}
	for _, state := range []struct {
		name string
		err  error
	}{
		{"running", nil},
		{"stopping", &wire.Error{Code: wire.ErrorCodeStopping}},
	} {
		t.Run(state.name, func(t *testing.T) {
			h := newHarness(t)
			eng := &sandboxEngine{Engine: h.Engine, err: state.err}
			r := serve(t, eng, h.Store, h.Hub).raw()
			r.hello()
			for _, form := range forms {
				r.wantSandboxBadRequest(`"f"`, form.body, "")
			}
			// An empty request id and one of 129 bytes.
			r.wantSandboxBadRequest("", `{"id":"c"}`, "")
			r.wantSandboxBadRequest(`"`+strings.Repeat("r", 129)+`"`, `{"id":"c","opt_out":true}`, wire.DetailRequestIDTooLong)
			r.wantSandboxBadRequest(`"`+strings.Repeat("r", 129)+`"`, `{"id":"c","id":"c"}`, wire.DetailRequestIDTooLong)
			if got := eng.asked(); len(got) != 0 {
				t.Fatalf("the engine was asked %+v for a body of bad form", got)
			}

			// Opt_out is not opt_out: the body is a read.
			f := r.sandboxRequest(`"ok"`, `{"id":"c","Opt_out":5,"extra":{"id":1}}`)
			if state.err == nil && f.Type != "reply" {
				t.Fatalf("a form-valid request answered %s %s", f.Type, f.Body)
			}
			if state.err != nil && (f.Type != "error" || !strings.Contains(string(f.Body), state.err.(*wire.Error).Code)) {
				t.Fatalf("a form-valid request answered %s %s, want %v", f.Type, f.Body, state.err)
			}
			got := eng.asked()
			if len(got) != 1 || got[0].ID != "c" || got[0].OptOut != nil {
				t.Fatalf("the engine was asked %+v, want one read of c", got)
			}
			r.sandboxRequest(`"ok2"`, `{"id":"c","opt_out":false}`)
			r.sandboxRequest(`"ok3"`, `{"id":"c","opt_out":true}`)
			got = eng.asked()
			if len(got) != 3 || got[1].OptOut == nil || *got[1].OptOut || got[2].OptOut == nil || !*got[2].OptOut {
				t.Fatalf("the engine was asked %+v", got)
			}
		})
	}
}

const optOutRoster = "\n[tools.exec]\nconversation_opt_out = true\n"

func sandboxServe(t *testing.T, rosterTail string, withhold ...string) (*serving, *enginetest.Harness) {
	t.Helper()
	h := enginetest.New(t, enginetest.RosterTOML+rosterTail, nil)
	return serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) { o.WithholdFeatures = withhold }), h
}

func newConversation(t *testing.T, c *client.Client) string {
	t.Helper()
	reply, err := c.CreateConversation(ctxT(t), wire.ConversationCreateRequest{CreationID: "mk"})
	if err != nil {
		t.Fatal(err)
	}
	return reply.ConversationID
}

// Lines 1, 3, 5 and 6a end to end: a roster without the key, then with it.
func TestConversationSandboxReadSetAndEvent(t *testing.T) {
	// Line 1 and 5: no key.
	s, h := sandboxServe(t, "")
	c := s.dial()
	ctx := ctxT(t)
	conv := newConversation(t, c)
	rows := func() int {
		var n int
		if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM conversation_sandbox`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	read, err := c.ConversationSandbox(ctx, conv)
	want := wire.ConversationSandboxReply{ConversationID: conv, RosterSandbox: "required", NextTurn: "required"}
	if err != nil || read != want {
		t.Fatalf("read = %+v, %v; want %+v", read, err, want)
	}
	_, err = c.SetConversationSandbox(ctx, conv, true)
	if we, ok := err.(*wire.Error); !ok || we.Code != wire.ErrorCodeSandboxOptOutNotPermitted {
		t.Fatalf("set true with the key false = %v", err)
	}
	if rows() != 0 {
		t.Fatal("a refused set wrote a row")
	}
	if got, err := c.SetConversationSandbox(ctx, conv, false); err != nil || got != want {
		t.Fatalf("set false with the key false = %+v, %v", got, err)
	}

	// Line 3 and the reply members, with the key.
	s, h = sandboxServe(t, optOutRoster)
	c = s.dial()
	conv = newConversation(t, c)
	watcher := s.raw()
	watcher.hello()
	watcher.send("sub", wire.RequestSubscribe, wire.SubscribeRequest{SinceSeq: 0})
	// Frames up to the subscribe reply carry history; the event follows it.
	for f := watcher.read(); f.Type != "reply" || f.ID != "sub"; f = watcher.read() {
	}
	on, err := c.SetConversationSandbox(ctx, conv, true)
	if err != nil || !on.OptOut || on.Seq == 0 || !on.Permitted || on.RosterSandbox != "required" || on.NextTurn != "none" {
		t.Fatalf("set true = %+v, %v", on, err)
	}
	again, err := c.SetConversationSandbox(ctx, conv, true)
	if err != nil || again != on {
		t.Fatalf("set true again = %+v, %v; want %+v", again, err, on)
	}
	for f := watcher.read(); ; f = watcher.read() {
		if f.Type == "event" && f.Kind == wire.EventKindConversationSandboxChanged {
			var ev wire.EvConversationSandboxChanged
			if err := json.Unmarshal(f.Body, &ev); err != nil || ev != (wire.EvConversationSandboxChanged{ConversationID: conv, OptOut: true, Seq: on.Seq}) {
				t.Fatalf("event = %s, %v", f.Body, err)
			}
			break
		}
	}
	if rows() != 1 {
		t.Fatalf("rows = %d, want one for a set and its repeat", rows())
	}
	var events int
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM events WHERE event_type = ?`, wire.EventKindConversationSandboxChanged).Scan(&events); err != nil || events != 1 {
		t.Fatalf("events = %d, %v; want one", events, err)
	}
	off, err := c.SetConversationSandbox(ctx, conv, false)
	if err != nil || off.OptOut || off.Seq <= on.Seq || off.NextTurn != "required" {
		t.Fatalf("set false = %+v, %v", off, err)
	}
}

// Line 6a, the request id: a set under 128 bytes is stored and answered; under
// 129 it is bad_request and writes nothing. No set that wrote a row is answered
// frame, with the longest conversation id that exists.
func TestConversationSandboxRequestIDBound(t *testing.T) {
	s, h := sandboxServe(t, optOutRoster)
	c := s.dial()
	conv := newConversation(t, c)
	r := s.raw()
	r.hello()
	f := r.sandboxRequest(`"`+strings.Repeat("r", 128)+`"`, `{"id":"`+conv+`","opt_out":true}`)
	var got wire.ConversationSandboxReply
	if f.Type != "reply" || json.Unmarshal(f.Body, &got) != nil || !got.OptOut || got.Seq == 0 {
		t.Fatalf("set under a 128-byte request id = %s %s", f.Type, f.Body)
	}
	r.wantSandboxBadRequest(`"`+strings.Repeat("r", 129)+`"`, `{"id":"`+conv+`","opt_out":false}`, wire.DetailRequestIDTooLong)
	state, err := h.Store.ConversationSandbox(conv)
	if err != nil || !state.OptOut || state.Seq != got.Seq {
		t.Fatalf("stored = %+v, %v", state, err)
	}
	// A reply with every member at its longest still fits a frame.
	big := wire.ConversationSandboxReply{ConversationID: strings.Repeat("c", 128), Seq: 1<<62 - 1, RosterSandbox: "required", NextTurn: "required"}
	frame, err := wire.NewReply(strings.Repeat("r", 128), big)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := json.Marshal(frame); len(data) > wire.MaxFrameBytes/100 {
		t.Fatalf("a reply is %d bytes", len(data))
	}
}

// The feature is in hello, can be withheld, and the client refuses to send the
// request to an engine without it (deliverable 7).
func TestConversationSandboxFeature(t *testing.T) {
	s, _ := sandboxServe(t, "")
	if !s.dial().HelloHasFeature(wire.FeatureConversationSandbox) {
		t.Fatal("hello lacks conversation_sandbox")
	}
	s, _ = sandboxServe(t, "", wire.FeatureConversationSandbox)
	c := s.dial()
	if c.HelloHasFeature(wire.FeatureConversationSandbox) {
		t.Fatal("a withheld feature is in hello")
	}
	if _, err := c.ConversationSandbox(ctxT(t), "x"); !isEngineOlder(err) {
		t.Fatalf("read = %v, want ErrEngineOlder", err)
	}
	if _, err := c.SetConversationSandbox(ctxT(t), "x", true); !isEngineOlder(err) {
		t.Fatalf("set = %v, want ErrEngineOlder", err)
	}
	r := s.raw()
	r.hello()
	r.wantSandboxBadRequest(`"w"`, `{"id":"x"}`, "")
}

func isEngineOlder(err error) bool { return errors.Is(err, client.ErrEngineOlder) }

// Line 4: a set is accepted while an apply runs, stores its row, and the apply
// completes.
func TestConversationSandboxAcceptedWhileApplyRuns(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	h := enginetest.New(t, toolRoster+optOutRoster, map[string][]fake.Step{
		"author":   {toolStep(writeCall("w-n1.txt", "n1.txt", "one\n")), enginetest.Reply(authorText)},
		"reviewer": {approve()},
	}, enginetest.WithBeforeApply(func(string) {
		entered <- struct{}{}
		<-release
	}))
	dir := workspaceDir(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	reply, err := h.Engine.Submit(toolSubmit("s1", dir))
	if err != nil {
		t.Fatal(err)
	}
	if row := waitTerminal(t, h, reply.TurnID); row.TerminalState != engine.StateApproved {
		t.Fatalf("turn ended %q, want approved", row.TerminalState)
	}
	type result struct {
		reply wire.ApplyReply
		err   error
	}
	done := make(chan result, 1)
	go func() {
		r, err := s.dial().Apply(ctxT(t), reply.TurnID)
		done <- result{r, err}
	}()
	<-entered
	c := s.dial()
	conv := newConversation(t, c)
	got, err := c.SetConversationSandbox(ctxT(t), conv, true)
	if err != nil || !got.OptOut || got.Seq == 0 {
		t.Fatalf("set while an apply runs = %+v, %v", got, err)
	}
	state, err := h.Store.ConversationSandbox(conv)
	if err != nil || !state.OptOut {
		t.Fatalf("stored = %+v, %v", state, err)
	}
	close(release)
	res := <-done
	if res.err != nil || res.reply.State != journal.ChangeSetApplied {
		t.Fatalf("apply = %+v, %v, want applied", res.reply, res.err)
	}
	if b, err := os.ReadFile(dir + "/n1.txt"); err != nil || string(b) != "one\n" {
		t.Fatalf("n1.txt = %q, %v", b, err)
	}
}
