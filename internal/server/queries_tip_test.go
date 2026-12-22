package server

import "testing"

// Acceptance line 16: each item carries the tip, in the default and the
// inclusive listing, with and without names; none for a conversation without
// a turn.
func TestListConversationsCarriesTipInEveryForm(t *testing.T) {
	store, root, child, turn := forkedStore(t)
	empty, err := store.CreateConversation(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{root: turn, child: turn, empty: ""}
	for _, names := range []bool{false, true} {
		for _, include := range []bool{false, true} {
			reply, err := listConversations(store, "r", nil, "", 50, names, include)
			if err != nil {
				t.Fatal(err)
			}
			if len(reply.Items) != len(want) {
				t.Fatalf("names=%v include=%v: %d items", names, include, len(reply.Items))
			}
			for _, it := range reply.Items {
				if it.Tip != want[it.ID] {
					t.Errorf("names=%v include=%v: item %s tip = %q, want %q", names, include, it.ID, it.Tip, want[it.ID])
				}
			}
		}
	}
}

// Acceptance line 16: the conversation reply gives the same turn, as the last
// item of turns for a root with turns and as parent.turn_id for a child with none.
func TestConversationReplyGivesTheTipOfTheListing(t *testing.T) {
	store, root, child, _ := forkedStore(t)
	openState := func(string) (string, error) { return "", nil }
	list, err := listConversations(store, "r", nil, "", 50, false, false)
	if err != nil {
		t.Fatal(err)
	}
	tips := map[string]string{}
	for _, it := range list.Items {
		tips[it.ID] = it.Tip
	}
	r, err := getConversation(store, openState, "r", root)
	if err != nil || len(r.Turns) == 0 || r.Turns[len(r.Turns)-1].ID != tips[root] {
		t.Fatalf("root reply = %+v, %v; want last turn %q", r, err, tips[root])
	}
	c, err := getConversation(store, openState, "r", child)
	if err != nil || len(c.Turns) != 0 || c.Parent == nil || c.Parent.TurnID != tips[child] {
		t.Fatalf("child reply = %+v, %v; want parent.turn_id %q", c, err, tips[child])
	}
}
