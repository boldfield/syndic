package server_test

import "testing"

// TestConversationNameTabOnlyAndMemberCase covers two lines of the delta's
// acceptance at the socket: a name that is one tab is refused, and a body with
// Name and no name reads the name and changes nothing.
func TestConversationNameTabOnlyAndMemberCase(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	id := ids[0]
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	prefix := `{"id":` + jsonString(id) + `,`

	r.nameRequest(prefix + `"name":"kept"}`)
	r.wantNameReply(id, str("kept"), 1)

	r.nameRequest(prefix + `"name":"\t"}`)
	r.wantRefusal("invalid_name", "control_character")
	wantStoredName(t, h.Store, id, str("kept"), 1)

	r.nameRequest(prefix + `"Name":"other"}`)
	r.wantNameReply(id, str("kept"), 1)
	wantStoredName(t, h.Store, id, str("kept"), 1)
}
