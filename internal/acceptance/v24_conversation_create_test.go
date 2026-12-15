package acceptance

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Acceptance of the lines of section 6 of
// docs/design/v24-delta-forks-and-submissions.md that FS-09 owns, against the
// real engine behind its control socket and the fake adapter.
//
//	Case  Clause                                                            Test
//	12    a lost reply: the same request is a replay, one conversation      TestV24ConversationCreateReplay/lost_reply_is_a_replay
//	12    another name or from_turn is creation_conflict, and so is a       TestV24ConversationCreateReplay/changed_member_is_a_conflict
//	      changed name that is invalid or a changed fork point that is
//	      open or unknown
//	12    another order of members and another escaping is a replay         TestV24ConversationCreateReplay/another_order_and_escaping_is_a_replay
//	12    a replay is answered while the engine is stopping                 engine: TestCreateConversationStatesAndOrder
//	12    stopped between the conversation row and the name: a restart      TestV24ConversationCreateCrashBetweenRowAndName
//	      finds no conversation, and the request sent again creates it
//	12    two equal requests together from two connections: one created,    TestV24ConversationCreateTogether
//	      one replay, one id
//	12    after a creation: name a number, workspace beside from_turn, a    TestV24ConversationCreateReplay/bad_form_after_a_creation
//	      member twice, a lone surrogate against a stored U+FFFD
//	12    the original body under a request id of 129 bytes and of 128      TestV24ConversationCreateReplay/request_id_bound
//	12    members by name: From_turn, "name" and "name", an unknown   TestV24ConversationCreateReplay/members_by_name
//	      member beside the original's
//	12    a request id of 128 bytes whose spelling is longer                TestV24ConversationCreateReplay/escaped_request_id
//	13    open is not_forkable; unknown is not_found; workspace with       TestV24ConversationCreateForkPoints
//	      from_turn is bad_request; each stores nothing; each terminal
//	      state is accepted
//	14    a root with no from_turn has no turn, is listed after the         TestV24ConversationCreateRootWithNoTurn
//	      conversations with a turn, and its first submit takes its
//	      workspace; another workspace is workspace_mismatch
//	15    a name given at creation is returned by conversation_name and    TestV24ConversationCreateName
//	      on the list item; a later change changes neither id nor parent;
//	      an invalid name stores nothing
//	16    accepted while a turn is open in the parent                       TestV24ConversationCreateWhileTurnOpen
//	16    accepted while an apply runs                                      TestV24ConversationCreateWhileApplying
//	7     subscribers receive conversation_created{conversation_id,         TestV24ConversationCreateForkPoints
//	      from_turn?}
//	rev.  line\nbreak is probing while probing, stopping while stopping,   TestV24ConversationCreateNameStatesAtTheSocket,
//	      invalid_name otherwise; a lone surrogate is bad_request in all    engine: TestCreateConversationStatesAndOrder,
//	      three; a malformed body is bad_request for a stored and an        server: TestConversationCreateFormBeforeState
//	      unused id, and a corrected body then creates

// sendCreate writes a conversation_create frame's bytes as given: the request
// id's spelling and the body are the test's, as no client library builds them.
func (p *rawPeer) sendCreate(requestIDJSON, bodyJSON string) {
	p.t.Helper()
	line := `{"v":` + string(rune('0'+wire.ProtocolVersion)) + `,"id":` + requestIDJSON + `,"type":"conversation_create","body":` + bodyJSON + "}\n"
	if _, err := p.conn.Write([]byte(line)); err != nil {
		p.t.Fatalf("write conversation_create: %v", err)
	}
}

func quoted(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// create sends the body and requires a conversation_create reply.
func (p *rawPeer) create(requestID, bodyJSON string) wire.ConversationCreateReply {
	p.t.Helper()
	p.sendCreate(quoted(requestID), bodyJSON)
	f := p.read()
	var reply wire.ConversationCreateReply
	if f.Type != "reply" || f.ID != requestID || json.Unmarshal(f.Body, &reply) != nil {
		p.t.Fatalf("reply to conversation_create %.200s = %s %s %.300s", bodyJSON, f.Type, f.ID, f.Body)
	}
	return reply
}

// createRefused sends the body and requires an error with the code.
func (p *rawPeer) createRefused(requestID, bodyJSON, code string) wire.Error {
	p.t.Helper()
	p.sendCreate(quoted(requestID), bodyJSON)
	return p.wantCreateError(code, bodyJSON)
}

func (p *rawPeer) wantCreateError(code, bodyJSON string) wire.Error {
	p.t.Helper()
	f := p.read()
	var e wire.Error
	if f.Type != "error" || json.Unmarshal(f.Body, &e) != nil || e.Code != code {
		p.t.Fatalf("conversation_create %.200s answered %s %.300s, want error %q", bodyJSON, f.Type, f.Body, code)
	}
	return e
}

func wantDetail(t *testing.T, e wire.Error, detail string) {
	t.Helper()
	got := ""
	if e.Detail != nil {
		got = *e.Detail
	}
	if got != detail {
		t.Fatalf("detail = %q, want %q", got, detail)
	}
}

// createBody builds a body from members in the order given.
func createBody(members ...string) string { return "{" + strings.Join(members, ",") + "}" }

// storedCreation reads what the journal holds for a creation_id.
type storedCreation struct {
	n    int // conversations with the creation_id
	id   string
	name *string
	fork *string
	hash string
}

func (s *suite) storedCreation(t *testing.T, creationID string) storedCreation {
	t.Helper()
	var out storedCreation
	conn := s.DB.Conn()
	if err := conn.QueryRow(`SELECT COUNT(*) FROM conversations WHERE creation_id = ?`, creationID).Scan(&out.n); err != nil {
		t.Fatal(err)
	}
	if out.n == 0 {
		return out
	}
	var fork *string
	var hash *string
	if err := conn.QueryRow(`SELECT id, fork_turn_id, creation_hash FROM conversations WHERE creation_id = ?`, creationID).Scan(&out.id, &fork, &hash); err != nil {
		t.Fatal(err)
	}
	out.fork = fork
	if hash != nil {
		out.hash = *hash
	}
	var name string
	switch err := conn.QueryRow(`SELECT name FROM conversation_names WHERE conversation_id = ?`, out.id).Scan(&name); {
	case err == nil:
		out.name = &name
	case !strings.Contains(err.Error(), "no rows"):
		t.Fatal(err)
	}
	return out
}

// terminalTurns runs a turn into each of the five terminal states in one
// conversation and returns their ids by state.
func terminalTurns(t *testing.T, s *suite, c *client.Client) (conv string, byState map[string]string) {
	t.Helper()
	byState = map[string]string{}
	approved, turn := convSubmit(t, s, c, convReq("t-approved", "reviewed question", convWorkspaceA, nil))
	wantTurn(t, turn, engine.StateApproved, "all_approved")
	conv = approved.ConversationID
	byState[engine.StateApproved] = approved.TurnID
	solo, turn := convSubmit(t, s, c, soloReq("t-solo", "solo question", convWorkspaceA, &conv))
	if turn.State != engine.StateSoloComplete {
		t.Fatalf("solo turn is %q", turn.State)
	}
	byState[engine.StateSoloComplete] = solo.TurnID
	incomplete, turn := convSubmit(t, s, c, convReq("t-incomplete", "NOT-APPROVED stays", convWorkspaceA, &conv))
	if turn.State != engine.StateIncomplete {
		t.Fatalf("turn is %q, want incomplete", turn.State)
	}
	byState[engine.StateIncomplete] = incomplete.TurnID
	overridden, turn := convSubmit(t, s, c, convReq("t-overridden", "NOT-APPROVED but accepted", convWorkspaceA, &conv))
	if turn.State != engine.StateIncomplete {
		t.Fatalf("turn is %q, want incomplete before the override", turn.State)
	}
	if err := c.Override(s.ctx(), overridden.TurnID, "the operator accepts it"); err != nil {
		t.Fatalf("override: %v", err)
	}
	byState[engine.StateOverridden] = overridden.TurnID
	for _, id := range byState {
		s.budgetsSettled(t, c, id)
	}
	releaseAuthor := s.h.Hold("author")
	cancelled, err := c.Submit(s.ctx(), convReq("t-cancelled", "a question to cancel", convWorkspaceA, &conv))
	if err != nil {
		t.Fatal(err)
	}
	s.WaitTurnState(cancelled.TurnID, engine.StateAuthorDispatched)
	if err := c.Cancel(s.ctx(), cancelled.TurnID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	releaseAuthor()
	s.WaitTerminal(cancelled.TurnID)
	byState[engine.StateCancelled] = cancelled.TurnID
	for state, id := range byState {
		if got := s.Turn(t, c, id); got.State != state {
			t.Fatalf("turn %s is %q, want %q", id, got.State, state)
		}
	}
	return conv, byState
}

func forkSuite(t *testing.T) *suite {
	t.Helper()
	steps := make([]fake.Step, 40)
	for i := range steps {
		steps[i] = unapprovedStep("NOT-APPROVED")
	}
	return newSuite(t, enginetest.RosterTOML, map[string][]fake.Step{"author": convSteps(40), "reviewer": steps})
}

// Case 12, sentence by sentence.
func TestV24ConversationCreateReplay(t *testing.T) {
	t.Parallel()
	s := forkSuite(t)
	c := s.Dial(t)
	p := s.rawPeer(t, true)
	_, turns := terminalTurns(t, s, c)
	fork := turns[engine.StateApproved]
	other := turns[engine.StateSoloComplete]
	releaseAuthor := s.h.Hold("author")
	open, err := c.Submit(s.ctx(), convReq("t-open", "an open question", convWorkspaceB, nil))
	if err != nil {
		t.Fatal(err)
	}
	s.WaitTurnState(open.TurnID, engine.StateAuthorDispatched)
	t.Cleanup(releaseAuthor)

	original := createBody(`"creation_id":"lost"`, `"name":"first line"`, `"from_turn":`+quoted(fork))
	var first wire.ConversationCreateReply
	t.Run("lost reply is a replay", func(t *testing.T) {
		first = p.create("l1", original)
		if !first.Created || first.ConversationID == "" || first.Parent == nil || first.Parent.TurnID != fork {
			t.Fatalf("creation = %+v", first)
		}
		again := p.create("l2", original)
		if again.Created || again.ConversationID != first.ConversationID || !reflect.DeepEqual(again.Parent, first.Parent) {
			t.Fatalf("the same request again = %+v, want the same id with created false", again)
		}
		if got := s.storedCreation(t, "lost"); got.n != 1 || got.id != first.ConversationID {
			t.Fatalf("the journal holds %+v", got)
		}
	})
	t.Run("changed member is a conflict", func(t *testing.T) {
		for name, body := range map[string]string{
			"another name":              createBody(`"creation_id":"lost"`, `"name":"second line"`, `"from_turn":`+quoted(fork)),
			"another fork point":        createBody(`"creation_id":"lost"`, `"name":"first line"`, `"from_turn":`+quoted(other)),
			"no name":                   createBody(`"creation_id":"lost"`, `"from_turn":`+quoted(fork)),
			"no fork point":             createBody(`"creation_id":"lost"`, `"name":"first line"`),
			"a root with a workspace":   createBody(`"creation_id":"lost"`, `"name":"first line"`, `"workspace":"/w"`),
			"an invalid name":           createBody(`"creation_id":"lost"`, `"name":"line\nbreak"`, `"from_turn":`+quoted(fork)),
			"a removal name":            createBody(`"creation_id":"lost"`, `"name":"   "`, `"from_turn":`+quoted(fork)),
			"an open fork point":        createBody(`"creation_id":"lost"`, `"name":"first line"`, `"from_turn":`+quoted(open.TurnID)),
			"an unknown fork point":     createBody(`"creation_id":"lost"`, `"name":"first line"`, `"from_turn":"no-such-turn"`),
			"an empty name for a name":  createBody(`"creation_id":"lost"`, `"name":""`, `"from_turn":`+quoted(fork)),
			"an empty fork point":       createBody(`"creation_id":"lost"`, `"name":"first line"`, `"from_turn":""`),
			"a name with other spaces ": createBody(`"creation_id":"lost"`, `"name":" first line"`, `"from_turn":`+quoted(fork)),
		} {
			before := s.counts(t)
			e := p.createRefused("x", body, wire.ErrorCodeCreationConflict)
			if e.ConversationID == nil || *e.ConversationID != first.ConversationID {
				t.Fatalf("%s: creation_conflict names %v, want %s", name, e.ConversationID, first.ConversationID)
			}
			if s.counts(t) != before {
				t.Fatalf("%s: the journal changed", name)
			}
		}
	})
	t.Run("another order and escaping is a replay", func(t *testing.T) {
		body := `{"from_turn":` + quoted(fork) + `,"name":"first\u0020l\u0069ne","\u0063reation_id":"lost","unknown":[1,{"name":"x"}]}`
		if got := p.create("o1", body); got.Created || got.ConversationID != first.ConversationID {
			t.Fatalf("replay = %+v", got)
		}
		if got := p.create("o2", `{"name":null,"creation_id":"nothing-else"}`); !got.Created {
			t.Fatalf("a null member is absent: %+v", got)
		}
		if got := p.create("o3", `{"creation_id":"nothing-else","from_turn":null,"workspace":null,"name":null}`); got.Created {
			t.Fatalf("a request that spells absent members as null is a replay: %+v", got)
		}
	})
	t.Run("bad form after a creation", func(t *testing.T) {
		stored := p.create("b0", createBody(`"creation_id":"fffd"`, `"name":"�"`))
		if !stored.Created {
			t.Fatalf("creation = %+v", stored)
		}
		before := s.counts(t)
		for _, body := range map[string]string{
			"name a number":              createBody(`"creation_id":"lost"`, `"name":5`, `"from_turn":`+quoted(fork)),
			"workspace beside from_turn": createBody(`"creation_id":"lost"`, `"name":"first line"`, `"from_turn":`+quoted(fork), `"workspace":"/w"`),
			"a member twice":             createBody(`"creation_id":"lost"`, `"name":"first line"`, `"name":"first line"`, `"from_turn":`+quoted(fork)),
			"a lone surrogate":           createBody(`"creation_id":"fffd"`, `"name":"\ud800"`),
			"a lone low surrogate":       createBody(`"creation_id":"fffd"`, `"name":"\udc00"`),
			"a malformed body":           `{"creation_id":"fffd","name":"x"`,
		} {
			p.sendCreate(quoted("b"), body)
			e := p.wantCreateError(wire.ErrorCodeBadRequest, body)
			wantDetail(t, e, "")
		}
		if s.counts(t) != before {
			t.Fatal("a refused request changed the journal")
		}
		if got := s.storedCreation(t, "fffd"); got.n != 1 || got.name == nil || *got.name != "�" {
			t.Fatalf("stored %+v: the conversation or its name changed", got)
		}
		if got := s.storedCreation(t, "lost"); got.n != 1 || got.name == nil || *got.name != "first line" {
			t.Fatalf("stored %+v: the conversation or its name changed", got)
		}
		if got := p.create("b9", createBody(`"creation_id":"fffd"`, `"name":"�"`)); got.Created || got.ConversationID != stored.ConversationID {
			t.Fatalf("the original body = %+v, want the replay", got)
		}
	})
	t.Run("request id bound", func(t *testing.T) {
		before := s.counts(t)
		p.sendCreate(quoted(strings.Repeat("r", 129)), original)
		wantDetail(t, p.wantCreateError(wire.ErrorCodeBadRequest, original), wire.DetailRequestIDTooLong)
		if s.counts(t) != before {
			t.Fatal("a request id over its bound changed the journal")
		}
		if got := p.create(strings.Repeat("r", 128), original); got.Created || got.ConversationID != first.ConversationID {
			t.Fatalf("under a request id of 128 bytes = %+v, want the replay", got)
		}
		// A request id over its bound is refused before the id is looked up,
		// for an unused creation_id too.
		p.sendCreate(quoted(strings.Repeat("r", 129)), createBody(`"creation_id":"never"`))
		wantDetail(t, p.wantCreateError(wire.ErrorCodeBadRequest, "never"), wire.DetailRequestIDTooLong)
		if s.storedCreation(t, "never").n != 0 {
			t.Fatal("a request id over its bound created a conversation")
		}
	})
	t.Run("members by name", func(t *testing.T) {
		root := p.create("m1", createBody(`"creation_id":"case"`, `"From_turn":`+quoted(fork)))
		if !root.Created || root.Parent != nil {
			t.Fatalf("From_turn is not from_turn, so this is a root: %+v", root)
		}
		if got := s.storedCreation(t, "case"); got.fork != nil {
			t.Fatalf("stored fork point %v for a root", got.fork)
		}
		p.createRefused("m2", createBody(`"creation_id":"case"`, `"from_turn":`+quoted(fork)), wire.ErrorCodeCreationConflict)
		p.createRefused("m3", `{"creation_id":"twice","name":"a","name":"a"}`, wire.ErrorCodeBadRequest)
		p.createRefused("m4", `{"creation_id":"twice","name":"a","\u006eame":"a"}`, wire.ErrorCodeBadRequest)
		p.createRefused("m4b", `{"creation_id":"twice","creation_id":"twice"}`, wire.ErrorCodeBadRequest)
		if s.storedCreation(t, "twice").n != 0 {
			t.Fatal("a body that gives a member twice created a conversation")
		}
		if got := p.create("m5", `{"creation_id":"lost","name":"first line","from_turn":`+quoted(fork)+`,"Name":"x","workspace_id":"y","extra":{"name":"z"}}`); got.Created || got.ConversationID != first.ConversationID {
			t.Fatalf("an unknown member beside the original's = %+v, want the replay", got)
		}
	})
	t.Run("escaped request id", func(t *testing.T) {
		var spelled strings.Builder
		for range 128 {
			spelled.WriteString(`\u0072`)
		}
		p.sendCreate(`"`+spelled.String()+`"`, createBody(`"creation_id":"escaped-id"`))
		f := p.read()
		var reply wire.ConversationCreateReply
		if spelled.Len() != 128*6 {
			t.Fatalf("spelling is %d bytes", spelled.Len())
		}
		if f.Type != "reply" || f.ID != strings.Repeat("r", 128) || json.Unmarshal(f.Body, &reply) != nil || !reply.Created {
			t.Fatalf("a request id of 128 bytes spelled at length answered %s %s %s", f.Type, f.ID, f.Body)
		}
	})
}

// Case 12: the engine stopped between the conversation row and the name,
// through the test seam: a restart finds no conversation for the id, and the
// request sent again creates it with its name.
func TestV24ConversationCreateCrashBetweenRowAndName(t *testing.T) {
	scripts := map[string][]fake.Step{"author": convSteps(8), "reviewer": convSteps(8)}
	s := newSuite(t, enginetest.RosterTOML, scripts)
	p := s.rawPeer(t, true)
	restore := journal.SetCreateConversationTestHook(func(stage string) error {
		if stage == "row" {
			return errors.New("the engine stopped here")
		}
		return nil
	})
	body := createBody(`"creation_id":"crash"`, `"name":"kept name"`)
	p.createRefused("c1", body, wire.ErrorCodeInternal)
	restore()
	if got := s.storedCreation(t, "crash"); got.n != 0 {
		t.Fatalf("the interrupted creation left %+v", got)
	}
	if n := s.counts(t); n.conversations != 0 || n.created != 0 {
		t.Fatalf("the interrupted creation left %+v", n)
	}
	s.Restart("", scripts)
	p = s.rawPeer(t, true)
	if got := s.storedCreation(t, "crash"); got.n != 0 {
		t.Fatalf("after the restart the journal holds %+v", got)
	}
	reply := p.create("c2", body)
	if !reply.Created {
		t.Fatalf("the request sent again = %+v, want a creation", reply)
	}
	if got := s.storedCreation(t, "crash"); got.n != 1 || got.id != reply.ConversationID || got.name == nil || *got.name != "kept name" {
		t.Fatalf("stored %+v, want the conversation with its name", got)
	}
}

// Case 12: two equal requests together from two connections, repeated: one
// reply has created true and the other false, with one id.
func TestV24ConversationCreateTogether(t *testing.T) {
	t.Parallel()
	s := newSuite(t, enginetest.RosterTOML, map[string][]fake.Step{"author": convSteps(2), "reviewer": convSteps(2)})
	a, b := s.rawPeer(t, true), s.rawPeer(t, true)
	for run := 0; run < 20; run++ {
		body := createBody(`"creation_id":"race-`+string(rune('a'+run))+`"`, `"name":"raced"`)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, p := range []*rawPeer{a, b} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				p.sendCreate(`"r"`, body)
			}()
		}
		close(start)
		wg.Wait()
		var replies [2]wire.ConversationCreateReply
		for i, p := range []*rawPeer{a, b} {
			f := p.read()
			if f.Type != "reply" || json.Unmarshal(f.Body, &replies[i]) != nil {
				t.Fatalf("run %d: answered %s %s", run, f.Type, f.Body)
			}
		}
		if replies[0].Created == replies[1].Created || replies[0].ConversationID != replies[1].ConversationID {
			t.Fatalf("run %d: %+v and %+v, want one created, one replay, one id", run, replies[0], replies[1])
		}
	}
	if n := s.counts(t); n.conversations != 20 || n.created != 20 {
		t.Fatalf("journal holds %+v after 20 creations", n)
	}
}

// Case 13, whole, with one fork point in each of the five terminal states; and
// the conversation_created event subscribers receive.
func TestV24ConversationCreateForkPoints(t *testing.T) {
	t.Parallel()
	s := forkSuite(t)
	c := s.Dial(t)
	p := s.rawPeer(t, true)
	parent, turns := terminalTurns(t, s, c)

	for state, id := range turns {
		reply := p.create("f-"+state, createBody(`"creation_id":"fork-`+state+`"`, `"from_turn":`+quoted(id)))
		if !reply.Created || reply.Parent == nil || reply.Parent.ConversationID != parent || reply.Parent.TurnID != id {
			t.Fatalf("a fork at a %s turn = %+v", state, reply)
		}
		got := s.storedCreation(t, "fork-"+state)
		if got.id != reply.ConversationID || got.fork == nil || *got.fork != id {
			t.Fatalf("stored %+v for the fork at a %s turn", got, state)
		}
		// Subscribers receive conversation_created{conversation_id, from_turn}.
		ev := s.WaitEvent(func(ev event) bool {
			created, ok := body[wire.EvConversationCreated](ev, wire.EventKindConversationCreated)
			return ok && created.ConversationID == reply.ConversationID
		})
		if created, _ := body[wire.EvConversationCreated](ev, wire.EventKindConversationCreated); created.FromTurn != id {
			t.Fatalf("conversation_created = %+v, want from_turn %s", created, id)
		}
	}

	releaseAuthor := s.h.Hold("author")
	open, err := c.Submit(s.ctx(), convReq("t-open", "an open question", convWorkspaceA, &parent))
	if err != nil {
		t.Fatal(err)
	}
	s.WaitTurnState(open.TurnID, engine.StateAuthorDispatched)
	before := s.counts(t)
	openBody := createBody(`"creation_id":"fork-open"`, `"from_turn":`+quoted(open.TurnID))
	e := p.createRefused("n1", openBody, wire.ErrorCodeNotForkable)
	wantDetail(t, e, "state:open")
	e = p.createRefused("n2", createBody(`"creation_id":"fork-unknown"`, `"from_turn":"no-such-turn"`), wire.ErrorCodeNotFound)
	wantDetail(t, e, "fork_turn_unknown")
	p.createRefused("n3", createBody(`"creation_id":"fork-ws"`, `"from_turn":`+quoted(turns[engine.StateApproved]), `"workspace":"/w"`), wire.ErrorCodeBadRequest)
	if s.counts(t) != before {
		t.Fatalf("a refusal stored something: %+v then %+v", before, s.counts(t))
	}
	for _, id := range []string{"fork-open", "fork-unknown", "fork-ws"} {
		if s.storedCreation(t, id).n != 0 {
			t.Fatalf("%s stored a conversation", id)
		}
	}
	// A refusal leaves the id free: once the turn ends, the same body creates.
	releaseAuthor()
	s.WaitTerminal(open.TurnID)
	if reply := p.create("n4", openBody); !reply.Created || reply.Parent == nil || reply.Parent.TurnID != open.TurnID {
		t.Fatalf("the same body after the turn ended = %+v", reply)
	}
}

// Case 15: a name given at creation is returned by conversation_name and is on
// the list item; a later change of name changes neither the id nor parent; an
// invalid name refuses the creation and stores nothing.
func TestV24ConversationCreateName(t *testing.T) {
	t.Parallel()
	s := forkSuite(t)
	c := s.Dial(t)
	p := s.rawPeer(t, true)
	parent, turns := terminalTurns(t, s, c)
	fork := turns[engine.StateApproved]

	child := p.create("a1", createBody(`"creation_id":"named"`, `"from_turn":`+quoted(fork)))
	if child.Parent == nil {
		t.Fatal("no parent")
	}
	named := p.create("a2", createBody(`"creation_id":"named-2"`, `"name":"  my fork  "`, `"from_turn":`+quoted(fork)))
	if got, err := c.ConversationName(s.ctx(), named.ConversationID); err != nil || got.Name == nil || *got.Name != "my fork" {
		t.Fatalf("conversation_name = %+v, %v; want the trimmed name", got, err)
	}
	if got, err := c.ConversationName(s.ctx(), child.ConversationID); err != nil || got.Name != nil {
		t.Fatalf("conversation_name of an unnamed child = %+v, %v", got, err)
	}
	listed := func(id string) wire.ConversationSummary {
		t.Helper()
		var cursor string
		for {
			page, err := c.Conversations(s.ctx(), nil, cursor, 50, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, it := range page.Items {
				if it.ID == id {
					return it
				}
			}
			if page.NextCursor == nil {
				t.Fatalf("conversation %s is not listed", id)
			}
			cursor = *page.NextCursor
		}
	}
	if it := listed(named.ConversationID); it.Name.Text == nil || *it.Name.Text != "my fork" {
		t.Fatalf("list item = %+v, want the name", it)
	}
	if _, err := c.SetConversationName(s.ctx(), named.ConversationID, "renamed"); err != nil {
		t.Fatal(err)
	}
	again := p.create("a3", createBody(`"creation_id":"named-2"`, `"name":"  my fork  "`, `"from_turn":`+quoted(fork)))
	if again.Created || again.ConversationID != named.ConversationID || !reflect.DeepEqual(again.Parent, named.Parent) {
		t.Fatalf("after a rename the replay = %+v, want %+v unchanged", again, named)
	}
	if it := listed(named.ConversationID); it.Name.Text == nil || *it.Name.Text != "renamed" || it.ID != named.ConversationID {
		t.Fatalf("list item after a rename = %+v", it)
	}
	if named.Parent.ConversationID != parent {
		t.Fatalf("parent = %+v", named.Parent)
	}

	before := s.counts(t)
	for i, name := range []string{"line\nbreak", "   ", "", strings.Repeat("x", 321), "a\u202eb"} {
		body := createBody(`"creation_id":"bad-name-`+string(rune('a'+i))+`"`, `"name":`+quoted(name))
		_ = p.createRefused("i", body, wire.ErrorCodeInvalidName)
		if s.storedCreation(t, "bad-name-"+string(rune('a'+i))).n != 0 {
			t.Fatalf("name %q stored a conversation", name)
		}
	}
	if s.counts(t) != before {
		t.Fatal("an invalid name changed the journal")
	}
}

// Case 14, the part this task owns: a root created with no from_turn has no
// turn, is listed with turn_count 0 and a null last_submitted_at after every
// conversation that has a turn, and its first submit is admitted with the
// workspace it was created with; another workspace is workspace_mismatch.
func TestV24ConversationCreateRootWithNoTurn(t *testing.T) {
	t.Parallel()
	s := forkSuite(t)
	c := s.Dial(t)
	p := s.rawPeer(t, true)

	root := p.create("r1", createBody(`"creation_id":"root"`, `"workspace":`+quoted(convWorkspaceA)))
	if !root.Created || root.Parent != nil {
		t.Fatalf("root = %+v", root)
	}
	if n := s.counts(t); n.turns != 0 || n.conversations != 1 {
		t.Fatalf("a root has turns: %+v", n)
	}
	withTurn, _ := convSubmit(t, s, c, convReq("has-turn", "a question", convWorkspaceB, nil))
	page, err := c.Conversations(s.ctx(), nil, "", 50, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].ID != withTurn.ConversationID || page.Items[1].ID != root.ConversationID {
		t.Fatalf("listing = %+v, want the conversation with a turn first", page.Items)
	}
	item := page.Items[1]
	if item.TurnCount != 0 || item.LastSubmittedAt != nil || item.Running || item.Preview != "" ||
		item.Workspace == nil || *item.Workspace != convWorkspaceA {
		t.Fatalf("the root's list item = %+v", item)
	}

	_, err = c.Submit(s.ctx(), convReq("wrong-ws", "a question", convWorkspaceB, &root.ConversationID))
	_ = wantRefusal(t, err, wire.ErrorCodeWorkspaceMismatch)
	reply, turn := convSubmit(t, s, c, convReq("first", "a question", convWorkspaceA, &root.ConversationID))
	if reply.ConversationID != root.ConversationID {
		t.Fatalf("the first submit went to %s, want %s", reply.ConversationID, root.ConversationID)
	}
	wantTurn(t, turn, engine.StateApproved, "all_approved")

	// A root made with no workspace adopts the first submit's, as v5 has it.
	bare := p.create("r2", createBody(`"creation_id":"bare"`, `"workspace":null`))
	reply, _ = convSubmit(t, s, c, convReq("bare-1", "a question", convWorkspaceB, &bare.ConversationID))
	if reply.ConversationID != bare.ConversationID {
		t.Fatalf("submit went to %s, want %s", reply.ConversationID, bare.ConversationID)
	}
}

// Case 16: a fork is accepted while a turn is open in the parent; the parent's
// open turn's row and its events are the same before and after.
func TestV24ConversationCreateWhileTurnOpen(t *testing.T) {
	t.Parallel()
	s := forkSuite(t)
	c := s.Dial(t)
	p := s.rawPeer(t, true)
	parent, turns := terminalTurns(t, s, c)
	release := s.h.Hold("author")
	open, err := c.Submit(s.ctx(), convReq("t-open", "an open question", convWorkspaceA, &parent))
	if err != nil {
		t.Fatal(err)
	}
	s.WaitTurnState(open.TurnID, engine.StateAuthorDispatched)

	rowBefore, eventsBefore := s.turnAndEvents(t, open.TurnID)
	reply := p.create("w1", createBody(`"creation_id":"while-open"`, `"from_turn":`+quoted(turns[engine.StateApproved])))
	if !reply.Created || reply.Parent == nil || reply.Parent.ConversationID != parent {
		t.Fatalf("a fork while a turn is open in the parent = %+v", reply)
	}
	elsewhere := p.create("w2", createBody(`"creation_id":"while-open-root"`))
	if !elsewhere.Created {
		t.Fatalf("a root while a turn is open = %+v", elsewhere)
	}
	rowAfter, eventsAfter := s.turnAndEvents(t, open.TurnID)
	if !reflect.DeepEqual(rowBefore, rowAfter) || !reflect.DeepEqual(eventsBefore, eventsAfter) {
		t.Fatalf("the open turn changed:\n%+v\n%+v\nevents %+v\n%+v", rowBefore, rowAfter, eventsBefore, eventsAfter)
	}
	release()
	s.WaitTerminal(open.TurnID)
}

func (s *suite) turnAndEvents(t *testing.T, turnID string) (*journal.TurnRow, []journal.Event) {
	t.Helper()
	row, err := s.Store.GetTurn(turnID)
	if err != nil {
		t.Fatal(err)
	}
	all, err := s.Store.EventsSince(0, 100000)
	if err != nil {
		t.Fatal(err)
	}
	var mine []journal.Event
	for _, e := range all {
		if e.TurnID == turnID {
			mine = append(mine, e)
		}
	}
	return row, mine
}

// Case 16: a fork is accepted while an apply runs, in the parent or anywhere;
// the parent's turn and its events are unchanged by it.
func TestV24ConversationCreateWhileApplying(t *testing.T) {
	entered, release := make(chan string), make(chan struct{})
	s, _, reply := apStaged(t, enginetest.WithBeforeApply(func(turnID string) {
		entered <- turnID
		<-release
	}))
	p := s.rawPeer(t, true)
	// The turn's terminal deliveries have settled, so only the fork could
	// change what is read below.
	s.budgetsSettled(t, s.Dial(t), reply.TurnID)
	type result struct {
		reply wire.ApplyReply
		err   error
	}
	done := make(chan result, 1)
	go func() {
		r, err := s.Engine.Apply(reply.TurnID)
		done <- result{r, err}
	}()
	if got := <-entered; got != reply.TurnID {
		t.Fatalf("apply opened for %q, want %q", got, reply.TurnID)
	}
	rowBefore, eventsBefore := s.turnAndEvents(t, reply.TurnID)
	setBefore := apChangeSet(t, s, reply.TurnID)

	child := p.create("a1", createBody(`"creation_id":"while-applying"`, `"from_turn":`+quoted(reply.TurnID)))
	if !child.Created || child.Parent == nil || child.Parent.ConversationID != reply.ConversationID {
		t.Fatalf("a fork while an apply runs = %+v", child)
	}
	if root := p.create("a2", createBody(`"creation_id":"while-applying-root"`)); !root.Created {
		t.Fatalf("a root while an apply runs = %+v", root)
	}
	rowAfter, eventsAfter := s.turnAndEvents(t, reply.TurnID)
	if !reflect.DeepEqual(rowBefore, rowAfter) {
		t.Fatalf("the parent's turn changed:\n%+v\n%+v", rowBefore, rowAfter)
	}
	if !reflect.DeepEqual(eventsBefore, eventsAfter) {
		t.Fatalf("the parent's events changed:\n%+v\n%+v", eventsBefore, eventsAfter)
	}
	if setAfter := apChangeSet(t, s, reply.TurnID); !reflect.DeepEqual(setBefore, setAfter) {
		t.Fatalf("the parent's change set changed:\n%+v\n%+v", setBefore, setAfter)
	}
	close(release)
	if r := <-done; r.err != nil || r.reply.State != journal.ChangeSetApplied {
		t.Fatalf("apply = %+v, %v", r.reply, r.err)
	}
}

// The carried-from-review lines, at the socket, with the engine probing for
// real: an unused id with "line\nbreak" is probing; with a lone surrogate
// escape it is bad_request; a malformed body is bad_request for a stored id
// and for an unused one, and a corrected body under the same id then creates.
// The stopping and running states of the same lines are the engine's own
// (TestCreateConversationStatesAndOrder) and the server's form test
// (TestConversationCreateFormBeforeState).
func TestV24ConversationCreateNameStatesAtTheSocket(t *testing.T) {
	t.Parallel()
	l := newLifecycle(t, lifecycleRoster("flat"))
	finish := l.bootProbing(lifeCfg{}, "reviewer")
	p := l.rawPeer(t, true)

	p.createRefused("p1", createBody(`"creation_id":"probe-1"`, `"name":"line\nbreak"`), wire.ErrorCodeProbing)
	p.createRefused("p2", createBody(`"creation_id":"probe-1"`, `"name":"fine"`), wire.ErrorCodeProbing)
	p.createRefused("p3", createBody(`"creation_id":"probe-1"`, `"name":"line\ud800break"`), wire.ErrorCodeBadRequest)
	p.createRefused("p4", `{"creation_id":"probe-1","name":"x"`, wire.ErrorCodeBadRequest)
	if l.storedCreation(t, "probe-1").n != 0 {
		t.Fatal("a refusal while probing stored a conversation")
	}
	finish()

	p = l.rawPeer(t, true)
	p.createRefused("r1", createBody(`"creation_id":"run-1"`, `"name":"line\nbreak"`), wire.ErrorCodeInvalidName)
	p.createRefused("r2", createBody(`"creation_id":"run-1"`, `"name":"line\ud800break"`), wire.ErrorCodeBadRequest)
	// A malformed body for an unused id, then the corrected body under the
	// same id: it creates.
	p.createRefused("r3", `{"creation_id":"run-1","name":"corrected"`, wire.ErrorCodeBadRequest)
	made := p.create("r4", createBody(`"creation_id":"run-1"`, `"name":"corrected"`))
	if !made.Created {
		t.Fatalf("the corrected body = %+v, want a creation", made)
	}
	// And a malformed body for a stored id.
	p.createRefused("r5", `{"creation_id":"run-1","name":"corrected"`, wire.ErrorCodeBadRequest)
	if got := p.create("r6", createBody(`"creation_id":"run-1"`, `"name":"corrected"`)); got.Created || got.ConversationID != made.ConversationID {
		t.Fatalf("the corrected body again = %+v, want the replay", got)
	}
}
