package tui

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// sandboxEngine answers hello, status and subscribe on a unix socket, with
// the features the test sets for the next connection, and records the id of
// each conversation_sandbox request it receives, answering it with a read
// that gives the values set with reply (seq 1, required, by default).
type sandboxEngine struct {
	socket   string
	features atomic.Pointer[[]string]
	reply    atomic.Pointer[wire.ConversationSandboxReply] // the values of every reply but its conversation id

	mu   sync.Mutex
	asks []string // the id of each conversation_sandbox request, in order
}

func (e *sandboxEngine) requests() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.asks)
}

func newSandboxEngine(t *testing.T, features ...string) *sandboxEngine {
	t.Helper()
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "s.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	e := &sandboxEngine{socket: l.Addr().String()}
	e.features.Store(&features)
	e.reply.Store(&wire.ConversationSandboxReply{Seq: 1, Permitted: true, RosterSandbox: "required", NextTurn: "required"})
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				r, w := wire.NewReader(c), wire.NewWriter(c)
				for {
					f, err := r.Read()
					if err != nil {
						return
					}
					var body any
					switch f.Type {
					case wire.RequestHello:
						body = wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-1", Features: *e.features.Load()}
					case wire.RequestStatus:
						body = wire.StatusReply{}
					case wire.RequestSubscribe:
						body = wire.SubscribeReply{OK: true, LiveFromSeq: 1}
					case wire.RequestConversationSandbox:
						var req wire.ConversationSandboxRequest
						_ = json.Unmarshal(f.Body, &req)
						e.mu.Lock()
						e.asks = append(e.asks, req.ID)
						e.mu.Unlock()
						rep := *e.reply.Load()
						rep.ConversationID = req.ID
						body = rep
					default:
						// Any other request the commands the App returns make is
						// answered empty; the connection stays up for the reads.
						body = struct{}{}
					}
					reply, _ := wire.NewReply(f.ID, body)
					_ = w.Write(reply)
				}
			}()
		}
	}()
	return e
}

// sandboxRig is an App with a conversation open, fed the messages the test
// chooses in the order it chooses.
type sandboxRig struct {
	t    *testing.T
	eng  *sandboxEngine
	app  *App
	last []sandboxReplyMsg // the replies to the reads the last message sent, not yet handled
}

const sandboxConv = "conv-1"

func newSandboxRig(t *testing.T, eng *sandboxEngine) *sandboxRig {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	app := NewApp(ctx, eng.socket, WithConversation(sandboxConv, nil))
	app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	r := &sandboxRig{t: t, eng: eng, app: app}
	r.connect(connectFirst)
	return r
}

// run executes cmd and every command a batch holds, each on its own goroutine
// since some wait for the engine's events, and returns the replies of the
// reads. It waits for as many replies as reads were issued: a read whose
// command was dropped never answers, and the test fails.
func (r *sandboxRig) run(cmd tea.Cmd, issued int) []sandboxReplyMsg {
	r.t.Helper()
	replies := make(chan sandboxReplyMsg, 64)
	var spawn func(tea.Cmd)
	spawn = func(c tea.Cmd) {
		if c == nil {
			return
		}
		go func() {
			switch m := c().(type) {
			case sandboxReplyMsg:
				replies <- m
			case tea.BatchMsg:
				for _, x := range m {
					spawn(x)
				}
			}
		}()
	}
	spawn(cmd)
	var out []sandboxReplyMsg
	for len(out) < issued {
		select {
		case m := <-replies:
			out = append(out, m)
		case <-time.After(5 * time.Second):
			r.t.Fatalf("%d reads issued, %d reached the engine and were answered", issued, len(out))
		}
	}
	return out
}

// update hands msg to the App, sends the reads its commands carry, and keeps
// their replies, unhandled, in r.last.
func (r *sandboxRig) update(msg tea.Msg) {
	r.t.Helper()
	before := r.app.sandboxReads
	_, cmd := r.app.Update(msg)
	r.last = r.run(cmd, r.app.sandboxReads-before)
}

// send runs a read the App issued outside Update.
func (r *sandboxRig) send(cmd tea.Cmd) []sandboxReplyMsg {
	r.t.Helper()
	return r.run(cmd, 1)
}

// connect makes a connection, as the App's own command does, and hands it to
// the App.
func (r *sandboxRig) connect(kind connectKind) {
	r.t.Helper()
	msg := connectCmd(r.app.ctx, r.app.gen, r.eng.socket, kind, 0)()
	cm, ok := msg.(connectedMsg)
	if !ok {
		r.t.Fatalf("connect returned %T", msg)
	}
	r.update(cm)
}

// reconnect ends the present connection and makes another.
func (r *sandboxRig) reconnect() {
	r.t.Helper()
	cmd := r.app.reconnect()
	cm, ok := cmd().(connectedMsg)
	if !ok {
		r.t.Fatal("reconnect did not connect")
	}
	r.update(cm)
}

// reads is the number of conversation_sandbox requests the engine received.
func (r *sandboxRig) reads() int { return len(r.eng.requests()) }

// replyOf is a reply of the present connection to a request for conv.
func (r *sandboxRig) replyOf(conv string, seq int64, optOut bool, next string) sandboxReplyMsg {
	return sandboxReplyMsg{cl: r.app.cl, reply: wire.ConversationSandboxReply{ConversationID: conv, OptOut: optOut, Seq: seq, Permitted: true, RosterSandbox: "required", NextTurn: next}}
}

func (r *sandboxRig) refusal() sandboxReplyMsg {
	return sandboxReplyMsg{cl: r.app.cl, err: &wire.Error{Code: "busy"}}
}

func (r *sandboxRig) handle(msg sandboxReplyMsg) { r.update(msg) }

func (r *sandboxRig) eventFrame(conv string, seq int64, optOut bool) eventMsg {
	body, _ := json.Marshal(wire.EvConversationSandboxChanged{ConversationID: conv, OptOut: optOut, Seq: seq})
	return eventMsg{gen: r.app.gen, frame: wire.Frame{Type: "event", Kind: wire.EventKindConversationSandboxChanged, Seq: seq, Body: body}}
}

func (r *sandboxRig) event(conv string, seq int64, optOut bool) {
	r.update(r.eventFrame(conv, seq, optOut))
}

// wantHeld checks the five values of the snapshot: the fixtures give opt_out
// exactly when next_turn is "none", permitted true and roster_sandbox
// "required". seq 0 wants none held.
func (r *sandboxRig) wantHeld(what string, seq int64, next string) {
	r.t.Helper()
	var want *sandboxSnapshot
	if seq != 0 {
		want = &sandboxSnapshot{OptOut: next == "none", Seq: seq, Permitted: true, RosterSandbox: "required", NextTurn: next}
	}
	got := r.app.sandboxHeld()
	if (got == nil) != (want == nil) || got != nil && *got != *want {
		r.t.Errorf("%s: held %+v, want %+v", what, got, want)
	}
}

func (r *sandboxRig) wantReads(what string, n int) {
	r.t.Helper()
	if r.reads() != n {
		r.t.Errorf("%s: %d reads sent, want %d", what, r.reads(), n)
	}
}

// permutations is every order of n steps.
func permutations(n int) [][]int {
	if n == 0 {
		return [][]int{{}}
	}
	var out [][]int
	for _, p := range permutations(n - 1) {
		for i := 0; i <= len(p); i++ {
			q := slices.Insert(slices.Clone(p), i, n-1)
			out = append(out, q)
		}
	}
	return out
}

const sandboxFeature = wire.FeatureConversationSandbox

func TestSandboxOpeningAndConnectionSendOneRead(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	// The connection's own read went on the wire, and names the open conversation.
	if got := eng.requests(); !slices.Equal(got, []string{sandboxConv}) {
		t.Fatalf("requests = %v, want one for %s", got, sandboxConv)
	}
	r.wantHeld("before the reply", 0, "")
	if len(r.last) != 1 {
		t.Fatalf("the connection's read got %d replies, want 1", len(r.last))
	}
	r.handle(r.last[0])
	r.wantHeld("after the reply", 1, "required")

	r.reconnect()
	if got := eng.requests(); !slices.Equal(got, []string{sandboxConv, sandboxConv}) {
		t.Fatalf("requests after a reconnect = %v, want one more for %s", got, sandboxConv)
	}
	r.wantHeld("snapshot dropped at a connection", 0, "")

	// An opening of another conversation sends one read, naming it.
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
	if got := eng.requests(); !slices.Equal(got, []string{sandboxConv, sandboxConv, "conv-2"}) {
		t.Fatalf("requests after an opening = %v", got)
	}
}

func TestSandboxNoConversationNoRead(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.app.openConversation("", nil)
	r.wantHeld("opened empty", 0, "")
	if r.app.readSandboxNow() != nil {
		t.Error("a read was sent with no conversation")
	}
	r.reconnect()
	r.wantReads("reconnect with none open", 1)

	// The first submit creates a conversation: an opening, and one read.
	r.update(submitMsg{turnID: "t1", conversationID: "conv-9", sub: submission{input: "hi"}})
	if got := r.eng.requests(); !slices.Equal(got, []string{sandboxConv, "conv-9"}) {
		t.Errorf("requests after the first submit = %v, want one for conv-9", got)
	}
	r.wantHeld("before the first submit's read is answered", 0, "")
	if len(r.last) != 1 {
		t.Fatalf("the first submit's read got %d replies, want 1", len(r.last))
	}
	r.handle(r.last[0])
	r.wantHeld("the first submit's read answered", 1, "required")
	// Another submit of the same conversation sends none.
	r.update(submitMsg{turnID: "t2", conversationID: "conv-9", sub: submission{input: "again"}})
	r.wantReads("a later submit", 2)
}

// An opening read (seq 1), a set's reply (seq 2) and the event (seq 2), in
// every order. The set's values are held in each, and the read's count and
// the snapshot after each step are those the rule of seq gives.
func TestSandboxOpeningSetAndEventInEveryOrder(t *testing.T) {
	steps := []string{"opening reply", "set reply", "event"}
	for _, order := range permutations(3) {
		name := ""
		for _, i := range order {
			name += steps[i] + "; "
		}
		t.Run(name, func(t *testing.T) {
			r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
			r.wantReads("opening", 1)
			// The expected state is the rule of seq worked by hand.
			var seq, floor int64
			var next string
			reads := 1
			for _, i := range order {
				switch i {
				case 0:
					r.handle(r.replyOf(sandboxConv, 1, false, "required"))
					if 1 >= floor {
						seq, next, floor = 1, "required", 1
					}
				case 1:
					r.app.takeSandboxReply(r.app.cl, r.replyOf(sandboxConv, 2, true, "none").reply)
					seq, next, floor = 2, "none", 2
				case 2:
					if seq < 2 { // none held, or one older than the event
						reads++
						seq, next = 0, ""
					}
					floor = max(floor, 2)
					r.event(sandboxConv, 2, true)
				}
				r.wantHeld(steps[i], seq, next)
				r.wantReads(steps[i], reads)
			}
			// The set's values are what is held at the end, whichever order, once
			// the read an event sent is answered with the same.
			if seq == 0 {
				r.handle(r.replyOf(sandboxConv, 2, true, "none"))
			}
			r.wantHeld("end", 2, "none")
		})
	}
}

// The carried case: set (seq 2), opening reply (seq 1), event (seq 2).
func TestSandboxSetThenOpeningReplyThenEvent(t *testing.T) {
	r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
	r.app.takeSandboxReply(r.app.cl, r.replyOf(sandboxConv, 2, true, "none").reply)
	r.wantHeld("after the set's reply", 2, "none")
	r.handle(r.replyOf(sandboxConv, 1, false, "required"))
	r.wantHeld("after the opening reply", 2, "none")
	r.wantReads("after the opening reply", 1)
	r.event(sandboxConv, 2, true)
	r.wantHeld("after the event", 2, "none")
	r.wantReads("after the event, its seq equal to the snapshot's", 1)
}

func TestSandboxNewerEventWhileReadOutstanding(t *testing.T) {
	r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
	r.event(sandboxConv, 2, true)
	r.wantReads("the newer event", 2)
	r.handle(r.replyOf(sandboxConv, 1, false, "required"))
	r.wantHeld("the first read's reply, of a lesser seq", 0, "")
	r.wantReads("the first read's reply", 2)
	r.handle(r.replyOf(sandboxConv, 2, true, "none"))
	r.wantHeld("the second read's reply", 2, "none")
	r.wantReads("the second read's reply", 2)
}

// An opening read and a set outstanding when a newer event is handled; the
// set is refused busy, the opening read's reply is ignored, and the read the
// event sent is answered: in every order of the three.
func TestSandboxEventWhileOpeningReadAndSetOutstanding(t *testing.T) {
	steps := []string{"set refused busy", "opening reply", "event's read reply"}
	for _, order := range permutations(3) {
		name := ""
		for _, i := range order {
			name += steps[i] + "; "
		}
		t.Run(name, func(t *testing.T) {
			r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
			r.event(sandboxConv, 3, true)
			r.wantReads("the newer event", 2)
			for _, i := range order {
				switch i {
				case 0:
					r.handle(r.refusal())
				case 1:
					r.handle(r.replyOf(sandboxConv, 1, false, "required"))
				case 2:
					r.handle(r.replyOf(sandboxConv, 3, true, "none"))
				}
			}
			r.wantHeld("end", 3, "none")
			r.wantReads("end", 2)
		})
	}
}

// A conversation opened again on the same connection while a read from its
// earlier opening is outstanding sends a new read, and the newest values are
// held whichever reply comes first.
func TestSandboxReopenedWhileReadOutstanding(t *testing.T) {
	for _, newestFirst := range []bool{false, true} {
		r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
		r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: sandboxConv}})
		r.wantReads("the second opening", 2)
		older, newer := r.replyOf(sandboxConv, 1, false, "required"), r.replyOf(sandboxConv, 2, true, "none")
		if newestFirst {
			r.handle(newer)
			r.wantHeld("newest first", 2, "none")
			r.handle(older) // below the floor already learned on this connection
		} else {
			r.handle(older)
			r.wantHeld("oldest first", 1, "required")
			r.handle(newer)
		}
		r.wantHeld("end", 2, "none")
		r.wantReads("end", 2)
	}
}

func TestSandboxRefusedReadIsNotSentAgain(t *testing.T) {
	r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
	r.handle(r.refusal())
	r.wantHeld("after the refusal", 0, "")
	r.wantReads("after the refusal", 1)
	// A set's reply that arrives after the read's refusal is taken.
	if !r.app.takeSandboxReply(r.app.cl, r.replyOf(sandboxConv, 2, true, "none").reply) {
		t.Error("a set's reply after a refusal was not taken")
	}
	r.wantHeld("the set's reply", 2, "none")
	r.wantReads("the set's reply", 1)
}

func TestSandboxEndedConnectionGivesNoSnapshot(t *testing.T) {
	r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
	r.handle(sandboxReplyMsg{cl: r.app.cl, err: context.Canceled})
	r.wantHeld("after an error", 0, "")
	r.wantReads("after an error", 1)
}

func TestSandboxRefusedReadThenEachMomentReads(t *testing.T) {
	r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
	r.handle(r.refusal())
	// A newer event, with none held, sends its read.
	r.event(sandboxConv, 1, true)
	r.wantReads("an event while none is held", 2)
	// So does /sandbox alone, at once, and it drops nothing.
	r.handle(r.replyOf(sandboxConv, 1, true, "none"))
	cmd := r.app.readSandboxNow()
	if cmd == nil {
		t.Fatal("no read sent")
	}
	r.send(cmd)
	r.wantHeld("a read sent now drops nothing", 1, "none")
	r.wantReads("/sandbox alone", 3)
	if got := r.eng.requests(); !slices.Equal(got, []string{sandboxConv, sandboxConv, sandboxConv}) {
		t.Errorf("requests = %v", got)
	}
}

// A reply to a read of one connection, handled after a reconnect, is
// discarded whatever its seq, and the new connection's read is taken.
func TestSandboxLateReplyAfterReconnect(t *testing.T) {
	r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
	late := r.replyOf(sandboxConv, 1, false, "required") // the old connection's read
	lateEvent := r.eventFrame(sandboxConv, 5, true)
	r.reconnect()
	r.wantReads("the reconnect", 2)
	r.handle(late)
	r.wantHeld("the late reply", 0, "")
	r.update(lateEvent)
	r.wantReads("the late event", 2)
	if _, seen := r.app.sandboxFloor[sandboxConv]; seen {
		t.Error("a late reply or event counted toward the floor of the new connection")
	}
	// The engine gives the same seq with another roster: it is taken.
	r.handle(r.replyOf(sandboxConv, 1, true, "none"))
	r.wantHeld("the new connection's read", 1, "none")
}

// The floor is of the connection: after a reconnect a lesser seq is taken.
func TestSandboxFloorDoesNotSurviveReconnect(t *testing.T) {
	r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
	r.handle(r.replyOf(sandboxConv, 7, true, "none"))
	r.reconnect()
	r.handle(r.replyOf(sandboxConv, 1, false, "required"))
	r.wantHeld("a lesser seq of the new engine", 1, "required")
}

// Another client's change reaches the TUI as an event, sends one read, and
// the answer to it replaces what was held.
func TestSandboxEventOfAnotherClient(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.handle(r.replyOf(sandboxConv, 1, false, "required"))
	r.event(sandboxConv, 1, false)
	r.wantReads("an event of the held seq", 1)
	r.wantHeld("an event of the held seq", 1, "required")

	eng.reply.Store(&wire.ConversationSandboxReply{OptOut: true, Seq: 2, Permitted: true, RosterSandbox: "required", NextTurn: "none"})
	r.event(sandboxConv, 2, true)
	r.wantReads("a greater seq", 2)
	r.wantHeld("a greater seq drops the snapshot", 0, "")
	if got := r.eng.requests(); !slices.Equal(got, []string{sandboxConv, sandboxConv}) {
		t.Errorf("requests = %v", got)
	}
	answer := r.last
	if len(answer) != 1 {
		t.Fatalf("the event's read got %d replies, want 1", len(answer))
	}

	// A reply with a lesser seq arriving after an event with a greater one.
	r.handle(r.replyOf(sandboxConv, 1, false, "required"))
	r.wantHeld("a lesser reply after the event", 0, "")
	r.wantReads("a lesser reply after the event", 2)

	r.handle(answer[0])
	r.wantHeld("the answer to the event's read", 2, "none")
	r.wantReads("the answer to the event's read", 2)
}

// An event for a conversation that is not open counts toward its floor and
// sends no read.
func TestSandboxEventOfConversationNotOpen(t *testing.T) {
	r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
	r.event("conv-2", 5, true)
	r.wantReads("an event of another conversation", 1)
	r.app.openConversation("conv-2", nil)
	r.handle(r.replyOf("conv-2", 3, false, "required"))
	r.wantHeld("a reply below the floor an event set", 0, "")
	r.handle(r.replyOf("conv-2", 5, true, "none"))
	r.wantHeld("a reply at the floor", 5, "none")
}

func TestSandboxWithoutFeature(t *testing.T) {
	eng := newSandboxEngine(t)
	r := newSandboxRig(t, eng)
	r.wantReads("connection without the feature", 0)
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
	r.wantReads("an opening without the feature", 0)
	r.event("conv-2", 4, true)
	r.wantReads("an event without the feature", 0)
	r.reconnect()
	r.wantReads("a reconnect without the feature", 0)
	if got := eng.requests(); len(got) != 0 {
		t.Errorf("requests = %v, want none", got)
	}
}

// A snapshot held, a reconnect to an engine without the feature, and another
// to one with it.
func TestSandboxSnapshotAcrossEngineWithoutFeature(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.handle(r.replyOf(sandboxConv, 1, true, "none"))
	r.wantHeld("held", 1, "none")

	eng.features.Store(&[]string{})
	r.reconnect()
	r.wantHeld("on an engine without the feature", 0, "")
	if r.app.sandbox != nil {
		t.Error("a snapshot of an earlier connection is still held")
	}
	r.wantReads("on an engine without the feature", 1)

	eng.features.Store(&[]string{sandboxFeature})
	r.reconnect()
	r.wantReads("on an engine with the feature again", 2)
	r.wantHeld("until the read is answered", 0, "")
}

// The first submit creates a conversation; on an engine without the feature it
// sends no read.
func TestSandboxFirstSubmitWithoutFeature(t *testing.T) {
	eng := newSandboxEngine(t)
	r := newSandboxRig(t, eng)
	r.app.openConversation("", nil)
	r.update(submitMsg{turnID: "t1", conversationID: "conv-9", sub: submission{input: "hi"}})
	r.wantReads("the first submit without the feature", 0)
	r.wantHeld("the first submit without the feature", 0, "")
}
