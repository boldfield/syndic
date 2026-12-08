package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// nameHooks are the server's two test seams for a change of name. A change
// is held just after it has passed the stopping test while hold is set, and
// its reply is kept from the client while withhold is set.
type nameHooks struct {
	mu       sync.Mutex
	hold     bool
	withhold bool
	changes  int // changes that passed the stopping test
	ids      map[string]bool
	passed   chan string
	release  chan struct{}
	finished chan string // a change carried through, the reply asked for
}

func newNameHooks() *nameHooks {
	return &nameHooks{ids: map[string]bool{}, passed: make(chan string, 8), release: make(chan struct{}), finished: make(chan string, 8)}
}

func (n *nameHooks) set(hold, withhold bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.hold, n.withhold = hold, withhold
}

func (n *nameHooks) changeCount() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.changes
}

func (n *nameHooks) options(o *server.Options) {
	o.AfterNameStoppingTest = func(id string) {
		n.mu.Lock()
		n.changes++
		n.ids[id] = true
		hold := n.hold
		n.mu.Unlock()
		if hold {
			n.passed <- id
			<-n.release
		}
	}
	o.WithholdNameReply = func(id string) bool {
		n.mu.Lock()
		change, w := n.ids[id], n.withhold
		delete(n.ids, id) // request ids repeat on a later connection
		n.mu.Unlock()
		if !change { // a read is answered, and is not waited for
			return false
		}
		n.finished <- id
		return w
	}
}

// serveNames serves eng on the paths' socket until the returned stop, with
// the seams of hooks when it is not nil.
func serveNames(t *testing.T, paths lockfile.Paths, eng server.Engine, h *enginetest.Harness, hooks *nameHooks) (stop func()) {
	t.Helper()
	opts := server.Options{Paths: paths, Engine: eng, Store: h.Store, Hub: h.Hub}
	if hooks != nil {
		hooks.options(&opts)
	}
	srv := server.New(opts)
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Serve(ctx); close(done) }()
	var once sync.Once
	stop = func() { once.Do(func() { cancel(); <-done; _ = srv.Close() }) }
	t.Cleanup(stop)
	return stop
}

// restarted is the engine of a restart: the one that stopped, answering as a
// running one. The stop having ended the first server, the TUI reconnects to
// a server of this.
type restarted struct{ server.Engine }

func (restarted) RefuseIfStopping() error   { return nil }
func (restarted) Stopping() <-chan struct{} { return nil }

// restart serves the engine that stopped, as a running one, on the socket.
func (r *nameRig) restart(hooks *nameHooks) *nameHooks {
	r.t.Helper()
	r.stop() // waits for the first server to end
	if hooks == nil {
		hooks = newNameHooks()
	}
	r.hooks = hooks
	r.stop = serveNames(r.t, r.paths, restarted{r.h.Engine}, r.h, hooks)
	return hooks
}

// nameRig is an App on a real engine whose server has the seams of a change
// of name, and which the test feeds its messages in the order it chooses: a
// new connection is kept back until the test lets the App handle it.
type nameRig struct {
	*convRig
	hooks *nameHooks
	stop  func()
	held  []connectedMsg
	reads int // replies to a read of a name the App has handled
	// connecting is set while connect waits: a new connection is then
	// handled at once, not kept.
	connecting bool
}

// stopsQuietly is an engine whose stop does not end its server: a connection
// stays open, and a change is refused stopping by a reply.
type stopsQuietly struct{ server.Engine }

func (stopsQuietly) Stopping() <-chan struct{} { return nil }

func startNameRig(t *testing.T) *nameRig {
	return startNameRigOn(t, func(e server.Engine) server.Engine { return e })
}

func startNameRigOn(t *testing.T, wrap func(server.Engine) server.Engine) *nameRig {
	t.Helper()
	scripts := map[string][]fake.Step{}
	for i := range 6 {
		scripts["author"] = append(scripts["author"], enginetest.Reply(fmt.Sprintf("answer %d", i+1)))
		scripts["reviewer"] = append(scripts["reviewer"], approve())
	}
	h := enginetest.New(t, enginetest.RosterTOML, scripts)
	paths := newPaths(t)
	hooks := newNameHooks()
	stop := serveNames(t, paths, wrap(h.Engine), h, hooks)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	rec := &engineRig{}
	d := &driver{t: t, app: NewApp(ctx, paths.Socket, WithWorkDir("/ws/here"), WithConversation("", nil), WithSubmitObserver(rec.record)), msgs: make(chan tea.Msg, 1024)}
	d.app.Update(resizeMsg(240, 24))
	d.run(d.app.Init())
	d.until("connected", func(string) bool { return d.app.state.ConnState == ConnStateConnected && d.strip() != "" })
	return &nameRig{convRig: &convRig{driver: d, rec: rec, h: h, paths: paths}, hooks: hooks, stop: stop}
}

// open makes a conversation, named prior when that is not empty, and opens it.
func (r *nameRig) open(prior string) string {
	r.t.Helper()
	var id string
	if prior == "" {
		id = openedConversation(r.t, r.convRig, "hello")
	} else {
		id = namedElsewhere(r.t, r.convRig, "hello", prior)
		r.typeLine("/switch " + id[:8])
		wantNameOnLine(r.convRig, id, prior)
	}
	r.reads = 0
	r.hooks.mu.Lock()
	r.hooks.changes = 0 // the naming above passed the stopping test as well
	r.hooks.mu.Unlock()
	for len(r.hooks.finished) > 0 {
		<-r.hooks.finished
	}
	return id
}

// pump hands the App the messages that arrive until cond holds; a new
// connection is kept in r.held, to be handled by connect, unless connect is
// waiting.
func (r *nameRig) pump(what string, cond func() bool) {
	r.t.Helper()
	deadline := time.After(40 * time.Second)
	for !cond() {
		select {
		case m := <-r.msgs:
			switch m := m.(type) {
			case connectedMsg:
				if !r.connecting {
					r.held = append(r.held, m)
					continue
				}
				// The connection handled had ended: a connection made before
				// a restart is to the server that stopped. Its reads are made
				// again on this one.
				r.reads = 0
			case conversationNameMsg:
				r.reads++
			}
			r.send(m)
		case <-deadline:
			r.t.Fatalf("timed out waiting for %s; view:\n%s", what, r.app.View())
		}
	}
}

// waitHeld waits for the App's new connection.
func (r *nameRig) waitHeld() {
	r.t.Helper()
	r.pump("a new connection", func() bool { return len(r.held) > 0 })
}

// connect lets the App handle the connections it made, and waits for the
// replies of wantReads reads of a name on a connection that stays up.
func (r *nameRig) connect(wantReads int) {
	r.t.Helper()
	held := r.held
	r.held = nil
	for _, m := range held {
		r.send(m)
	}
	r.connecting = true
	defer func() { r.connecting = false }()
	r.pump("the reads of the name", func() bool { return r.reads >= wantReads && r.app.state.ConnState == ConnStateConnected })
}

// enter types the line and presses Enter, and returns where the message of
// the command it started will arrive, as the Program would run it.
func (r *nameRig) enter(line string) <-chan tea.Msg {
	r.t.Helper()
	r.app.input.SetValue(line)
	_, cmd := r.app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		r.t.Fatalf("%q made no request", line)
	}
	out := make(chan tea.Msg, 1)
	go func() { out <- cmd() }()
	return out
}

// complete hands the App the completion of a command, once it has one.
func (r *nameRig) complete(ch <-chan tea.Msg) (nameReplyMsg, tea.Cmd) {
	r.t.Helper()
	select {
	case m := <-ch:
		reply, ok := m.(nameReplyMsg)
		if !ok {
			r.t.Fatalf("completion %#v", m)
		}
		_, cmd := r.app.Update(reply)
		return reply, cmd
	case <-time.After(40 * time.Second):
		r.t.Fatal("the command never completed")
		return nameReplyMsg{}, nil
	}
}

func (r *nameRig) holdNextChange(withhold bool) {
	r.hooks.set(true, withhold)
}

func (r *nameRig) lineOf() string { return conversationLine(r.app) }

func (r *nameRig) screen() string { return ansi.Strip(r.app.View()) }

func (r *nameRig) wantSaid(parts ...string) {
	r.t.Helper()
	got := r.screen()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			r.t.Fatalf("the screen does not say %q:\n%s", p, got)
		}
	}
}

func (r *nameRig) wantNotSaid(parts ...string) {
	r.t.Helper()
	got := r.screen()
	for _, p := range parts {
		if strings.Contains(got, p) {
			r.t.Fatalf("the screen says %q:\n%s", p, got)
		}
	}
}

// stopEngine begins the engine's stop.
func (r *nameRig) stopEngine() {
	r.t.Helper()
	if err := r.h.Engine.Stop(context.Background()); err != nil {
		r.t.Fatal(err)
	}
}

// reconnecting hands the App messages until it has begun to reconnect.
func (r *nameRig) reconnecting() {
	r.t.Helper()
	r.pump("the App to begin to reconnect", func() bool { return r.app.state.ConnState == ConnStateReconnecting })
}

const (
	notKnown      = "not known whether the name was changed"
	mayTakeEffect = "the change may still take effect"
)

func wantOutcome(t *testing.T, msg nameReplyMsg, want client.Outcome) {
	t.Helper()
	if got := client.OutcomeOf(msg.err); got != want {
		t.Fatalf("the library reported %v (%v), want %v", got, msg.err, want)
	}
}

// A valid change is held just after it has passed the stopping test while the
// engine begins to stop, and its reply is kept until the old connection has
// ended. The App handles the stopping event first, then the completion; after
// reconnecting it reads the name, made after the row was written.
func TestNameHeldChangeWhileTheEngineStopsIsNotKnownThenRead(t *testing.T) {
	for _, completionFirst := range []bool{false, true} {
		name := "stopping event first"
		if completionFirst {
			name = "completion first"
		}
		t.Run(name, func(t *testing.T) {
			r := startNameRig(t)
			id := r.open("")
			r.holdNextChange(true)
			done := r.enter("/name Held")
			<-r.hooks.passed
			r.stopEngine()
			if !completionFirst {
				r.reconnecting()
			}
			r.hooks.release <- struct{}{}
			<-r.hooks.finished // the row is written, the reply kept from the client
			hooks := r.hooks
			r.restart(nil)
			reply, cmd := r.complete(done)
			wantOutcome(t, reply, client.OutcomeNoReply)
			if cmd != nil {
				t.Fatalf("the completion made a command")
			}
			r.wantSaid(notKnown, mayTakeEffect)
			r.wantNotSaid("is now named")
			if completionFirst {
				r.reconnecting()
			}
			if got := storedName(t, r.convRig, id); got != "Held" {
				t.Fatalf("stored %q: the held change was not carried out", got)
			}
			r.waitHeld()
			r.connect(1)
			wantNameOnLine(r.convRig, id, "Held")
			if hooks.changeCount() != 1 || r.hooks.changeCount() != 0 {
				t.Fatalf("%d changes reached the engine, then %d: want the one, once", hooks.changeCount(), r.hooks.changeCount())
			}
		})
	}
}

// A change held after the stopping test and then refused by a later rule, an
// invalid name, with its refusal kept from the client: no row is added, the
// App says the outcome is not known, and after reconnecting shows the name as
// it was, or none.
func TestNameHeldChangeRefusedLaterWhileTheEngineStopsIsNotKnownThenRead(t *testing.T) {
	for _, prior := range []string{"", "Before"} {
		t.Run("prior="+prior, func(t *testing.T) {
			r := startNameRig(t)
			id := r.open(prior)
			line := r.lineOf()
			r.holdNextChange(true)
			done := r.enter("/name abc\n")
			<-r.hooks.passed
			r.stopEngine()
			r.reconnecting()
			r.hooks.release <- struct{}{}
			<-r.hooks.finished // refused by the name's rule, the refusal kept
			hooks := r.hooks
			r.restart(nil)
			reply, cmd := r.complete(done)
			wantOutcome(t, reply, client.OutcomeNoReply)
			if cmd != nil {
				t.Fatalf("the completion made a command")
			}
			r.wantSaid(notKnown, mayTakeEffect)
			want := prior
			if want == "" {
				want = "<none>"
			}
			if got := storedName(t, r.convRig, id); got != want {
				t.Fatalf("stored %q, want %q: a row was added", got, want)
			}
			r.waitHeld()
			r.connect(1)
			if got := r.lineOf(); got != line {
				t.Fatalf("the conversation line is %q, was %q", got, line)
			}
			if hooks.changeCount() != 1 || r.hooks.changeCount() != 0 {
				t.Fatalf("%d changes reached the engine, then %d: want the one, once", hooks.changeCount(), r.hooks.changeCount())
			}
		})
	}
}

// A change refused stopping by a reply the client receives is reported as that
// refusal, not as an outcome that is not known, and no row exists.
func TestNameChangeRefusedStoppingByAReplyIsThatRefusal(t *testing.T) {
	r := startNameRigOn(t, func(e server.Engine) server.Engine { return stopsQuietly{e} })
	id := r.open("")
	r.stopEngine()
	reply, cmd := r.complete(r.enter("/name Refused"))
	wantOutcome(t, reply, client.OutcomeReply)
	var refusal *wire.Error
	if !errors.As(reply.err, &refusal) || refusal.Code != wire.ErrorCodeStopping {
		t.Fatalf("error %v, want the stopping refusal", reply.err)
	}
	if cmd != nil || len(r.app.nameUnknown) != 0 {
		t.Fatalf("a refusal was handled as no answer: %v, %v", cmd, r.app.nameUnknown)
	}
	r.wantSaid("stopping")
	r.wantNotSaid("not known")
	if got := storedName(t, r.convRig, id); got != "<none>" {
		t.Fatalf("stored %q: a row exists", got)
	}
}

// lateCompletion starts a change that is answered at once, keeps its
// completion from the App until the engine's stopping event has made it
// reconnect, then hands it over.
func lateCompletion(t *testing.T, r *nameRig, line string) (reply nameReplyMsg, cmd tea.Cmd) {
	t.Helper()
	r.hooks.set(false, false)
	ch := r.enter(line)
	var m tea.Msg
	select {
	case m = <-ch:
	case <-time.After(40 * time.Second):
		t.Fatal("the change was never answered")
	}
	r.stopEngine()
	r.reconnecting()
	r.restart(nil)
	_, cmd = r.app.Update(m)
	return m.(nameReplyMsg), cmd
}

// A success reply the client matched, whose completion reaches the App only
// after the stopping event made it reconnect, is that success: shown by the
// rule for id and seq, never reported as not known, and no read is made on
// its account; the reopening's read still is.
func TestNameSuccessHandledAfterTheStoppingEventIsThatSuccess(t *testing.T) {
	r := startNameRig(t)
	id := r.open("")
	reply, cmd := lateCompletion(t, r, "/name Matched")
	if reply.err != nil {
		t.Fatalf("error %v", reply.err)
	}
	if cmd != nil || len(r.app.nameUnknown) != 0 {
		t.Fatalf("a read was made on its account: %v, %v", cmd, r.app.nameUnknown)
	}
	r.wantSaid("is now named Matched")
	r.wantNotSaid("not known")
	wantNameOnLine(r.convRig, id, "Matched")
	r.waitHeld()
	r.connect(1)
	r.wantNotSaid("not known")
	wantNameOnLine(r.convRig, id, "Matched")
	if r.hooks.changeCount() != 0 {
		t.Fatalf("the change was sent again")
	}
}

// The same for a refusal that answered the change.
func TestNameRefusalHandledAfterTheStoppingEventIsThatRefusal(t *testing.T) {
	r := startNameRig(t)
	id := r.open("")
	line := r.lineOf()
	reply, cmd := lateCompletion(t, r, "/name abc\n")
	wantOutcome(t, reply, client.OutcomeReply)
	if cmd != nil || len(r.app.nameUnknown) != 0 {
		t.Fatalf("a read was made on its account: %v, %v", cmd, r.app.nameUnknown)
	}
	r.wantSaid("invalid_name")
	r.wantNotSaid("not known")
	r.waitHeld()
	r.connect(1)
	if got := r.lineOf(); got != line {
		t.Fatalf("the conversation line is %q, was %q", got, line)
	}
	if got := storedName(t, r.convRig, id); got != "<none>" {
		t.Fatalf("stored %q", got)
	}
}

// The `stopping` refusal itself, matched and handled only after the stopping
// event made the App reconnect.
func TestNameStoppingRefusalHandledAfterTheStoppingEventIsThatRefusal(t *testing.T) {
	r := startNameRigOn(t, func(e server.Engine) server.Engine { return stopsQuietly{e} })
	r.open("")
	r.stopEngine()
	ch := r.enter("/name Refused")
	m := <-ch
	r.reconnecting()
	_, cmd := r.app.Update(m)
	if cmd != nil || len(r.app.nameUnknown) != 0 {
		t.Fatalf("a read was made on its account: %v, %v", cmd, r.app.nameUnknown)
	}
	r.wantSaid("stopping")
	r.wantNotSaid("not known")
}

// An ordinary disconnect with a change held after admission: the App
// reconnects and its read is answered before the engine carries the change
// out; the change is then carried out. The notice said the change may still
// take effect, the change was not sent again, and the next read shows it.
func TestNameChangeHeldAcrossADisconnectIsReadAgainAfterItIsCarriedOut(t *testing.T) {
	r := startNameRig(t)
	id := r.open("")
	r.holdNextChange(false)
	done := r.enter("/name Late")
	<-r.hooks.passed
	_ = r.app.cl.Close() // an ordinary disconnect: the engine is not stopping
	r.reconnecting()
	r.waitHeld()
	reply, cmd := r.complete(done)
	wantOutcome(t, reply, client.OutcomeNoReply)
	if cmd != nil {
		t.Fatalf("the completion made a command")
	}
	r.wantSaid(notKnown, mayTakeEffect)
	r.connect(1) // answered while the change is held: the name is none
	if got := r.lineOf(); strings.Contains(got, "Late") {
		t.Fatalf("the name shown before the change was carried out: %q", got)
	}
	r.hooks.release <- struct{}{}
	<-r.hooks.finished
	r.complete(r.enter("/name"))
	r.wantSaid("is named Late")
	wantNameOnLine(r.convRig, id, "Late")
	if r.hooks.changeCount() != 1 {
		t.Fatalf("%d changes reached the engine, want the one", r.hooks.changeCount())
	}
}

// With the operator in another conversation by then, nothing of this is
// drawn on that conversation's line.
func TestNameChangeHeldAcrossADisconnectDrawsNothingOnAnotherConversation(t *testing.T) {
	r := startNameRig(t)
	id := r.open("")
	other := submitElsewhere(t, r.convRig, "/ws/here", "other")
	r.holdNextChange(false)
	done := r.enter("/name Late")
	<-r.hooks.passed
	r.typeLine("/switch " + other[:8])
	r.pump("the other conversation", func() bool { return r.app.conversationID == other })
	_ = r.app.cl.Close()
	r.reconnecting()
	r.waitHeld()
	r.complete(done)
	r.connect(2) // the reopening's read, and the read of the conversation the change was for
	r.hooks.release <- struct{}{}
	<-r.hooks.finished
	line := r.lineOf()
	if !strings.Contains(line, "conversation "+other[:8]) || strings.Contains(line, "Late") {
		t.Fatalf("the conversation line is %q", line)
	}
	r.typeLine("/switch " + id[:8])
	wantNameOnLine(r.convRig, id, "Late")
}

// The App reconnects, after a change with no answer, to an engine whose hello
// lacks conversation_names: it sends no read, says it could not read the
// name, does not send the change again, and the name on the conversation line
// stays.
func TestNameChangeWithNoAnswerThenAnEngineWithoutTheFeature(t *testing.T) {
	r := startNameRig(t)
	id := r.open("Kept")
	r.holdNextChange(true)
	done := r.enter("/name Changed")
	<-r.hooks.passed
	_ = r.app.cl.Close()
	r.hooks.release <- struct{}{}
	<-r.hooks.finished
	r.stop()
	next := newNameHooks()
	serveNames(t, r.paths, noFeaturesEngine{r.h.Engine}, r.h, next)
	r.reconnecting()
	r.waitHeld()
	r.complete(done)
	r.wantSaid(notKnown)
	r.connect(0)
	r.wantSaid("could not read the name", "could not be refreshed")
	if got := r.lineOf(); !strings.Contains(got, "conversation "+id[:8]+" Kept,") {
		t.Fatalf("the conversation line is %q", got)
	}
	if next.changeCount() != 0 || r.reads != 0 {
		t.Fatalf("%d changes sent again, %d reads", next.changeCount(), r.reads)
	}
}

// A change given up before it was sent changed nothing, and is said so.
func TestNameChangeNeverSentIsNotAnUnknownOutcome(t *testing.T) {
	r := startNameRig(t)
	id := r.open("")
	r.app.input.SetValue("/name Never")
	_, cmd := r.app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	r.app.cancel() // the App gave the change up before it was sent
	reply, cmd := r.complete(func() <-chan tea.Msg { c := make(chan tea.Msg, 1); c <- cmd(); return c }())
	wantOutcome(t, reply, client.OutcomeNeverSent)
	if cmd != nil || len(r.app.nameUnknown) != 0 {
		t.Fatalf("handled as no answer: %v, %v", cmd, r.app.nameUnknown)
	}
	r.wantSaid("nothing was changed")
	r.wantNotSaid("not known")
	if got := storedName(t, r.convRig, id); got != "<none>" || r.hooks.changeCount() != 0 {
		t.Fatalf("stored %q after %d changes", got, r.hooks.changeCount())
	}
}

// A change the App gave up after it may have been sent is not known: it is
// not dropped and not sent again, and its name is read once connected again.
func TestNameChangeGivenUpAfterItMayHaveBeenSentIsNotKnown(t *testing.T) {
	r := startNameRig(t)
	id := r.open("")
	r.holdNextChange(false)
	done := r.enter("/name Maybe")
	<-r.hooks.passed
	r.app.cancel()
	reply, cmd := r.complete(done)
	wantOutcome(t, reply, client.OutcomePossiblySent)
	if cmd != nil {
		t.Fatalf("the completion made a command")
	}
	r.wantSaid(notKnown, mayTakeEffect)
	r.hooks.release <- struct{}{}
	<-r.hooks.finished
	r.app.ctx, r.app.cancel = context.WithCancel(context.Background())
	_ = r.app.cl.Close() // the read the cancelled context ended may be an event; end the connection
	r.pump("the App to reconnect", func() bool { return len(r.held) > 0 })
	r.connect(1)
	wantNameOnLine(r.convRig, id, "Maybe")
	if r.hooks.changeCount() != 1 {
		t.Fatalf("%d changes reached the engine, want the one", r.hooks.changeCount())
	}
}
