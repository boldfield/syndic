package acceptance

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// journalCounts is what a submission request must leave as it found it: the
// journal's rows, the event sequence and the adapters' dispatch count.
type journalCounts struct {
	turns, conversations, events, closed int
	created                              int // turn_submitted and conversation_created events
	lastSeq                              int64
	dispatches                           int
}

func (s *suite) counts(t *testing.T) journalCounts {
	t.Helper()
	var c journalCounts
	conn := s.DB.Conn()
	for query, dst := range map[string]*int{
		`SELECT COUNT(*) FROM turns`:              &c.turns,
		`SELECT COUNT(*) FROM conversations`:      &c.conversations,
		`SELECT COUNT(*) FROM events`:             &c.events,
		`SELECT COUNT(*) FROM closed_submissions`: &c.closed,
	} {
		if err := conn.QueryRow(query).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	if err := conn.QueryRow(`SELECT COUNT(*) FROM events WHERE event_type IN ('turn_submitted', 'conversation_created')`).Scan(&c.created); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM events`).Scan(&c.lastSeq); err != nil {
		t.Fatal(err)
	}
	for _, a := range s.Adapters {
		c.dispatches += len(a.Calls())
	}
	return c
}

// sendSubmission writes a submission frame's bytes as given: the request id's
// spelling and the body are the test's, as no client library builds them.
func (p *rawPeer) sendSubmission(requestID, bodyJSON string) {
	p.t.Helper()
	idJSON, err := json.Marshal(requestID)
	if err != nil {
		p.t.Fatal(err)
	}
	line := `{"v":` + string(rune('0'+wire.ProtocolVersion)) + `,"id":` + string(idJSON) + `,"type":"submission","body":` + bodyJSON + "}\n"
	if _, err := p.conn.Write([]byte(line)); err != nil {
		p.t.Fatalf("write submission: %v", err)
	}
}

// submission sends the body and reads the reply, which must be a submission
// reply.
func (p *rawPeer) submission(requestID, bodyJSON string) wire.SubmissionReply {
	p.t.Helper()
	p.sendSubmission(requestID, bodyJSON)
	f := p.read()
	var reply wire.SubmissionReply
	if f.Type != "reply" || f.ID != requestID || json.Unmarshal(f.Body, &reply) != nil {
		p.t.Fatalf("reply to submission %s = %s %s %s", bodyJSON, f.Type, f.ID, f.Body)
	}
	return reply
}

// badRequest sends the body and requires bad_request with the detail ("" for
// none), returning the detail.
func (p *rawPeer) badRequest(requestID, bodyJSON, detail string) {
	p.t.Helper()
	p.sendSubmission(requestID, bodyJSON)
	f := p.read()
	var e wire.Error
	if f.Type != "error" || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeBadRequest {
		p.t.Fatalf("submission %.200s answered %s %.200s, want bad_request", bodyJSON, f.Type, f.Body)
	}
	got := ""
	if e.Detail != nil {
		got = *e.Detail
	}
	if detail != "" && got != detail {
		p.t.Fatalf("submission %.200s: detail %q, want %q", bodyJSON, got, detail)
	}
}

func idBody(id string) string {
	b, _ := json.Marshal(map[string]string{"submission_id": id})
	return string(b)
}

func closeBody(id string) string {
	b, _ := json.Marshal(map[string]any{"submission_id": id, "close": true})
	return string(b)
}

func submissionSuite(t *testing.T) *suite {
	return newSuite(t, enginetest.RosterTOML, map[string][]fake.Step{"author": repeat(8), "reviewer": repeat(8)})
}

// Cases 1, 2, 4 and 5 of section 6: a lookup of an admitted id, while its turn
// is open and after it ends; of an id never seen; a close of an admitted id;
// a submit refused busy. None writes anything or dispatches.
func TestSubmission_LookupAdmittedUnknownAndBusy(t *testing.T) {
	t.Parallel()
	s := submissionSuite(t)
	c := s.Dial(t)
	p := s.rawPeer(t, true)

	// Case 1, while the turn is open.
	release := s.h.Hold("author")
	submitted, err := c.Submit(s.ctx(), wire.SubmitRequest{SubmissionID: "open-1", Input: "what is the answer?"})
	if err != nil {
		t.Fatal(err)
	}
	open, conversation := submitted.TurnID, submitted.ConversationID
	s.WaitTurnState(open, engine.StateAuthorDispatched)
	before := s.counts(t)
	got := p.submission("r1", idBody("open-1"))
	if got.Outcome != wire.SubmissionAdmitted || got.TurnID != open || got.ConversationID != conversation || got.SubmissionID != "open-1" || got.ClosedAt != "" {
		t.Fatalf("lookup while the turn is open = %+v, want admitted for %s in %s", got, open, conversation)
	}
	if after := s.counts(t); after != before {
		t.Fatalf("a lookup changed the journal or dispatched: %+v then %+v", before, after)
	}
	release()
	s.budgetsSettled(t, c, open)

	// And after it ends.
	before = s.counts(t)
	if got = p.submission("r2", idBody("open-1")); got.Outcome != wire.SubmissionAdmitted || got.TurnID != open || got.ConversationID != conversation {
		t.Fatalf("lookup after the turn ended = %+v", got)
	}
	// Case 4: a close of an admitted id returns admitted and writes nothing; a
	// replayed submit still returns the stored reply.
	if got = p.submission("r3", closeBody("open-1")); got.Outcome != wire.SubmissionAdmitted || got.TurnID != open || got.ConversationID != conversation {
		t.Fatalf("close of an admitted id = %+v", got)
	}
	if after := s.counts(t); after != before {
		t.Fatalf("a lookup and a close of an admitted id changed the journal or dispatched: %+v then %+v", before, after)
	}
	if replay, err := c.Submit(s.ctx(), wire.SubmitRequest{SubmissionID: "open-1", Input: "what is the answer?"}); err != nil || !reflect.DeepEqual(replay, submitted) {
		t.Fatalf("replayed submit after a close = %+v, %v; want the stored reply %+v", replay, err, submitted)
	}

	// Case 2: an id never seen is unknown, nothing is written, and a later
	// submit with it is admitted.
	before = s.counts(t)
	if got = p.submission("r4", idBody("never-seen")); got.Outcome != wire.SubmissionUnknown || got.TurnID != "" || got.ConversationID != "" || got.ClosedAt != "" {
		t.Fatalf("lookup of an unseen id = %+v", got)
	}
	if after := s.counts(t); after != before {
		t.Fatalf("a lookup of an unseen id changed the journal: %+v then %+v", before, after)
	}
	later := s.Submit(t, c, "never-seen")
	s.budgetsSettled(t, c, later)
	if got = p.submission("r5", idBody("never-seen")); got.Outcome != wire.SubmissionAdmitted || got.TurnID != later {
		t.Fatalf("lookup after the later submit = %+v, want admitted for %s", got, later)
	}

	// Case 5: a submit refused busy is not recorded.
	holder, releaseHolder := s.openTurn(t, c, "holder")
	_, err = c.Submit(s.ctx(), wire.SubmitRequest{SubmissionID: "busy-1", Input: "second"})
	_ = wantRefusal(t, err, wire.ErrorCodeBusy)
	if got = p.submission("r6", idBody("busy-1")); got.Outcome != wire.SubmissionUnknown {
		t.Fatalf("lookup of an id refused busy = %+v, want unknown", got)
	}
	releaseHolder()
	s.budgetsSettled(t, c, holder)
	again := s.Submit(t, c, "busy-1")
	s.budgetsSettled(t, c, again)
	if got = p.submission("r7", idBody("busy-1")); got.Outcome != wire.SubmissionAdmitted || got.TurnID != again {
		t.Fatalf("lookup after the id was admitted later = %+v", got)
	}
}

// Case 7 and acceptance 3 of section 6, as far as this request goes: a close
// of an unseen id writes one row, a second close returns the first time, and
// the same close after a restart returns closed. It creates no turn,
// conversation or event and dispatches nothing.
func TestSubmission_CloseUnseenAndRestart(t *testing.T) {
	t.Parallel()
	scripts := map[string][]fake.Step{"author": repeat(8), "reviewer": repeat(8)}
	s := newSuite(t, enginetest.RosterTOML, scripts)
	p := s.rawPeer(t, true)

	before := s.counts(t)
	first := p.submission("c1", closeBody("to-close"))
	if first.Outcome != wire.SubmissionClosed || first.SubmissionID != "to-close" || first.ClosedAt == "" || first.TurnID != "" {
		t.Fatalf("close of an unseen id = %+v", first)
	}
	after := s.counts(t)
	want := before
	want.closed++
	if after != want {
		t.Fatalf("a close wrote more than one closed_submissions row: %+v then %+v", before, after)
	}
	s.Clock.Advance(3600 * 1e9)
	if second := p.submission("c2", closeBody("to-close")); second.Outcome != wire.SubmissionClosed || second.ClosedAt != first.ClosedAt {
		t.Fatalf("second close = %+v, want closed at %s", second, first.ClosedAt)
	}
	if got := p.submission("c3", idBody("to-close")); got.Outcome != wire.SubmissionClosed || got.ClosedAt != first.ClosedAt {
		t.Fatalf("lookup of a closed id = %+v", got)
	}
	if s.counts(t) != after {
		t.Fatal("a second close or a lookup of a closed id changed the journal")
	}

	s.Restart("", scripts)
	p = s.rawPeer(t, true)
	if got := p.submission("c4", closeBody("to-close")); got.Outcome != wire.SubmissionClosed || got.ClosedAt != first.ClosedAt {
		t.Fatalf("the same close after a restart = %+v, want closed at %s", got, first.ClosedAt)
	}
}

// Case 7: the bounds on submission_id and on the request id, and the largest
// reply.
func TestSubmission_BoundsAndLargestReply(t *testing.T) {
	t.Parallel()
	s := submissionSuite(t)
	p := s.rawPeer(t, true)

	// 257 bytes is bad_request with its detail, 256 bytes is served.
	p.badRequest("b1", idBody(strings.Repeat("x", 257)), wire.DetailSubmissionIDTooLong)
	p.badRequest("b2", closeBody(strings.Repeat("x", 257)), wire.DetailSubmissionIDTooLong)
	if s.counts(t).closed != 0 {
		t.Fatal("a refused close wrote a row")
	}

	// The largest reply: a 256-byte id under a 128-byte request id, closed and
	// answered closed, within a frame.
	longID := strings.Repeat("é", 128) // 256 bytes
	requestID := strings.Repeat("r", 128)
	got := p.submission(requestID, closeBody(longID))
	if got.Outcome != wire.SubmissionClosed || got.SubmissionID != longID || got.ClosedAt == "" {
		t.Fatalf("close of a 256-byte id under a 128-byte request id = %+v", got)
	}
	if largest, tooLarge := s.oversizedFrame(); tooLarge || largest >= wire.MaxFrameBytes {
		t.Fatalf("largest frame %d, too large %v", largest, tooLarge)
	}

	// A request id of 129 bytes writes nothing, and a lookup afterwards is
	// unknown.
	p.badRequest(strings.Repeat("r", 129), closeBody("late-id"), wire.DetailRequestIDTooLong)
	if got := p.submission("b3", idBody("late-id")); got.Outcome != wire.SubmissionUnknown {
		t.Fatalf("lookup after a close under a 129-byte request id = %+v", got)
	}

	// A request id so long that no reply but frame fits: the close writes
	// nothing and the answer is frame.
	n := frameOnlyRequestIDLength(t)
	before := s.counts(t)
	p.sendSubmission(strings.Repeat("r", n), closeBody("frame-id"))
	f := p.read()
	var e wire.Error
	if f.Type != "error" || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeFrame {
		t.Fatalf("a request id of %d bytes answered %s %.200s, want error frame", n, f.Type, f.Body)
	}
	if s.counts(t) != before {
		t.Fatal("a close under an over-long request id wrote")
	}
	p = s.rawPeer(t, true)
	if got := p.submission("b4", idBody("frame-id")); got.Outcome != wire.SubmissionUnknown {
		t.Fatalf("lookup after a close answered frame = %+v", got)
	}
}

// frameOnlyRequestIDLength finds a request id length for which the request
// itself fits a frame, the refusal request_id_too_long does not, and the frame
// refusal does.
func frameOnlyRequestIDLength(t *testing.T) int {
	t.Helper()
	size := func(id string, e *wire.Error) int {
		f, err := wire.NewError(id, e)
		if err != nil {
			t.Fatal(err)
		}
		f.V = wire.ProtocolVersion
		data, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		return len(data) + 1
	}
	detail := wire.DetailRequestIDTooLong
	for n := wire.MaxFrameBytes; n > 129; n-- {
		id := strings.Repeat("r", n)
		request := len(`{"v":2,"id":"","type":"submission","body":`+closeBody("frame-id")+"}\n") + n
		if request > wire.MaxFrameBytes {
			continue
		}
		if size(id, &wire.Error{Code: wire.ErrorCodeBadRequest, Detail: &detail}) > wire.MaxFrameBytes &&
			size(id, &wire.Error{Code: wire.ErrorCodeFrame}) <= wire.MaxFrameBytes {
			return n
		}
	}
	t.Fatal("no request id length makes only the frame refusal fit")
	return 0
}

// Case 3 of section 6, over the socket: a close of an unseen id, then a submit
// of it is refused submission_closed with the first closed_at, and creates no
// turn, conversation, event or dispatch.
func TestSubmission_ClosedIdIsNeverAdmitted(t *testing.T) {
	t.Parallel()
	s := submissionSuite(t)
	p := s.rawPeer(t, true)
	closed := p.submission("c1", closeBody("never-admitted"))
	if closed.Outcome != wire.SubmissionClosed || closed.ClosedAt == "" {
		t.Fatalf("close = %+v", closed)
	}
	before := s.counts(t)
	c := s.Dial(t)
	_, err := c.Submit(s.ctx(), wire.SubmitRequest{SubmissionID: "never-admitted", Input: "what is the answer?"})
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.ErrorCodeSubmissionClosed || we.ClosedAt == nil || *we.ClosedAt != closed.ClosedAt {
		t.Fatalf("submit of a closed id = %v, want submission_closed at %s", err, closed.ClosedAt)
	}
	if s.counts(t) != before {
		t.Fatal("a refused submit changed the journal")
	}
	if got := p.submission("c2", idBody("never-admitted")); got.Outcome != wire.SubmissionClosed {
		t.Fatalf("lookup after the refusal = %+v", got)
	}
}

// Case 6 of section 6, over two connections: a close and a submit of one id,
// sent together, many times; every run ends with exactly one of a turn and a
// closed row, and the two replies agree with which.
func TestSubmission_CloseAndSubmitFromTwoConnectionsExactlyOneWins(t *testing.T) {
	t.Parallel()
	for run := 0; run < 15; run++ {
		s := submissionSuite(t)
		p := s.rawPeer(t, true)
		c := s.Dial(t)
		var wg sync.WaitGroup
		var reply wire.SubmitReply
		var submitErr error
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			reply, submitErr = c.Submit(s.ctx(), wire.SubmitRequest{SubmissionID: "race", Input: "q"})
		}()
		go func() {
			defer wg.Done()
			<-start
			p.sendSubmission("c1", closeBody("race"))
		}()
		close(start)
		wg.Wait()
		f := p.read()
		var closeReply wire.SubmissionReply
		if f.Type != "reply" || f.ID != "c1" || json.Unmarshal(f.Body, &closeReply) != nil {
			t.Fatalf("run %d: close answered %s %s", run, f.Type, f.Body)
		}
		got := s.counts(t)
		if got.turns+got.closed != 1 {
			t.Fatalf("run %d: %d turns and %d closed rows", run, got.turns, got.closed)
		}
		if got.turns == 1 {
			if submitErr != nil || closeReply.Outcome != wire.SubmissionAdmitted || closeReply.TurnID != reply.TurnID {
				t.Fatalf("run %d: a turn exists but submit = %+v, %v and close = %+v", run, reply, submitErr, closeReply)
			}
			continue
		}
		var we *wire.Error
		if !errors.As(submitErr, &we) || we.Code != wire.ErrorCodeSubmissionClosed || closeReply.Outcome != wire.SubmissionClosed ||
			we.ClosedAt == nil || *we.ClosedAt != closeReply.ClosedAt {
			t.Fatalf("run %d: a closed row exists but submit = %v and close = %+v", run, submitErr, closeReply)
		}
	}
}
