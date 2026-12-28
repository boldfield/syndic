package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const authorText = "the answer is 42"

// largestFrame is the biggest frame any server instance in this binary wrote.
var largestFrame atomic.Int64

func observeLargest(n int) {
	for {
		cur := largestFrame.Load()
		if int64(n) <= cur || largestFrame.CompareAndSwap(cur, int64(n)) {
			return
		}
	}
}

func TestMain(m *testing.M) {
	code := m.Run()
	if n := largestFrame.Load(); n > wire.MaxFrameBytes {
		fmt.Fprintf(os.Stderr, "a server wrote a frame of %d bytes, over the %d limit\n", n, wire.MaxFrameBytes)
		code = 1
	}
	os.Exit(code)
}

// serving is a Server on a real socket in a temp directory.
type serving struct {
	t        *testing.T
	srv      *server.Server
	paths    lockfile.Paths
	done     chan struct{} // closed when Serve has returned
	serveErr error
	cancel   context.CancelFunc
	frames   atomic.Int64 // largest frame since resetFrames
}

func (s *serving) resetFrames() { s.frames.Store(0) }

func (s *serving) maxFrame() int64 { return s.frames.Load() }

// serve starts a server over eng, store and h. The server is closed when the
// test ends.
func serve(t *testing.T, eng server.Engine, store *journal.Store, h *hub.Hub) *serving {
	t.Helper()
	return serveWith(t, eng, store, h, nil)
}

// serveWith is serve with a change to the server's options before it starts.
func serveWith(t *testing.T, eng server.Engine, store *journal.Store, h *hub.Hub, tune func(*server.Options)) *serving {
	t.Helper()
	dir, err := os.MkdirTemp("", "srv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	s := &serving{t: t, paths: lockfile.Paths{Dir: dir, Socket: filepath.Join(dir, "engine.sock"), Lock: filepath.Join(dir, "engine.lock")}}
	opts := server.Options{
		Paths:  s.paths,
		Engine: eng,
		Store:  store,
		Hub:    h,
		FrameObserver: func(n int) {
			observeLargest(n)
			for {
				cur := s.frames.Load()
				if int64(n) <= cur || s.frames.CompareAndSwap(cur, int64(n)) {
					return
				}
			}
		},
	}
	if tune != nil {
		tune(&opts)
	}
	s.srv = server.New(opts)
	if err := s.srv.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.done = make(chan struct{})
	go func() {
		s.serveErr = s.srv.Serve(ctx)
		close(s.done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-s.done:
		case <-time.After(10 * time.Second):
			t.Error("Serve did not return after cancel")
		}
		_ = s.srv.Close()
	})
	return s
}

func (s *serving) dial() *client.Client {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := client.Dial(ctx, s.paths.Socket, "test", "0")
	if err != nil {
		s.t.Fatalf("Dial: %v", err)
	}
	s.t.Cleanup(func() { _ = c.Close() })
	return c
}

// rawConn is a client that speaks frames directly.
type rawConn struct {
	t    *testing.T
	c    net.Conn
	r    *wire.Reader
	w    *wire.Writer
	tail *tailReader
}

// tailReader remembers the last byte read through it, so the end of a
// connection can be told to fall at a frame boundary.
type tailReader struct {
	r    io.Reader
	last byte
}

func (t *tailReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 {
		t.last = p[n-1]
	}
	return n, err
}

// atBoundary reports whether everything read so far ends with a whole frame.
func (t *tailReader) atBoundary() bool { return t.last == 0 || t.last == '\n' }

func (s *serving) raw() *rawConn {
	s.t.Helper()
	c, err := net.Dial("unix", s.paths.Socket)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = c.Close() })
	tail := &tailReader{r: c}
	return &rawConn{t: s.t, c: c, r: wire.NewReader(tail), w: wire.NewWriter(c), tail: tail}
}

func (r *rawConn) send(id, typ string, body any) {
	r.t.Helper()
	f, err := wire.NewRequest(id, typ, body)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.w.Write(f); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rawConn) read() wire.Frame {
	r.t.Helper()
	if err := r.c.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
		r.t.Fatal(err)
	}
	f, err := r.r.Read()
	if err != nil {
		r.t.Fatalf("read frame: %v", err)
	}
	return f
}

func (r *rawConn) wantError(code string) wire.Error {
	r.t.Helper()
	f := r.read()
	if f.Type != "error" {
		r.t.Fatalf("frame type %q, want error %q: %s", f.Type, code, f.Body)
	}
	var e wire.Error
	if err := json.Unmarshal(f.Body, &e); err != nil {
		r.t.Fatal(err)
	}
	if e.Code != code {
		r.t.Fatalf("error code %q, want %q", e.Code, code)
	}
	return e
}

func (r *rawConn) wantClosed() {
	r.t.Helper()
	if err := r.c.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
		r.t.Fatal(err)
	}
	if f, err := r.r.Read(); err == nil {
		r.t.Fatalf("connection still open, read %s %s", f.Type, f.Body)
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		r.t.Fatal("connection not closed")
	}
}

// noticeGuaranteed reports whether a subscriber that stops reading must be
// sent the lagging notice before it is closed. On Linux the server keeps room
// in the socket for it (room_linux.go); elsewhere it may close without it.
func noticeGuaranteed() bool { return runtime.GOOS == "linux" }

// readToLagging reads r after the server has dropped it as lagging, passing
// every other frame to each, until the lagging notice, which it checks and
// returns, followed by the end. Where the notice is not guaranteed, a clean
// end at a frame boundary in its place returns nil.
func (r *rawConn) readToLagging(each func(wire.Frame)) *wire.Error {
	r.t.Helper()
	if err := r.c.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
		r.t.Fatal(err)
	}
	for {
		f, err := r.r.Read()
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				r.t.Fatal("connection not closed")
			}
			if noticeGuaranteed() || !errors.Is(err, io.EOF) || !r.tail.atBoundary() {
				r.t.Fatalf("read %v, want the lagging notice", err)
			}
			return nil
		}
		if f.Type != "error" {
			each(f)
			continue
		}
		var e wire.Error
		if f.ID != "" || json.Unmarshal(f.Body, &e) != nil || e.Code != "lagging" {
			r.t.Fatalf("frame = %s %q %s, want lagging with an empty id", f.Type, f.ID, f.Body)
		}
		if e.LastSeq == nil {
			r.t.Fatalf("lagging without last_seq: %s", f.Body)
		}
		r.wantClosed()
		return &e
	}
}

func (r *rawConn) hello() {
	r.t.Helper()
	r.send("h", wire.RequestHello, wire.HelloRequest{Client: "raw", Protocol: wire.ProtocolVersion, Features: []string{wire.FeatureTurns}})
	if f := r.read(); f.Type != "reply" || f.ID != "h" {
		r.t.Fatalf("hello reply = %+v", f)
	}
}

func soloReq(id string) wire.SubmitRequest {
	preset := "solo"
	return wire.SubmitRequest{SubmissionID: id, Input: "question", Preset: &preset}
}

func reviewReq(id string) wire.SubmitRequest {
	return wire.SubmitRequest{SubmissionID: id, Input: "what is the answer?"}
}

func approve() fake.Step {
	return enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
	})
}

func newHarness(t *testing.T) *enginetest.Harness {
	t.Helper()
	scripts := map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText), enginetest.Reply(authorText), enginetest.Reply(authorText)},
		"reviewer": {approve(), approve(), approve()},
	}
	return enginetest.New(t, enginetest.RosterTOML, scripts)
}

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func waitTerminal(t *testing.T, h *enginetest.Harness, turnID string) *journal.TurnRow {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		row, err := h.Store.GetTurn(turnID)
		if err != nil {
			t.Fatal(err)
		}
		if row.TerminalState != "" {
			return row
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("turn %s never ended", turnID)
	return nil
}

func TestHandshakeProtocolMismatch(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)

	r := s.raw()
	r.send("1", wire.RequestHello, wire.HelloRequest{Client: "raw", Protocol: 1})
	r.wantError("protocol")
	r.wantClosed()
}

// TestHandshakeLiteralV1Hello writes the bytes a version 1 client sends: the
// envelope itself says v 1.
func TestHandshakeLiteralV1Hello(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)

	r := s.raw()
	line := `{"v":1,"id":"1","type":"hello","body":{"client":"old","client_version":"0","protocol":1}}` + "\n"
	if _, err := r.c.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	r.wantError("protocol")
	r.wantClosed()
}

func TestV1ClientRefusedAndHealthMembersOnTheWire(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	ctx := ctxT(t)
	c := s.dial()
	if c.Hello().Protocol != 2 {
		t.Fatalf("hello protocol = %d", c.Hello().Protocol)
	}

	sus, err := c.Suspend(ctx, wire.SuspendRequest{Participant: ptrTo("author"), Reason: "maintenance"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sus.Rows) == 0 {
		t.Fatalf("suspend rows = %+v", sus.Rows)
	}
	roster, err := config.Load(h.RosterPath)
	if err != nil {
		t.Fatal(err)
	}
	ep := roster.Endpoints[0]
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	until := time.Now().Add(time.Hour)
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		if err := tx.SetHealthLastResult(ep.Name, "llama2", journal.LastResult{Class: "server_fault", TransportStatus: "http_500", At: at}); err != nil {
			return err
		}
		return tx.RecordCooldown(journal.Cooldown{ScopeKey: config.ScopeKey(ep), Identity: config.DerivedIdentity(ep), NotBefore: until, Cause: "rate_limited", ObservedAt: time.Now()})
	}); err != nil {
		t.Fatal(err)
	}
	st, err := c.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Cooldowns) != 1 || st.Cooldowns[0].Cause != "rate_limited" || st.Cooldowns[0].NotBefore == nil {
		t.Fatalf("status cooldowns = %+v", st.Cooldowns)
	}
	var author wire.Participant
	for _, p := range st.Participants {
		if p.ID == "author" {
			author = p
		}
	}
	if author.State != "suspended" || author.Health == nil || author.Health.Cause != "operator" || author.Health.Row == "" {
		t.Fatalf("author = state %q health %+v", author.State, author.Health)
	}
	lr := author.Health.LastResult
	if lr == nil || lr.Class != "server_fault" || lr.TransportStatus != "http_500" || lr.At != "2026-01-02T03:04:05Z" {
		t.Fatalf("health last_result = %+v", lr)
	}
	if author.Cooling == nil || author.Cooling.Cause != "rate_limited" || author.Cooling.Until == nil || author.Cooling.Unbounded {
		t.Fatalf("author cooling = %+v", author.Cooling)
	}
	suspended := 0
	for _, row := range st.Health {
		if row.State == "suspended" && row.Cause == "operator" {
			suspended++
		}
	}
	if suspended == 0 {
		t.Fatalf("status health = %+v", st.Health)
	}

	res, err := c.Resume(ctx, wire.ResumeRequest{Participant: ptrTo("author")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) == 0 || res.Rows[0].State != "trial" {
		t.Fatalf("resume reply = %+v", res)
	}
	if _, err := c.Resume(ctx, wire.ResumeRequest{Scope: ptrTo("nowhere")}); err == nil {
		t.Fatal("scope without clear_cooldown accepted")
	}

	st, err = c.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range st.Participants {
		if p.ID == "author" && p.State != "trial" {
			t.Fatalf("author state after resume = %q", p.State)
		}
	}
}

func TestHandshakeFirstFrameNotHello(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)

	r := s.raw()
	r.send("1", wire.RequestStatus, struct{}{})
	r.wantError("protocol")
	r.wantClosed()
}

func TestOversizedClientFrame(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)

	for _, afterHello := range []bool{false, true} {
		r := s.raw()
		if afterHello {
			r.hello()
		}
		junk := append(bytes.Repeat([]byte("x"), 2<<20), '\n')
		go func() { _, _ = r.c.Write(junk) }()
		r.wantError("frame")
		r.wantClosed()
	}
}

func TestSocketMode(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)

	info, err := os.Stat(s.paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket mode = %o, want 600", perm)
	}
}

func TestBadRequests(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	cases := []struct {
		name string
		typ  string
		body string
	}{
		{"unknown type", "frobnicate", `{}`},
		{"submit missing input", wire.RequestSubmit, `{"submission_id":"x"}`},
		{"cancel empty body", wire.RequestCancel, `{}`},
		{"cancel not an object", wire.RequestCancel, `[1]`},
		{"cancel wrong type", wire.RequestCancel, `{"turn_id":5}`},
		{"override missing reason", wire.RequestOverride, `{"turn_id":"t"}`},
		{"release missing pool", wire.RequestRelease, `{"reason":"r"}`},
		{"turn empty body", wire.RequestTurn, `{}`},
		{"transcript empty body", wire.RequestTranscript, `{}`},
		{"content missing limit", wire.RequestContent, `{"ref":"msg:1","offset":0}`},
		{"subscribe missing since_seq", wire.RequestSubscribe, `{}`},
		{"status not an object", wire.RequestStatus, `[1]`},
		{"unsubscribe not an object", wire.RequestUnsubscribe, `"x"`},
	}
	for i, tc := range cases {
		id := fmt.Sprintf("b%d", i)
		if err := r.w.Write(wire.Frame{ID: id, Type: tc.typ, Body: json.RawMessage(tc.body)}); err != nil {
			t.Fatal(err)
		}
		f := r.read()
		if f.ID != id || f.Type != "error" {
			t.Fatalf("%s: got %s id %q: %s", tc.name, f.Type, f.ID, f.Body)
		}
		var e wire.Error
		if err := json.Unmarshal(f.Body, &e); err != nil || e.Code != "bad_request" {
			t.Fatalf("%s: error = %s, want bad_request", tc.name, f.Body)
		}
	}

	// Explicitly empty reasons are the engine's to refuse.
	r.send("o", wire.RequestOverride, wire.OverrideRequest{TurnID: "nope", Reason: ""})
	if e := r.wantError("reason_required"); e.Code != "reason_required" {
		t.Fatal("override with empty reason did not reach the engine")
	}
	// An unknown turn is not_found, not an internal error.
	r.send("t", wire.RequestTurn, wire.TurnRequest{TurnID: "nope"})
	r.wantError("not_found")
	r.send("tr", wire.RequestTranscript, wire.TranscriptRequest{TurnID: "nope"})
	r.wantError("not_found")
	r.send("c", wire.RequestContent, wire.ContentRequest{Ref: "msg:nope", Limit: 10})
	r.wantError("not_found")
}

func TestSoloTurnEndToEnd(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	if hello := c.Hello(); hello.RunID == "" || hello.Protocol != wire.ProtocolVersion {
		t.Fatalf("hello = %+v", hello)
	}
	st, err := c.Status(ctx)
	if err != nil || len(st.Participants) == 0 || st.RunID != c.Hello().RunID {
		t.Fatalf("status = %+v, %v", st, err)
	}

	reply, err := c.Submit(ctx, soloReq("solo-1"))
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, reply.TurnID)

	turn, err := c.Turn(ctx, reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if turn.State != engine.StateSoloComplete || turn.Mode != "solo" || turn.Preset != "solo" {
		t.Fatalf("turn = %+v", turn)
	}
	if turn.TerminalReason == nil || *turn.TerminalReason == "" {
		t.Fatalf("terminal reason missing: %+v", turn)
	}
	if len(turn.Attempts) != 1 || turn.Attempts[0].Participant != "author" || turn.Attempts[0].Status == "" || turn.Attempts[0].TransportStatus == "" {
		t.Fatalf("attempts = %+v", turn.Attempts)
	}
	if len(turn.Verdicts) != 0 || len(turn.OpenBlocks) != 0 {
		t.Fatalf("verdicts %+v blocks %+v", turn.Verdicts, turn.OpenBlocks)
	}
	if turn.CandidateHash != nil {
		t.Logf("solo turn carries candidate hash %s", *turn.CandidateHash)
	}
	if turn.Budget.Projected == nil {
		t.Fatalf("budget missing: %+v", turn.Budget)
	}

	tr, err := c.Transcript(ctx, reply.TurnID, "", 0)
	if err != nil || len(tr.Items) == 0 {
		t.Fatalf("transcript = %+v, %v", tr, err)
	}
	var sawAuthor bool
	for _, it := range tr.Items {
		body, err := c.Content(ctx, it.Ref)
		if err != nil {
			t.Fatalf("content %s: %v", it.Ref, err)
		}
		if int64(len(body)) != it.ByteLen {
			t.Fatalf("content %s: %d bytes, item says %d", it.Ref, len(body), it.ByteLen)
		}
		if strings.Contains(string(body), authorText) {
			sawAuthor = true
		}
	}
	if !sawAuthor {
		t.Fatal("no transcript item holds the author's text")
	}

	// Cancel of a finished turn is the engine's answer, whatever it is, and
	// reaches the client as the same result the engine gives directly.
	want := h.Engine.Cancel(reply.TurnID)
	got := c.Cancel(ctx, reply.TurnID)
	var wantWire, gotWire *wire.Error
	if errors.As(want, &wantWire) != errors.As(got, &gotWire) || (wantWire != nil && wantWire.Code != gotWire.Code) {
		t.Fatalf("cancel via socket = %v, direct = %v", got, want)
	}
}

// A deliberate turn's per-phase projection, stored in its budget record, is
// returned by the turn reply that /budget renders.
func TestTurnReplyCarriesPhaseProjection(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	turnID, err := h.Store.CreateTurn(h.Engine.Hello().RunID, "review", nil)
	if err != nil {
		t.Fatal(err)
	}
	budget := `{"projected":30,"worst_case_projected":30,"limit":100,"phases":[{"phase":"integration","participant":"author","estimated_tokens":20,"max_output_tokens":4},{"phase":"integration_repair","participant":"author","estimated_tokens":2,"max_output_tokens":4}]}`
	if err := h.Store.SetTurnBudget(turnID, json.RawMessage(budget)); err != nil {
		t.Fatal(err)
	}
	turn, err := c.Turn(ctx, turnID)
	if err != nil {
		t.Fatal(err)
	}
	want := []wire.PhaseEstimate{
		{Phase: "integration", Participant: "author", EstimatedTokens: 20, MaxOutputTokens: 4},
		{Phase: "integration_repair", Participant: "author", EstimatedTokens: 2, MaxOutputTokens: 4},
	}
	if !slices.Equal(turn.Budget.Phases, want) {
		t.Fatalf("phases = %+v, want %+v", turn.Budget.Phases, want)
	}
}

func TestReviewTurnEndToEnd(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	reply, err := c.Submit(ctx, reviewReq("review-1"))
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, reply.TurnID)

	turn, err := c.Turn(ctx, reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if turn.State != engine.StateApproved || turn.Mode != "review" {
		t.Fatalf("turn = %+v", turn)
	}
	if turn.TerminalReason == nil || *turn.TerminalReason != "all_approved" {
		t.Fatalf("terminal reason = %v", turn.TerminalReason)
	}
	// Terminal delivery may or may not have begun by now; it comes after
	// the author and review attempts.
	if len(turn.Attempts) < 2 || turn.Attempts[0].Phase != "author" || turn.Attempts[1].Phase != "review" {
		t.Fatalf("attempts = %+v", turn.Attempts)
	}
	if len(turn.Verdicts) != 1 || !turn.Verdicts[0].Parsed || turn.Verdicts[0].ValidationStatus != "valid" {
		t.Fatalf("verdicts = %+v", turn.Verdicts)
	}
	if turn.CandidateHash == nil || *turn.CandidateHash == "" {
		t.Fatalf("candidate hash missing: %+v", turn)
	}
	row, err := h.Store.GetTurn(reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	cand, err := h.Store.GetCandidate(row.CandidateID)
	if err != nil || cand.ContentHash != *turn.CandidateHash {
		t.Fatalf("candidate hash %v, journal says %+v (%v)", *turn.CandidateHash, cand, err)
	}
	if turn.EstimatedPromptTokens <= 0 {
		t.Fatalf("estimated prompt tokens = %d", turn.EstimatedPromptTokens)
	}

	tr, err := c.Transcript(ctx, reply.TurnID, "", 1)
	if err != nil || len(tr.Items) != 1 || tr.NextCursor == nil {
		t.Fatalf("first transcript page = %+v, %v", tr, err)
	}
	rest, err := c.Transcript(ctx, reply.TurnID, *tr.NextCursor, 0)
	if err != nil || len(rest.Items) == 0 {
		t.Fatalf("second transcript page = %+v, %v", rest, err)
	}
}

func TestOpenTurnBusyAndCancel(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	release := h.Hold("author")
	reply, err := c.Submit(ctx, reviewReq("open-1"))
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(reply.TurnID, engine.StateAuthorDispatched)

	turn, err := c.Turn(ctx, reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if turn.State != engine.StateAuthorDispatched || turn.TerminalReason != nil {
		t.Fatalf("open turn = %+v", turn)
	}
	if len(turn.Attempts) != 1 || len(turn.Verdicts) != 0 {
		t.Fatalf("open turn attempts %+v verdicts %+v", turn.Attempts, turn.Verdicts)
	}
	if st, err := c.Status(ctx); err != nil || len(st.TurnsOpen) != 1 || st.TurnsOpen[0] != reply.TurnID {
		t.Fatalf("status turns_open = %+v, %v", st.TurnsOpen, err)
	}

	_, err = c.Submit(ctx, reviewReq("open-2"))
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.ErrorCodeBusy || we.TurnID == nil || *we.TurnID != reply.TurnID {
		t.Fatalf("second submit error = %v, want busy with turn_id %s", err, reply.TurnID)
	}

	if err := c.Cancel(ctx, reply.TurnID); err != nil {
		t.Fatal(err)
	}
	release()
	turn, err = c.Turn(ctx, reply.TurnID)
	if err != nil || turn.State != engine.StateCancelled {
		t.Fatalf("after cancel: %+v, %v", turn, err)
	}
}

func TestContentPagingAndFrameBound(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	// 12 MiB of the bytes that cost the most to JSON-escape.
	pattern := []byte("\"\\\x01\x1f\t\n\r\"\\ab")
	body := bytes.Repeat(pattern, (12<<20)/len(pattern)+1)[:12<<20]
	ref := seedOutput(t, h, body)

	s.resetFrames()
	got, err := c.Content(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("fetched %d bytes, want %d, and they differ", len(got), len(body))
	}
	if n := s.maxFrame(); n == 0 || n >= 512<<10 {
		t.Fatalf("largest frame during the fetch = %d bytes, want under %d", n, 512<<10)
	}

	// A limit over the page size is clamped.
	r := s.raw()
	r.hello()
	r.send("c", wire.RequestContent, wire.ContentRequest{Ref: ref, Offset: 0, Limit: 1000000})
	f := r.read()
	if f.Type != "reply" {
		t.Fatalf("content reply = %s %s", f.Type, f.Body)
	}
	var page wire.ContentReply
	if err := json.Unmarshal(f.Body, &page); err != nil {
		t.Fatal(err)
	}
	raw, err := wire.DecodePage(page.Data)
	if err != nil || len(raw) != wire.MaxContentPageBytes || page.Total != int64(len(body)) {
		t.Fatalf("page of %d bytes (%v), total %d", len(raw), err, page.Total)
	}
}

// emitFlood commits n events of the given payload size in separate
// transactions.
func emitFlood(t *testing.T, h *hub.Hub, n, size int) {
	t.Helper()
	payload, err := json.Marshal(map[string]string{"pad": strings.Repeat("p", size)})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		err := h.Tx(func(tx *journal.Tx, emit hub.Emit) error {
			return emit("", "flood", json.RawMessage(payload))
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// emitBatches commits n events of the given payload size, batch to a
// transaction.
func emitBatches(t *testing.T, h *hub.Hub, n, size, batch int) {
	t.Helper()
	payload, err := json.Marshal(map[string]string{"pad": strings.Repeat("p", size)})
	if err != nil {
		t.Fatal(err)
	}
	for n > 0 {
		k := min(batch, n)
		err := h.Tx(func(tx *journal.Tx, emit hub.Emit) error {
			for i := 0; i < k; i++ {
				if err := emit("", "flood", json.RawMessage(payload)); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		n -= k
	}
}

func TestReplayThenLive(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	// Replaying 300 flooded events can outlast ctxT's 20s on a loaded host.
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)

	reply, err := c.Submit(ctx, soloReq("replay-1"))
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, reply.TurnID)
	partway, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}
	partway -= 2

	// Keep writing while the subscriber replays and goes live.
	const extra = 300
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		emitFlood(t, h.Hub, extra, 64)
	}()
	live, err := c.Subscribe(ctx, partway)
	if err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	last, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}
	if live <= partway {
		t.Fatalf("live_from_seq %d not after since_seq %d", live, partway)
	}

	next := partway + 1
	for next <= last {
		ev, err := c.NextEvent(ctx)
		if err != nil {
			t.Fatalf("waiting for seq %d: %v", next, err)
		}
		if ev.Seq != next {
			t.Fatalf("got seq %d, want %d", ev.Seq, next)
		}
		next++
	}
}

func TestProbeRowsReplayFromZero(t *testing.T) {
	h := newHarness(t)
	if err := h.Store.AppendEvent("probe_completed", json.RawMessage(`{"endpoint":"local"}`)); err != nil {
		t.Fatal(err)
	}
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	if _, err := c.Subscribe(ctx, 0); err != nil {
		t.Fatal(err)
	}
	last, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for seq := int64(0); seq < last; {
		ev, err := c.NextEvent(ctx)
		if err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, ev.Kind)
		seq = ev.Seq
	}
	if !contains(kinds, "probe_completed") || !contains(kinds, "engine_started") {
		t.Fatalf("replay from 0 = %v", kinds)
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func TestRestartReplaysCurrentRun(t *testing.T) {
	h := newHarness(t)
	oldFirst := h.Engine.Hello().RunFirstSeq

	eng, err := engine.New(engine.Options{
		Store:         h.Store,
		Hub:           h.Hub,
		RosterPath:    h.RosterPath,
		EngineVersion: enginetest.EngineVersion,
		Clock:         h.Clock,
		NewAdapter: func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error) {
			return fake.New(nil, fake.Options{DefaultReportedModel: enginetest.DefaultReportedModel}), enginetest.AdapterVersion, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })

	s := serve(t, eng, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)
	first := c.Hello().RunFirstSeq
	if first <= oldFirst {
		t.Fatalf("run_first_seq %d not after the first run's %d", first, oldFirst)
	}
	if _, err := c.Subscribe(ctx, first-1); err != nil {
		t.Fatal(err)
	}
	ev, err := c.NextEvent(ctx)
	if err != nil || ev.Kind != "run_opened" || ev.Seq != first {
		t.Fatalf("first event = %+v, %v; want run_opened at %d", ev, err, first)
	}
}

func TestSubscribeReplaceAndUnsubscribe(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	seq, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}
	r.send("s1", wire.RequestSubscribe, wire.SubscribeRequest{SinceSeq: seq})
	r.send("s2", wire.RequestSubscribe, wire.SubscribeRequest{SinceSeq: seq})
	for _, id := range []string{"s1", "s2"} {
		if f := r.read(); f.Type != "reply" || f.ID != id {
			t.Fatalf("subscribe reply = %+v, want %s", f, id)
		}
	}

	// Requests are still served on a subscribed connection, and every new
	// event arrives exactly once, from the replacement alone.
	r.send("st", wire.RequestStatus, struct{}{})
	emitFlood(t, h.Hub, 3, 8)
	var events []int64
	var gotStatus bool
	for len(events) < 3 || !gotStatus {
		f := r.read()
		switch {
		case f.Type == "event":
			events = append(events, f.Seq)
		case f.Type == "reply" && f.ID == "st":
			gotStatus = true
		default:
			t.Fatalf("unexpected frame %+v", f)
		}
	}
	for i, got := range events {
		if got != seq+1+int64(i) {
			t.Fatalf("events = %v, want %d.. in order", events, seq+1)
		}
	}

	r.send("u", wire.RequestUnsubscribe, struct{}{})
	for {
		f := r.read()
		if f.Type == "reply" && f.ID == "u" {
			break
		}
		if f.Type != "event" {
			t.Fatalf("unexpected frame %+v", f)
		}
	}
	emitFlood(t, h.Hub, 2, 8)
	r.send("st2", wire.RequestStatus, struct{}{})
	if f := r.read(); f.Type != "reply" || f.ID != "st2" {
		t.Fatalf("after unsubscribe got %+v, want only the status reply", f)
	}
}

func TestLaggingSubscriberIsDisconnected(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	ctx := ctxT(t)

	slow := s.raw()
	slow.hello()
	start, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}
	slow.send("s", wire.RequestSubscribe, wire.SubscribeRequest{SinceSeq: start})
	if f := slow.read(); f.Type != "reply" {
		t.Fatalf("subscribe reply = %+v", f)
	}

	healthy := s.dial()
	if _, err := healthy.Subscribe(ctx, start); err != nil {
		t.Fatal(err)
	}

	// A turn is in progress while the flood lands.
	c := s.dial()
	release := h.Hold("author")
	turn, err := c.Submit(ctx, soloReq("lag-1"))
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(turn.TurnID, engine.StateAuthorDispatched)

	// slow reads nothing, so its socket (raised to hold a frame of the
	// largest size) and the server's queue for it fill, and the flood is more
	// than the hub queues for it besides.
	const flood = 6000
	emitBatches(t, h.Hub, flood, 1<<10, 100)
	release()
	waitTerminal(t, h, turn.TurnID)
	last, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}

	// The healthy client got everything, in order.
	for next := start + 1; next <= last; next++ {
		ev, err := healthy.NextEvent(ctx)
		if err != nil || ev.Seq != next {
			t.Fatalf("healthy client: seq %d, %v; want %d", ev.Seq, err, next)
		}
	}

	// Reading the slow connection now yields its backlog, then lagging
	// naming the last seq it was given, then the end.
	var lastSeen int64
	e := slow.readToLagging(func(f wire.Frame) {
		if f.Type != "event" {
			t.Fatalf("frame = %+v, want an event", f)
		}
		lastSeen = f.Seq
	})
	if e != nil && *e.LastSeq != lastSeen {
		t.Fatalf("last_seq = %d, last event delivered %d", *e.LastSeq, lastSeen)
	}
}

func TestDetachReconnectResubscribe(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	ctx := ctxT(t)

	release := h.Hold("author")
	a := s.dial()
	start, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Subscribe(ctx, start); err != nil {
		t.Fatal(err)
	}
	reply, err := a.Submit(ctx, reviewReq("detach-1"))
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(reply.TurnID, engine.StateAuthorDispatched)
	var lastSeq int64
	for {
		ev, err := a.NextEvent(ctx)
		if err != nil {
			t.Fatal(err)
		}
		lastSeq = ev.Seq
		if ev.Kind == "attempt_begun" {
			break
		}
	}
	if err := a.Close(); err != nil {
		t.Logf("close: %v", err)
	}

	// Every client is gone; the turn is still open.
	time.Sleep(100 * time.Millisecond)
	if row, err := h.Store.GetTurn(reply.TurnID); err != nil || row.TerminalState != "" {
		t.Fatalf("turn after the client left: %+v, %v", row, err)
	}
	release()
	row := waitTerminal(t, h, reply.TurnID)
	if row.TerminalState != engine.StateApproved {
		t.Fatalf("turn ended %q, want approved: closing every client must not cancel it", row.TerminalState)
	}

	b := s.dial()
	if _, err := b.Subscribe(ctx, lastSeq); err != nil {
		t.Fatal(err)
	}
	max, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}
	var sawApproved bool
	for next := lastSeq + 1; next <= max; next++ {
		ev, err := b.NextEvent(ctx)
		if err != nil || ev.Seq != next {
			t.Fatalf("seq %d, %v; want %d", ev.Seq, err, next)
		}
		if ev.Kind == "turn_state" && bytes.Contains(ev.Body, []byte(engine.StateApproved)) {
			sawApproved = true
		}
	}
	if !sawApproved {
		t.Fatal("reconnected client never saw the approved turn_state")
	}
	turn, err := b.Turn(ctx, reply.TurnID)
	if err != nil || turn.State != engine.StateApproved {
		t.Fatalf("turn after reconnect = %+v, %v", turn, err)
	}
}

func TestStatusHasNoSecret(t *testing.T) {
	const sentinel = "SENTINEL-SECRET-VALUE-9f3a"
	t.Setenv("SYNDIC_SERVER_TEST_KEY", sentinel)
	roster := strings.Replace(enginetest.RosterTOML, `dialect = "chat_completions_v1"`,
		"dialect = \"chat_completions_v1\"\nauth = { source = \"env\", name = \"SYNDIC_SERVER_TEST_KEY\" }", 1)
	h := enginetest.New(t, roster, map[string][]fake.Step{})
	s := serve(t, h.Engine, h.Store, h.Hub)

	r := s.raw()
	r.hello()
	r.send("st", wire.RequestStatus, struct{}{})
	f := r.read()
	if f.Type != "reply" {
		t.Fatalf("status = %s %s", f.Type, f.Body)
	}
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(sentinel)) {
		t.Fatal("status frame contains the secret")
	}
}

func TestEngineStoppingNotifiesClients(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)

	plain := s.raw()
	plain.hello()
	subscribed := s.raw()
	subscribed.hello()
	seq, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}
	subscribed.send("s", wire.RequestSubscribe, wire.SubscribeRequest{SinceSeq: seq})
	if f := subscribed.read(); f.Type != "reply" {
		t.Fatalf("subscribe reply = %+v", f)
	}

	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}

	for name, r := range map[string]*rawConn{"plain": plain, "subscribed": subscribed} {
		var got *wire.Error
		for got == nil {
			f := r.read()
			if f.Type == "event" {
				continue // engine_stopping is delivered before the notice
			}
			if f.Type != "error" || f.ID != "" {
				t.Fatalf("%s: frame = %+v, want stopping error", name, f)
			}
			var e wire.Error
			if err := json.Unmarshal(f.Body, &e); err != nil {
				t.Fatal(err)
			}
			got = &e
		}
		if got.Code != "stopping" {
			t.Fatalf("%s: error code %q, want stopping", name, got.Code)
		}
		r.wantClosed()
	}

	select {
	case <-s.done:
		if s.serveErr != nil {
			t.Fatalf("Serve returned %v", s.serveErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return when the engine stopped")
	}
}

func TestServeReturnsOnContextCancel(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	s.cancel()
	select {
	case <-s.done:
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return after cancel")
	}
	r.wantClosed()
}

// blockedHarness is a harness whose reviewer blocks.
func blockedHarness(t *testing.T) *enginetest.Harness {
	t.Helper()
	block := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high", "evidence", "remedy", "reason")
	})
	return enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": {block},
	})
}

func TestBlockedReviewTurnRecord(t *testing.T) {
	h := blockedHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	reply, err := c.Submit(ctx, reviewReq("blocked-1"))
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, reply.TurnID)

	turn, err := c.Turn(ctx, reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if turn.State != engine.StateIncomplete {
		t.Fatalf("state = %q, want %q", turn.State, engine.StateIncomplete)
	}
	if len(turn.Verdicts) != 1 || turn.Verdicts[0].Parsed != true {
		t.Fatalf("verdicts = %+v", turn.Verdicts)
	}
	wantID := turn.Verdicts[0].ID + ":b1"
	if turn.TerminalReason == nil || *turn.TerminalReason != "block:"+wantID {
		t.Fatalf("terminal reason = %v, want block:%s", turn.TerminalReason, wantID)
	}
	if len(turn.OpenBlocks) != 1 {
		t.Fatalf("open blocks = %+v", turn.OpenBlocks)
	}
	if b := turn.OpenBlocks[0]; b.ID != wantID || b.Severity != "high" || b.State != "open" {
		t.Fatalf("block = %+v, want %s high open", b, wantID)
	}
	rows, err := h.Store.OpenBlocks(reply.TurnID)
	if err != nil || len(rows) != 1 || rows[0].ID != wantID {
		t.Fatalf("journal blocks = %+v, %v", rows, err)
	}
}

// TestApproveWithChangesTurnRecord has the reviewer approve with changes. The
// verdict parsed, though it records no decision, so turn reports it parsed
// with the revision_request status.
func TestApproveWithChangesTurnRecord(t *testing.T) {
	changes := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		return fake.VerdictApproveWithChanges(req.Envelope.CandidateHash, req.Envelope.AttemptID)
	})
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": {changes},
	})
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	reply, err := c.Submit(ctx, reviewReq("changes-1"))
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, reply.TurnID)

	turn, err := c.Turn(ctx, reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if turn.State != engine.StateIncomplete {
		t.Fatalf("state = %q, want %q", turn.State, engine.StateIncomplete)
	}
	if len(turn.Verdicts) != 1 || !turn.Verdicts[0].Parsed || turn.Verdicts[0].ValidationStatus != "revision_request" {
		t.Fatalf("verdicts = %+v, want one parsed revision_request", turn.Verdicts)
	}
}

// TestNoEventAfterUnsubscribeReply floods events while the subscription is
// ended and replaced, and requires that nothing of the old subscription
// follows the reply that ended it.
func TestNoEventAfterUnsubscribeReply(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	start, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}
	r.send("s1", wire.RequestSubscribe, wire.SubscribeRequest{SinceSeq: start})
	if f := r.read(); f.Type != "reply" || f.ID != "s1" {
		t.Fatalf("subscribe reply = %+v", f)
	}

	stop := make(chan struct{})
	flooded := make(chan struct{})
	go func() {
		defer close(flooded)
		payload := json.RawMessage(`{"pad":"p"}`)
		for {
			select {
			case <-stop:
				return
			default:
			}
			err := h.Hub.Tx(func(tx *journal.Tx, emit hub.Emit) error { return emit("", "flood", payload) })
			if err != nil {
				return
			}
		}
	}()
	defer func() { close(stop); <-flooded }()

	// Take some of the flood, then replace the subscription mid-stream.
	seen := start
	for seen < start+20 {
		f := r.read()
		if f.Type != "event" {
			t.Fatalf("frame = %+v", f)
		}
		seen = f.Seq
	}
	r.send("s2", wire.RequestSubscribe, wire.SubscribeRequest{SinceSeq: seen})
	for {
		f := r.read()
		if f.Type == "reply" && f.ID == "s2" {
			break
		}
		if f.Type != "event" {
			t.Fatalf("frame = %+v", f)
		}
	}
	// After the replace reply only the replacement delivers: seq follows on
	// from since_seq with no repeat and no gap.
	next := seen + 1
	for i := 0; i < 30; i++ {
		f := r.read()
		if f.Type != "event" || f.Seq != next {
			t.Fatalf("after replace got %s seq %d, want event %d", f.Type, f.Seq, next)
		}
		next++
	}

	r.send("u", wire.RequestUnsubscribe, struct{}{})
	for {
		f := r.read()
		if f.Type == "reply" && f.ID == "u" {
			break
		}
		if f.Type != "event" {
			t.Fatalf("frame = %+v", f)
		}
	}
	// Nothing but the status reply may follow, however much is emitted.
	time.Sleep(50 * time.Millisecond)
	r.send("st", wire.RequestStatus, struct{}{})
	if f := r.read(); f.Type != "reply" || f.ID != "st" {
		t.Fatalf("after unsubscribe reply got %+v, want only the status reply", f)
	}
}

// TestStopDuringAccept stops the engine while connections are being made, to
// catch a connection published before it can be written to.
func TestStopDuringAccept(t *testing.T) {
	for i := 0; i < 20; i++ {
		h := newHarness(t)
		s := serve(t, h.Engine, h.Store, h.Hub)
		var wg sync.WaitGroup
		for j := 0; j < 8; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				conn, err := net.Dial("unix", s.paths.Socket)
				if err != nil {
					return
				}
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				_, _ = io.Copy(io.Discard, conn)
				_ = conn.Close()
			}()
		}
		if err := h.Engine.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		select {
		case <-s.done:
		case <-time.After(10 * time.Second):
			t.Fatal("Serve did not return")
		}
	}
}

// TestNonReadingSubscriberIsDropped checks that a subscriber that never reads
// is disconnected by the server without its help, and that what it finds when
// it does read is its backlog, then lagging naming the last event it was
// written, then the end.
func TestNonReadingSubscriberIsDropped(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	slow := s.raw()
	slow.hello()
	start, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}
	slow.send("s", wire.RequestSubscribe, wire.SubscribeRequest{SinceSeq: start})
	if f := slow.read(); f.Type != "reply" {
		t.Fatalf("subscribe reply = %+v", f)
	}

	const flood = 400
	emitFlood(t, h.Hub, flood, 24<<10)

	// Still without reading: the server has closed its end, so a write fails.
	waitPeerClosed(t, slow)

	var n int
	var lastEvent int64
	e := slow.readToLagging(func(f wire.Frame) {
		if f.Type != "event" {
			t.Fatalf("frame = %s %q %s, want an event", f.Type, f.ID, f.Body)
		}
		n++
		lastEvent = f.Seq
	})
	if e != nil && *e.LastSeq != lastEvent {
		t.Fatalf("last_seq = %d, want %d", *e.LastSeq, lastEvent)
	}
	if n >= flood {
		t.Fatalf("got all %d events, backlog was not cut off", n)
	}
}

// stalledSubscriber subscribes a raw client that then reads nothing while n
// large events are emitted, too few for it to lag.
func stalledSubscriber(t *testing.T, s *serving, h *enginetest.Harness, n int) *rawConn {
	t.Helper()
	r := s.raw()
	r.hello()
	start, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}
	r.send("s", wire.RequestSubscribe, wire.SubscribeRequest{SinceSeq: start})
	if f := r.read(); f.Type != "reply" {
		t.Fatalf("subscribe reply = %+v", f)
	}
	// One transaction, so the stall is well short of stallGrace when the
	// caller acts on it.
	emitBatches(t, h.Hub, n, 24<<10, n)
	return r
}

// waitServe requires Serve to return within limit.
func waitServe(t *testing.T, s *serving, limit time.Duration) {
	t.Helper()
	select {
	case <-s.done:
		if s.serveErr != nil {
			t.Fatalf("Serve returned %v", s.serveErr)
		}
	case <-time.After(limit):
		t.Fatalf("Serve did not return within %v of the engine stopping", limit)
	}
}

// TestStopWithStalledSubscriber stops the engine while a subscriber that is
// not reading has a backlog: Serve returns promptly, and the client finds
// whole events and then the stopping notice as the last frame.
func TestStopWithStalledSubscriber(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := stalledSubscriber(t, s, h, 160)
	time.Sleep(200 * time.Millisecond)

	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitServe(t, s, 5*time.Second)

	for {
		f := r.read()
		if f.Type == "event" {
			continue
		}
		var e wire.Error
		if f.Type != "error" || f.ID != "" || json.Unmarshal(f.Body, &e) != nil || e.Code != "stopping" {
			t.Fatalf("frame = %s %q %s, want stopping", f.Type, f.ID, f.Body)
		}
		break
	}
	r.wantClosed()
}

// TestStopWithUnreadReplies stops the engine while a client has asked for
// large content pages and is not reading them, so a reply write is stuck.
func TestStopWithUnreadReplies(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)

	body := bytes.Repeat([]byte(`"`), 4<<20)
	turnID, err := h.Store.CreateTurn(h.Engine.Hello().RunID, "solo", nil)
	if err != nil {
		t.Fatal(err)
	}
	attemptID, err := h.Store.BeginAttempt(turnID, "author", "author", 0, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.DB.Conn().Exec(`UPDATE attempts SET raw_output = ? WHERE id = ?`, string(body), attemptID); err != nil {
		t.Fatal(err)
	}
	r := s.raw()
	r.hello()
	for i := 0; i < 8; i++ {
		r.send(fmt.Sprintf("c%d", i), wire.RequestContent, wire.ContentRequest{Ref: "attempt:" + attemptID, Offset: int64(i) * wire.MaxContentPageBytes, Limit: wire.MaxContentPageBytes})
	}
	time.Sleep(300 * time.Millisecond)

	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitServe(t, s, 5*time.Second)
}

// stallStatus is an engine whose Status waits to be released.
type stallStatus struct {
	server.Engine
	entered chan struct{}
	release chan struct{}
}

func (e *stallStatus) Status() (wire.StatusReply, error) {
	close(e.entered)
	<-e.release
	return e.Engine.Status()
}

// TestNothingFollowsStopping holds a request in the engine across the stop:
// its reply, finished after the notice, is never written.
func TestNothingFollowsStopping(t *testing.T) {
	h := newHarness(t)
	eng := &stallStatus{Engine: h.Engine, entered: make(chan struct{}), release: make(chan struct{})}
	s := serve(t, eng, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	r.send("st", wire.RequestStatus, struct{}{})
	<-eng.entered

	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e := r.wantError("stopping"); e.Code != "stopping" {
		t.Fatal("no stopping notice")
	}
	close(eng.release)
	r.wantClosed()
	waitServe(t, s, 5*time.Second)
}

// TestLongReplayIsPacedByTheReader replays thousands of events from the start
// of the journal, to a client reading at full speed and to one reading with a
// small delay. Replay waits for the reader: both get every seq once, in
// order, and neither is lagging.
func TestLongReplayIsPacedByTheReader(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	const flood = 5000
	emitBatches(t, h.Hub, flood, 1<<10, 500)
	ctx := ctxT(t)
	last, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}

	fast := s.dial()
	if _, err := fast.Subscribe(ctx, 0); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	for next := int64(1); next <= last; next++ {
		ev, err := fast.NextEvent(ctx)
		if err != nil {
			t.Fatalf("after %d of %d events: %v", next-1, last, err)
		}
		if ev.Seq != next {
			t.Fatalf("got seq %d, want %d", ev.Seq, next)
		}
	}

	slow := s.raw()
	slow.hello()
	slow.send("s", wire.RequestSubscribe, wire.SubscribeRequest{SinceSeq: 0})
	if f := slow.read(); f.Type != "reply" || f.ID != "s" {
		t.Fatalf("subscribe reply = %s %q %s", f.Type, f.ID, f.Body)
	}
	for next := int64(1); next <= last; next++ {
		if next%10 == 0 {
			time.Sleep(time.Millisecond)
		}
		f := slow.read()
		if f.Type != "event" || f.Seq != next {
			t.Fatalf("got %s seq %d %s, want event %d", f.Type, f.Seq, f.Body, next)
		}
	}
}

// TestLaggingWithQueuedReplies has a subscriber that stops reading send
// requests whose replies queue behind its events: one small reply, many
// small ones, and several content pages. Whatever replies fit go ahead of
// the lagging notice; the rest are dropped, never written into the room kept
// for the notice, so on Linux the notice arrives in every case.
func TestLaggingWithQueuedReplies(t *testing.T) {
	cases := []struct {
		name string
		send func(r *rawConn, ref string) map[string]bool
	}{
		{"one status", func(r *rawConn, _ string) map[string]bool {
			r.send("st", wire.RequestStatus, struct{}{})
			return map[string]bool{"st": true}
		}},
		{"many statuses", func(r *rawConn, _ string) map[string]bool {
			ids := map[string]bool{}
			for i := 0; i < 200; i++ {
				id := fmt.Sprintf("st%d", i)
				r.send(id, wire.RequestStatus, struct{}{})
				ids[id] = true
			}
			return ids
		}},
		{"content pages", func(r *rawConn, ref string) map[string]bool {
			ids := map[string]bool{}
			for i := 0; i < 4; i++ {
				id := fmt.Sprintf("c%d", i)
				r.send(id, wire.RequestContent, wire.ContentRequest{Ref: ref, Offset: int64(i) * wire.MaxContentPageBytes, Limit: wire.MaxContentPageBytes})
				ids[id] = true
			}
			return ids
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			s := serve(t, h.Engine, h.Store, h.Hub)
			ref := seedOutput(t, h, bytes.Repeat([]byte("\"\\\x01a"), (1<<20)/4))
			slow := s.raw()
			slow.hello()
			start, err := h.Store.MaxSeq()
			if err != nil {
				t.Fatal(err)
			}
			slow.send("s", wire.RequestSubscribe, wire.SubscribeRequest{SinceSeq: start})
			if f := slow.read(); f.Type != "reply" {
				t.Fatalf("subscribe reply = %+v", f)
			}
			// Enough to fill the socket, raised to hold a frame of the
			// largest size, so the replies queue behind events.
			emitBatches(t, h.Hub, 160, 24<<10, 160)
			ids := tc.send(slow, ref)

			waitPeerClosed(t, slow)
			var lastEvent int64
			e := slow.readToLagging(func(f wire.Frame) {
				switch {
				case f.Type == "event":
					lastEvent = f.Seq
				case f.Type == "reply" && ids[f.ID]:
					delete(ids, f.ID)
				default:
					t.Fatalf("frame = %s %q %s, want an event or a reply", f.Type, f.ID, f.Body)
				}
			})
			if e == nil {
				// Closed without the notice where it is not guaranteed.
				return
			}
			if *e.LastSeq != lastEvent {
				t.Fatalf("last_seq = %d, want %d", *e.LastSeq, lastEvent)
			}
		})
	}
}

// seedOutput stores body as the raw output of a new attempt and returns its
// content ref.
func seedOutput(t *testing.T, h *enginetest.Harness, body []byte) string {
	t.Helper()
	turnID, err := h.Store.CreateTurn(h.Engine.Hello().RunID, "solo", nil)
	if err != nil {
		t.Fatal(err)
	}
	attemptID, err := h.Store.BeginAttempt(turnID, "author", "author", 0, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.DB.Conn().Exec(`UPDATE attempts SET raw_output = ? WHERE id = ?`, string(body), attemptID); err != nil {
		t.Fatal(err)
	}
	return "attempt:" + attemptID
}

// waitPeerClosed waits, without reading, for the server to close r: a write
// then fails. It writes single spaces, which never end a frame, so the server
// has nothing to answer.
func waitPeerClosed(t *testing.T, r *rawConn) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := r.c.Write([]byte(" ")); err != nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("server never closed the connection of a subscriber that does not read")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// wholeFramesFit reports whether the server can raise a socket's send buffer
// to hold a frame of the largest size and the room it keeps for a notice
// (room_linux.go), so a frame is never left partly written.
func wholeFramesFit(t *testing.T) bool {
	t.Helper()
	if runtime.GOOS != "linux" {
		return false
	}
	raw, err := os.ReadFile("/proc/sys/net/core/wmem_max")
	if err != nil {
		return false
	}
	wmemMax, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return wmemMax >= wire.MaxFrameBytes+16<<10
}

// TestNonReadingSubscriberLargeEvents has a subscriber stop reading for good
// while events larger than a default socket buffer arrive. The server closes
// it without its help. Read afterwards, it finds whole events in order and
// then lagging with last_seq, the end. Where the kernel caps the send buffer
// below one large frame, the server may have had to leave a frame partly
// written; then the whole events are followed only by the end. Another client
// is unaffected meanwhile.
func TestNonReadingSubscriberLargeEvents(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	ctx := ctxT(t)
	slow := s.raw()
	slow.hello()
	start, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}
	slow.send("s", wire.RequestSubscribe, wire.SubscribeRequest{SinceSeq: start})
	if f := slow.read(); f.Type != "reply" {
		t.Fatalf("subscribe reply = %+v", f)
	}
	const flood = 40
	emitBatches(t, h.Hub, flood, 400<<10, 10)

	waitPeerClosed(t, slow)
	other := s.dial()
	if _, err := other.Status(ctx); err != nil {
		t.Fatalf("another client's status: %v", err)
	}

	notice := wholeFramesFit(t)
	if err := slow.c.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var n int
	lastEvent := start
	for {
		f, err := slow.r.Read()
		if err != nil {
			if notice {
				t.Fatalf("after %d events: %v, want lagging", n, err)
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Fatal("connection not closed")
			}
			// A frame cut short may end the stream, but nothing may
			// follow it.
			if !errors.Is(err, io.EOF) {
				t.Fatalf("after %d events: %v, want the end", n, err)
			}
			break
		}
		if f.Type == "event" {
			if f.Seq != lastEvent+1 {
				t.Fatalf("event seq %d after %d", f.Seq, lastEvent)
			}
			n++
			lastEvent = f.Seq
			continue
		}
		var e wire.Error
		if f.Type != "error" || f.ID != "" || json.Unmarshal(f.Body, &e) != nil || e.Code != "lagging" {
			t.Fatalf("frame = %s %q, want lagging with an empty id", f.Type, f.ID)
		}
		if e.LastSeq == nil || *e.LastSeq != lastEvent {
			t.Fatalf("last_seq = %v, want %d", e.LastSeq, lastEvent)
		}
		slow.wantClosed()
		break
	}
	if n >= flood {
		t.Fatalf("got all %d events, the subscriber never lagged", n)
	}
}

// The turn record carries the latest round's author tool account, with its
// figures; a large account is carried by account_ref that the content request
// resolves, and the frame stays under the limit.
func TestTurnRecordCarriesAuthorTools(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	reply, err := c.Submit(ctx, soloReq("solo-tools"))
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, reply.TurnID)

	turn, err := c.Turn(ctx, reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	at := turn.AuthorTools
	if at == nil || at.TurnID != reply.TurnID || at.Round != 0 || at.Participant != "author" || at.AccountRef != "" ||
		at.Offered == nil || at.Withdrawn == nil || at.Withheld == nil || at.Calls == nil || at.Bound == nil || at.Limit == "" {
		t.Fatalf("author_tools = %+v", at)
	}

	long := strings.Repeat("t", 120)
	var offered []journal.AuthorToolOffered
	for i := 0; i < 200; i++ {
		offered = append(offered, journal.AuthorToolOffered{Name: fmt.Sprintf("srv/%s%03d", long, i), ProviderName: fmt.Sprintf("mcp_1_%d", i)})
	}
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		if err := tx.WriteAuthorToolAccount(journal.AuthorToolAccountInput{
			TurnID: reply.TurnID, Round: 1, Participant: "author", Line: journal.AuthorToolsLineNone, Offered: offered,
		}); err != nil {
			return err
		}
		return tx.WriteAuthorToolFigures(reply.TurnID, 1, journal.AuthorToolFigures{Calls: 5, Bound: 5, Limit: journal.AuthorToolsLimitReached})
	}); err != nil {
		t.Fatal(err)
	}
	s.resetFrames()
	turn, err = c.Turn(ctx, reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	at = turn.AuthorTools
	if at == nil || at.Round != 1 || at.AccountRef == "" || at.Offered != nil || at.Withdrawn != nil || at.Withheld != nil ||
		at.Line != journal.AuthorToolsLineNone || at.Limit != "reached" || *at.Calls != 5 {
		t.Fatalf("author_tools = %+v", at)
	}
	if n := s.maxFrame(); n == 0 || n >= 64<<10 {
		t.Errorf("largest frame = %d bytes", n)
	}
	body, err := c.Content(ctx, at.AccountRef)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.HasPrefix(text, "syndic-author-tools/v1\noffered 200\n") || strings.Contains(text, "calls ") || !strings.HasSuffix(text, "withdrawn 0\nwithheld 0\n") {
		t.Errorf("account bytes %q", text[:120])
	}
}

// A turn with no account carries no author_tools.
func TestTurnRecordWithoutAccountOmitsAuthorTools(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	var turnID string
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun(json.RawMessage(`{}`))
		if err != nil {
			return err
		}
		turnID, err = tx.CreateTurn(run, "solo", nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	r.send("t", wire.RequestTurn, wire.TurnRequest{TurnID: turnID})
	f := r.read()
	if f.Type != "reply" || strings.Contains(string(f.Body), "author_tools") {
		t.Fatalf("reply %s %s", f.Type, f.Body)
	}
}

func TestSuspendAndResumeOverTheSocket(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	r.send("a", wire.RequestSuspend, wire.SuspendRequest{Endpoint: ptrString("local"), Reason: "maintenance"})
	var sus wire.SuspendReply
	f := r.read()
	if f.Type != "reply" || f.ID != "a" {
		t.Fatalf("suspend frame = %+v", f)
	}
	if err := json.Unmarshal(f.Body, &sus); err != nil || len(sus.Rows) != 1 || sus.Rows[0].State != "suspended" {
		t.Fatalf("suspend reply = %s, %v", f.Body, err)
	}

	r.send("b", wire.RequestResume, wire.ResumeRequest{Endpoint: ptrString("local")})
	var res wire.ResumeReply
	f = r.read()
	if err := json.Unmarshal(f.Body, &res); f.Type != "reply" || err != nil || len(res.Rows) != 1 || res.Rows[0].State != "trial" {
		t.Fatalf("resume reply = %s, %v", f.Body, err)
	}

	r.send("c", wire.RequestResume, wire.ResumeRequest{Endpoint: ptrString("nope")})
	r.wantError(wire.ErrorCodeNoSuchEndpoint)
	r.send("d", wire.RequestSuspend, struct{}{})
	r.wantError(wire.ErrorCodeBadRequest)
}

func ptrString(s string) *string { return &s }

func ptrTo(s string) *string { return &s }

// A submit that omits input is accepted by the server's decoding when it
// carries retry_of (v23 delta, section 6, case 6); the engine then judges the
// source and refuses an unknown one.
func TestSubmitWithoutInputWithRetryOfReachesEngine(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	if err := r.w.Write(wire.Frame{ID: "r1", Type: wire.RequestSubmit, Body: json.RawMessage(`{"submission_id":"x","retry_of":"t1"}`)}); err != nil {
		t.Fatal(err)
	}
	f := r.read()
	var e wire.Error
	if f.Type != "error" || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeNotFound || e.Detail == nil || *e.Detail != "retry_turn_unknown" {
		t.Fatalf("reply = %s %s, want not_found retry_turn_unknown", f.Type, f.Body)
	}

	if err := r.w.Write(wire.Frame{ID: "r2", Type: wire.RequestSubmit, Body: json.RawMessage(`{"submission_id":"x"}`)}); err != nil {
		t.Fatal(err)
	}
	f = r.read()
	e = wire.Error{}
	if f.Type != "error" || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeBadRequest || e.Detail == nil || *e.Detail != "missing input" {
		t.Fatalf("reply = %s %s, want bad_request missing input", f.Type, f.Body)
	}
}

// An empty retry_of does not let a submit omit input: it is refused as a
// submit without input, not run as an ordinary submit of an empty input.
func TestSubmitWithEmptyRetryOfIsMissingInput(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	for i, body := range []string{`{"submission_id":"x","retry_of":""}`, `{"submission_id":"x","retry_of":null}`} {
		if err := r.w.Write(wire.Frame{ID: fmt.Sprintf("e%d", i), Type: wire.RequestSubmit, Body: json.RawMessage(body)}); err != nil {
			t.Fatal(err)
		}
		f := r.read()
		var e wire.Error
		if f.Type != "error" || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeBadRequest || e.Detail == nil || *e.Detail != "missing input" {
			t.Fatalf("%s: reply = %s %s, want bad_request missing input", body, f.Type, f.Body)
		}
	}
}

// TestHandshakeRefusesClientWithoutTurns: a hello that lacks the turns
// feature is refused protocol, whatever the engine's max_open_turns is (v17
// delta, section 6); one that declares it is accepted and the reply declares
// it too. The pair (base version, feature list) decides: only the current
// version with turns is accepted.
func TestHandshakeRefusesClientWithoutTurns(t *testing.T) {
	scripts := map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": {approve()},
	}
	for limit, extra := range map[string]string{
		"absent": "",
		"one":    "\n[engine]\nmax_open_turns = 1\n",
		"three":  "\n[engine]\nmax_open_turns = 3\n",
	} {
		t.Run("limit "+limit, func(t *testing.T) {
			h := enginetest.New(t, enginetest.RosterTOML+extra, scripts)
			s := serve(t, h.Engine, h.Store, h.Hub)
			cur, old := wire.ProtocolVersion, wire.ProtocolVersion-1
			for _, tc := range []struct {
				name     string
				protocol int
				features string
				accepted bool
			}{
				{"current absent", cur, ``, false},
				{"current other only", cur, `"features":["retry"],`, false},
				{"current empty list", cur, `"features":[],`, false},
				{"current turns", cur, `"features":["turns"],`, true},
				{"old absent", old, ``, false},
				{"old turns", old, `"features":["turns"],`, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					r := s.raw()
					line := fmt.Sprintf(`{"v":%d,"id":"1","type":"hello","body":{"client":"raw",%s"protocol":%d}}`+"\n", cur, tc.features, tc.protocol)
					if _, err := r.c.Write([]byte(line)); err != nil {
						t.Fatal(err)
					}
					if !tc.accepted {
						r.wantError("protocol")
						r.wantClosed()
						return
					}
					f := r.read()
					var reply wire.HelloReply
					if f.Type != "reply" || json.Unmarshal(f.Body, &reply) != nil || !slices.Contains(reply.Features, wire.FeatureTurns) {
						t.Fatalf("hello reply = %+v", f)
					}
				})
			}
		})
	}
}

func TestEventFrameCarriesTheRowsTurn(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	reply, err := c.Submit(ctx, soloReq("turn-id-1"))
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, reply.TurnID)
	if err := h.Store.AppendEvent("probe_completed", json.RawMessage(`{"endpoint":"local"}`)); err != nil {
		t.Fatal(err)
	}
	rows, err := h.Store.EventsSince(0, 100000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Subscribe(ctx, 0); err != nil {
		t.Fatal(err)
	}
	withTurn, without := 0, 0
	for _, row := range rows {
		ev, err := c.NextEvent(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if ev.Seq != row.Seq || ev.TurnID != row.TurnID {
			t.Fatalf("seq %d: frame turn_id %q, row turn %q", row.Seq, ev.TurnID, row.TurnID)
		}
		if ev.Legacy {
			t.Fatalf("seq %d: legacy set", ev.Seq)
		}
		if row.TurnID == "" {
			without++
		} else {
			withTurn++
		}
	}
	if withTurn == 0 || without == 0 {
		t.Fatalf("want rows with and without a turn, got %d and %d", withTurn, without)
	}
}

func TestEventFrameKeepsDeliverableRowNearTheFrameLimit(t *testing.T) {
	// Pad a body so the frame fits the limit without turn_id and not with it.
	f := wire.NewEvent(15, "turn_submitted", time.Unix(0, 0).UTC(), json.RawMessage(`{"x":""}`))
	f.V = wire.ProtocolVersion
	base, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	pad := wire.MaxFrameBytes - (len(base) + 1)
	f.Body = json.RawMessage(`{"x":"` + strings.Repeat("a", pad) + `"}`)
	if !server.EventFrameFits(f) {
		t.Fatal("frame without turn_id should fit exactly")
	}
	f.TurnID = "01TURN"
	if server.EventFrameFits(f) {
		t.Fatal("frame with turn_id should not fit")
	}
}

func TestEventAtTheFrameLimitIsDeliveredLiveAndReplayed(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	// Measure the turn_submitted frame, with turn_id, for a short id.
	probe, err := c.Submit(ctx, soloReq(strings.Repeat("p", 10)))
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, probe.TurnID)
	rows, err := h.Store.EventsSince(0, 100000)
	if err != nil {
		t.Fatal(err)
	}
	size := -1
	for _, row := range rows {
		if row.Kind == "turn_submitted" && row.TurnID != "" {
			f := wire.NewEvent(row.Seq, row.Kind, row.At, row.Data)
			f.TurnID = row.TurnID
			f.V = wire.ProtocolVersion
			data, err := json.Marshal(f)
			if err != nil {
				t.Fatal(err)
			}
			size = len(data) + 1
			break
		}
	}
	if size < 0 {
		t.Fatal("no turn_submitted row")
	}
	// One byte over the limit with turn_id, within it without.
	idLen := 10 + wire.MaxFrameBytes + 1 - size

	live := s.dial()
	hi := rows[len(rows)-1].Seq
	if _, err := live.Subscribe(ctx, hi); err != nil {
		t.Fatal(err)
	}
	long, err := c.Submit(ctx, soloReq(strings.Repeat("a", idLen)))
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, long.TurnID)

	check := func(name string, cl *client.Client) {
		t.Helper()
		for {
			ev, err := cl.NextEvent(ctx)
			if err != nil {
				t.Fatalf("%s: turn_submitted not delivered: %v", name, err)
			}
			if ev.Kind != "turn_submitted" || !strings.Contains(string(ev.Body), `"`+strings.Repeat("a", idLen)+`"`) {
				continue
			}
			var body struct {
				TurnID string `json:"turn_id"`
			}
			if json.Unmarshal(ev.Body, &body) != nil || body.TurnID != long.TurnID {
				t.Fatalf("%s: body turn_id %q, want %q", name, body.TurnID, long.TurnID)
			}
			// OQ-27: the frame cannot hold the body and the member.
			if ev.TurnID != "" {
				t.Fatalf("%s: turn_id %q present past the frame limit", name, ev.TurnID)
			}
			return
		}
	}
	check("live", live)
	replay := s.dial()
	if _, err := replay.Subscribe(ctx, hi); err != nil {
		t.Fatal(err)
	}
	check("replay", replay)
}
