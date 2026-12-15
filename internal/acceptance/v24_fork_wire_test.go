package acceptance

import (
	"reflect"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Acceptance of the lines of section 6 of
// docs/design/v24-delta-forks-and-submissions.md that FS-11 owns, through the
// control socket.
//
//	Case  Clause                                                         Test
//	11    a fork of the child: line 1, 2, child's first; inherited 3     TestV24ForkParentAndInherited
//	      for it and 2 for the child; parent names the child and turn
//	14    a root with no turn is listed after those with a turn, with    TestV24ForkParentAndInherited,
//	      turn_count 0, running false, empty preview, null time;        TestV24ConversationCreateRootWithNoTurn
//	      its conversation reply has no turns; select resolves it by
//	      id, prefix and name
//	15    the name given at creation is on the list item; a later        TestV24ConversationCreateName
//	      change of name changes neither the id nor parent
//	22    after a restart, conversation, conversations and a new         TestV24ForkWireAfterRestart
//	      submit give the same parent, inherited and history
//	v22   a child is created shown; hiding the parent does not hide      TestV24ForkHiding
//	      the child, nor the reverse
//	4     fixtures at the frame bound with parent present                server: TestConversationsFrameBoundWithParent

func conversationsPage(t *testing.T, s *suite, c *client.Client, hidden bool) wire.ConversationsReply {
	t.Helper()
	page, err := c.Conversations(s.ctx(), nil, "", 100, hidden)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func itemOf(t *testing.T, page wire.ConversationsReply, id string) wire.ConversationSummary {
	t.Helper()
	for _, it := range page.Items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("conversation %s is not listed", id)
	return wire.ConversationSummary{}
}

func TestV24ForkParentAndInherited(t *testing.T) {
	t.Parallel()
	s := forkSuite(t)
	c := s.Dial(t)
	p := s.rawPeer(t, true)

	t1, _ := convSubmit(t, s, c, soloReq("t1", "first", convWorkspaceA, nil))
	parent := t1.ConversationID
	t2, _ := convSubmit(t, s, c, soloReq("t2", "second", convWorkspaceA, &parent))
	_, _ = convSubmit(t, s, c, soloReq("t3", "third", convWorkspaceA, &parent))
	child := p.create("f1", createBody(`"creation_id":"fork"`, `"from_turn":`+quoted(t2.TurnID))).ConversationID

	// A child with no turn of its own: inherited 2, no own turns.
	empty, err := c.Conversation(s.ctx(), child)
	if err != nil {
		t.Fatal(err)
	}
	wantParent := &wire.ConversationParent{ConversationID: parent, TurnID: t2.TurnID}
	if !reflect.DeepEqual(empty.Parent, wantParent) || empty.Inherited == nil || *empty.Inherited != 2 || len(empty.Turns) != 0 {
		t.Fatalf("conversation of a child with no turn = %+v", empty)
	}
	if root, err := c.Conversation(s.ctx(), parent); err != nil || root.Parent != nil || root.Inherited != nil || len(root.Turns) != 3 {
		t.Fatalf("conversation of the root = %+v, %v", root, err)
	}

	c1, _ := convSubmit(t, s, c, soloReq("c1", "child first", "", &child))
	grand := p.create("f2", createBody(`"creation_id":"grandfork"`, `"from_turn":`+quoted(c1.TurnID))).ConversationID

	got, err := c.Conversation(s.ctx(), grand)
	if err != nil {
		t.Fatal(err)
	}
	if want := (&wire.ConversationParent{ConversationID: child, TurnID: c1.TurnID}); !reflect.DeepEqual(got.Parent, want) ||
		got.Inherited == nil || *got.Inherited != 3 || len(got.Turns) != 0 {
		t.Fatalf("conversation of the fork of the child = %+v, want parent %+v, inherited 3", got, want)
	}
	if ch, err := c.Conversation(s.ctx(), child); err != nil || ch.Inherited == nil || *ch.Inherited != 2 || len(ch.Turns) != 1 {
		t.Fatalf("conversation of the child = %+v, %v; want inherited 2, one own turn", ch, err)
	}
	g1, _ := convSubmit(t, s, c, soloReq("g1", "grandchild first", "", &grand))
	if got, want := includedTurns(t, s, g1.ContextHash), []string{t1.TurnID, t2.TurnID, c1.TurnID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("line of the fork of the child = %v, want %v", got, want)
	}

	// Case 14: a root with no turn, listed after every conversation with one.
	root := p.create("r1", createBody(`"creation_id":"root"`, `"workspace":`+quoted(convWorkspaceA), `"name":"empty root"`))
	page := conversationsPage(t, s, c, false)
	if n := len(page.Items); n != 4 || page.Items[3].ID != root.ConversationID {
		t.Fatalf("listing = %+v, want the conversation with no turn last", page.Items)
	}
	it := page.Items[3]
	if it.TurnCount != 0 || it.Running || it.Preview != "" || it.LastSubmittedAt != nil || it.Parent != nil {
		t.Fatalf("list item of a conversation with no turn = %+v", it)
	}
	if got := itemOf(t, page, child).Parent; !reflect.DeepEqual(got, wantParent) {
		t.Fatalf("listed child's parent = %+v, want %+v", got, wantParent)
	}
	if got := itemOf(t, page, grand).Parent; got == nil || got.ConversationID != child || got.TurnID != c1.TurnID {
		t.Fatalf("listed fork of the child's parent = %+v", got)
	}
	if itemOf(t, page, parent).Parent != nil {
		t.Fatal("a root lists a parent")
	}
	noTurns, err := c.Conversation(s.ctx(), root.ConversationID)
	if err != nil || noTurns.Turns == nil || len(noTurns.Turns) != 0 || noTurns.Parent != nil {
		t.Fatalf("conversation with no turn = %+v, %v", noTurns, err)
	}

	// conversation_select resolves it by id, by prefix and by name.
	for _, selector := range []string{root.ConversationID, root.ConversationID[:12], "empty root"} {
		prepared, err := c.PrepareConversationSelect(selector, convWorkspaceA)
		if err != nil {
			t.Fatal(err)
		}
		body, err := prepared.Send(s.ctx())
		if err != nil {
			t.Fatalf("select %q: %v", selector, err)
		}
		reply, err := client.DecodeConversationSelect(body)
		if err != nil || reply.ID != root.ConversationID {
			t.Fatalf("select %q = %+v, %v; want %s", selector, reply, err, root.ConversationID)
		}
	}
}

func TestV24ForkHiding(t *testing.T) {
	t.Parallel()
	s := forkSuite(t)
	c := s.Dial(t)
	p := s.rawPeer(t, true)

	t1, _ := convSubmit(t, s, c, soloReq("t1", "first", convWorkspaceA, nil))
	parent := t1.ConversationID
	child := p.create("f1", createBody(`"creation_id":"fork"`, `"from_turn":`+quoted(t1.TurnID))).ConversationID

	hiddenOf := func(id string) bool {
		t.Helper()
		h := itemOf(t, conversationsPage(t, s, c, true), id).Hidden
		if h == nil {
			t.Fatal("inclusive listing without hidden")
		}
		return *h
	}
	if hiddenOf(child) || hiddenOf(parent) {
		t.Fatal("a child is created hidden")
	}
	if _, err := c.SetConversationHidden(s.ctx(), parent, true); err != nil {
		t.Fatal(err)
	}
	if !hiddenOf(parent) || hiddenOf(child) {
		t.Fatal("hiding the parent changed the child")
	}
	if _, err := c.SetConversationHidden(s.ctx(), parent, false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetConversationHidden(s.ctx(), child, true); err != nil {
		t.Fatal(err)
	}
	if hiddenOf(parent) || !hiddenOf(child) {
		t.Fatal("hiding the child changed the parent")
	}
}

func TestV24ForkWireAfterRestart(t *testing.T) {
	t.Parallel()
	s := forkSuite(t)
	c := s.Dial(t)
	p := s.rawPeer(t, true)

	t1, _ := convSubmit(t, s, c, soloReq("t1", "first", convWorkspaceA, nil))
	parent := t1.ConversationID
	_, _ = convSubmit(t, s, c, soloReq("t2", "second", convWorkspaceA, &parent))
	child := p.create("f1", createBody(`"creation_id":"fork"`, `"from_turn":`+quoted(t1.TurnID), `"name":"kid"`)).ConversationID
	c1, _ := convSubmit(t, s, c, soloReq("c1", "child first", "", &child))
	root := p.create("r1", createBody(`"creation_id":"root"`, `"workspace":`+quoted(convWorkspaceA))).ConversationID

	snapshot := func(c *client.Client) (wire.ConversationReply, wire.ConversationReply, wire.ConversationReply, wire.ConversationsReply) {
		t.Helper()
		a, err := c.Conversation(s.ctx(), child)
		if err != nil {
			t.Fatal(err)
		}
		b, err := c.Conversation(s.ctx(), root)
		if err != nil {
			t.Fatal(err)
		}
		d, err := c.Conversation(s.ctx(), parent)
		if err != nil {
			t.Fatal(err)
		}
		return a, b, d, conversationsPage(t, s, c, false)
	}
	c2, _ := convSubmit(t, s, c, soloReq("c2", "child second", "", &child))
	if got, want := includedTurns(t, s, c2.ContextHash), []string{t1.TurnID, c1.TurnID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("history before the restart = %v, want %v", got, want)
	}
	a1, b1, d1, l1 := snapshot(c)
	s.Restart("", map[string][]fake.Step{"author": convSteps(40), "reviewer": convSteps(40)})
	c = s.Dial(t)
	a2, b2, d2, l2 := snapshot(c)
	if !reflect.DeepEqual(a1, a2) || !reflect.DeepEqual(l1, l2) || !reflect.DeepEqual(b1, b2) || !reflect.DeepEqual(d1, d2) {
		t.Fatalf("replies differ after a restart:\n%+v\n%+v\n%+v\n%+v", a1, a2, l1, l2)
	}
	if a2.Parent == nil || a2.Parent.ConversationID != parent || a2.Inherited == nil || *a2.Inherited != 1 {
		t.Fatalf("child after the restart = %+v", a2)
	}
	c3, _ := convSubmit(t, s, c, soloReq("c3", "child third", "", &child))
	if got, want := includedTurns(t, s, c3.ContextHash), []string{t1.TurnID, c1.TurnID, c2.TurnID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("history after the restart = %v, want %v", got, want)
	}
}
