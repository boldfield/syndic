package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// reloadEngine is a fake engine on a unix socket. It answers hello with
// what hello holds, status with status or statusErr, subscribe with a live
// seq, and reload with reloadErr or an accepted reply. It records the reload
// requests it was sent and can drop every connection it holds.
type reloadEngine struct {
	t      *testing.T
	socket string
	ln     net.Listener

	mu              sync.Mutex
	hello           wire.HelloReply
	closeAfterHello bool // the connection is dropped once hello is answered
	status          wire.StatusReply
	statusErr       *wire.Error
	reloadErr       *wire.Error
	accepted        wire.ReloadAcceptedReply
	reloads         []wire.ReloadRequest
	conns           []net.Conn // every connection accepted, closed with the test
}

func newReloadEngine(t *testing.T) *reloadEngine {
	t.Helper()
	dir, err := os.MkdirTemp("", "e31")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	e := &reloadEngine{t: t, socket: filepath.Join(dir, "s")}
	e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-1", State: "started"}
	e.status = wire.StatusReply{DefaultPreset: "review", Revision: wire.Revision{Default: 2, Ceiling: 5}}
	e.accepted = wire.ReloadAcceptedReply{RunID: "run-1", ReloadID: "r1", RosterFileSHA256: "abc"}
	e.listen()
	return e
}

func (e *reloadEngine) listen() {
	ln, err := net.Listen("unix", e.socket)
	if err != nil {
		e.t.Fatal(err)
	}
	e.ln = ln
	e.t.Cleanup(func() {
		_ = ln.Close()
		// An open connection keeps the serving goroutine, and the client at
		// its other end with its 1 MiB frame buffer, alive for the whole run.
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, c := range e.conns {
			_ = c.Close()
		}
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			e.mu.Lock()
			e.conns = append(e.conns, conn)
			e.mu.Unlock()
			go e.serve(conn)
		}
	}()
}

// set changes what the engine answers, under its lock.
func (e *reloadEngine) set(f func(e *reloadEngine)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f(e)
}

func (e *reloadEngine) sent() []wire.ReloadRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]wire.ReloadRequest(nil), e.reloads...)
}

func (e *reloadEngine) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r, w := wire.NewReader(conn), wire.NewWriter(conn)
	for {
		f, err := r.Read()
		if err != nil {
			return
		}
		var body any = struct{}{}
		var fail *wire.Error
		e.mu.Lock()
		drop := false
		switch f.Type {
		case wire.RequestHello:
			body, drop = e.hello, e.closeAfterHello
		case wire.RequestStatus:
			body, fail = e.status, e.statusErr
		case wire.RequestSubscribe:
			body = wire.SubscribeReply{OK: true, LiveFromSeq: 100}
		case wire.RequestReload:
			var req wire.ReloadRequest
			_ = json.Unmarshal(f.Body, &req)
			e.reloads = append(e.reloads, req)
			body, fail = e.accepted, e.reloadErr
		}
		e.mu.Unlock()
		var out wire.Frame
		if fail != nil {
			out, err = wire.NewError(f.ID, fail)
		} else {
			out, err = wire.NewReply(f.ID, body)
		}
		if err != nil {
			e.t.Error(err)
			return
		}
		if err := w.Write(out); err != nil {
			return
		}
		if drop {
			return
		}
	}
}

// reloadRig is an App against a reloadEngine. The App's commands are run by
// the test, in the foreground, so nothing waits on a clock: what the App
// asks the clock for, the observation deadline, the rig records (ticks) and
// fires on request (deadline).
type reloadRig struct {
	t     *testing.T
	app   *App
	eng   *reloadEngine
	ticks []armedTick // every tick the App scheduled, in order
}

// armedTick is one message the App scheduled: after what duration, and the
// command that produces it when the clock would.
type armedTick struct {
	after time.Duration
	cmd   tea.Cmd
}

func newReloadRig(t *testing.T) *reloadRig {
	t.Helper()
	asciiProfile(t)
	eng := newReloadEngine(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a := NewApp(ctx, eng.socket, WithWorkDir(t.TempDir()))
	a.now = func() time.Time { return chatNow }
	r := &reloadRig{t: t, app: a, eng: eng}
	a.tick = func(d time.Duration, fn func(time.Time) tea.Msg) tea.Cmd {
		cmd := func() tea.Msg { return fn(chatNow.Add(d)) }
		r.ticks = append(r.ticks, armedTick{after: d, cmd: cmd})
		return cmd
	}
	a.Update(resizeMsg(100, 40))
	return r
}

// connectForTest makes a connection as the App's own commands do, the dial
// and then status and subscribe, without the App: it returns the connectedMsg
// the commands would have produced.
func connectForTest(t *testing.T, a *App, socket string, kind connectKind, lastSeq int64) connectedMsg {
	t.Helper()
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	dm, ok := dialCmd(ctx, a.gen, socket, 0)().(dialedMsg)
	if !ok {
		t.Fatal("the dial gave up")
	}
	msg := subscribeCmd(ctx, a.gen, dm.cl, kind, lastSeq)()
	cm, ok := msg.(connectedMsg)
	if !ok {
		t.Fatalf("connect returned %T", msg)
	}
	return cm
}

// finishConnect runs a reconnect the App began, the dial and then status and
// subscribe, handing the App the dialed connection's hello as the App's own
// Update would see it, and returns the connectedMsg that ends it.
func finishConnect(t *testing.T, a *App, dial tea.Cmd) connectedMsg {
	t.Helper()
	dm, ok := dial().(dialedMsg)
	if !ok {
		t.Fatal("the reconnect did not dial")
	}
	_, next := a.Update(dm)
	if next == nil {
		t.Fatal("the dial was not followed by status and subscribe")
	}
	cm, ok := next().(connectedMsg)
	if !ok {
		t.Fatal("the reconnect did not connect")
	}
	return cm
}

// dial runs the dial of one connection attempt as the TUI runs it, and hands
// the App the hello the engine answered. It returns the App's reply: the
// status and subscribe that follow.
func (r *reloadRig) dial() tea.Cmd {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(r.app.ctx, 5*time.Second)
	defer cancel()
	msg := dialCmd(ctx, r.app.gen, r.eng.socket, 0)()
	if msg == nil {
		r.t.Fatal("the dial gave up")
	}
	_, cmd := r.app.Update(msg)
	return cmd
}

// connect runs one connection attempt as the TUI runs it, the dial and then
// status and subscribe, and hands the App each result: a connected TUI, or a
// hello of an engine whose status failed. It returns the App's last reply.
func (r *reloadRig) connect() tea.Cmd {
	r.t.Helper()
	next := r.dial()
	if next == nil {
		r.t.Fatal("the dial was not followed by status and subscribe")
	}
	_, cmd := r.app.Update(next())
	return cmd
}

// dispatch runs a typed command line and returns what the App replied once
// the command's request, if it sent one, was answered.
func (r *reloadRig) dispatch(line string) tea.Cmd {
	r.t.Helper()
	cmd := dispatch(r.app, line)
	if cmd == nil {
		return nil
	}
	_, next := r.app.Update(cmd())
	return next
}

// lose ends the connection's event read with an error, as a closed
// connection does.
func (r *reloadRig) lose() tea.Cmd {
	r.t.Helper()
	_, cmd := r.app.Update(eventMsg{gen: r.app.gen, err: errors.New("EOF")})
	return cmd
}

// deadline fires the observation deadline the App armed last, as the clock
// would when it is due: the App asked for it 15 seconds after it was armed,
// the 15 seconds of section 8, and the message it produces is the current
// deadline's, not a stale one.
func (r *reloadRig) deadline() {
	r.t.Helper()
	if len(r.ticks) == 0 {
		r.t.Fatal("no deadline was armed")
	}
	last := r.ticks[len(r.ticks)-1]
	if last.after != 15*time.Second {
		r.t.Fatalf("the deadline was armed for %v, want 15s", last.after)
	}
	msg, ok := last.cmd().(reloadDeadlineMsg)
	if !ok || msg.seq != r.app.reloadSeq {
		r.t.Fatalf("the tick armed last produces %#v, want the deadline %d", msg, r.app.reloadSeq)
	}
	r.app.Update(msg)
}

// strayDeadline hands the App a deadline message for the current sequence
// number when the App has armed none, or the observation has ended: a
// deadline that is nobody's, which must change nothing.
func (r *reloadRig) strayDeadline() {
	r.t.Helper()
	if len(r.ticks) > 0 {
		if msg, ok := r.ticks[len(r.ticks)-1].cmd().(reloadDeadlineMsg); ok && msg.seq == r.app.reloadSeq && r.app.state.Reload != nil {
			r.t.Fatal("a deadline is armed and the observation is open: use deadline")
		}
	}
	r.app.Update(reloadDeadlineMsg{seq: r.app.reloadSeq})
}

// probe runs one hello probe of the chain: the tick, then the dial.
func (r *reloadRig) probe() tea.Cmd {
	r.t.Helper()
	_, cmd := r.app.Update(reloadProbeTickMsg{gen: r.app.gen, seq: r.app.probeSeq})
	if cmd == nil {
		return nil
	}
	_, next := r.app.Update(cmd())
	return next
}

func (r *reloadRig) stopping(seq int64, runID, reloadID string) tea.Cmd {
	_, cmd := r.app.Update(eventMsg{gen: r.app.gen, frame: chatFrame(r.t, seq, wire.EventKindEngineStopping, wire.EvEngineStopping{RunID: runID, ReloadID: reloadID})})
	return cmd
}

// resume types /resume and leaves the reconnect it begins unrun.
func (r *reloadRig) resume() {
	r.t.Helper()
	dispatch(r.app, "/resume")
}

func (r *reloadRig) banners() []string { return renderBanners(r.app.state) }

func (r *reloadRig) wantBanner(want string) {
	r.t.Helper()
	v := r.app.View()
	if !strings.Contains(v, want) {
		r.t.Fatalf("the view lacks %q; banners %q:\n%s", want, r.banners(), v)
	}
	for _, other := range []string{"engine: reloading", "engine: reloading (probing)", "engine: restart not confirmed", "engine: reconnecting"} {
		if other == want || !strings.Contains(v, other) {
			continue
		}
		if want != "engine: reloading (probing)" || other != "engine: reloading" {
			r.t.Fatalf("the view shows %q beside %q:\n%s", other, want, v)
		}
	}
}

func (r *reloadRig) wantNoEngineBanner() {
	r.t.Helper()
	v := r.app.View()
	for _, b := range []string{"engine: reloading", "engine: restart not confirmed", "engine: reconnecting"} {
		if strings.Contains(v, b) {
			r.t.Fatalf("the view still shows %q:\n%s", b, v)
		}
	}
}

func TestHelpListsReloadAndTheCommandIsKnown(t *testing.T) {
	found := false
	for _, l := range commandHelp {
		if strings.HasPrefix(l, "/reload [force] ") {
			found = true
		}
	}
	if !found {
		t.Fatal("/help does not list /reload [force]")
	}
	if _, ok := commands["reload"]; !ok {
		t.Fatal("reload is not a command")
	}
	a := offlineApp(t)
	if cmd := dispatch(a, "/reload now"); cmd != nil || a.refusal != reloadUsage {
		t.Fatalf("/reload now: cmd %v, refusal %q", cmd != nil, a.refusal)
	}
	if cmd := dispatch(a, "/reload"); cmd != nil || a.refusal != "engine: not connected" {
		t.Fatalf("/reload while not connected: cmd %v, refusal %q", cmd != nil, a.refusal)
	}
}

// Section 6: each refusal's text, and no confirmation prompt.
func TestReloadRefusalTexts(t *testing.T) {
	turn := "t9"
	for _, tc := range []struct {
		name string
		err  *wire.Error
		want string
	}{
		{"busy with a turn", &wire.Error{Code: wire.ErrorCodeBusy, TurnID: &turn}, reloadBusyTurn},
		{"busy with a delivery", &wire.Error{Code: wire.ErrorCodeBusy, Detail: ptr(wire.BusyDetailDelivery)}, reloadBusyDelivery},
		{"busy with an apply", &wire.Error{Code: wire.ErrorCodeBusy, Detail: ptr(wire.BusyDetailApply)}, reloadBusyApply},
		{"an engine without the request", &wire.Error{Code: wire.ErrorCodeBadRequest}, reloadNotUnderstood},
		{"busy with another reload", &wire.Error{Code: wire.ErrorCodeBusy, Detail: ptr(wire.BusyDetailReload)}, "busy: reload"},
		{"unavailable", &wire.Error{Code: wire.ErrorCodeReloadUnavailable, Detail: ptr(wire.ReloadDetailCheckTimeout)}, "reload_unavailable: check_timeout"},
		{"stopping", &wire.Error{Code: "stopping"}, "stopping"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newReloadRig(t)
			r.eng.set(func(e *reloadEngine) { e.reloadErr = tc.err })
			r.connect()
			if r.app.question != nil || r.app.confirm != nil || r.app.reasonForm != nil {
				t.Fatal("a prompt is open before the command")
			}
			r.dispatch("/reload")
			if r.app.refusal != tc.want {
				t.Fatalf("refusal = %q, want %q", r.app.refusal, tc.want)
			}
			if !strings.Contains(r.app.View(), tc.want) {
				t.Fatalf("the view lacks %q:\n%s", tc.want, r.app.View())
			}
			if r.app.question != nil || r.app.confirm != nil || r.app.reasonForm != nil {
				t.Fatal("/reload asked a confirmation")
			}
			if r.app.state.Reload != nil {
				t.Fatal("a refused reload is being observed")
			}
		})
	}
}

func TestReloadForceSendsForceAndAsksNothing(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	r.dispatch("/reload force")
	r.dispatch("/reload")
	sent := r.eng.sent()
	if len(sent) != 2 || !sent[0].Force || sent[1].Force {
		t.Fatalf("requests sent = %+v, want force then not", sent)
	}
	if r.app.question != nil || r.app.confirm != nil || r.app.reasonForm != nil {
		t.Fatal("a confirmation was asked")
	}
}

// refusalLines is a roster_invalid reply of n lines, one with a control
// character and one with a bidirectional override, in a fixed order that is
// not sorted, so the order shown is the order received.
func refusalLines(n int) []string {
	lines := make([]string, 0, n)
	for i := n - 1; i >= 0; i-- {
		l := fmt.Sprintf("refusal %02d: key participants[%d].x is not known", i, i)
		switch i {
		case 7:
			l += " \x1b[31mred\x1b[0m"
		case 11:
			l += " \u202eoverride"
		}
		lines = append(lines, l)
	}
	return lines
}

// chatBody is the chat tab's rows as the View shows them, without the chrome.
func chatBody(a *App) string {
	l := a.layoutChat()
	return strings.Join(l.lines, "\n")
}

// Section 6: refused roster_invalid shows the refusal lines in the chat as an
// engine notice, in the order received, as safe text. Section 2 allows 64.
func TestReloadRefusedShowsEveryLineInOrderAsSafeText(t *testing.T) {
	r := newReloadRig(t)
	r.app.Update(resizeMsg(120, 100))
	lines := refusalLines(64)
	r.eng.set(func(e *reloadEngine) { e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: lines} })
	r.connect()
	addTurn(r.app, "t1", 1, "approved", "first question", "first answer")
	r.dispatch("/reload")

	v := r.app.View()
	if strings.Contains(v, "\x1b[31m") || strings.Contains(v, "\u202e") {
		t.Fatalf("a control or bidi character reached the terminal:\n%q", v)
	}
	at := strings.Index(v, "first answer")
	if at < 0 {
		t.Fatalf("the turn is not shown:\n%s", v)
	}
	if h := strings.Index(v, reloadRefusedHeadline); h < at {
		t.Fatalf("the notice (%d) is not after the turn (%d):\n%s", h, at, v)
	}
	last := -1
	for i := 63; i >= 0; i-- {
		want := fmt.Sprintf("refusal %02d: key participants[%d].x is not known", i, i)
		pos := strings.Index(v, want)
		if pos < 0 {
			t.Fatalf("line %q is not shown:\n%s", want, v)
		}
		if pos < last {
			t.Fatalf("line %q is out of the order received:\n%s", want, v)
		}
		last = pos
	}
	if !strings.Contains(v, `\x1b[31mred\x1b[0m`) || !strings.Contains(v, `\u202eoverride`) {
		t.Fatalf("the escapes are not shown as safe text:\n%s", v)
	}
	if r.app.refusal != "" {
		t.Fatalf("message line = %q, want nothing beside the notice", r.app.refusal)
	}
}

// v6 addendum 1 section 3: the notice stands after the turn it was typed
// after, so a later turn's answer is what a chat at the bottom follows.
func TestReloadRefusalDoesNotHideALaterTurnWhileFollowing(t *testing.T) {
	r := newReloadRig(t)
	lines := refusalLines(64)
	r.eng.set(func(e *reloadEngine) { e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: lines} })
	r.connect()
	addTurn(r.app, "t1", 1, "approved", "first question", "first answer")
	r.dispatch("/reload")
	var answer []string
	for i := range 40 {
		answer = append(answer, fmt.Sprintf("new answer %d", i))
	}
	addTurn(r.app, "t2", 2, "approved", "second question", strings.Join(answer, "\n"))

	body := chatBody(r.app)
	n, a1, a2 := strings.Index(body, "refusal 63"), strings.Index(body, "first answer"), strings.Index(body, "new answer 39")
	if a1 >= n || n >= a2 {
		t.Fatalf("order: first answer %d, notice %d, second answer %d:\n%s", a1, n, a2, body)
	}
	if v := r.app.View(); !strings.Contains(v, "new answer 39") || strings.Contains(v, "refusal 00:") {
		t.Fatalf("a chat at the bottom does not show the later turn's last rows:\n%s", v)
	}
}

func TestReloadRefusalTypedBeforeAnyTurnHeadsTheChat(t *testing.T) {
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) {
		e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: []string{"the only line"}}
	})
	r.connect()
	r.dispatch("/reload")
	addTurn(r.app, "t1", 1, "approved", "first question", "first answer")
	body := chatBody(r.app)
	if n, a := strings.Index(body, "the only line"), strings.Index(body, "first answer"); n < 0 || a < 0 || n > a {
		t.Fatalf("notice %d, answer %d:\n%s", n, a, body)
	}
}

// A notice belongs to the opening of the chat it was typed in: another
// conversation's turns never follow it.
func TestReloadRefusalStaysInTheOpeningItWasTypedIn(t *testing.T) {
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) {
		e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: refusalLines(64)}
	})
	r.connect()
	r.app.openConversation("c1", nil)
	addTurn(r.app, "t1", 1, "approved", "first question", "first answer")
	r.dispatch("/reload")
	if !strings.Contains(chatBody(r.app), "refusal 63") {
		t.Fatal("the notice is not shown where it was typed")
	}
	r.app.openConversation("", nil)
	r.app.state.Scope = &TurnScope{ConversationID: "c2", Turns: map[string]bool{"t2": true}, Submissions: map[string]bool{}}
	addTurn(r.app, "t2", 2, "approved", "second question", "second answer")
	body := chatBody(r.app)
	if strings.Contains(body, "refusal") || !strings.Contains(body, "second answer") {
		t.Fatalf("the notice followed into another opening:\n%s", body)
	}
}

// A notice's rows keep their anchor when older notices are dropped.
func TestReloadNoticeRowsHaveStableItemsAcrossTrimming(t *testing.T) {
	a := chatApp(t)
	for i := range maxEngineNotices + 1 {
		a.addEngineNotice(a.opening, nil, []string{fmt.Sprintf("line %d", i)})
	}
	if len(a.notices) != maxEngineNotices || a.notices[0].lines[0] != "line 1" || a.notices[0].id != 2 {
		t.Fatalf("notices after one too many: %d, first %+v", len(a.notices), a.notices[0])
	}
	_, rows := noticeRows(a.chatNotices(), 80)
	if rows[0].Item != "notice/2" || rows[0].Char != 0 || rows[1].Item != "notice/2" || rows[1].Char == 0 {
		t.Fatalf("rows %+v", rows[:3])
	}
}

// The engine's refusal was answered: a reconnect in between does not drop it.
func TestReloadRefusalIsShownAfterAResume(t *testing.T) {
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) {
		e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: []string{"refusal after request"}}
	})
	r.connect()
	cmd := dispatch(r.app, "/reload")
	reply := cmd()
	r.resume()
	r.app.Update(reply)
	if !strings.Contains(chatBody(r.app), "refusal after request") {
		t.Fatalf("the refusal is not shown:\n%s", chatBody(r.app))
	}
	r2 := newReloadRig(t)
	r2.eng.set(func(e *reloadEngine) {
		e.reloadErr = &wire.Error{Code: wire.ErrorCodeBusy, Detail: ptr(wire.BusyDetailApply)}
	})
	r2.connect()
	cmd = dispatch(r2.app, "/reload")
	reply = cmd()
	dispatch(r2.app, "/resume")
	r2.app.Update(reply)
	if r2.app.refusal != reloadBusyApply {
		t.Fatalf("message line = %q, want the busy text", r2.app.refusal)
	}
}

// Section 8, Clients: accepted shows engine: reloading, then engine: reloading
// (probing), reconnects, and the banner clears. The engine_started event does
// not clear it (R9); the started hello does.
func TestReloadAcceptedStripStates(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	r.app.state.Status.RosterFileChanged = true
	r.wantBanner(rosterChangedBanner)
	r.dispatch("/reload")
	if r.app.refusal != "" {
		t.Fatalf("message line = %q", r.app.refusal)
	}
	r.wantBanner("engine: reloading")
	// The old engine still answers while it stops, and no deadline is armed
	// until it is lost; a deadline message here says nothing.
	r.strayDeadline()
	r.wantBanner("engine: reloading")
	if !strings.Contains(r.app.View(), rosterChangedBanner) {
		t.Fatal("the roster banner is gone before the new manifest was read")
	}

	// The handoff closes every client.
	seq := r.app.reloadSeq
	r.lose()
	r.wantBanner("engine: reloading")
	if r.app.state.ConnState != ConnStateReconnecting || r.app.reloadSeq == seq {
		t.Fatalf("after the loss: %s, deadline %d (was %d)", r.app.state.ConnState, r.app.reloadSeq, seq)
	}

	// The new image answers probing with the reload's id.
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-2", ReloadID: "r1", State: "probing"}
		e.status.RosterFileChanged = false
	})
	chains := r.app.probeSeq
	r.connect()
	r.wantBanner("engine: reloading (probing)")
	if r.app.probeSeq == chains {
		t.Fatal("no probe chain was begun")
	}
	// engine_started arrives live before the started barrier: not confirmation.
	r.app.Update(eventMsg{gen: r.app.gen, frame: chatFrame(t, 101, wire.EventKindEngineStarted, wire.EvEngineStarted{RunID: "run-2", ManifestHash: "m2", RosterHash: "h2"})})
	r.wantBanner("engine: reloading (probing)")
	// A probe that still reads probing keeps the chain going.
	if next := r.probe(); next == nil {
		t.Fatal("the chain ended while the engine answers probing")
	}
	r.wantBanner("engine: reloading (probing)")
	// The barrier passes: the next probe reads started and the banner clears.
	r.eng.set(func(e *reloadEngine) { e.hello.State = "started" })
	next := r.probe()
	r.wantNoEngineBanner()
	if r.app.state.Reload != nil || !r.app.confirmedReloads["r1"] {
		t.Fatalf("reload %+v confirmed %v", r.app.state.Reload, r.app.confirmedReloads)
	}
	// A refresh is sent, or marked wanted behind the one the engine_started
	// event has in flight.
	if next == nil && !r.app.statusDirty {
		t.Fatal("status was not asked again after the confirmation")
	}
	if strings.Contains(r.app.View(), "roster file changed") {
		t.Fatalf("the roster banner stayed after reconnecting to the new manifest:\n%s", r.app.View())
	}
	// The chain is over.
	if r.probe() != nil {
		t.Fatal("the chain went on after the confirmation")
	}
}

// Section 8, Clients: a second TUI shows the same on the event; with no engine
// after 15 seconds it shows engine: restart not confirmed and keeps trying.
func TestReloadSecondTUIOnTheStoppingEvent(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	cmd := r.stopping(101, "run-1", "r1")
	if r.app.state.Reload == nil || r.app.state.Reload.ID != "r1" || r.app.state.Reload.OldRun != "run-1" {
		t.Fatalf("reload = %+v", r.app.state.Reload)
	}
	if cmd == nil || r.app.reloadSeq == 0 {
		t.Fatal("no reconnect and deadline were begun")
	}
	r.wantBanner("engine: reloading")
	if r.app.state.ConnState != ConnStateReconnecting {
		t.Fatalf("conn state %s", r.app.state.ConnState)
	}
	r.deadline()
	r.wantBanner("engine: restart not confirmed")
	if r.app.state.ConnState != ConnStateReconnecting {
		t.Fatal("the TUI stopped trying")
	}
	// Still no engine: nothing changes.
	r.deadline()
	r.wantBanner("engine: restart not confirmed")

	// The new engine comes up started, the file matching the new manifest.
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-2", ReloadID: "r1", State: "started"}
	})
	r.connect()
	r.wantNoEngineBanner()
	if r.app.state.Reload != nil || r.app.state.ConnState != ConnStateConnected {
		t.Fatalf("reload %+v, state %s", r.app.state.Reload, r.app.state.ConnState)
	}
	if strings.Contains(r.app.View(), "roster file changed") {
		t.Fatal("the roster banner shows while the file matches the manifest")
	}
}

// R3: the banner names /reload, and after reconnecting it stands only while
// the file differs from the new manifest.
func TestRosterChangedBannerAfterReconnect(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	r.stopping(101, "run-1", "r1")
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-2", ReloadID: "r1", State: "started"}
		e.status.RosterFileChanged = true
	})
	r.connect()
	if !strings.Contains(r.app.View(), "roster file changed since start; /reload to apply") {
		t.Fatalf("the banner is not shown while the file differs:\n%s", r.app.View())
	}
	if strings.Contains(r.app.View(), "restart the engine") {
		t.Fatal("the banner still says to restart the engine by hand")
	}
}

// A replayed stop is history: it begins no observation.
func TestReloadReplayedStoppingIsNotObserved(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	r.app.liveFromSeq = 100
	r.stopping(5, "run-0", "r0")
	if r.app.state.Reload != nil {
		t.Fatalf("reload = %+v, want none for a replayed stop", r.app.state.Reload)
	}
}

// Probing, then gone: the strip never stays on (probing) with no engine, and
// reaches restart not confirmed at the deadline.
func TestReloadProbingThenGoneReachesNotConfirmed(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	r.stopping(101, "run-1", "r1")
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-2", ReloadID: "r1", State: "probing"}
	})
	r.connect()
	r.wantBanner("engine: reloading (probing)")
	before := r.app.reloadSeq
	r.lose()
	r.wantBanner("engine: reloading")
	if r.app.reloadSeq == before {
		t.Fatal("the loss armed no deadline")
	}
	r.deadline()
	r.wantBanner("engine: restart not confirmed")
}

// A hello alone counts as an engine answering: status failing afterwards does
// not make the strip say no engine answered.
func TestReloadHelloCountsWhenStatusFails(t *testing.T) {
	for _, state := range []string{"probing", "started"} {
		t.Run(state, func(t *testing.T) {
			r := newReloadRig(t)
			r.connect()
			r.stopping(101, "run-1", "r1")
			r.eng.set(func(e *reloadEngine) {
				e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-2", ReloadID: "r1", State: state}
				e.statusErr = &wire.Error{Code: wire.ErrorCodeInternal}
			})
			seq := r.app.reloadSeq
			next := r.connect()
			if r.app.state.ConnState != ConnStateReconnecting {
				t.Fatalf("connected without status: %s", r.app.state.ConnState)
			}
			if next == nil {
				t.Fatal("the TUI stopped trying after the hello")
			}
			switch state {
			case "probing":
				r.wantBanner("engine: reloading (probing)")
				if r.app.reloadSeq == seq {
					t.Fatal("the hello re-armed no deadline")
				}
				// The deadline from before the answer is stale; the one armed
				// by the answer runs its 15 seconds from it.
				r.app.Update(reloadDeadlineMsg{seq: seq})
				r.wantBanner("engine: reloading (probing)")
				r.deadline()
				r.wantBanner("engine: restart not confirmed")
			case "started":
				r.deadline()
				r.wantBanner("engine: reconnecting")
				if r.app.state.Reload != nil {
					t.Fatalf("reload %+v after a started hello", r.app.state.Reload)
				}
			}
		})
	}
}

// A /resume while already disconnected resets no clock.
func TestReloadResumeWhileDisconnectedKeepsTheDeadline(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	r.stopping(101, "run-1", "r1")
	seq := r.app.reloadSeq
	r.resume()
	if r.app.reloadSeq != seq {
		t.Fatalf("a /resume while disconnected re-armed the deadline: %d, was %d", r.app.reloadSeq, seq)
	}
	r.app.Update(reloadDeadlineMsg{seq: seq})
	r.wantBanner("engine: restart not confirmed")
}

// A late accepted reply never reopens a reload a started hello has confirmed,
// whatever came between.
func TestReloadLateAcceptedAfterAConfirmingHello(t *testing.T) {
	for _, between := range []string{"nothing", "a second loss", "the stopping event"} {
		t.Run(between, func(t *testing.T) {
			r := newReloadRig(t)
			r.connect()
			cmd := dispatch(r.app, "/reload")
			reply := cmd()
			if between == "the stopping event" {
				r.stopping(101, "run-1", "r1")
			} else {
				r.lose()
			}
			r.eng.set(func(e *reloadEngine) {
				e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-2", ReloadID: "r1", State: "started"}
			})
			r.connect()
			r.wantNoEngineBanner()
			if between == "a second loss" {
				r.lose()
				r.wantBanner("engine: reconnecting")
			}
			r.app.Update(reply)
			if r.app.state.Reload != nil {
				t.Fatalf("the late reply reopened the reload: %+v", r.app.state.Reload)
			}
			r.strayDeadline()
			if strings.Contains(r.app.View(), "restart not confirmed") || strings.Contains(r.app.View(), "engine: reloading") {
				t.Fatalf("the strip reports a confirmed reload:\n%s", r.app.View())
			}
		})
	}
}

// An accepted reply handled after the connection was lost still begins the
// observation, with its deadline.
func TestReloadAcceptedReplyAfterTheConnectionWasLost(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	cmd := dispatch(r.app, "/reload")
	reply := cmd()
	r.lose()
	r.wantBanner("engine: reconnecting")
	seq := r.app.reloadSeq
	r.app.Update(reply)
	r.wantBanner("engine: reloading")
	if r.app.reloadSeq == seq {
		t.Fatal("no deadline was armed")
	}
	r.deadline()
	r.wantBanner("engine: restart not confirmed")
}

// A started hello of another run without the id is some other start: the
// engine that is up is not restarting. The old run still answering is not.
func TestReloadAnotherStartEndsTheObservation(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	r.stopping(101, "run-1", "r1")
	// The old engine, still stopping, answers hello as before.
	r.connect()
	r.wantBanner("engine: reloading")
	r.lose()
	// A start by hand after the reload's start failed.
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-3", State: "started"}
	})
	r.connect()
	r.wantNoEngineBanner()
	if r.app.state.Reload != nil {
		t.Fatalf("reload %+v after another start", r.app.state.Reload)
	}
}

// Section 8, Clients: against an engine without the request the TUI shows
// the line of section 6, through the real client, on the view, for /reload
// and for /reload force alike; the engine's own words are not shown.
func TestReloadAgainstAnEngineWithoutTheRequest(t *testing.T) {
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) {
		e.reloadErr = &wire.Error{Code: wire.ErrorCodeBadRequest, Detail: ptr("unknown request: reload")}
	})
	r.connect()
	for _, line := range []string{"/reload", "/reload force"} {
		r.app.refusal = ""
		r.dispatch(line)
		v := r.app.View()
		if !strings.Contains(v, "this engine cannot reload; restart it by hand") || strings.Contains(v, "unknown request") {
			t.Fatalf("after %s the view lacks the line of section 6 (refusal %q):\n%s", line, r.app.refusal, v)
		}
	}
}

// The reload banner stands in place of the reconnect banner, never beside it,
// and the strip itself carries neither.
func TestReloadBannerReplacesReconnecting(t *testing.T) {
	s := NewState()
	s.ConnState = ConnStateReconnecting
	s.Reload = &ReloadState{ID: "r1"}
	if b := renderBanners(s); len(b) != 1 || b[0] != "engine: reloading" {
		t.Fatalf("banners = %q", b)
	}
	s.Reload.Probing = true
	if b := renderBanners(s); b[0] != "engine: reloading (probing)" {
		t.Fatalf("banners = %q", b)
	}
	s.Reload.Unconfirmed = true
	if b := renderBanners(s); b[0] != "engine: restart not confirmed" {
		t.Fatalf("banners = %q", b)
	}
	if strings.Contains(renderStrip(s, 200, time.Time{}, false), "reload") {
		t.Fatal("the reload is in the strip's left part")
	}
	s.Reload = nil
	if b := renderBanners(s); len(b) != 1 || b[0] != "engine: reconnecting" {
		t.Fatalf("banners = %q", b)
	}
}

// Section 6: an engine answers by hello alone. A hello read while status and
// subscribe are still in flight is seen at once: the strip shows probing from
// it, a started one confirms the reload, and a deadline that fires meanwhile
// says nothing, since an engine answered.
func TestReloadHelloIsSeenWhileStatusAndSubscribeAreInFlight(t *testing.T) {
	for _, state := range []string{"probing", "started"} {
		t.Run(state, func(t *testing.T) {
			r := newReloadRig(t)
			r.connect()
			r.stopping(101, "run-1", "r1")
			r.wantBanner("engine: reloading")
			seq := r.app.reloadSeq
			r.eng.set(func(e *reloadEngine) {
				e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-2", ReloadID: "r1", State: state}
			})
			// The dial answered hello; status and subscribe are not yet sent.
			next := r.dial()
			if next == nil || r.app.pending == nil || r.app.cl != nil || r.app.state.ConnState != ConnStateReconnecting {
				t.Fatalf("after the dial: next %v, pending %v, cl %v, %s", next != nil, r.app.pending != nil, r.app.cl != nil, r.app.state.ConnState)
			}
			// The deadline armed at the loss, and the current one, fire now.
			r.app.Update(reloadDeadlineMsg{seq: seq})
			r.deadline()
			switch state {
			case "probing":
				r.wantBanner("engine: reloading (probing)")
			case "started":
				r.wantBanner("engine: reconnecting")
				if r.app.state.Reload != nil || !r.app.confirmedReloads["r1"] {
					t.Fatalf("reload %+v confirmed %v after a started hello", r.app.state.Reload, r.app.confirmedReloads)
				}
			}
			// Status and subscribe finish.
			r.app.Update(next())
			if r.app.cl == nil || r.app.pending != nil || r.app.state.ConnState != ConnStateConnected {
				t.Fatalf("after status and subscribe: cl %v, pending %v, %s", r.app.cl != nil, r.app.pending != nil, r.app.state.ConnState)
			}
			if state == "probing" {
				r.wantBanner("engine: reloading (probing)")
			} else {
				r.wantNoEngineBanner()
			}
		})
	}
}

// An engine that answers hello and then drops the connection before status
// is answered is gone: probing is no longer what is seen, and the 15 seconds
// run from the loss.
func TestReloadConnectionDroppedAfterHelloIsALoss(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	r.stopping(101, "run-1", "r1")
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-2", ReloadID: "r1", State: "probing"}
		e.closeAfterHello = true
	})
	seq := r.app.reloadSeq
	next := r.dial()
	r.wantBanner("engine: reloading (probing)")
	_, again := r.app.Update(next())
	if again == nil {
		t.Fatal("the TUI stopped trying after the connection dropped")
	}
	r.wantBanner("engine: reloading")
	if r.app.reloadSeq == seq || r.app.pending != nil || r.app.lastHello != nil {
		t.Fatalf("after the drop: deadline %d (was %d), pending %v, last hello %v", r.app.reloadSeq, seq, r.app.pending != nil, r.app.lastHello)
	}
	r.deadline()
	r.wantBanner("engine: restart not confirmed")
}

// A /resume while an engine has answered hello on a connection being made
// gives that connection up: nothing answers until the next does.
func TestReloadResumeWhileStatusIsInFlightIsALoss(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	r.stopping(101, "run-1", "r1")
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-2", ReloadID: "r1", State: "probing"}
	})
	next := r.dial()
	r.wantBanner("engine: reloading (probing)")
	seq := r.app.reloadSeq
	r.resume()
	if r.app.pending != nil || r.app.reloadSeq == seq {
		t.Fatalf("after /resume: pending %v, deadline %d (was %d)", r.app.pending != nil, r.app.reloadSeq, seq)
	}
	r.wantBanner("engine: reloading")
	// The given-up connection's status and subscribe are of an ended attempt.
	r.app.Update(next())
	if r.app.cl != nil || r.app.state.ConnState != ConnStateReconnecting {
		t.Fatal("an ended attempt's connection was taken up")
	}
	r.deadline()
	r.wantBanner("engine: restart not confirmed")
}

// A late accepted reply takes up the latest hello an engine answered and is
// held to answer: the new engine answering probing before the reply was
// handled is shown as probing, whether the hello came alone or with a
// connection.
func TestReloadLateAcceptedAfterAProbingHello(t *testing.T) {
	for _, how := range []string{"hello alone", "connected"} {
		t.Run(how, func(t *testing.T) {
			r := newReloadRig(t)
			r.connect()
			cmd := dispatch(r.app, "/reload")
			reply := cmd()
			r.lose()
			r.wantBanner("engine: reconnecting")
			r.eng.set(func(e *reloadEngine) {
				e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-2", ReloadID: "r1", State: "probing"}
				if how == "hello alone" {
					e.statusErr = &wire.Error{Code: wire.ErrorCodeInternal}
				}
			})
			r.connect()
			if r.app.state.Reload != nil {
				t.Fatalf("reload %+v before the accepted reply", r.app.state.Reload)
			}
			seq, chains := r.app.reloadSeq, r.app.probeSeq
			r.app.Update(reply)
			r.wantBanner("engine: reloading (probing)")
			switch how {
			case "hello alone":
				if r.app.reloadSeq == seq {
					t.Fatal("no deadline was armed while nothing is held")
				}
				r.deadline()
				r.wantBanner("engine: restart not confirmed")
			case "connected":
				if r.app.probeSeq == chains {
					t.Fatal("no probe chain was begun on the probing engine")
				}
				r.eng.set(func(e *reloadEngine) { e.hello.State = "started" })
				r.probe()
				r.wantNoEngineBanner()
			}
		})
	}
}

// A probe's hello handled after the connection it was asked beside was lost
// proves what it proves: a started one confirms the reload, the evidence
// not lost with the connection. What it said of the moment is not taken: a
// probing one does not say an engine answers now.
func TestReloadProbeHandledAfterTheConnectionWasLost(t *testing.T) {
	for _, state := range []string{"started", "probing"} {
		t.Run(state, func(t *testing.T) {
			r := newReloadRig(t)
			r.connect()
			r.stopping(101, "run-1", "r1")
			r.eng.set(func(e *reloadEngine) {
				e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-2", ReloadID: "r1", State: "probing"}
			})
			r.connect()
			r.wantBanner("engine: reloading (probing)")
			r.eng.set(func(e *reloadEngine) { e.hello.State = state })
			_, dialProbe := r.app.Update(reloadProbeTickMsg{gen: r.app.gen, seq: r.app.probeSeq})
			answer := dialProbe()
			r.lose()
			r.wantBanner("engine: reloading")
			_, next := r.app.Update(answer)
			if next != nil {
				t.Fatal("a probe of a lost connection asked for more")
			}
			switch state {
			case "started":
				if r.app.state.Reload != nil || !r.app.confirmedReloads["r1"] {
					t.Fatalf("reload %+v confirmed %v after the probe's started hello", r.app.state.Reload, r.app.confirmedReloads)
				}
				r.deadline()
				r.wantBanner("engine: reconnecting")
			case "probing":
				r.wantBanner("engine: reloading")
				r.deadline()
				r.wantBanner("engine: restart not confirmed")
			}
		})
	}
}

// v12 section 6 and v6 addendum 1 section 3: a refusal that arrives after a
// later turn did, since the check runs beside other clients' turns, is
// placed where the chat ends as it arrives, so a chat following at the
// bottom shows it; a turn that arrives after it follows it.
func TestReloadLateRefusalIsShownWhileFollowing(t *testing.T) {
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) {
		e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: []string{"late roster refusal", "and its second line"}}
	})
	r.connect()
	addTurn(r.app, "t1", 1, "approved", "first question", "first answer")
	cmd := dispatch(r.app, "/reload")
	reply := cmd()
	// Another client's turn arrives, with an answer taller than the window,
	// before the engine's refusal is handled.
	var answer []string
	for i := range 80 {
		answer = append(answer, fmt.Sprintf("new answer %d", i))
	}
	addTurn(r.app, "t2", 2, "approved", "second question", strings.Join(answer, "\n"))
	if v := r.app.View(); !strings.Contains(v, "new answer 79") {
		t.Fatalf("the chat is not at the bottom before the refusal:\n%s", v)
	}

	r.app.Update(reply)
	v := r.app.View()
	if !strings.Contains(v, "late roster refusal") || !strings.Contains(v, "and its second line") {
		t.Fatalf("the refusal that arrived is out of sight of a chat at the bottom:\n%s", v)
	}
	body := chatBody(r.app)
	a2, n := strings.Index(body, "new answer 79"), strings.Index(body, "late roster refusal")
	if a2 < 0 || n < a2 {
		t.Fatalf("order: second answer %d, notice %d:\n%s", a2, n, body)
	}

	// A turn that arrives after the notice follows it, and the chat follows
	// that turn.
	addTurn(r.app, "t3", 3, "approved", "third question", "third answer")
	body = chatBody(r.app)
	n, a3 := strings.Index(body, "late roster refusal"), strings.Index(body, "third answer")
	if n < 0 || a3 < n {
		t.Fatalf("order: notice %d, third answer %d:\n%s", n, a3, body)
	}
	if v := r.app.View(); !strings.Contains(v, "third answer") {
		t.Fatalf("the chat stopped following at the notice:\n%s", v)
	}
}

// v12 sections 5 and 6: a stale hello of an earlier connection's unrelated
// run neither confirms a reload nor ends its observation. Only what a stale
// hello proves, that an engine started with a reload's id, is taken from it.
func TestReloadStaleHelloOfAnotherRunDoesNotEndANewerObservation(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	// A /resume dials; its connection answers run-1 started, and the answer
	// is held back while another /resume replaces the attempt.
	r.resume()
	ctx, cancel := context.WithTimeout(r.app.ctx, 5*time.Second)
	defer cancel()
	stale := dialCmd(ctx, r.app.gen, r.eng.socket, 0)()
	if _, ok := stale.(dialedMsg); !ok {
		t.Fatalf("the dial gave %T", stale)
	}
	r.resume()
	r.connect()

	// A reload of run-1 is confirmed by run-2's started hello; then run-2
	// reloads in turn.
	r.stopping(101, "run-1", "r1")
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-2", ReloadID: "r1", State: "started"}
	})
	r.connect()
	r.wantNoEngineBanner()
	r.stopping(102, "run-2", "r2")
	r.wantBanner("engine: reloading")

	// The held-back answer of the earlier attempt arrives: run-1 started,
	// without r2. It is not the engine that is up, and it ends nothing.
	r.app.Update(stale)
	if r.app.state.Reload == nil || r.app.state.Reload.ID != "r2" {
		t.Fatalf("reload %+v after a stale hello of an unrelated run", r.app.state.Reload)
	}
	r.wantBanner("engine: reloading")
	r.deadline()
	r.wantBanner("engine: restart not confirmed")
}

// v12 section 6: an engine answering without the reload's id is some other
// start. One the TUI connects to while it is still probing is read again
// until it says started, with no event to wait for after the barrier (R9);
// its started hello ends the observation as any other start does.
func TestReloadAnotherStartProbingThenStartedEndsTheObservation(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	r.stopping(101, "run-1", "r1")
	// The reload's start failed; a start by hand is probing, with no id.
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-3", State: "probing"}
	})
	chains := r.app.probeSeq
	r.connect()
	// (probing) is the reload's own restart; this engine is not it.
	r.wantBanner("engine: reloading")
	if r.app.probeSeq == chains {
		t.Fatal("no probe chain was begun on the probing engine")
	}
	if next := r.probe(); next == nil {
		t.Fatal("the chain ended while the engine answers probing")
	}
	r.wantBanner("engine: reloading")
	// A deadline while connected to an answering engine says nothing.
	r.deadline()
	r.wantBanner("engine: reloading")

	// The barrier passes with no event: the next probe reads started.
	r.eng.set(func(e *reloadEngine) { e.hello.State = "started" })
	next := r.probe()
	r.wantNoEngineBanner()
	if r.app.state.Reload != nil || r.app.confirmedReloads["r1"] {
		t.Fatalf("reload %+v confirmed %v after another start", r.app.state.Reload, r.app.confirmedReloads)
	}
	if next == nil && !r.app.statusDirty {
		t.Fatal("status was not asked again after the other start")
	}
	if r.probe() != nil {
		t.Fatal("the chain went on after the other start")
	}
}

// An engine that answers hello and drops the connection before status and
// subscribe are answered is redialed with the backoff a failing dial has,
// not in a tight loop; a connection made, or a /resume, starts it over.
func TestRedialBacksOffAfterAConnectionDroppedAfterHello(t *testing.T) {
	r := newReloadRig(t)
	want := []time.Duration{minBackoff, 2 * minBackoff, 4 * minBackoff, 8 * minBackoff, 16 * minBackoff, maxBackoff, maxBackoff}
	for i, w := range want {
		if got := r.app.nextRedial(); got != w {
			t.Fatalf("delay %d = %s, want %s", i, got, w)
		}
	}
	r.app.redial = 0

	r.eng.set(func(e *reloadEngine) { e.closeAfterHello = true })
	for i, w := range want[1:3] {
		next := r.dial()
		_, again := r.app.Update(next())
		if again == nil {
			t.Fatal("the TUI stopped trying after the connection dropped")
		}
		if r.app.redial != w {
			t.Fatalf("after drop %d the next wait is %s, want %s", i, r.app.redial, w)
		}
	}
	r.eng.set(func(e *reloadEngine) { e.closeAfterHello = false })
	r.connect()
	if r.app.redial != 0 || r.app.state.ConnState != ConnStateConnected {
		t.Fatalf("after connecting: wait %s, %s", r.app.redial, r.app.state.ConnState)
	}
	r.app.redial = maxBackoff
	r.resume()
	if r.app.redial != 0 {
		t.Fatalf("after /resume: wait %s", r.app.redial)
	}
}

// v6 addendum 1 section 3 and addendum 8 section 2: a notice that followed a
// turn still held back by the first load keeps its place among the turns the
// chat draws. A turn that arrives after it is drawn after it, so a chat at the
// bottom follows that turn's answer, and the notice takes its own turn's place
// when the held read lands.
func TestReloadNoticeDuringFirstLoadDoesNotHideALaterTurn(t *testing.T) {
	r := newReloadRig(t)
	lines := refusalLines(64)
	r.eng.set(func(e *reloadEngine) { e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: lines} })
	r.connect()
	// Both turns are known from before; the conversation is opened with every
	// read held, and only the first record lands.
	addTurn(r.app, "t1", 1, "approved", "first question", "first answer")
	addTurn(r.app, "t2", 2, "approved", "second question", "second answer")
	seq := openHeld(r.app, "convB", "t1", "t2")
	landRead(r.app, "t1", seq["t1"], &wire.TurnReply{State: "approved", Mode: "review"})
	if !r.app.firstLoadInProgress() {
		t.Fatal("the first load is not holding the second turn")
	}
	if drawn := r.app.chatDrawn(); len(drawn) != 0 {
		t.Fatalf("the chat draws %v, want nothing while every turn is held", drawn)
	}

	r.dispatch("/reload")
	if v := r.app.View(); !strings.Contains(v, "refusal 00:") {
		t.Fatalf("the refusal is not shown during the first load:\n%s", v)
	}

	// A new turn of the conversation arrives while the second read is held.
	var answer []string
	for i := range 80 {
		answer = append(answer, fmt.Sprintf("next answer %d", i))
	}
	r.app.state.Scope.add("t3")
	addTurn(r.app, "t3", 3, "approved", "third question", strings.Join(answer, "\n"))
	body := chatBody(r.app)
	n, a3 := strings.Index(body, "refusal 63"), strings.Index(body, "next answer 79")
	if n < 0 || a3 < 0 || a3 < n {
		t.Fatalf("order during the load: notice %d, third answer %d:\n%s", n, a3, body)
	}
	if v := r.app.View(); !strings.Contains(v, "next answer 79") || strings.Contains(v, "refusal 00:") {
		t.Fatalf("a chat at the bottom does not show the later turn's last rows during the load:\n%s", v)
	}

	// The held read lands and the held turns are drawn: drawn after the
	// notice was received, they stand after it, as the new turn does.
	landRead(r.app, "t2", seq["t2"], &wire.TurnReply{State: "approved", Mode: "review"})
	if r.app.firstLoadInProgress() {
		t.Fatal("the first load did not end")
	}
	body = chatBody(r.app)
	n, a1, a2, a3 := strings.Index(body, "refusal 63"), strings.Index(body, "first answer"), strings.Index(body, "second answer"), strings.Index(body, "next answer 79")
	if n < 0 || a1 < n || a2 < a1 || a3 < a2 {
		t.Fatalf("order after the reveal: notice %d, first %d, second %d, third %d:\n%s", n, a1, a2, a3, body)
	}
	if v := r.app.View(); !strings.Contains(v, "next answer 79") || strings.Contains(v, "refusal 00:") {
		t.Fatalf("a chat at the bottom does not show the later turn's last rows after the reveal:\n%s", v)
	}
}

// v12 sections 5 and 6: an accepted reply handled late, of a reload whose
// start failed and whose observation some other start ended, does not replace
// the observation of a newer reload; the newer engine's probing hello is what
// the strip shows.
func TestReloadLateAcceptedOfAFailedReloadDoesNotReplaceANewerObservation(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	cmd := dispatch(r.app, "/reload")
	reply := cmd()
	r.stopping(101, "run-1", "r1")
	r.wantBanner("engine: reloading")
	// r1's start failed; a start by hand ends its observation.
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-3", State: "started"}
	})
	r.connect()
	r.wantNoEngineBanner()
	// run-3 reloads in turn.
	r.stopping(102, "run-3", "r2")
	r.wantBanner("engine: reloading")

	// The accepted reply of r1 is handled only now.
	r.app.Update(reply)
	if rl := r.app.state.Reload; rl == nil || rl.ID != "r2" || rl.OldRun != "run-3" {
		t.Fatalf("reload %+v after a late reply of an earlier reload", r.app.state.Reload)
	}
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-4", ReloadID: "r2", State: "probing"}
	})
	r.connect()
	r.wantBanner("engine: reloading (probing)")
}

// A late accepted reply of a reload whose observation ended reopens nothing,
// with no newer reload observed either: the engine that is up is not
// restarting.
func TestReloadLateAcceptedOfAnEndedObservationReopensNothing(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	cmd := dispatch(r.app, "/reload")
	reply := cmd()
	r.stopping(101, "run-1", "r1")
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-3", State: "started"}
	})
	r.connect()
	r.wantNoEngineBanner()
	r.app.Update(reply)
	if r.app.state.Reload != nil {
		t.Fatalf("reload %+v reopened by a late reply", r.app.state.Reload)
	}
	r.wantNoEngineBanner()
}

// v12 sections 5 and 6: an accepted reply handled late, of a reload whose
// stopping event was never handled because the connection was lost first,
// does not replace the observation of a newer reload either. The stopping
// event of the newer reload is live and begins its observation; the older
// reply then changes nothing, and the newer engine's probing hello is what
// the strip shows.
func TestReloadLateAcceptedAfterAMissedStoppingDoesNotReplaceANewerObservation(t *testing.T) {
	r := newReloadRig(t)
	r.connect()
	cmd := dispatch(r.app, "/reload")
	reply := cmd()
	// The connection goes before stopping(r1) is read; r1's start fails and
	// a start by hand follows.
	r.lose()
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-3", State: "started"}
	})
	r.connect()
	r.wantNoEngineBanner()
	// run-3 reloads in turn.
	r.stopping(102, "run-3", "r2")
	r.wantBanner("engine: reloading")

	// The accepted reply of r1 is handled only now.
	r.app.Update(reply)
	if rl := r.app.state.Reload; rl == nil || rl.ID != "r2" || rl.OldRun != "run-3" {
		t.Fatalf("reload %+v after a late reply of a reload never observed", r.app.state.Reload)
	}
	r.eng.set(func(e *reloadEngine) {
		e.hello = wire.HelloReply{Features: []string{wire.FeatureTurns}, Protocol: wire.ProtocolVersion, RunID: "run-4", ReloadID: "r2", State: "probing"}
	})
	r.connect()
	r.wantBanner("engine: reloading (probing)")
}

// v12 section 3 tests the roster before the open turn, so a refusal can come
// while a turn is open. The notice stands after what the chat had drawn of
// that turn, its input and progress line, and the answer the turn draws later
// stands after the notice: a chat at the bottom shows the answer's last rows
// (v6 addendum 1, sections 3 and 4), with the notice in the scrollback above.
func TestReloadRefusalDuringAnOpenTurnDoesNotHideItsAnswer(t *testing.T) {
	r := newReloadRig(t)
	lines := refusalLines(64)
	r.eng.set(func(e *reloadEngine) { e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: lines} })
	r.connect()
	addTurn(r.app, "t1", 1, "reviewers_dispatched", "running question", "")
	if v := r.app.View(); !strings.Contains(v, "turn in progress") {
		t.Fatalf("the open turn is not shown:\n%s", v)
	}
	r.dispatch("/reload")
	v := r.app.View()
	if !strings.Contains(v, "refusal 00:") {
		t.Fatalf("the refusal is not shown while the turn is open:\n%s", v)
	}
	body := chatBody(r.app)
	q, p, n := strings.Index(body, "running question"), strings.Index(body, "turn in progress"), strings.Index(body, "refusal 63")
	if q < 0 || p < q || n < p {
		t.Fatalf("order while open: question %d, progress %d, notice %d:\n%s", q, p, n, body)
	}

	// The same turn completes with an answer taller than the window.
	var answer []string
	for i := range 80 {
		answer = append(answer, fmt.Sprintf("completed answer %d", i))
	}
	addTurn(r.app, "t1", 1, "approved", "running question", strings.Join(answer, "\n"))
	body = chatBody(r.app)
	q, n, a0, a79 := strings.Index(body, "running question"), strings.Index(body, "refusal 63"), strings.Index(body, "completed answer 0"), strings.Index(body, "completed answer 79")
	if q < 0 || n < q || a0 < n || a79 < a0 {
		t.Fatalf("order once complete: question %d, notice %d, answer %d..%d:\n%s", q, n, a0, a79, body)
	}
	if strings.Contains(body, "turn in progress") {
		t.Fatalf("the progress line outlived the turn:\n%s", body)
	}
	if v := r.app.View(); !strings.Contains(v, "completed answer 79") || strings.Contains(v, "refusal 00:") {
		t.Fatalf("a chat at the bottom does not show the open turn's answer:\n%s", v)
	}
	// A turn that arrives after the notice follows the completed one.
	addTurn(r.app, "t2", 2, "approved", "second question", "second answer")
	body = chatBody(r.app)
	n, a79, a2 := strings.Index(body, "refusal 63"), strings.Index(body, "completed answer 79"), strings.Index(body, "second answer")
	if n < 0 || a79 < n || a2 < a79 {
		t.Fatalf("order with a later turn: notice %d, answer %d, second %d:\n%s", n, a79, a2, body)
	}
	if v := r.app.View(); !strings.Contains(v, "second answer") {
		t.Fatalf("the chat stopped following at the notice:\n%s", v)
	}
}

// toolFrames delivers, through Update, a tool call of attempt at1 of turn t1
// that was accepted and then executed: one new tool line of the progress
// item.
func (r *reloadRig) toolCall(seq int64, id, name string) {
	r.t.Helper()
	if _, ok := r.app.state.Attempts["at1"]; !ok {
		r.app.state.Attempts["at1"] = AttemptInfo{ID: "at1", TurnID: "t1", Participant: "alice", Phase: "author"}
	}
	r.app.Update(eventMsg{gen: r.app.gen, frame: chatFrame(r.t, seq, wire.EventKindToolCallAccepted, map[string]any{
		"call_id": id, "attempt_id": "at1", "participant": "alice", "name": name, "class": "none"})})
	r.app.Update(eventMsg{gen: r.app.gen, frame: chatFrame(r.t, seq+1, wire.EventKindToolResult, map[string]any{
		"call_id": id, "result_id": "r" + id, "status": "executed", "byte_len": 9})})
}

// wantBodyOrder fails unless each text is found in body after the one before it.
func wantBodyOrder(t *testing.T, body string, texts ...string) {
	t.Helper()
	last := -1
	for _, want := range texts {
		at := strings.Index(body, want)
		if at < 0 {
			t.Fatalf("%q is not shown:\n%s", want, body)
		}
		if at < last {
			t.Fatalf("%q is out of order:\n%s", want, body)
		}
		last = at
	}
}

// wantWhole fails unless every row of the item is adjacent to the next: no
// notice stands inside it.
func wantWhole(t *testing.T, rows []FollowRow, item string) {
	t.Helper()
	first, last := -1, -1
	for i, r := range rows {
		if r.Item == item {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		t.Fatalf("no row of %s", item)
	}
	for i := first; i <= last; i++ {
		if rows[i].Item != item {
			t.Fatalf("%s is cut at row %d by %s", item, i, rows[i].Item)
		}
	}
}

// The rule of engineNotice: a notice stands before the first item that was
// not drawn when it was received or whose source has changed since, between
// whole items; its place moves only upward, an item once after it stays after
// it, and a later notice never stands before an earlier one. Whether an item
// changed is read from its source key alone: rows that differ with the same
// key are the same item drawn otherwise, and the same rows with another key
// are a changed item. The seen mark of a view moves before a notice that came
// to stand before the mark's item.
func TestNoticePlacedBetweenWholeItems(t *testing.T) {
	t1 := []FollowRow{
		{Item: "t1/blank", Char: 0, End: 1},
		{Item: "t1/input", Char: 0, End: 10},
		{Item: "t1/progress", Char: 0, End: 30},
	}
	t2 := []FollowRow{
		{Item: "t2/blank", Char: 0, End: 1},
		{Item: "t2/input", Char: 0, End: 8},
		{Item: "t2/answer", Char: 0, End: 12},
	}
	// The source keys of the items, as turnRows gives them beside the rows.
	s1 := map[string]string{"t1/blank": "blank", "t1/input": "first question", "t1/progress": "author running"}
	s2 := map[string]string{"t2/blank": "blank", "t2/input": "second question", "t2/answer": "second answer"}
	keysOf := func(ms ...map[string]string) map[string]string {
		out := map[string]string{}
		for _, m := range ms {
			for k, v := range m {
				out[k] = v
			}
		}
		return out
	}
	// Every item drawn and unchanged: after every turn.
	n := engineNotice{id: 1, drawn: keysOf(s1)}
	if p := placeNotices([]engineNotice{n}, nil, [][]FollowRow{t1}, []map[string]string{s1}); p[0].slot != 1 || p[0].row != 0 || len(p[0].overtook) != 0 {
		t.Fatalf("unchanged turn: place %+v, want after it", p[0])
	}
	// A turn not drawn at receipt stands after the notice, whole.
	if p := placeNotices([]engineNotice{n}, nil, [][]FollowRow{t1, t2}, []map[string]string{s1, s2}); p[0].slot != 1 || p[0].row != 0 {
		t.Fatalf("a later turn: place %+v, want before it", p[0])
	}
	// The turn drawn at another width: the progress item's rows differ, its
	// source does not. Nothing changed, so the notice stays after the turn.
	narrow := []FollowRow{t1[0], t1[1], {Item: "t1/progress", Char: 0, End: 18}, {Item: "t1/progress", Char: 18, End: 30}}
	if p := placeNotices([]engineNotice{n}, nil, [][]FollowRow{narrow, t2}, []map[string]string{s1, s2}); p[0].slot != 1 || p[0].row != 0 || len(p[0].overtook) != 0 {
		t.Fatalf("the same items at another width: place %+v, want after the first turn", p[0])
	}
	// The progress item gained a tool call: its source changed. The notice
	// stands before the whole item, and the item is overtaken.
	grown := []FollowRow{t1[0], t1[1], {Item: "t1/progress", Char: 0, End: 30}, {Item: "t1/progress", Char: 30, End: 50}}
	grownKeys := keysOf(s1, map[string]string{"t1/progress": "author running, one tool call"})
	p := placeNotices([]engineNotice{n}, nil, [][]FollowRow{grown, t2}, []map[string]string{grownKeys, s2})
	if p[0].slot != 0 || p[0].row != 2 || len(p[0].overtook) != 1 || p[0].overtook[0] != "t1/progress" {
		t.Fatalf("a changed item: place %+v, want before the progress item, overtaking it", p[0])
	}
	// The item's source returns to what it was at receipt: it stays after
	// the notice, and is not overtaken again.
	if p := placeNotices([]engineNotice{n}, nil, [][]FollowRow{t1, t2}, []map[string]string{s1, s2}); p[0].slot != 0 || p[0].row != 2 || len(p[0].overtook) != 0 {
		t.Fatalf("an item once after the notice: place %+v, want still before the progress item", p[0])
	}
	// An item that replaced its placeholder in place, under the same id,
	// stands whole after the notice: the answer "loading…" that loaded,
	// whether to a longer text or to one of the same length.
	loading := []FollowRow{t2[0], t2[1], {Item: "t2/answer", Char: 0, End: 8}}
	loadingKeys := keysOf(s2, map[string]string{"t2/answer": "candidate not yet fetched"})
	n2 := engineNotice{id: 2, drawn: keysOf(loadingKeys)}
	loaded := []FollowRow{t2[0], t2[1], {Item: "t2/answer", Char: 0, End: 40}, {Item: "t2/answer", Char: 40, End: 80}}
	if p := placeNotices([]engineNotice{n2}, nil, [][]FollowRow{loading}, []map[string]string{loadingKeys}); p[0].slot != 1 {
		t.Fatalf("loading: place %+v, want after the turn", p[0])
	}
	if p := placeNotices([]engineNotice{n2}, nil, [][]FollowRow{loaded}, []map[string]string{s2}); p[0].slot != 0 || p[0].row != 2 {
		t.Fatalf("loaded: place %+v, want before the whole answer", p[0])
	}
	n3 := engineNotice{id: 5, drawn: keysOf(loadingKeys)}
	if p := placeNotices([]engineNotice{n3}, nil, [][]FollowRow{loading}, []map[string]string{s2}); p[0].slot != 0 || p[0].row != 2 {
		t.Fatalf("loaded to the same length: place %+v, want before the whole answer", p[0])
	}
	// A later notice whose rule would put it before an earlier one stands
	// with it: neither moves down.
	early := engineNotice{id: 3, drawn: keysOf(s1, s2)}
	late := engineNotice{id: 4, drawn: keysOf(map[string]string{"t1/blank": "blank"})}
	ps := placeNotices([]engineNotice{early, late}, nil, [][]FollowRow{t1, t2}, []map[string]string{s1, s2})
	if ps[0].slot != 0 || ps[0].row != 1 || ps[1].slot != 0 || ps[1].row != 1 {
		t.Fatalf("places %+v, want both before t1/input", ps)
	}

	// Drawn, through the chat's own builder: the notice's rows stand between
	// whole items, and the seen mark follows the rule.
	a := chatApp(t)
	a.height = 16
	addTurn(a, "t1", 1, "approved", "first question", numbered("first answer", 30))
	addTurn(a, "t2", 2, "author_dispatched", "second question", "")
	a.state.CurrentTurn = "t2"
	a.state.Attempts["at1"] = AttemptInfo{ID: "at1", TurnID: "t2", Participant: "alice", Phase: "author"}
	press(a, tea.KeyMsg{Type: tea.KeyHome})
	if l := a.layoutChat(); l.bottom || l.count != 0 {
		t.Fatalf("after Home: bottom %t, count %d", l.bottom, l.count)
	}
	a.addEngineNotice(a.opening, a.chatDrawn(), []string{"one line"})
	a.chatLaidOut, a.chatKeptValid = false, false
	l := a.layoutChat()
	wantBodyOrder(t, strings.Join(l.lines, "\n"), "second question", "turn in progress", reloadRefusedHeadline, "one line")
	if l.count != 2 {
		t.Fatalf("count after the notice = %d, want its 2 rows", l.count)
	}
	// The progress item gains a tool line: it stands whole after the notice,
	// and the mark, which was at the end of the progress line, moves before
	// the notice, so the notice's rows and the item's count as new.
	a.state = applyEvidence(a.state, "t2", 3, wire.EventKindToolCallAccepted, evBody(map[string]any{
		"call_id": "c1", "attempt_id": "at1", "participant": "alice", "name": "search_docs", "class": "none"}))
	a.chatLaidOut, a.chatKeptValid = false, false
	l = a.layoutChat()
	wantBodyOrder(t, strings.Join(l.lines, "\n"), "second question", reloadRefusedHeadline, "one line", "turn in progress", "search_docs")
	wantWhole(t, l.rows, "t2/progress")
	wantWhole(t, l.rows, "notice/1")
	if l.count != 4 {
		t.Fatalf("count after the tool line = %d, want 4: the notice's 2 rows, the progress line and the tool line", l.count)
	}
}

// Opus, round 5: an approved turn whose answer had not loaded, drawn as
// "loading…", is filled in under the same item after the refusal. The answer
// stands whole after the notice, and a chat at the bottom follows it.
func TestReloadNoticeStandsBeforeTheAnswerThatLoadsAfterIt(t *testing.T) {
	r := newReloadRig(t)
	lines := refusalLines(64)
	r.eng.set(func(e *reloadEngine) { e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: lines} })
	r.connect()
	addTurn(r.app, "t1", 1, "approved", "the question", "placeholder")
	delete(r.app.content.data, "candidate:cand-t1") // the candidate's content is still being fetched
	r.app.chatLaidOut, r.app.chatKeptValid = false, false
	if v := r.app.View(); !strings.Contains(v, "loading…") {
		t.Fatalf("the answer is not loading:\n%s", v)
	}
	r.dispatch("/reload")
	wantBodyOrder(t, chatBody(r.app), "the question", "approved by", "loading…", reloadRefusedHeadline, "refusal 63", "refusal 00")
	if v := r.app.View(); !strings.Contains(v, "refusal 00:") {
		t.Fatalf("the refusal is not shown:\n%s", v)
	}

	var answer []string
	for i := range 80 {
		answer = append(answer, fmt.Sprintf("completed answer %d", i))
	}
	r.app.Update(contentMsg{ref: "candidate:cand-t1", data: strings.Join(answer, "\n")})
	body := chatBody(r.app)
	wantBodyOrder(t, body, "the question", "approved by", reloadRefusedHeadline, "refusal 63", "refusal 00", "completed answer 0", "completed answer 1", "completed answer 79")
	if strings.Contains(body, "loading…") {
		t.Fatalf("the placeholder outlived the answer:\n%s", body)
	}
	l := r.app.layoutChat()
	wantWhole(t, l.rows, "t1/answer")
	if v := r.app.View(); !strings.Contains(v, "completed answer 79") || strings.Contains(v, "refusal 00:") {
		t.Fatalf("a chat at the bottom does not show the loaded answer's last rows:\n%s", v)
	}
}

// Opus, round 5: a turn whose input was not loaded, drawn as "(input not
// loaded)", has it filled in under the same item after the refusal. The input
// stands whole after the notice, and the turn's outcome and answer with it.
func TestReloadNoticeStandsBeforeTheInputThatLoadsAfterIt(t *testing.T) {
	r := newReloadRig(t)
	r.eng.set(func(e *reloadEngine) {
		e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: []string{"the refusal line"}}
	})
	r.connect()
	addTurn(r.app, "t1", 1, "approved", "", "the answer")
	if v := r.app.View(); !strings.Contains(v, "(input not loaded)") {
		t.Fatalf("the input is not the placeholder:\n%s", v)
	}
	r.dispatch("/reload")
	wantBodyOrder(t, chatBody(r.app), "(input not loaded)", "approved by", "the answer", "the refusal line")

	ti := r.app.state.Turns["t1"]
	ti.InputRef = "input:t1"
	r.app.state.Turns["t1"] = ti
	r.app.Update(contentMsg{ref: "input:t1", data: "the question that was asked"})
	body := chatBody(r.app)
	wantBodyOrder(t, body, "the refusal line", "the question that was asked", "approved by", "the answer")
	if strings.Contains(body, "(input not loaded)") {
		t.Fatalf("the placeholder outlived the input:\n%s", body)
	}
	l := r.app.layoutChat()
	wantWhole(t, l.rows, "t1/input")
	if v := r.app.View(); !strings.Contains(v, "the answer") {
		t.Fatalf("a chat at the bottom does not show the turn:\n%s", v)
	}
}

// Sol, round 5: a tool call arrives in the progress item after the refusal.
// The item stands whole after the notice, the rows of each item are adjacent,
// and the scroll model works across the notice: Home then Down twice lands on
// the notice's first row, and Up reaches the question.
func TestReloadNoticeBeforeTheProgressItemThatGrows(t *testing.T) {
	r := newReloadRig(t)
	lines := refusalLines(64)
	r.eng.set(func(e *reloadEngine) { e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: lines} })
	r.connect()
	addTurn(r.app, "t1", 1, "author_dispatched", "the question", "")
	r.app.state.CurrentTurn = "t1"
	r.dispatch("/reload")
	wantBodyOrder(t, chatBody(r.app), "the question", "turn in progress", reloadRefusedHeadline, "refusal 00")

	r.toolCall(101, "c1", "search_docs")
	l := r.app.layoutChat()
	body := strings.Join(l.lines, "\n")
	wantBodyOrder(t, body, "the question", reloadRefusedHeadline, "refusal 63", "refusal 00", "turn in progress", "search_docs")
	wantWhole(t, l.rows, "t1/progress")
	wantWhole(t, l.rows, "notice/1")
	if n := len(l.rows); l.rows[n-2].Item != "t1/progress" || l.rows[n-1].Item != "t1/progress" || l.rows[n-1].Char != l.rows[n-2].End {
		t.Fatalf("the progress item's last rows %+v", l.rows[n-2:])
	}

	press(r.app, tea.KeyMsg{Type: tea.KeyHome})
	pressN(r.app, tea.KeyDown, 2)
	l = r.app.layoutChat()
	if l.first != 2 || l.rows[2].Item != "notice/1" || !strings.Contains(l.lines[2], reloadRefusedHeadline) {
		t.Fatalf("after Home and Down twice the first row is %d (%s), want 2, the notice's headline", l.first, l.rows[l.first].Item)
	}
	if first := window(r.app)[0]; !strings.Contains(first, reloadRefusedHeadline) {
		t.Fatalf("the window's first row is %q, want the headline", first)
	}
	press(r.app, tea.KeyMsg{Type: tea.KeyUp})
	l = r.app.layoutChat()
	if l.first != 1 || !strings.Contains(l.lines[1], "the question") {
		t.Fatalf("after Up the first row is %d (%q), want the question", l.first, l.lines[l.first])
	}
	if first := window(r.app)[0]; !strings.Contains(first, "the question") {
		t.Fatalf("the window's first row is %q, want the question", first)
	}
}

// Sol, round 5: with the chat away from the bottom and its mark at the end
// of the running turn's progress line, a refusal of 64 lines adds 65 rows,
// and a tool call that then arrives puts the progress item after the notice.
// The mark, set when the progress line stood before the notice, stands
// before it still, so the conversation line counts every row after it: the
// notice's 65, the progress line and the tool line.
func TestReloadNoticeCountsEveryNewRowWhenTheProgressItemMovesAfterIt(t *testing.T) {
	r := newReloadRig(t)
	lines := refusalLines(64)
	r.eng.set(func(e *reloadEngine) { e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: lines} })
	r.connect()
	r.app.workDir = "/ws" // so the conversation line has room for the count
	addTurn(r.app, "t0", 1, "approved", "earlier question", numbered("earlier answer", 80))
	addTurn(r.app, "t1", 2, "author_dispatched", "the question", "")
	r.app.state.CurrentTurn = "t1"
	if v := r.app.View(); !strings.Contains(v, "turn in progress") {
		t.Fatalf("the running turn is not at the bottom:\n%s", v)
	}
	press(r.app, tea.KeyMsg{Type: tea.KeyHome})
	if l := r.app.layoutChat(); l.bottom || l.count != 0 || strings.Contains(conversationLine(r.app), "new lines") {
		t.Fatalf("after Home: bottom %t, count %d, line %q", l.bottom, l.count, conversationLine(r.app))
	}

	r.dispatch("/reload")
	if l, line := r.app.layoutChat(), conversationLine(r.app); l.count != 65 || !strings.Contains(line, "↓ 65 new lines") {
		t.Fatalf("after the refusal the count is %d and the conversation line reads %q, want 65 new lines", l.count, line)
	}

	r.toolCall(101, "c1", "search_docs")
	l := r.app.layoutChat()
	wantBodyOrder(t, strings.Join(l.lines, "\n"), "earlier answer 79", "the question", reloadRefusedHeadline, "refusal 00", "turn in progress", "search_docs")
	wantWhole(t, l.rows, "t1/progress")
	if line := conversationLine(r.app); l.count != 67 || !strings.Contains(line, "↓ 67 new lines") {
		t.Fatalf("after the tool call the count is %d and the conversation line reads %q, want 67 new lines: the notice's 65, the progress line and the tool line", l.count, line)
	}
	if l.first != 0 {
		t.Fatalf("the first row moved to %d", l.first)
	}
	// Another tool call grows the item that is already after the notice:
	// one more row, and no row counted twice.
	r.toolCall(103, "c2", "read_file")
	if line := conversationLine(r.app); !strings.Contains(line, "↓ 68 new lines") {
		t.Fatalf("after the second tool call the conversation line reads %q, want 68 new lines", line)
	}
	press(r.app, tea.KeyMsg{Type: tea.KeyEnd})
	if l := r.app.layoutChat(); !l.bottom || l.count != 0 {
		t.Fatalf("after End: bottom %t, count %d", l.bottom, l.count)
	}
}
