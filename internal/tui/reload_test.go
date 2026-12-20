package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// reloadEngine is a fake engine that answers hello, status, subscribe and
// reload as it is told to.
type reloadEngine struct {
	socket string

	mu          sync.Mutex
	hello       wire.HelloReply
	fileChanged bool
	reloadErr   *wire.Error // when set, a reload is refused with it
	reloadReply wire.ReloadAcceptedReply
	reloadSeen  []wire.ReloadRequest
	badRequest  bool          // an engine that predates the request
	statusErr   *wire.Error   // when set, a status is refused with it
	statusSeen  chan struct{} // when set, told of each status request
	statusHold  chan struct{} // when set, a status is answered only once it is closed
}

func newReloadEngine(t *testing.T) *reloadEngine {
	t.Helper()
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "e.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	e := &reloadEngine{socket: l.Addr().String(), hello: wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-1", State: "started"}}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go e.serve(c)
		}
	}()
	return e
}

func (e *reloadEngine) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	r, w := wire.NewReader(c), wire.NewWriter(c)
	for {
		f, err := r.Read()
		if err != nil {
			return
		}
		e.mu.Lock()
		var body any
		var refusal *wire.Error
		switch f.Type {
		case wire.RequestHello:
			body = e.hello
		case wire.RequestStatus:
			body = wire.StatusReply{RosterFileChanged: e.fileChanged}
			refusal = e.statusErr
			if e.statusSeen != nil {
				select {
				case e.statusSeen <- struct{}{}:
				default:
				}
			}
			if hold := e.statusHold; hold != nil {
				e.mu.Unlock()
				<-hold
				e.mu.Lock()
			}
		case wire.RequestSubscribe:
			body = wire.SubscribeReply{OK: true}
		case wire.RequestReload:
			var req wire.ReloadRequest
			_ = json.Unmarshal(f.Body, &req)
			e.reloadSeen = append(e.reloadSeen, req)
			switch {
			case e.badRequest:
				refusal = &wire.Error{Code: wire.ErrorCodeBadRequest}
			case e.reloadErr != nil:
				refusal = e.reloadErr
			default:
				body = e.reloadReply
			}
		default:
			e.mu.Unlock()
			return
		}
		e.mu.Unlock()
		var out wire.Frame
		if refusal != nil {
			out, _ = wire.NewError(f.ID, refusal)
		} else {
			out, _ = wire.NewReply(f.ID, body)
		}
		_ = w.Write(out)
	}
}

func (e *reloadEngine) set(f func(*reloadEngine)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f(e)
}

type reloadRig struct {
	t   *testing.T
	eng *reloadEngine
	app *App
}

func newReloadRig(t *testing.T) *reloadRig {
	t.Helper()
	r := &reloadRig{t: t, eng: newReloadEngine(t)}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r.app = NewApp(ctx, r.eng.socket)
	r.app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	r.connect(connectFirst)
	return r
}

// connect runs the App's own connect command for its current generation.
func (r *reloadRig) connect(kind connectKind) {
	r.t.Helper()
	cm, ok := connectCmd(r.app.ctx, r.app.gen, r.eng.socket, kind, r.app.state.LastSeq, r.app.hellos)().(connectedMsg)
	if !ok {
		r.t.Fatal("connect did not connect")
	}
	r.app.Update(cm)
	r.t.Cleanup(func() { _ = cm.cl.Close() })
}

// run sends a command line and delivers the outcome of its request.
func (r *reloadRig) run(line string) tea.Cmd {
	r.t.Helper()
	cmd := dispatch(r.app, line)
	if cmd == nil {
		return nil
	}
	_, next := r.app.Update(cmd())
	return next
}

func (r *reloadRig) view() string { return r.app.View() }

func (r *reloadRig) say() string { return r.app.refusal + "\n" + strings.Join(r.app.panel, "\n") }

func stoppingFrame(seq int64, runID, reloadID string) wire.Frame {
	b, _ := json.Marshal(wire.EvEngineStopping{RunID: runID, ReloadID: reloadID})
	return wire.Frame{Seq: seq, Kind: wire.EventKindEngineStopping, At: "2024-01-01T00:00:00Z", Body: b}
}

func startedFrame(seq int64, runID, reloadID string) wire.Frame {
	b, _ := json.Marshal(wire.EvEngineStarted{RunID: runID, ReloadID: reloadID})
	return wire.Frame{Seq: seq, Kind: wire.EventKindEngineStarted, At: "2024-01-01T00:00:00Z", Body: b}
}

func probingHello(reloadID string) wire.HelloReply {
	return wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-2", State: "probing", ReloadID: reloadID}
}

func startedHello(reloadID string) wire.HelloReply {
	return wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-2", State: "started", ReloadID: reloadID}
}

// frame delivers an event on the current connection.
func (r *reloadRig) frame(f wire.Frame) tea.Cmd {
	_, cmd := r.app.Update(eventMsg{gen: r.app.gen, frame: f})
	return cmd
}

// lose ends the current connection as a read error does.
func (r *reloadRig) lose() tea.Cmd {
	_, cmd := r.app.Update(eventMsg{gen: r.app.gen, err: errors.New("EOF")})
	return cmd
}

// deadline delivers the newest observation deadline.
func (r *reloadRig) deadline() tea.Cmd {
	_, cmd := r.app.Update(reloadDeadlineMsg{id: r.app.state.Reload.ID, seq: r.app.reloadDeadlineSeq})
	return cmd
}

// probeRead delivers the next probe tick and returns the read it starts, unrun.
func (r *reloadRig) probeRead() tea.Cmd {
	r.t.Helper()
	_, cmd := r.app.Update(reloadProbeMsg{id: r.app.state.Reload.ID, seq: r.app.reloadProbeSeq})
	if cmd == nil {
		r.t.Fatal("the probe tick read nothing")
	}
	return cmd
}

// probe delivers the next probe tick and the hello it reads.
func (r *reloadRig) probe() tea.Cmd {
	r.t.Helper()
	_, next := r.app.Update(r.probeRead()())
	return next
}

func TestReloadRefusedRosterInvalidShowsTheLinesInOrderAsSafeText(t *testing.T) {
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) {
		e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: []string{"zeta: first line", "alpha: \x1b[31mred\x1b[0m second"}}
	})
	r.run("/reload")
	v := r.view()
	first, second := strings.Index(v, "zeta: first line"), strings.Index(v, `alpha: \x1b[31mred\x1b[0m second`)
	if first < 0 || second < 0 || first > second {
		t.Fatalf("refusal lines missing or out of order (%d, %d):\n%s", first, second, v)
	}
	if strings.Contains(v, "\x1b[31m") {
		t.Fatal("the refusal line was not escaped")
	}
	if r.app.state.Reload.ID != "" {
		t.Fatal("a refused reload began a reload")
	}
	if strings.Contains(v, "engine: reloading") {
		t.Fatalf("a refusal changed the strip:\n%s", v)
	}
}

func TestReloadRefusalKeepsAllSixtyFourLinesInOrder(t *testing.T) {
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) {
		e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: []string{"older notice"}}
	})
	r.run("/reload")
	var lines []string
	for i := range 64 {
		lines = append(lines, fmt.Sprintf("line-%03d", i))
	}
	r.eng.set(func(e *reloadEngine) { e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: lines} })
	r.run("/reload")
	r.app.Update(tea.WindowSizeMsg{Width: 100, Height: 100})
	v := r.view()
	last := strings.Index(v, "older notice")
	for _, l := range lines {
		i := strings.Index(v, l)
		if i < 0 || i < last {
			t.Fatalf("%s missing or out of order:\n%s", l, v)
		}
		last = i
	}
}

func TestReloadRefusalMessages(t *testing.T) {
	cases := []struct {
		name string
		err  *wire.Error
		bad  bool
		want string
	}{
		{"busy turn", &wire.Error{Code: wire.ErrorCodeBusy, TurnID: strp("t1")}, false, "a turn is open; /reload force ends it incomplete"},
		{"busy delivery", &wire.Error{Code: wire.ErrorCodeBusy, Detail: strp(wire.BusyDetailDelivery)}, false, "a delivery is in flight; retry shortly, or /reload force"},
		{"busy apply", &wire.Error{Code: wire.ErrorCodeBusy, Detail: strp(wire.BusyDetailApply)}, false, "an apply is in progress; reload when it has finished"},
		{"engine without the request", nil, true, "this engine cannot reload; restart it by hand"},
		{"other error", &wire.Error{Code: wire.ErrorCodeReloadUnavailable, Detail: strp(wire.ReloadDetailNoExecutable)}, false, "reload_unavailable: no_executable"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newReloadRig(t)
			r.eng.set(func(e *reloadEngine) { e.reloadErr, e.badRequest = c.err, c.bad })
			r.run("/reload")
			if got := r.say(); !strings.Contains(got, c.want) {
				t.Fatalf("got %q, want %q", got, c.want)
			}
			if r.app.state.Reload.ID != "" {
				t.Fatal("a refusal began a reload")
			}
		})
	}
}

func TestReloadForceAndNoPrompt(t *testing.T) {
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) { e.reloadReply = wire.ReloadAcceptedReply{RunID: "run-1", ReloadID: "r1"} })
	r.run("/reload force")
	r.run("/reload")
	r.eng.mu.Lock()
	defer r.eng.mu.Unlock()
	if len(r.eng.reloadSeen) != 2 || !r.eng.reloadSeen[0].Force || r.eng.reloadSeen[1].Force {
		t.Fatalf("requests = %+v", r.eng.reloadSeen)
	}
	if r.app.confirm != nil || r.app.question != nil {
		t.Fatal("a prompt was opened")
	}
}

func TestReloadAcceptedShowsReloadingProbingThenClears(t *testing.T) {
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) { e.reloadReply = wire.ReloadAcceptedReply{RunID: "run-1", ReloadID: "r1"} })
	r.run("/reload")
	if !strings.Contains(r.view(), "engine: reloading") {
		t.Fatalf("no reloading banner:\n%s", r.view())
	}
	// The engine stops, then answers probing with the reload_id.
	r.frame(stoppingFrame(5, "run-1", "r1"))
	v := r.view()
	if !strings.Contains(v, "engine: reloading") || strings.Contains(v, "engine: reconnecting") {
		t.Fatalf("after the stop:\n%s", v)
	}
	r.eng.set(func(e *reloadEngine) { e.hello = probingHello("r1") })
	r.connect(connectResume)
	if v := r.view(); !strings.Contains(v, "engine: reloading (probing)") {
		t.Fatalf("no probing banner:\n%s", v)
	}
	// The new engine starts: the next read of its hello confirms the reload.
	r.eng.set(func(e *reloadEngine) { e.hello = startedHello("r1") })
	r.probe()
	if v := r.view(); strings.Contains(v, "engine: reload") || strings.Contains(v, "restart not confirmed") || strings.Contains(v, "reconnecting") {
		t.Fatalf("banner not cleared:\n%s", v)
	}
	if r.app.state.Reload.ID != "" {
		t.Fatal("reload state kept")
	}
}

func TestReloadConfirmedByHelloStarted(t *testing.T) {
	r := newReloadRig(t)
	r.frame(stoppingFrame(5, "run-1", "r1"))
	r.eng.set(func(e *reloadEngine) { e.hello = startedHello("r1") })
	r.connect(connectResume)
	if v := r.view(); strings.Contains(v, "engine: reload") {
		t.Fatalf("banner kept after confirmation:\n%s", v)
	}
}

func TestReloadAnotherStartEndsTheObservation(t *testing.T) {
	r := newReloadRig(t)
	r.frame(stoppingFrame(5, "run-1", "r1"))
	// The run that is ending still answers: the reload goes on.
	r.connect(connectResume)
	if v := r.view(); !strings.Contains(v, "engine: reloading") {
		t.Fatalf("the ending run ended the reload:\n%s", v)
	}
	r.lose()
	r.eng.set(func(e *reloadEngine) { e.hello = startedHello("") })
	r.connect(connectResume)
	if v := r.view(); strings.Contains(v, "engine: reload") || strings.Contains(v, "restart not confirmed") {
		t.Fatalf("another start shown as the reload:\n%s", v)
	}
}

func TestReloadSecondTUIShowsTheSameOnTheEvent(t *testing.T) {
	// This TUI sent no reload; it learns of it from the event alone.
	r := newReloadRig(t)
	if cmd := r.frame(stoppingFrame(5, "run-1", "r1")); cmd == nil {
		t.Fatal("no reconnect")
	}
	if v := r.view(); !strings.Contains(v, "engine: reloading") || strings.Contains(v, "engine: reconnecting") {
		t.Fatalf("second TUI:\n%s", v)
	}
	r.eng.set(func(e *reloadEngine) { e.hello = probingHello("r1") })
	r.connect(connectResume)
	if v := r.view(); !strings.Contains(v, "engine: reloading (probing)") {
		t.Fatalf("second TUI while probing:\n%s", v)
	}
	r.eng.set(func(e *reloadEngine) { e.hello = startedHello("r1") })
	r.probe()
	if v := r.view(); strings.Contains(v, "engine: reload") {
		t.Fatalf("second TUI after the start:\n%s", v)
	}
	// A stop with no reload_id is an ordinary stop.
	r2 := newReloadRig(t)
	r2.frame(stoppingFrame(5, "run-1", ""))
	if v := r2.view(); !strings.Contains(v, "engine: reconnecting") || strings.Contains(v, "engine: reloading") {
		t.Fatalf("ordinary stop:\n%s", v)
	}
}

func TestReloadNoEngineAfterTheDeadlineIsNotConfirmedAndKeepsTrying(t *testing.T) {
	r := newReloadRig(t)
	r.frame(stoppingFrame(5, "run-1", "r1"))
	if strings.Contains(r.view(), "restart not confirmed") {
		t.Fatal("not confirmed before the deadline")
	}
	r.deadline()
	if v := r.view(); !strings.Contains(v, "engine: restart not confirmed") || strings.Contains(v, "engine: reloading") {
		t.Fatalf("after the deadline:\n%s", v)
	}
	if r.app.state.ConnState != ConnStateReconnecting {
		t.Fatal("the TUI stopped trying")
	}
	// An engine that answers late is still the reload's.
	r.eng.set(func(e *reloadEngine) { e.hello = probingHello("r1") })
	r.connect(connectResume)
	if v := r.view(); !strings.Contains(v, "engine: reloading (probing)") || strings.Contains(v, "restart not confirmed") {
		t.Fatalf("late answer:\n%s", v)
	}
}

func TestReloadDeadlineIgnoredWhileAnEngineAnswers(t *testing.T) {
	r := newReloadRig(t)
	r.frame(stoppingFrame(5, "run-1", "r1"))
	r.eng.set(func(e *reloadEngine) { e.hello = probingHello("r1") })
	r.connect(connectResume)
	r.deadline()
	if v := r.view(); strings.Contains(v, "restart not confirmed") || !strings.Contains(v, "(probing)") {
		t.Fatalf("an answering engine reported as unconfirmed:\n%s", v)
	}
}

func TestReloadEngineStartedEventDoesNotConfirmWhileHelloProbes(t *testing.T) {
	r := newReloadRig(t)
	r.frame(stoppingFrame(5, "run-1", "r1"))
	r.eng.set(func(e *reloadEngine) { e.hello = probingHello("r1") })
	r.connect(connectResume)
	seq := r.app.reloadProbeSeq
	r.frame(startedFrame(9, "run-2", "r1"))
	if r.app.reloadProbeSeq == seq {
		t.Fatal("engine_started did not read the hello again")
	}
	if v := r.view(); !strings.Contains(v, "engine: reloading (probing)") {
		t.Fatalf("engine_started confirmed the reload:\n%s", v)
	}
	// The hello read on the event still says probing.
	r.probe()
	if v := r.view(); !strings.Contains(v, "engine: reloading (probing)") {
		t.Fatalf("probing across the event:\n%s", v)
	}
	// The start then fails: the connection ends and nothing answers.
	r.lose()
	r.deadline()
	if v := r.view(); !strings.Contains(v, "engine: restart not confirmed") {
		t.Fatalf("failed start after engine_started:\n%s", v)
	}
}

func TestReloadConfirmedWhenHelloTurnsStartedAfterTheEvent(t *testing.T) {
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) { e.fileChanged = true })
	r.lose()
	r.connect(connectResume)
	r.frame(stoppingFrame(5, "run-1", "r1"))
	r.eng.set(func(e *reloadEngine) { e.hello = probingHello("r1") })
	r.connect(connectResume)
	r.frame(startedFrame(9, "run-2", "r1"))
	r.probe()
	// The start passes its barrier with no further event.
	r.eng.set(func(e *reloadEngine) {
		e.hello = startedHello("r1")
		e.fileChanged = false
	})
	cl, gen := r.app.cl, r.app.gen
	next := r.probe()
	if v := r.view(); strings.Contains(v, "engine: reload") {
		t.Fatalf("a started hello did not clear the banner:\n%s", v)
	}
	if r.app.cl != cl || r.app.gen != gen {
		t.Fatal("reading the hello dropped the subscribed connection")
	}
	if r.app.state.Hello.State != "started" {
		t.Fatalf("hello state = %q", r.app.state.Hello.State)
	}
	// The status is asked again, and the file now matches the new manifest.
	// The request engine_started sent is still in flight, so another is sent
	// when its reply arrives.
	if next != nil || !r.app.statusDirty {
		t.Fatal("no status asked after the start")
	}
	_, next = r.app.Update(statusCmd(r.app.ctx, r.app.gen, r.app.cl)())
	if next == nil {
		t.Fatal("the status was not asked again")
	}
	r.app.Update(next())
	if v := r.view(); strings.Contains(v, "roster file changed") {
		t.Fatalf("roster banner kept after the start:\n%s", v)
	}
}

func TestReloadDeadlineDuringAProbeIsNotUnconfirmed(t *testing.T) {
	r := newReloadRig(t)
	r.frame(stoppingFrame(5, "run-1", "r1"))
	stale := r.app.reloadDeadlineSeq
	r.eng.set(func(e *reloadEngine) { e.hello = probingHello("r1") })
	r.connect(connectResume)
	read := r.probeRead()
	// The deadline arrives while the probe's read is in flight.
	r.app.Update(reloadDeadlineMsg{id: "r1", seq: stale})
	if v := r.view(); strings.Contains(v, "restart not confirmed") || !strings.Contains(v, "engine: reloading (probing)") {
		t.Fatalf("deadline during a probe:\n%s", v)
	}
	r.app.Update(read())
	if v := r.view(); strings.Contains(v, "restart not confirmed") || !strings.Contains(v, "engine: reloading (probing)") {
		t.Fatalf("after the probe:\n%s", v)
	}
}

func TestReloadEngineLostWhileProbingIsNotConfirmedAtTheDeadline(t *testing.T) {
	r := newReloadRig(t)
	r.frame(stoppingFrame(5, "run-1", "r1"))
	r.eng.set(func(e *reloadEngine) { e.hello = probingHello("r1") })
	r.connect(connectResume)
	read := r.probeRead()
	if r.lose() == nil {
		t.Fatal("no deadline armed after the loss")
	}
	if v := r.view(); strings.Contains(v, "(probing)") {
		t.Fatalf("probing kept after the loss:\n%s", v)
	}
	// A probe that answers after the loss says nothing of the lost engine.
	_, cmd := r.app.Update(read())
	if v := r.view(); strings.Contains(v, "(probing)") || cmd != nil {
		t.Fatalf("a late probe answer counted:\n%s", v)
	}
	r.deadline()
	if v := r.view(); !strings.Contains(v, "engine: restart not confirmed") {
		t.Fatalf("after the deadline:\n%s", v)
	}
	// An answer clears it; a later loss counts again from the loss.
	r.connect(connectResume)
	if v := r.view(); strings.Contains(v, "restart not confirmed") {
		t.Fatalf("an answer kept the unconfirmed banner:\n%s", v)
	}
	r.lose()
	r.deadline()
	if v := r.view(); !strings.Contains(v, "engine: restart not confirmed") {
		t.Fatalf("after the second loss:\n%s", v)
	}
}

// A hello answers whether or not the status and subscription that follow it
// succeed: v12 section 6 confirms a reload by the hello alone.
func TestReloadHelloAnswersWhenTheStatusFails(t *testing.T) {
	for name, tc := range map[string]struct {
		hello wire.HelloReply
		want  string // the reload line of the strip, or "" when it is cleared
	}{
		"probing": {probingHello("r1"), "engine: reloading (probing)"},
		"started": {startedHello("r1"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReloadRig(t)
			r.frame(stoppingFrame(5, "run-1", "r1"))
			r.eng.set(func(e *reloadEngine) {
				e.hello = tc.hello
				e.statusErr = &wire.Error{Code: wire.ErrorCodeInternal}
			})
			if _, _, _, _, err := connectOnce(r.app.ctx, r.eng.socket, connectResume, r.app.state.LastSeq, r.app.hellos); err == nil {
				t.Fatal("the status did not fail")
			}
			r.deadline()
			v := r.view()
			if strings.Contains(v, "restart not confirmed") {
				t.Fatalf("an engine that answered hello reported as unconfirmed:\n%s", v)
			}
			if tc.want == "" {
				if strings.Contains(v, "engine: reload") || r.app.state.Reload.ID != "" {
					t.Fatalf("a started hello did not confirm the reload:\n%s", v)
				}
				return
			}
			if !strings.Contains(v, tc.want) {
				t.Fatalf("want %q:\n%s", tc.want, v)
			}
			// The answer counts the time anew; with no answer after it, the
			// restart is not confirmed.
			r.deadline()
			if v := r.view(); !strings.Contains(v, "engine: restart not confirmed") || strings.Contains(v, "(probing)") {
				t.Fatalf("no answer after the probing hello:\n%s", v)
			}
		})
	}
}

// A hello received while the status that follows it is still awaited counts
// at the deadline, and is shown at once by the wait on hellos.
func TestReloadHelloAnswersWhileTheStatusIsAwaited(t *testing.T) {
	r := newReloadRig(t)
	r.frame(stoppingFrame(5, "run-1", "r1"))
	seen, hold := make(chan struct{}, 1), make(chan struct{})
	r.eng.set(func(e *reloadEngine) {
		e.hello = probingHello("r1")
		e.statusSeen, e.statusHold = seen, hold
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		if cl, _, _, _, err := connectOnce(r.app.ctx, r.eng.socket, connectResume, r.app.state.LastSeq, r.app.hellos); err == nil {
			_ = cl.Close()
		}
	}()
	t.Cleanup(func() { <-done })
	t.Cleanup(func() { close(hold) })
	<-seen
	r.app.Update(helloSeenMsg{})
	if v := r.view(); !strings.Contains(v, "engine: reloading (probing)") {
		t.Fatalf("the hello was not shown at once:\n%s", v)
	}
	r.deadline()
	if v := r.view(); !strings.Contains(v, "engine: restart not confirmed") {
		t.Fatalf("no answer since the hello:\n%s", v)
	}
}

// /resume while no connection is up is another attempt, not a loss: the time
// without an answer goes on counting from the loss.
func TestReloadResumeWhileDisconnectedKeepsTheDeadline(t *testing.T) {
	r := newReloadRig(t)
	r.frame(stoppingFrame(5, "run-1", "r1"))
	first := reloadDeadlineMsg{id: "r1", seq: r.app.reloadDeadlineSeq}
	dispatch(r.app, "/resume")
	dispatch(r.app, "/resume")
	r.app.Update(first)
	if v := r.view(); !strings.Contains(v, "engine: restart not confirmed") {
		t.Fatalf("/resume restarted the deadline:\n%s", v)
	}
}

func TestReloadAcceptedReplyAfterTheConnectionWasLost(t *testing.T) {
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) { e.reloadReply = wire.ReloadAcceptedReply{RunID: "run-1", ReloadID: "r1"} })
	reply := dispatch(r.app, "/reload")()
	r.lose()
	_, cmd := r.app.Update(reply)
	if cmd == nil {
		t.Fatal("no deadline armed")
	}
	if v := r.view(); !strings.Contains(v, "engine: reloading") || strings.Contains(v, "engine: reconnecting") {
		t.Fatalf("reload banner:\n%s", v)
	}
	r.deadline()
	if v := r.view(); !strings.Contains(v, "engine: restart not confirmed") {
		t.Fatalf("deadline banner:\n%s", v)
	}
	// A newer hello that already says started settles it, and the reply read
	// again does not begin it anew.
	r.eng.set(func(e *reloadEngine) { e.hello = startedHello("r1") })
	r.connect(connectResume)
	r.app.Update(reply)
	if v := r.view(); strings.Contains(v, "engine: reload") || strings.Contains(v, "restart not confirmed") {
		t.Fatalf("settled reload shown again:\n%s", v)
	}
}

// An accepted reply read late is reconciled with the hello a connection
// attempt received since the connection was lost, even when the status after
// it failed: a matching started hello confirms the reload (v12 sections 5 and
// 6), and a reload already confirmed is not begun again by the reply.
func TestReloadLateAcceptedReplyAfterAStartedHelloBeforeTheStatus(t *testing.T) {
	for _, lossBy := range []string{"readEOF", "stoppingEvent"} {
		t.Run(lossBy, func(t *testing.T) {
			r := newReloadRig(t)
			r.eng.set(func(e *reloadEngine) { e.reloadReply = wire.ReloadAcceptedReply{RunID: "run-1", ReloadID: "r1"} })
			reply := dispatch(r.app, "/reload")()
			if lossBy == "readEOF" {
				r.lose()
			} else {
				r.frame(stoppingFrame(5, "run-1", "r1"))
			}
			r.eng.set(func(e *reloadEngine) {
				e.hello = startedHello("r1")
				e.statusErr = &wire.Error{Code: wire.ErrorCodeInternal}
			})
			if _, _, _, _, err := connectOnce(r.app.ctx, r.eng.socket, connectResume, r.app.state.LastSeq, r.app.hellos); err == nil {
				t.Fatal("the status did not fail")
			}
			if lossBy == "stoppingEvent" {
				r.app.Update(helloSeenMsg{})
				if v := r.view(); strings.Contains(v, "engine: reload") || strings.Contains(v, "restart not confirmed") {
					t.Fatalf("the started hello did not confirm the reload:\n%s", v)
				}
			}
			r.app.Update(reply)
			r.app.Update(helloSeenMsg{})
			r.app.Update(reloadDeadlineMsg{id: "r1", seq: r.app.reloadDeadlineSeq})
			if v := r.view(); strings.Contains(v, "engine: reload") || strings.Contains(v, "restart not confirmed") || r.app.state.Reload.ID != "" {
				t.Fatalf("the late reply reopened a confirmed reload:\n%s", v)
			}
		})
	}
}

// The stop of a reload already confirmed, read again on a later connection,
// does not begin its observation anew.
func TestReloadStopOfASettledReloadReadAgain(t *testing.T) {
	r := newReloadRig(t)
	r.frame(stoppingFrame(5, "run-1", "r1"))
	r.eng.set(func(e *reloadEngine) { e.hello = startedHello("r1") })
	r.connect(connectResume)
	if r.app.state.Reload.ID != "" {
		t.Fatal("the started hello did not confirm the reload")
	}
	r.frame(stoppingFrame(5, "run-1", "r1"))
	if v := r.view(); strings.Contains(v, "engine: reload") || r.app.state.Reload.ID != "" {
		t.Fatalf("a settled reload begun again:\n%s", v)
	}
}

func TestRosterBannerTextAndClearsAfterReconnect(t *testing.T) {
	const banner = "roster file changed since start; /reload to apply"
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) { e.fileChanged = true })
	r.lose()
	r.connect(connectResume)
	if !strings.Contains(r.view(), banner) {
		t.Fatalf("no banner:\n%s", r.view())
	}
	// A reload ends with the file matching the new manifest.
	r.frame(stoppingFrame(5, "run-1", "r1"))
	r.eng.set(func(e *reloadEngine) {
		e.fileChanged = false
		e.hello = startedHello("r1")
	})
	r.connect(connectResume)
	if v := r.view(); strings.Contains(v, banner) || strings.Contains(v, "engine: reload") {
		t.Fatalf("banner kept:\n%s", v)
	}
}

func TestHelpListsReload(t *testing.T) {
	found := false
	for _, l := range commandHelp {
		if strings.HasPrefix(l, "/reload [force]") {
			found = true
		}
	}
	if !found {
		t.Fatal("/help does not list /reload")
	}
}

// rosterInvalid delivers a roster_invalid refusal with the lines.
func rosterInvalid(a *App, lines ...string) {
	a.Update(reloadReplyMsg{gen: a.gen, err: &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: lines}})
}

func refusalLines(prefix string, from, n int) []string {
	var out []string
	for i := from; i < from+n; i++ {
		out = append(out, fmt.Sprintf("%s %03d", prefix, i))
	}
	return out
}

func TestEngineNoticesStandBeforeLaterTurnsAndFollow(t *testing.T) {
	a := chatFollowApp(t)
	addTurn(a, "t1", 1, "approved", "question", "short")
	rosterInvalid(a, refusalLines("refusal", 0, 64)...)
	wantLastRow(t, a, "the refusal")
	addTurn(a, "t2", 2, "approved", "again", numbered("new answer", 40))
	wantLastRow(t, a, "the next turn")
	if w := strings.Join(window(a), "\n"); !strings.Contains(w, "new answer 39") {
		t.Fatalf("the next answer is not shown while following:\n%s", w)
	}
	all := ansi.Strip(strings.Join(a.layoutChat().lines, "\n"))
	short, first, last, again := strings.Index(all, "short"), strings.Index(all, "refusal 000"), strings.Index(all, "refusal 063"), strings.Index(all, "› again")
	if short < 0 || first < short || last < first || again < last {
		t.Fatalf("the notices are not between their turn and the next (%d %d %d %d):\n%s", short, first, last, again, all)
	}
}

func TestEngineNoticesStayWithTheirConversation(t *testing.T) {
	a := chatFollowApp(t)
	addTurn(a, "t1", 1, "approved", "question", "short")
	rosterInvalid(a, refusalLines("refusal", 0, 64)...)
	dispatch(a, "/new")
	a.state.Scope.add("t2")
	addTurn(a, "t2", 2, "approved", "again", numbered("new answer", 40))
	wantLastRow(t, a, "the new conversation's turn")
	if w := strings.Join(window(a), "\n"); !strings.Contains(w, "new answer 39") {
		t.Fatalf("the new conversation's answer is not shown:\n%s", w)
	}
	if all := ansi.Strip(strings.Join(a.layoutChat().lines, "\n")); strings.Contains(all, "refusal") {
		t.Fatalf("another conversation's notices are shown:\n%s", all)
	}
}

func TestEngineNoticesKeepTheAnchorAndCountAsOlderOnesGo(t *testing.T) {
	a := chatFollowApp(t)
	addTurn(a, "t1", 1, "approved", "question", "short")
	rosterInvalid(a, refusalLines("refusal", 0, maxEngineNotices)...)
	pressN(a, tea.KeyHome, 1)
	pressN(a, tea.KeyDown, 5)
	before, count := window(a)[0], newLines(t, a)
	if a.layoutChat().bottom || !strings.Contains(before, "refusal") {
		t.Fatalf("not away from the bottom on a notice: %q", before)
	}
	// One more refusal: the oldest notice goes, and the view does not move.
	rosterInvalid(a, "refusal new")
	if got := window(a)[0]; got != before {
		t.Fatalf("first row %q, want %q", got, before)
	}
	if got := newLines(t, a); got != count+1 {
		t.Fatalf("new lines = %d, want %d", got, count+1)
	}
	if all := ansi.Strip(strings.Join(a.layoutChat().lines, "\n")); strings.Contains(all, "refusal 000") {
		t.Fatal("the oldest notice was kept past the bound")
	}
}
