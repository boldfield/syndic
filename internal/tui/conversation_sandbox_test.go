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
// that gives the values set with reply (openFix by default).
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
	e.reply.Store(&openFix)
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

// Fixtures that differ in every value, so that a snapshot joined from two
// replies, or a value not taken from the reply, shows in what is held.
var (
	// openFix is what the engine answers an opening read with: a stored
	// opt-out that the roster leaves not permitted.
	openFix = wire.ConversationSandboxReply{OptOut: true, Seq: 1, Permitted: false, RosterSandbox: "off", NextTurn: "none"}
	// setFix is what a /sandbox on set answers: the opt-out cleared.
	setFix = wire.ConversationSandboxReply{OptOut: false, Seq: 2, Permitted: true, RosterSandbox: "required", NextTurn: "required"}
)

// at is f with another seq.
func at(f wire.ConversationSandboxReply, seq int64) wire.ConversationSandboxReply {
	f.Seq = seq
	return f
}

// replyOf is a reply of the present connection to a request for conv.
func (r *sandboxRig) replyOf(conv string, f wire.ConversationSandboxReply) sandboxReplyMsg {
	f.ConversationID = conv
	return sandboxReplyMsg{cl: r.app.cl, reply: f}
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

// wantHeld checks all five values of the snapshot against f, or that none is
// held when f is nil.
func (r *sandboxRig) wantHeld(what string, f *wire.ConversationSandboxReply) {
	r.t.Helper()
	var want *sandboxSnapshot
	if f != nil {
		want = &sandboxSnapshot{OptOut: f.OptOut, Seq: f.Seq, Permitted: f.Permitted, RosterSandbox: f.RosterSandbox, NextTurn: f.NextTurn}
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
	r.wantHeld("before the reply", nil)
	if len(r.last) != 1 {
		t.Fatalf("the connection's read got %d replies, want 1", len(r.last))
	}
	r.handle(r.last[0])
	r.wantHeld("after the reply", &openFix)

	r.reconnect()
	if got := eng.requests(); !slices.Equal(got, []string{sandboxConv, sandboxConv}) {
		t.Fatalf("requests after a reconnect = %v, want one more for %s", got, sandboxConv)
	}
	r.wantHeld("snapshot dropped at a connection", nil)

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
	r.wantHeld("opened empty", nil)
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
	r.wantHeld("before the first submit's read is answered", nil)
	if len(r.last) != 1 {
		t.Fatalf("the first submit's read got %d replies, want 1", len(r.last))
	}
	r.handle(r.last[0])
	want := openFix
	want.ConversationID = "conv-9"
	r.wantHeld("the first submit's read answered", &want)
	// Another submit of the same conversation sends none.
	r.update(submitMsg{turnID: "t2", conversationID: "conv-9", sub: submission{input: "again"}})
	r.wantReads("a later submit", 2)
}

// A snapshot of seq 0 is a snapshot: the zero seq does not mean none held.
func TestSandboxSeqZeroIsHeld(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&wire.ConversationSandboxReply{OptOut: true, Seq: 0, Permitted: true, RosterSandbox: "off", NextTurn: "none"})
	r := newSandboxRig(t, eng)
	r.handle(r.last[0])
	r.wantHeld("a reply of seq 0", &wire.ConversationSandboxReply{OptOut: true, Seq: 0, Permitted: true, RosterSandbox: "off", NextTurn: "none"})
}

// An opening read (seq 1), a set's reply (seq 2) and the event (seq 2), in
// every order. The set's values are held in each, and the read's count and
// the snapshot after each step are those the rule of seq gives. The replies
// of the reads are those the engine gave them.
func TestSandboxOpeningSetAndEventInEveryOrder(t *testing.T) {
	steps := []string{"opening reply", "set reply", "event"}
	for _, order := range permutations(3) {
		name := ""
		for _, i := range order {
			name += steps[i] + "; "
		}
		t.Run(name, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			r := newSandboxRig(t, eng)
			opening := r.last[0]
			eng.reply.Store(&setFix) // what the read the event sends is answered with
			r.wantReads("opening", 1)
			// The expected state is the rule of seq worked by hand.
			var held *wire.ConversationSandboxReply
			var floor int64
			reads := 1
			var eventRead []sandboxReplyMsg
			for _, i := range order {
				switch i {
				case 0:
					r.handle(opening)
					if 1 >= floor {
						held, floor = &openFix, 1
					}
				case 1:
					r.app.takeSandboxReply(r.app.cl, r.replyOf(sandboxConv, setFix).reply)
					held, floor = &setFix, 2
				case 2:
					if held == nil || held.Seq < 2 { // none held, or one older than the event
						reads++
						held = nil
					}
					floor = max(floor, 2)
					r.event(sandboxConv, 2, false)
					eventRead = r.last
				}
				r.wantHeld(steps[i], held)
				r.wantReads(steps[i], reads)
			}
			// The set's values are what is held at the end, whichever order, once
			// the read an event sent is answered.
			if held == nil {
				if len(eventRead) != 1 {
					t.Fatalf("the event's read got %d replies, want 1", len(eventRead))
				}
				r.handle(eventRead[0])
			}
			r.wantHeld("end", &setFix)
		})
	}
}

// The carried case: set (seq 2), opening reply (seq 1), event (seq 2).
func TestSandboxSetThenOpeningReplyThenEvent(t *testing.T) {
	r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
	opening := r.last[0]
	r.app.takeSandboxReply(r.app.cl, r.replyOf(sandboxConv, setFix).reply)
	r.wantHeld("after the set's reply", &setFix)
	r.handle(opening)
	r.wantHeld("after the opening reply", &setFix)
	r.wantReads("after the opening reply", 1)
	r.event(sandboxConv, 2, false)
	r.wantHeld("after the event", &setFix)
	r.wantReads("after the event, its seq equal to the snapshot's", 1)
}

func TestSandboxNewerEventWhileReadOutstanding(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	opening := r.last[0]
	eng.reply.Store(&setFix)
	r.event(sandboxConv, 2, false)
	r.wantReads("the newer event", 2)
	eventRead := r.last[0]
	r.handle(opening)
	r.wantHeld("the first read's reply, of a lesser seq", nil)
	r.wantReads("the first read's reply", 2)
	r.handle(eventRead)
	r.wantHeld("the second read's reply", &setFix)
	r.wantReads("the second read's reply", 2)
}

// An opening read and a set outstanding when a newer event is handled; the
// set is refused busy, the opening read's reply is ignored, and the read the
// event sent is answered: in every order of the three.
func TestSandboxEventWhileOpeningReadAndSetOutstanding(t *testing.T) {
	steps := []string{"set refused busy", "opening reply", "event's read reply"}
	newest := at(setFix, 3)
	for _, order := range permutations(3) {
		name := ""
		for _, i := range order {
			name += steps[i] + "; "
		}
		t.Run(name, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			r := newSandboxRig(t, eng)
			opening := r.last[0]
			eng.reply.Store(&newest)
			r.event(sandboxConv, 3, false)
			r.wantReads("the newer event", 2)
			eventRead := r.last[0]
			for _, i := range order {
				switch i {
				case 0:
					r.handle(r.refusal())
				case 1:
					r.handle(opening)
				case 2:
					r.handle(eventRead)
				}
			}
			r.wantHeld("end", &newest)
			r.wantReads("end", 2)
		})
	}
}

// A conversation opened again on the same connection while a read from its
// earlier opening is outstanding sends a new read, and the newest values are
// held whichever reply comes first.
func TestSandboxReopenedWhileReadOutstanding(t *testing.T) {
	for _, newestFirst := range []bool{false, true} {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRig(t, eng)
		older := r.last[0]
		eng.reply.Store(&setFix)
		r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: sandboxConv}})
		r.wantReads("the second opening", 2)
		newer := r.last[0]
		if newestFirst {
			r.handle(newer)
			r.wantHeld("newest first", &setFix)
			r.handle(older) // below the floor already learned on this connection
		} else {
			r.handle(older)
			r.wantHeld("oldest first", &openFix)
			r.handle(newer)
		}
		r.wantHeld("end", &setFix)
		r.wantReads("end", 2)
	}
}

func TestSandboxRefusedReadIsNotSentAgain(t *testing.T) {
	r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
	r.handle(r.refusal())
	r.wantHeld("after the refusal", nil)
	r.wantReads("after the refusal", 1)
	// A set's reply that arrives after the read's refusal is taken.
	if !r.app.takeSandboxReply(r.app.cl, r.replyOf(sandboxConv, setFix).reply) {
		t.Error("a set's reply after a refusal was not taken")
	}
	r.wantHeld("the set's reply", &setFix)
	r.wantReads("the set's reply", 1)
}

func TestSandboxEndedConnectionGivesNoSnapshot(t *testing.T) {
	r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
	r.handle(sandboxReplyMsg{cl: r.app.cl, err: context.Canceled})
	r.wantHeld("after an error", nil)
	r.wantReads("after an error", 1)
}

func TestSandboxRefusedReadThenEachMomentReads(t *testing.T) {
	r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
	r.handle(r.refusal())
	// A newer event, with none held, sends its read.
	r.event(sandboxConv, 1, true)
	r.wantReads("an event while none is held", 2)
	r.handle(r.last[0])
	r.wantHeld("the event's read", &openFix)
	// So does /sandbox alone, at once, and it drops nothing.
	cmd := r.app.readSandboxNow()
	if cmd == nil {
		t.Fatal("no read sent")
	}
	r.send(cmd)
	r.wantHeld("a read sent now drops nothing", &openFix)
	r.wantReads("/sandbox alone", 3)
	if got := r.eng.requests(); !slices.Equal(got, []string{sandboxConv, sandboxConv, sandboxConv}) {
		t.Errorf("requests = %v", got)
	}
}

// A reply to a read of one connection, handled after a reconnect, is
// discarded whatever its seq, and the new connection's read is taken, though
// the engine gives the same seq with other values.
func TestSandboxLateReplyAfterReconnect(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	late := r.last[0] // the old connection's read, seq 1
	lateEvent := r.eventFrame(sandboxConv, 5, true)
	sameSeq := at(setFix, 1)
	eng.reply.Store(&sameSeq)
	r.reconnect()
	r.wantReads("the reconnect", 2)
	fresh := r.last[0]
	r.handle(late)
	r.wantHeld("the late reply", nil)
	r.update(lateEvent)
	r.wantReads("the late event", 2)
	if _, seen := r.app.sandboxFloor[sandboxConv]; seen {
		t.Error("a late reply or event counted toward the floor of the new connection")
	}
	r.handle(fresh)
	r.wantHeld("the new connection's read", &sameSeq)
}

// The floor is of the connection: after a reconnect a lesser seq is taken.
func TestSandboxFloorDoesNotSurviveReconnect(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	high := at(openFix, 7)
	eng.reply.Store(&high)
	r := newSandboxRig(t, eng)
	r.handle(r.last[0])
	r.wantHeld("the first connection's read", &high)
	eng.reply.Store(&setFix)
	r.reconnect()
	r.handle(r.last[0])
	r.wantHeld("a lesser seq of the new engine", &setFix)
}

// Another client's change reaches the TUI as an event, sends one read, and
// the answer to it replaces what was held.
func TestSandboxEventOfAnotherClient(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	opening := r.last[0]
	r.handle(opening)
	r.event(sandboxConv, 1, true)
	r.wantReads("an event of the held seq", 1)
	r.wantHeld("an event of the held seq", &openFix)

	eng.reply.Store(&setFix)
	r.event(sandboxConv, 2, false)
	r.wantReads("a greater seq", 2)
	r.wantHeld("a greater seq drops the snapshot", nil)
	if got := r.eng.requests(); !slices.Equal(got, []string{sandboxConv, sandboxConv}) {
		t.Errorf("requests = %v", got)
	}
	answer := r.last
	if len(answer) != 1 {
		t.Fatalf("the event's read got %d replies, want 1", len(answer))
	}

	// A reply with a lesser seq arriving after an event with a greater one.
	r.handle(opening)
	r.wantHeld("a lesser reply after the event", nil)
	r.wantReads("a lesser reply after the event", 2)

	r.handle(answer[0])
	r.wantHeld("the answer to the event's read", &setFix)
	r.wantReads("the answer to the event's read", 2)
}

// An event for a conversation that is not open counts toward its floor and
// sends no read.
func TestSandboxEventOfConversationNotOpen(t *testing.T) {
	r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
	r.event("conv-2", 5, true)
	r.wantReads("an event of another conversation", 1)
	r.app.openConversation("conv-2", nil)
	r.handle(r.replyOf("conv-2", at(setFix, 3)))
	r.wantHeld("a reply below the floor an event set", nil)
	atFloor := at(openFix, 5)
	atFloor.ConversationID = "conv-2"
	r.handle(r.replyOf("conv-2", atFloor))
	r.wantHeld("a reply at the floor", &atFloor)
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
	r.handle(r.last[0])
	r.wantHeld("held", &openFix)

	eng.features.Store(&[]string{})
	r.reconnect()
	r.wantHeld("on an engine without the feature", nil)
	if r.app.sandbox != nil {
		t.Error("a snapshot of an earlier connection is still held")
	}
	r.wantReads("on an engine without the feature", 1)

	eng.features.Store(&[]string{sandboxFeature})
	r.reconnect()
	r.wantReads("on an engine with the feature again", 2)
	r.wantHeld("until the read is answered", nil)
}

// The first submit creates a conversation; on an engine without the feature it
// sends no read.
func TestSandboxFirstSubmitWithoutFeature(t *testing.T) {
	eng := newSandboxEngine(t)
	r := newSandboxRig(t, eng)
	r.app.openConversation("", nil)
	r.update(submitMsg{turnID: "t1", conversationID: "conv-9", sub: submission{input: "hi"}})
	r.wantReads("the first submit without the feature", 0)
	r.wantHeld("the first submit without the feature", nil)
}
