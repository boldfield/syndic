package tui

import (
	"context"
	"encoding/json"
	"errors"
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

// sandboxAsk is one conversation_sandbox request the engine received: a read,
// or a set when set is not nil.
type sandboxAsk struct {
	conv string
	set  *bool
}

// sandboxEngine answers hello, status and subscribe on a unix socket, with
// the features the test sets for the next connection, and records each
// conversation_sandbox request it receives. It answers such a request with
// the values set with reply (openFix by default), or refuses it busy while
// refuse is set. After the reply to subscribe it sends fillerEvents events of
// a kind the TUI does not know, so that every wait for the next event the
// App's commands make ends: the rig runs each command to its end before it
// looks at what was sent.
type sandboxEngine struct {
	socket    string
	features  atomic.Pointer[[]string]
	reply     atomic.Pointer[wire.ConversationSandboxReply] // the values of every reply but its conversation id
	refuse    atomic.Bool
	refuseSet atomic.Pointer[wire.Error]       // when set, the refusal of every set, reads being answered
	createID  atomic.Pointer[string]           // the id of the conversation the next conversation_create makes; nil is "conv-new"
	submit    atomic.Pointer[wire.SubmitReply] // the reply to a submit; nil admits a turn "t-wire" of the conversation named
	status    atomic.Pointer[wire.StatusReply] // the reply to status; nil is the empty reply

	mu      sync.Mutex
	asks    []sandboxAsk
	creates []wire.ConversationCreateRequest // every conversation_create received
	submits []wire.SubmitRequest             // every submit received, a retry included
	turns   map[string]wire.TurnReply        // the reply to a turn request, by turn id; an unknown turn is answered empty
	conns   []net.Conn                       // every connection accepted, closed at the test's end
	ended   bool                             // the test has ended: a connection accepted now is closed

	serving sync.WaitGroup // the accept loop and every connection's server
}

const fillerEvents = 1000

// reads is the conversation id of each read received, in order.
func (e *sandboxEngine) reads() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for _, a := range e.asks {
		if a.set == nil {
			out = append(out, a.conv)
		}
	}
	return out
}

// sets is each set received, in order: the conversation and the value.
func (e *sandboxEngine) sets() []sandboxAsk {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []sandboxAsk
	for _, a := range e.asks {
		if a.set != nil {
			out = append(out, a)
		}
	}
	return out
}

// created is every conversation_create received.
func (e *sandboxEngine) created() []wire.ConversationCreateRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.creates)
}

func newSandboxEngine(t *testing.T, features ...string) *sandboxEngine {
	t.Helper()
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "s.sock"))
	if err != nil {
		t.Fatal(err)
	}
	e := &sandboxEngine{socket: l.Addr().String()}
	e.features.Store(&features)
	e.reply.Store(&openFix)
	// At the test's end the listener and every connection accepted are
	// closed, and the test waits for each goroutine serving them to return.
	t.Cleanup(func() {
		_ = l.Close()
		e.mu.Lock()
		e.ended = true
		for _, c := range e.conns {
			_ = c.Close()
		}
		e.mu.Unlock()
		e.serving.Wait()
	})
	e.serving.Add(1)
	go func() {
		defer e.serving.Done()
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			e.mu.Lock()
			if e.ended {
				_ = c.Close()
			}
			e.conns = append(e.conns, c)
			e.mu.Unlock()
			e.serving.Add(1)
			go func() {
				defer e.serving.Done()
				e.serve(c)
			}()
		}
	}()
	return e
}

func (e *sandboxEngine) serve(c net.Conn) {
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
			body = wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-1", Features: append([]string{wire.FeatureTurns}, *e.features.Load()...)}
		case wire.RequestStatus:
			body = wire.StatusReply{}
			if p := e.status.Load(); p != nil {
				body = *p
			}
		case wire.RequestSubscribe:
			body = wire.SubscribeReply{OK: true, LiveFromSeq: 1}
		case wire.RequestSubmit:
			var req wire.SubmitRequest
			_ = json.Unmarshal(f.Body, &req)
			e.mu.Lock()
			e.submits = append(e.submits, req)
			e.mu.Unlock()
			rep := wire.SubmitReply{TurnID: "t-wire", ConversationID: sandboxConv}
			if req.ConversationID != nil {
				rep.ConversationID = *req.ConversationID
			}
			if p := e.submit.Load(); p != nil {
				rep = *p
			}
			body = rep
		case wire.RequestTurn:
			var req wire.TurnRequest
			_ = json.Unmarshal(f.Body, &req)
			e.mu.Lock()
			rep := e.turns[req.TurnID]
			e.mu.Unlock()
			body = rep
		case wire.RequestConversationSandbox:
			var req wire.ConversationSandboxRequest
			_ = json.Unmarshal(f.Body, &req)
			e.mu.Lock()
			e.asks = append(e.asks, sandboxAsk{conv: req.ID, set: req.OptOut})
			e.mu.Unlock()
			if e.refuse.Load() {
				refusal, _ := wire.NewError(f.ID, &wire.Error{Code: wire.ErrorCodeBusy})
				_ = w.Write(refusal)
				continue
			}
			if we := e.refuseSet.Load(); we != nil && req.OptOut != nil {
				refusal, _ := wire.NewError(f.ID, we)
				_ = w.Write(refusal)
				continue
			}
			rep := *e.reply.Load()
			rep.ConversationID = req.ID
			body = rep
		case wire.RequestConversationCreate:
			var req wire.ConversationCreateRequest
			_ = json.Unmarshal(f.Body, &req)
			e.mu.Lock()
			e.creates = append(e.creates, req)
			e.mu.Unlock()
			id := "conv-new"
			if p := e.createID.Load(); p != nil {
				id = *p
			}
			body = wire.ConversationCreateReply{ConversationID: id, Created: true}
		default:
			// Any other request the App's commands make is answered empty.
			body = struct{}{}
		}
		reply, _ := wire.NewReply(f.ID, body)
		_ = w.Write(reply)
		if f.Type == wire.RequestSubscribe {
			for i := range fillerEvents {
				_ = w.Write(wire.Frame{Type: "event", Kind: "sandbox_test_filler", Seq: int64(1000 + i), Body: json.RawMessage(`{}`)})
			}
		}
	}
}

// sandboxRig is an App with a conversation open, fed the messages the test
// chooses in the order it chooses.
type sandboxRig struct {
	t      *testing.T
	eng    *sandboxEngine
	app    *App
	last   []sandboxReplyMsg // the replies to the reads the last message sent, not yet handled
	others []tea.Msg         // every other message the last message's commands returned, not yet handled
}

const sandboxConv = "conv-1"

func newSandboxRig(t *testing.T, eng *sandboxEngine) *sandboxRig {
	t.Helper()
	return newSandboxRigWith(t, eng, WithConversation(sandboxConv, nil))
}

// newSandboxRigWith is newSandboxRig with the App's options chosen: with none,
// the App starts on no conversation, as it does without --conversation.
func newSandboxRigWith(t *testing.T, eng *sandboxEngine, opts ...Option) *sandboxRig {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	app := NewApp(ctx, eng.socket, opts...)
	// The present client, whichever connection made it, is closed at the
	// test's end; reconnect closed each earlier one.
	t.Cleanup(func() {
		cancel()
		if app.cl != nil {
			_ = app.cl.Close()
		}
	})
	app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	// The one-second tick of an open turn is not waited for: no test sleeps.
	app.tickRunning = true
	r := &sandboxRig{t: t, eng: eng, app: app}
	r.connect(connectFirst)
	return r
}

// run executes cmd and every command a batch holds, each on its own
// goroutine, and returns when every one of them has returned, with the
// replies of the reads among them. Every request the commands make has then
// been answered, so what the engine recorded is all that was sent.
func (r *sandboxRig) run(cmd tea.Cmd) []sandboxReplyMsg {
	r.t.Helper()
	out, others := r.runAll(cmd)
	r.others = others
	return out
}

// runAll is run, returning every other message the commands made as well.
func (r *sandboxRig) runAll(cmd tea.Cmd) ([]sandboxReplyMsg, []tea.Msg) {
	r.t.Helper()
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		out    []sandboxReplyMsg
		others []tea.Msg
	)
	var spawn func(tea.Cmd)
	spawn = func(c tea.Cmd) {
		if c == nil {
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch m := c().(type) {
			case sandboxReplyMsg:
				mu.Lock()
				out = append(out, m)
				mu.Unlock()
			case tea.BatchMsg:
				for _, x := range m {
					spawn(x)
				}
			case nil:
			default:
				mu.Lock()
				others = append(others, m)
				mu.Unlock()
			}
		}()
	}
	spawn(cmd)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		r.t.Fatal("the commands the App returned did not finish")
	}
	return out, others
}

// update hands msg to the App, runs the commands it returns, and keeps the
// replies of the reads they sent, unhandled, in r.last.
func (r *sandboxRig) update(msg tea.Msg) {
	r.t.Helper()
	_, cmd := r.app.Update(msg)
	r.last = r.run(cmd)
}

// connect makes a connection, as the App's own command does, and hands it to
// the App.
func (r *sandboxRig) connect(kind connectKind) {
	r.t.Helper()
	r.update(connectForTest(r.t, r.app, r.eng.socket, kind, 0))
}

// reconnect ends the present connection and makes another.
func (r *sandboxRig) reconnect() {
	r.t.Helper()
	r.update(finishConnect(r.t, r.app, r.app.reconnect()))
}

// one is the single reply of the reads the last message sent.
func (r *sandboxRig) one(what string) sandboxReplyMsg {
	r.t.Helper()
	if len(r.last) != 1 {
		r.t.Fatalf("%s: %d reads answered, want 1", what, len(r.last))
	}
	return r.last[0]
}

// set sends a set of the open conversation's opt-out on the present
// connection, as /sandbox on or off would, the engine answering it with f,
// and returns the reply or the refusal unhandled.
func (r *sandboxRig) set(optOut bool, f wire.ConversationSandboxReply) (wire.ConversationSandboxReply, error) {
	r.t.Helper()
	r.eng.reply.Store(&f)
	return r.app.cl.SetConversationSandbox(context.Background(), r.app.conversationID, optOut)
}

// takeSet hands a set's reply to the hook that takes it as a snapshot.
func (r *sandboxRig) takeSet(reply wire.ConversationSandboxReply) bool {
	return r.app.takeSandboxReply(r.app.cl, reply)
}

func (r *sandboxRig) handle(msg sandboxReplyMsg) { r.update(msg) }

func (r *sandboxRig) eventFrame(conv string, seq int64, optOut bool) eventMsg {
	body, _ := json.Marshal(wire.EvConversationSandboxChanged{ConversationID: conv, OptOut: optOut, Seq: seq})
	return eventMsg{gen: r.app.gen, frame: wire.Frame{Type: "event", Kind: wire.EventKindConversationSandboxChanged, Seq: seq, Body: body}}
}

func (r *sandboxRig) event(conv string, seq int64, optOut bool) {
	r.update(r.eventFrame(conv, seq, optOut))
}

// Fixtures whose values are all valid together (section 3) and that differ
// in every value from one another, so that a snapshot joined from two
// replies, or a value not taken from the reply, shows in what is held.
var (
	// openFix is a stored opt-out the roster no longer permits: not in force.
	openFix = wire.ConversationSandboxReply{OptOut: true, Seq: 1, Permitted: false, RosterSandbox: "required", NextTurn: "required"}
	// setFix is /sandbox on's reply: the opt-out removed, under a roster
	// whose every turn runs unconfined.
	setFix = wire.ConversationSandboxReply{OptOut: false, Seq: 2, Permitted: true, RosterSandbox: "none", NextTurn: "none"}
	// inForceFix is an opt-out another client set, in force.
	inForceFix = wire.ConversationSandboxReply{OptOut: true, Seq: 3, Permitted: true, RosterSandbox: "required", NextTurn: "none"}
)

// at is f with another seq.
func at(f wire.ConversationSandboxReply, seq int64) wire.ConversationSandboxReply {
	f.Seq = seq
	return f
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

// wantReads checks the reads the engine received, by the conversation each
// names.
func (r *sandboxRig) wantReads(what string, convs ...string) {
	r.t.Helper()
	if got := r.eng.reads(); !slices.Equal(got, convs) {
		r.t.Errorf("%s: reads sent %v, want %v", what, got, convs)
	}
}

// reads is n reads of the open conversation of the rig.
func reads(n int) []string { return slices.Repeat([]string{sandboxConv}, n) }

// permutations is every order of n steps.
func permutations(n int) [][]int {
	if n == 0 {
		return [][]int{{}}
	}
	var out [][]int
	for _, p := range permutations(n - 1) {
		for i := 0; i <= len(p); i++ {
			out = append(out, slices.Insert(slices.Clone(p), i, n-1))
		}
	}
	return out
}

func orderName(steps []string, order []int) string {
	name := ""
	for _, i := range order {
		name += steps[i] + "; "
	}
	return name
}

const sandboxFeature = wire.FeatureConversationSandbox

// A connection, a reconnect and an opening each send one read, naming the
// open conversation, and drop what was held.
func TestSandboxOpeningAndConnectionSendOneRead(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.wantReads("the connection", sandboxConv)
	r.wantHeld("before the reply", nil)
	r.handle(r.one("the connection"))
	r.wantHeld("after the reply", &openFix)
	r.wantReads("a reply sends nothing", sandboxConv)

	eng.reply.Store(&setFix)
	r.reconnect()
	r.wantReads("a reconnect", sandboxConv, sandboxConv)
	r.wantHeld("dropped at a connection", nil)
	r.handle(r.one("the reconnect"))
	r.wantHeld("the reconnect's read", &setFix)

	// An opening of another conversation sends one read, naming it.
	eng.reply.Store(&inForceFix)
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
	r.wantReads("an opening", sandboxConv, sandboxConv, "conv-2")
	r.wantHeld("dropped at an opening", nil)
	r.handle(r.one("the opening"))
	r.wantHeld("the opening's read", &inForceFix)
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
	r.wantReads("reconnect with none open", sandboxConv)

	// The first submit creates a conversation: an opening, and one read.
	r.app.tickRunning = true // the elapsed-time tick is not of this test
	eng.reply.Store(&setFix)
	r.update(submitMsg{turnID: "t1", conversationID: "conv-9", sub: submission{input: "hi"}})
	r.wantReads("the first submit", sandboxConv, "conv-9")
	r.wantHeld("before the first submit's read is answered", nil)
	r.handle(r.one("the first submit"))
	r.wantHeld("the first submit's read answered", &setFix)
	// Another submit of the same conversation sends none.
	r.update(submitMsg{turnID: "t2", conversationID: "conv-9", sub: submission{input: "again"}})
	r.wantReads("a later submit", sandboxConv, "conv-9")
	r.wantHeld("a later submit", &setFix)
}

// A snapshot of seq 0, of a conversation with no opt-out row, is a snapshot:
// the zero seq does not mean none held.
func TestSandboxSeqZeroIsHeld(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	none := wire.ConversationSandboxReply{OptOut: false, Seq: 0, Permitted: true, RosterSandbox: "required", NextTurn: "required"}
	eng.reply.Store(&none)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantHeld("a reply of seq 0", &none)
	// An event of seq 0 is not greater than the snapshot's.
	r.event(sandboxConv, 0, false)
	r.wantReads("an event of seq 0", sandboxConv)
	r.wantHeld("an event of seq 0", &none)
}

// /sandbox on's set sent while the opening read is unanswered: the opening
// read's reply (seq 1), the set's reply (seq 2) and the event (seq 2), handled
// in every order. The snapshot and the reads sent after each step are those
// the rule of seq gives, and the set's values are held at the end.
func TestSandboxOpeningSetAndEventInEveryOrder(t *testing.T) {
	steps := []string{"opening reply", "set reply", "event"}
	for _, order := range permutations(3) {
		t.Run(orderName(steps, order), func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			r := newSandboxRig(t, eng)
			opening := r.one("the connection")
			setReply, err := r.set(false, setFix) // the engine's state is now the set's: the event's read gives it too
			if err != nil {
				t.Fatal(err)
			}
			// The expected state is the rule of seq worked by hand.
			var held *wire.ConversationSandboxReply
			var floor int64
			n := 1
			var eventRead []sandboxReplyMsg
			for _, i := range order {
				switch i {
				case 0:
					r.handle(opening)
					if openFix.Seq >= floor {
						held, floor = &openFix, openFix.Seq
					}
				case 1:
					if !r.takeSet(setReply) {
						t.Error("the set's reply was not taken")
					}
					held, floor = &setFix, setFix.Seq
				case 2:
					if held == nil || held.Seq < 2 { // none held, or one older than the event
						n++
						held = nil
					}
					floor = max(floor, 2)
					r.event(sandboxConv, 2, false)
					eventRead = r.last
				}
				r.wantHeld("after the "+steps[i], held)
				r.wantReads("after the "+steps[i], reads(n)...)
			}
			if held == nil {
				r.handle(eventRead[0])
				r.wantReads("the event's read answered", reads(n)...)
			}
			r.wantHeld("end", &setFix)
		})
	}
}

// Carried from review: set reply (seq 2, the opt-out removed), opening reply
// (seq 1, the opt-out set and in force), event (seq 2), the snapshot and the
// status line asserted after each: no sandbox does not return between the
// stale reply and the event.
func TestSandboxSetThenOpeningReplyThenEvent(t *testing.T) {
	// Under a roster that sandboxes: the opening reply says the opt-out is in
	// force, the set's reply that it was removed.
	inForce := wire.ConversationSandboxReply{OptOut: true, Seq: 1, Permitted: true, RosterSandbox: "required", NextTurn: "none"}
	removed := wire.ConversationSandboxReply{OptOut: false, Seq: 2, Permitted: true, RosterSandbox: "required", NextTurn: "required"}
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&inForce)
	r := newSandboxRig(t, eng)
	opening := r.one("the connection")
	r.wantPhrase("the opening read not answered", phraseChecking)
	setReply, err := r.set(false, removed)
	if err != nil {
		t.Fatal(err)
	}
	r.takeSet(setReply)
	r.wantHeld("after the set's reply", &removed)
	r.wantPhrase("after the set's reply", "")
	r.handle(opening)
	r.wantHeld("after the opening reply", &removed)
	r.wantPhrase("between the stale reply and the event", "")
	r.wantReads("after the opening reply", sandboxConv)
	r.event(sandboxConv, 2, false)
	r.wantHeld("after the event", &removed)
	r.wantPhrase("after the event", "")
	r.wantReads("after the event, its seq equal to the snapshot's", sandboxConv)
}

// A newer event handled while a read is outstanding sends one more read; the
// first read's reply, of a lesser seq, is ignored and calls for no read.
func TestSandboxNewerEventWhileReadOutstanding(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	opening := r.one("the connection")
	eng.reply.Store(&setFix)
	r.event(sandboxConv, 2, false)
	r.wantReads("the newer event", sandboxConv, sandboxConv)
	eventRead := r.one("the newer event")
	r.handle(opening)
	r.wantHeld("the first read's reply, of a lesser seq", nil)
	r.wantReads("the first read's reply", sandboxConv, sandboxConv)
	r.handle(eventRead)
	r.wantHeld("the second read's reply", &setFix)
	r.wantReads("the second read's reply", sandboxConv, sandboxConv)
}

// An opening read and the operator's /sandbox off set both outstanding when a
// newer event is handled; the set is refused busy, the opening read's reply is
// ignored, and the read the event sent is answered and its values held: in
// every order of the three, what is held asserted after each.
func TestSandboxEventWhileOpeningReadAndSetOutstanding(t *testing.T) {
	steps := []string{"set refused busy", "opening reply", "event's read reply"}
	for _, order := range permutations(3) {
		t.Run(orderName(steps, order), func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			r := newSandboxRig(t, eng)
			opening := r.one("the connection")
			eng.refuse.Store(true)
			_, setErr := r.set(true, setFix) // /sandbox off
			var we *wire.Error
			if !errors.As(setErr, &we) || we.Code != wire.ErrorCodeBusy {
				t.Fatalf("the set was answered %v, want busy", setErr)
			}
			eng.refuse.Store(false)
			eng.reply.Store(&inForceFix) // another client's change
			r.event(sandboxConv, inForceFix.Seq, true)
			r.wantReads("the newer event", sandboxConv, sandboxConv)
			r.wantHeld("the newer event", nil)
			eventRead := r.one("the newer event")
			var held *wire.ConversationSandboxReply // none, until the event's read is answered
			for _, i := range order {
				switch i {
				case 0:
					// The refusal reaches the TUI as a reply that is no snapshot.
					r.handle(sandboxReplyMsg{cl: r.app.cl, err: setErr})
				case 1:
					r.handle(opening)
				case 2:
					r.handle(eventRead)
					held = &inForceFix
				}
				r.wantHeld("after the "+steps[i], held)
				r.wantReads("after the "+steps[i], sandboxConv, sandboxConv)
			}
			r.wantHeld("end", &inForceFix)
		})
	}
}

// A conversation opened again on the same connection while a read from its
// earlier opening is outstanding sends a new read, and the newest values are
// held whichever reply comes first; a reply below the floor already learned
// on the connection is not taken.
func TestSandboxReopenedWhileReadOutstanding(t *testing.T) {
	for _, newestFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "oldest first", true: "newest first"}[newestFirst], func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			r := newSandboxRig(t, eng)
			older := r.one("the first opening")
			eng.reply.Store(&setFix)
			r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: sandboxConv}})
			r.wantReads("the second opening", sandboxConv, sandboxConv)
			r.wantHeld("the second opening", nil)
			newer := r.one("the second opening")
			if newestFirst {
				r.handle(newer)
				r.wantHeld("the newest reply", &setFix)
				r.handle(older) // below the floor the newer reply set
				r.wantHeld("a reply below the floor", &setFix)
			} else {
				r.handle(older)
				r.wantHeld("the oldest reply", &openFix)
				r.handle(newer)
			}
			r.wantHeld("end", &setFix)
			r.wantReads("end", sandboxConv, sandboxConv)
		})
	}
}

// A read of a conversation that was left, answered after another was opened,
// is not held as the open conversation's snapshot.
func TestSandboxReplyOfConversationLeft(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	left := r.one("the opening of conv-1")
	eng.reply.Store(&setFix)
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
	r.wantReads("the opening of conv-2", sandboxConv, "conv-2")
	opened := r.one("the opening of conv-2")
	r.handle(left)
	r.wantHeld("conv-1's reply after conv-2 was opened", nil)
	r.handle(opened)
	r.wantHeld("conv-2's reply", &setFix)
	r.handle(left)
	r.wantHeld("conv-1's reply after conv-2's", &setFix)
	r.wantReads("end", sandboxConv, "conv-2")
}

// The opening read is refused by the engine: no snapshot, and the read is not
// sent again. A set sent while the read was outstanding, whose reply arrives
// after the refusal, is taken: the refusal does not discard it.
func TestSandboxRefusedReadIsNotSentAgain(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.refuse.Store(true)
	r := newSandboxRig(t, eng)
	refused := r.one("the connection")
	var we *wire.Error
	if !errors.As(refused.err, &we) || we.Code != wire.ErrorCodeBusy {
		t.Fatalf("the opening read was answered %v, want busy", refused.err)
	}
	eng.refuse.Store(false)
	// The set is sent and answered while the refusal is not yet handled.
	setReply, err := r.set(false, setFix)
	if err != nil {
		t.Fatal(err)
	}

	r.handle(refused)
	r.wantHeld("after the refusal", nil)
	r.wantReads("after the refusal", sandboxConv)

	if !r.takeSet(setReply) {
		t.Error("a set's reply after a refusal was not taken")
	}
	r.wantHeld("the set's reply", &setFix)
	r.wantReads("the set's reply", sandboxConv)
}

// A read whose connection ends gives no snapshot, changes nothing held, and
// is not sent again.
func TestSandboxEndedConnectionGivesNoSnapshot(t *testing.T) {
	r := newSandboxRig(t, newSandboxEngine(t, sandboxFeature))
	r.handle(r.one("the connection"))
	r.wantHeld("held", &openFix)
	cmd := r.app.readSandboxNow()
	_ = r.app.cl.Close()
	ended := r.run(cmd)
	if len(ended) != 1 || ended[0].err == nil {
		t.Fatalf("the read on an ended connection gave %+v, want an error", ended)
	}
	r.handle(ended[0])
	r.wantHeld("after the connection ended", &openFix)
	r.wantReads("after the connection ended", sandboxConv)
}

// After a refused read, each of the moments sends its one read, and /sandbox
// alone sends one at once.
func TestSandboxRefusedReadThenEachMomentReads(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.refuse.Store(true)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantReads("the refusal", sandboxConv)
	eng.refuse.Store(false)

	// A newer event, with none held, sends its read.
	r.event(sandboxConv, 1, true)
	r.wantReads("an event while none is held", sandboxConv, sandboxConv)
	r.handle(r.one("the event"))
	r.wantHeld("the event's read", &openFix)

	// /sandbox alone sends one at once, and drops nothing.
	eng.reply.Store(&setFix)
	got := r.run(r.app.readSandboxNow())
	r.wantHeld("a read sent now drops nothing", &openFix)
	r.wantReads("/sandbox alone", reads(3)...)
	if len(got) != 1 {
		t.Fatalf("/sandbox alone: %d reads answered", len(got))
	}
	r.handle(got[0])
	r.wantHeld("/sandbox alone answered", &setFix)
	r.wantReads("/sandbox alone answered", reads(3)...)
}

// A reply to a read of one connection, handled after a reconnect, is
// discarded whatever its seq, as is an event of that connection, and the new
// connection's read is taken, though the engine gives the same seq with other
// values.
func TestSandboxLateReplyAfterReconnect(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	late := r.one("the first connection") // seq 1
	lateEvent := r.eventFrame(sandboxConv, 5, true)
	sameSeq := at(setFix, 1)
	eng.reply.Store(&sameSeq)
	r.reconnect()
	r.wantReads("the reconnect", sandboxConv, sandboxConv)
	fresh := r.one("the reconnect")
	r.handle(late)
	r.wantHeld("the late reply", nil)
	r.update(lateEvent)
	r.wantReads("the late event", sandboxConv, sandboxConv)
	if _, seen := r.app.sandboxFloor[sandboxConv]; seen {
		t.Error("a late reply or event counted toward the floor of the new connection")
	}
	r.handle(fresh)
	r.wantHeld("the new connection's read", &sameSeq)
	// The late reply, handled again now that a snapshot of its seq is held,
	// still changes nothing.
	r.handle(late)
	r.wantHeld("the late reply after the new read", &sameSeq)
}

// The floor is of the connection: after a reconnect a lesser seq is taken.
func TestSandboxFloorDoesNotSurviveReconnect(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	high := at(openFix, 7)
	eng.reply.Store(&high)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the first connection"))
	r.wantHeld("the first connection's read", &high)
	eng.reply.Store(&setFix)
	r.reconnect()
	r.handle(r.one("the reconnect"))
	r.wantHeld("a lesser seq of the new engine", &setFix)
}

// Another client's change reaches the TUI as an event, with no request by the
// operator of this one; the event sends one read and the answer to it
// replaces what was held. A reply of a lesser seq handled after the event
// changes nothing.
func TestSandboxEventOfAnotherClient(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	opening := r.one("the connection")
	r.handle(opening)
	r.event(sandboxConv, openFix.Seq, true)
	r.wantReads("an event of the held seq", sandboxConv)
	r.wantHeld("an event of the held seq", &openFix)

	eng.reply.Store(&inForceFix)
	r.event(sandboxConv, inForceFix.Seq, true)
	r.wantReads("a greater seq", sandboxConv, sandboxConv)
	r.wantHeld("a greater seq drops the snapshot", nil)
	answer := r.one("the event")

	r.handle(opening)
	r.wantHeld("a lesser reply after the event", nil)
	r.wantReads("a lesser reply after the event", sandboxConv, sandboxConv)

	r.handle(answer)
	r.wantHeld("the answer to the event's read", &inForceFix)
	r.wantReads("the answer to the event's read", sandboxConv, sandboxConv)
}

// An event for a conversation that is not open counts toward its floor and
// sends no read.
func TestSandboxEventOfConversationNotOpen(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.event("conv-2", 5, true)
	r.wantReads("an event of another conversation", sandboxConv)
	below := at(setFix, 3)
	eng.reply.Store(&below)
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
	r.wantReads("the opening of conv-2", sandboxConv, "conv-2")
	r.handle(r.one("the opening of conv-2"))
	r.wantHeld("a reply below the floor an event set", nil)
	atFloor := at(inForceFix, 5)
	eng.reply.Store(&atFloor)
	r.handle(r.run(r.app.readSandboxNow())[0])
	r.wantHeld("a reply at the floor", &atFloor)
}

// On an engine without the feature no read is sent at a connection, an
// opening, an event, a reconnect or a first submit.
func TestSandboxWithoutFeature(t *testing.T) {
	eng := newSandboxEngine(t)
	r := newSandboxRig(t, eng)
	r.wantReads("a connection without the feature")
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
	r.wantReads("an opening without the feature")
	r.event("conv-2", 4, true)
	r.wantReads("an event without the feature")
	r.reconnect()
	r.wantReads("a reconnect without the feature")
	if r.app.readSandboxNow() != nil {
		t.Error("a read was made without the feature")
	}
	r.app.openConversation("", nil)
	r.app.tickRunning = true
	r.update(submitMsg{turnID: "t1", conversationID: "conv-9", sub: submission{input: "hi"}})
	r.wantReads("the first submit without the feature")
	r.wantHeld("without the feature", nil)
}

// A snapshot held, a reconnect to an engine without the feature, and another
// to one with it.
func TestSandboxSnapshotAcrossEngineWithoutFeature(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantHeld("held", &openFix)

	eng.features.Store(&[]string{})
	r.reconnect()
	r.wantHeld("on an engine without the feature", nil)
	if r.app.sandbox != nil {
		t.Error("a snapshot of an earlier connection is still held")
	}
	r.wantReads("on an engine without the feature", sandboxConv)

	eng.features.Store(&[]string{sandboxFeature})
	eng.reply.Store(&setFix)
	r.reconnect()
	r.wantReads("on an engine with the feature again", sandboxConv, sandboxConv)
	r.wantHeld("until the read is answered", nil)
	r.handle(r.one("the reconnect"))
	r.wantHeld("the read answered", &setFix)
}
