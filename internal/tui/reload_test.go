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
	badRequest  bool // an engine that predates the request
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
	cm, ok := connectCmd(r.app.ctx, r.app.gen, r.eng.socket, kind, r.app.state.LastSeq)().(connectedMsg)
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
	r.app.Update(eventMsg{gen: r.app.gen, frame: stoppingFrame(5, "run-1", "r1")})
	v := r.view()
	if !strings.Contains(v, "engine: reloading") || strings.Contains(v, "engine: reconnecting") {
		t.Fatalf("after the stop:\n%s", v)
	}
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-2", State: "probing", ReloadID: "r1"}
	})
	r.connect(connectResume)
	if v := r.view(); !strings.Contains(v, "engine: reloading (probing)") {
		t.Fatalf("no probing banner:\n%s", v)
	}
	// The new engine starts: the event asks again, and the hello confirms.
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-2", State: "started", ReloadID: "r1"}
	})
	r.app.Update(eventMsg{gen: r.app.gen, frame: startedFrame(9, "run-2", "r1")})
	r.connect(connectResume)
	if v := r.view(); strings.Contains(v, "engine: reload") || strings.Contains(v, "restart not confirmed") {
		t.Fatalf("banner not cleared:\n%s", v)
	}
	if r.app.state.Reload.ID != "" {
		t.Fatal("reload state kept")
	}
}

func TestReloadConfirmedByHelloStarted(t *testing.T) {
	r := newReloadRig(t)
	r.app.Update(eventMsg{gen: r.app.gen, frame: stoppingFrame(5, "run-1", "r1")})
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-2", State: "started", ReloadID: "r1"}
	})
	r.connect(connectResume)
	if v := r.view(); strings.Contains(v, "engine: reload") {
		t.Fatalf("banner kept after confirmation:\n%s", v)
	}
}

func TestReloadSecondTUIShowsTheSameOnTheEvent(t *testing.T) {
	// This TUI sent no reload; it learns of it from the event alone.
	r := newReloadRig(t)
	_, cmd := r.app.Update(eventMsg{gen: r.app.gen, frame: stoppingFrame(5, "run-1", "r1")})
	if cmd == nil {
		t.Fatal("no reconnect")
	}
	if v := r.view(); !strings.Contains(v, "engine: reloading") || strings.Contains(v, "engine: reconnecting") {
		t.Fatalf("second TUI:\n%s", v)
	}
	// A stop with no reload_id is an ordinary stop.
	r2 := newReloadRig(t)
	r2.app.Update(eventMsg{gen: r2.app.gen, frame: stoppingFrame(5, "run-1", "")})
	if v := r2.view(); !strings.Contains(v, "engine: reconnecting") || strings.Contains(v, "engine: reloading") {
		t.Fatalf("ordinary stop:\n%s", v)
	}
}

func TestReloadNoEngineAfterTheDeadlineIsNotConfirmedAndKeepsTrying(t *testing.T) {
	r := newReloadRig(t)
	r.app.Update(eventMsg{gen: r.app.gen, frame: stoppingFrame(5, "run-1", "r1")})
	if strings.Contains(r.view(), "restart not confirmed") {
		t.Fatal("not confirmed before the deadline")
	}
	r.app.Update(reloadDeadlineMsg{id: "r1", seq: r.app.reloadDeadlineSeq})
	if v := r.view(); !strings.Contains(v, "engine: restart not confirmed") || strings.Contains(v, "engine: reloading") {
		t.Fatalf("after the deadline:\n%s", v)
	}
	if r.app.state.ConnState != ConnStateReconnecting {
		t.Fatal("the TUI stopped trying")
	}
	// An engine that answers late still ends the reload.
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-2", State: "probing", ReloadID: "r1"}
	})
	r.connect(connectResume)
	if v := r.view(); !strings.Contains(v, "engine: reloading (probing)") || strings.Contains(v, "restart not confirmed") {
		t.Fatalf("late answer:\n%s", v)
	}
}

func TestReloadDeadlineIgnoredOnceAnEngineAnswered(t *testing.T) {
	r := newReloadRig(t)
	r.app.Update(eventMsg{gen: r.app.gen, frame: stoppingFrame(5, "run-1", "r1")})
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-2", State: "probing", ReloadID: "r1"}
	})
	r.connect(connectResume)
	r.app.Update(reloadDeadlineMsg{id: "r1", seq: r.app.reloadDeadlineSeq})
	if v := r.view(); strings.Contains(v, "restart not confirmed") {
		t.Fatalf("an answering engine reported as unconfirmed:\n%s", v)
	}
}

func TestRosterBannerTextAndClearsAfterReconnect(t *testing.T) {
	const banner = "roster file changed since start; /reload to apply"
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) { e.fileChanged = true })
	r.app.Update(eventMsg{gen: r.app.gen, err: errors.New("lost")})
	r.connect(connectResume)
	if !strings.Contains(r.view(), banner) {
		t.Fatalf("no banner:\n%s", r.view())
	}
	// A reload ends with the file matching the new manifest.
	r.app.Update(eventMsg{gen: r.app.gen, frame: stoppingFrame(5, "run-1", "r1")})
	r.eng.set(func(e *reloadEngine) {
		e.fileChanged = false
		e.hello = wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-2", State: "started", ReloadID: "r1"}
	})
	r.connect(connectResume)
	if v := r.view(); strings.Contains(v, banner) || strings.Contains(v, "engine: reload") {
		t.Fatalf("banner kept:\n%s", v)
	}
}

func TestHelpListsReload(t *testing.T) {
	found := false
	for _, l := range commandHelp {
		if strings.HasPrefix(l, "/reload") {
			found = true
		}
	}
	if !found {
		t.Fatal("/help does not list /reload")
	}
}

func TestReloadEngineStartedEventDoesNotConfirmWhileHelloProbes(t *testing.T) {
	r := newReloadRig(t)
	r.app.Update(eventMsg{gen: r.app.gen, frame: stoppingFrame(5, "run-1", "r1")})
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-2", State: "probing", ReloadID: "r1"}
	})
	r.connect(connectResume)
	r.app.Update(eventMsg{gen: r.app.gen, frame: startedFrame(9, "run-2", "r1")})
	// The start fails after the event: the connection ends and nothing answers.
	r.app.Update(eventMsg{gen: r.app.gen, err: errors.New("lost")})
	r.app.Update(reloadDeadlineMsg{id: "r1", seq: r.app.reloadDeadlineSeq})
	if v := r.view(); !strings.Contains(v, "engine: restart not confirmed") {
		t.Fatalf("failed start after engine_started:\n%s", v)
	}
	// Held at probing across the event, the engine is still reloading.
	r2 := newReloadRig(t)
	r2.app.Update(eventMsg{gen: r2.app.gen, frame: stoppingFrame(5, "run-1", "r1")})
	r2.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-2", State: "probing", ReloadID: "r1"}
	})
	r2.connect(connectResume)
	r2.app.Update(eventMsg{gen: r2.app.gen, frame: startedFrame(9, "run-2", "r1")})
	r2.connect(connectResume)
	if v := r2.view(); !strings.Contains(v, "engine: reloading (probing)") {
		t.Fatalf("probing across the event:\n%s", v)
	}
}

func TestReloadProbingThenGoneIsNotConfirmedAtTheDeadline(t *testing.T) {
	r := newReloadRig(t)
	r.app.Update(eventMsg{gen: r.app.gen, frame: stoppingFrame(5, "run-1", "r1")})
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-2", State: "probing", ReloadID: "r1"}
	})
	r.connect(connectResume)
	_, cmd := r.app.Update(eventMsg{gen: r.app.gen, err: errors.New("lost")})
	if cmd == nil {
		t.Fatal("no deadline armed after the loss")
	}
	if v := r.view(); strings.Contains(v, "(probing)") {
		t.Fatalf("probing kept after the loss:\n%s", v)
	}
	r.app.Update(reloadDeadlineMsg{id: "r1", seq: r.app.reloadDeadlineSeq})
	if v := r.view(); !strings.Contains(v, "engine: restart not confirmed") {
		t.Fatalf("after the deadline:\n%s", v)
	}
}

func TestReloadAcceptedReplyAfterTheConnectionWasLost(t *testing.T) {
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) { e.reloadReply = wire.ReloadAcceptedReply{RunID: "run-1", ReloadID: "r1"} })
	reply := dispatch(r.app, "/reload")()
	r.app.Update(eventMsg{gen: r.app.gen, err: errors.New("EOF")})
	_, cmd := r.app.Update(reply)
	if cmd == nil {
		t.Fatal("no deadline armed")
	}
	if v := r.view(); !strings.Contains(v, "engine: reloading") || strings.Contains(v, "engine: reconnecting") {
		t.Fatalf("reload banner:\n%s", v)
	}
	r.app.Update(reloadDeadlineMsg{id: "r1", seq: r.app.reloadDeadlineSeq})
	if v := r.view(); !strings.Contains(v, "engine: restart not confirmed") {
		t.Fatalf("deadline banner:\n%s", v)
	}
	// A newer hello that already says started settles it.
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-2", State: "started", ReloadID: "r1"}
	})
	r.connect(connectResume)
	r.app.Update(reply)
	if v := r.view(); strings.Contains(v, "engine: reload") {
		t.Fatalf("settled reload shown again:\n%s", v)
	}
}

func TestReloadRefusalKeepsAllSixtyFourLinesInOrder(t *testing.T) {
	r := newReloadRig(t)
	var lines []string
	for i := range 64 {
		lines = append(lines, fmt.Sprintf("line-%03d", i))
	}
	r.app.addEngineNotices([]string{"older notice"})
	r.app.addEngineNotices(lines)
	r.app.Update(tea.WindowSizeMsg{Width: 100, Height: 100})
	v := r.view()
	last := -1
	for _, l := range lines {
		i := strings.Index(v, l)
		if i < 0 || i < last {
			t.Fatalf("%s missing or out of order:\n%s", l, v)
		}
		last = i
	}
}

// probingRig is a reload whose new engine answers probing on the connection
// the chat uses, with the probe of its hello pending.
func probingRig(t *testing.T) (*reloadRig, tea.Cmd) {
	t.Helper()
	r := newReloadRig(t)
	r.app.Update(eventMsg{gen: r.app.gen, frame: stoppingFrame(5, "run-1", "r1")})
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-2", State: "probing", ReloadID: "r1"}
	})
	r.connect(connectResume)
	if v := r.view(); !strings.Contains(v, "engine: reloading (probing)") {
		t.Fatalf("probing:\n%s", v)
	}
	_, probe := r.app.Update(reloadProbeMsg{id: "r1", gen: r.app.gen})
	if probe == nil {
		t.Fatal("the hello is not read again while the engine answers probing")
	}
	return r, probe
}

func TestReloadProbingIsReadAgainUntilHelloSaysStarted(t *testing.T) {
	r, probe := probingRig(t)
	// The event is journaled before the barrier: it confirms nothing.
	r.app.Update(eventMsg{gen: r.app.gen, frame: startedFrame(9, "run-2", "r1")})
	cl := r.app.cl
	_, next := r.app.Update(probe())
	if next == nil {
		t.Fatal("probing again is not scheduled")
	}
	if v := r.view(); !strings.Contains(v, "engine: reloading (probing)") {
		t.Fatalf("still probing:\n%s", v)
	}
	if r.app.cl != cl {
		t.Fatal("the probe replaced the connection the chat uses")
	}
	// The barrier passes with no further event: the next read of the hello says started.
	r.eng.set(func(e *reloadEngine) { e.hello.State = "started" })
	_, probe = r.app.Update(reloadProbeMsg{id: "r1", gen: r.app.gen})
	if probe == nil {
		t.Fatal("the hello was not read again")
	}
	r.app.Update(probe())
	if v := r.view(); strings.Contains(v, "engine: reload") {
		t.Fatalf("banner kept after started:\n%s", v)
	}
	if r.app.state.Reload.ID != "" {
		t.Fatal("reload state kept")
	}
}

func TestReloadDeadlineDuringAProbeIsNotUnconfirmed(t *testing.T) {
	r, probe := probingRig(t)
	// The deadline started by the stop arrives while the probe dials.
	r.app.Update(reloadDeadlineMsg{id: "r1", seq: r.app.reloadDeadlineSeq})
	if v := r.view(); strings.Contains(v, "restart not confirmed") || !strings.Contains(v, "engine: reloading (probing)") {
		t.Fatalf("an engine answering probing was reported unconfirmed:\n%s", v)
	}
	r.app.Update(probe())
	if v := r.view(); !strings.Contains(v, "engine: reloading (probing)") {
		t.Fatalf("after the probe:\n%s", v)
	}
}

func TestReloadEngineLostDuringAProbeIsUnconfirmedAtTheDeadline(t *testing.T) {
	r, probe := probingRig(t)
	reply := probe()
	// The start fails while the probe is out: the connection ends.
	_, cmd := r.app.Update(eventMsg{gen: r.app.gen, err: errors.New("lost")})
	if cmd == nil {
		t.Fatal("no reconnect")
	}
	if v := r.view(); strings.Contains(v, "(probing)") || !strings.Contains(v, "engine: reloading") {
		t.Fatalf("after the loss:\n%s", v)
	}
	// The probe's answer belongs to the lost connection.
	if _, next := r.app.Update(reply); next != nil {
		t.Fatal("a stale probe scheduled another")
	}
	if v := r.view(); strings.Contains(v, "(probing)") {
		t.Fatalf("a stale probe set probing:\n%s", v)
	}
	r.app.Update(reloadDeadlineMsg{id: "r1", seq: r.app.reloadDeadlineSeq})
	if v := r.view(); !strings.Contains(v, "engine: restart not confirmed") {
		t.Fatalf("after the deadline:\n%s", v)
	}
	// An engine answering probing later, then lost again, gets a deadline of its own.
	r.connect(connectResume)
	if v := r.view(); !strings.Contains(v, "engine: reloading (probing)") {
		t.Fatalf("late answer:\n%s", v)
	}
	if _, cmd := r.app.Update(eventMsg{gen: r.app.gen, err: errors.New("lost")}); cmd == nil {
		t.Fatal("no reconnect")
	}
	r.app.Update(reloadDeadlineMsg{id: "r1", seq: r.app.reloadDeadlineSeq})
	if v := r.view(); !strings.Contains(v, "engine: restart not confirmed") {
		t.Fatalf("after the second loss:\n%s", v)
	}
}

func TestReloadAnotherStartEndsTheReload(t *testing.T) {
	r := newReloadRig(t)
	r.app.Update(eventMsg{gen: r.app.gen, frame: stoppingFrame(5, "run-1", "r1")})
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Protocol: wire.ProtocolVersion, RunID: "run-3", State: "probing"}
	})
	r.connect(connectResume)
	if v := r.view(); strings.Contains(v, "engine: reload") || strings.Contains(v, "restart not confirmed") {
		t.Fatalf("another start shown as the reload:\n%s", v)
	}
}

func TestReloadNoticesStayWithTheirConversation(t *testing.T) {
	a := chatFollowApp(t)
	addTurn(a, "t1", 1, "approved", "question", "short")
	var lines []string
	for i := range 64 {
		lines = append(lines, fmt.Sprintf("refusal %02d", i))
	}
	a.addEngineNotices(lines)
	a.chatLaidOut, a.chatKeptValid = false, false
	if w := strings.Join(window(a), "\n"); !strings.Contains(w, "refusal 63") {
		t.Fatalf("the refusal is not shown:\n%s", w)
	}
	dispatch(a, "/new")
	a.state.Scope.add("t2")
	addTurn(a, "t2", 2, "approved", "again", numbered("new answer", 40))
	wantLastRow(t, a, "the next conversation's answer")
	w := strings.Join(window(a), "\n")
	if !strings.Contains(w, "new answer 39") || strings.Contains(w, "refusal") {
		t.Fatalf("the next conversation's answer is hidden by an old refusal:\n%s", w)
	}
}

func TestReloadNoticesKeepStableIdentityAndPlaceAfterTheirTurn(t *testing.T) {
	r := newReloadRig(t)
	r.app.state.Turns = map[string]TurnInfo{"t1": {SubmitSeq: 1}}
	var first []string
	for i := range maxEngineNotices {
		first = append(first, fmt.Sprintf("refusal %02d", i))
	}
	r.app.addEngineNotices(first)
	idOf := func(text string) int {
		for _, n := range r.app.engineNotices {
			if n.text == text {
				return n.id
			}
		}
		return -1
	}
	before := idOf("refusal 05")
	r.app.addEngineNotices([]string{"refusal 50"})
	if got := idOf("refusal 05"); got != before || got < 0 {
		t.Fatalf("identity of a kept notice moved: %d -> %d", before, got)
	}
	r.app.state.Turns["t2"] = TurnInfo{SubmitSeq: 2}
	r.app.addEngineNotices([]string{"late refusal"})
	if got := noticesAfter(r.app.engineNotices, "t1"); len(got) != maxEngineNotices-1 {
		t.Fatalf("notices after t1: %d", len(got))
	}
	if got := noticesAfter(r.app.engineNotices, "t2"); len(got) != 1 || got[0].text != "late refusal" {
		t.Fatalf("notice after t2: %v", got)
	}
}
