package server_test

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

const (
	selectWorkspace = "/w/select"
	selectElsewhere = "/w/elsewhere"
)

// selectConversationIn creates a conversation of workspace ws (nil: none).
func selectConversationIn(t *testing.T, store *journal.Store, ws *string) string {
	t.Helper()
	var id string
	err := store.Tx(func(tx *journal.Tx) (err error) {
		id, err = tx.CreateConversation(ws)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func nameConversation(t *testing.T, store *journal.Store, id string, name *string) {
	t.Helper()
	if _, err := store.ChangeConversationName(id, name, func(int64) bool { return true }); err != nil {
		t.Fatal(err)
	}
}

// requireNoIDStartsWith checks section 6's standing assumption: no id is, or
// begins with, a text a test uses as a name.
func requireNoIDStartsWith(t *testing.T, ids []string, texts ...string) {
	t.Helper()
	for _, id := range ids {
		for _, text := range texts {
			if strings.HasPrefix(id, text) {
				t.Fatalf("id %s begins with %q, which the test uses as a name", id, text)
			}
		}
	}
}

func selectID(t *testing.T, c *client.Client, selector, workspace string) (string, error) {
	t.Helper()
	prepared, err := c.PrepareConversationSelect(selector, workspace)
	if err != nil {
		t.Fatal(err)
	}
	if !prepared.Fits() {
		t.Fatal("select request does not fit")
	}
	body, err := prepared.Send(ctxT(t))
	if err != nil {
		return "", err
	}
	reply, err := client.DecodeConversationSelect(body)
	if err != nil {
		t.Fatal(err)
	}
	return reply.ID, nil
}

func wantSelected(t *testing.T, c *client.Client, selector, workspace, want string) {
	t.Helper()
	got, err := selectID(t, c, selector, workspace)
	if err != nil || got != want {
		t.Fatalf("select %q from %q = %q, %v; want %s", selector, workspace, got, err, want)
	}
}

func wantNotSelected(t *testing.T, c *client.Client, selector, workspace, code string) {
	t.Helper()
	got, err := selectID(t, c, selector, workspace)
	if got != "" {
		t.Fatalf("select %q from %q = %q, want %s", selector, workspace, got, code)
	}
	wantCode(t, err, code)
}

func TestConversationSelectByName(t *testing.T) {
	h := newHarness(t)
	ws := selectWorkspace
	a := selectConversationIn(t, h.Store, &ws)
	b := selectConversationIn(t, h.Store, &ws)
	requireNoIDStartsWith(t, []string{a, b}, "fix", "Fix", " fix", "fix ")
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	if !c.HelloHasFeature(wire.FeatureConversationSelect) || !c.HelloHasFeature(wire.FeatureConversationNames) {
		t.Fatalf("hello features = %v, want conversation_select and conversation_names", c.Hello().Features)
	}

	nameConversation(t, h.Store, a, str("fix"))
	wantSelected(t, c, "fix", ws, a)
	nameConversation(t, h.Store, b, str("fix"))
	wantNotSelected(t, c, "fix", ws, wire.ErrorCodeAmbiguous)
	nameConversation(t, h.Store, a, str("other"))
	wantSelected(t, c, "fix", ws, b)
	nameConversation(t, h.Store, b, nil)
	wantNotSelected(t, c, "fix", ws, "not_found")
}

func TestConversationSelectByIDAndPrefix(t *testing.T) {
	h := newHarness(t)
	ws := selectWorkspace
	// Conversations are made until a first one has a proper prefix no other
	// id shares, and two ids share a first character: both are certain with
	// 17 hex ids, and the loop only ends with them.
	var ids []string
	a, unique, shared := "", "", ""
	for len(ids) < 200 {
		ids = append(ids, selectConversationIn(t, h.Store, &ws))
		a, unique, shared = "", "", ""
		for _, cand := range ids {
			for n := 1; n < len(cand); n++ {
				count := 0
				for _, id := range ids {
					if strings.HasPrefix(id, cand[:n]) {
						count++
					}
				}
				if count == 1 {
					a, unique = cand, cand[:n]
					break
				}
			}
			if a != "" {
				break
			}
		}
		seen := map[string]int{}
		for _, id := range ids {
			seen[id[:1]]++
			if seen[id[:1]] == 2 {
				shared = id[:1]
			}
		}
		if a != "" && shared != "" {
			break
		}
	}
	if a == "" || shared == "" {
		t.Fatalf("no fixture with a unique proper prefix and a shared first character in %d ids", len(ids))
	}
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	for _, from := range []string{selectWorkspace, selectElsewhere} {
		wantSelected(t, c, a, from, a)
		wantSelected(t, c, unique, from, a)
	}
	wantNotSelected(t, c, shared, selectWorkspace, wire.ErrorCodeAmbiguous)
	wantNotSelected(t, c, "zzzz-no-such", selectWorkspace, "not_found")
}

func TestConversationSelectNameIsByteForByte(t *testing.T) {
	h := newHarness(t)
	ws := selectWorkspace
	a := selectConversationIn(t, h.Store, &ws)
	requireNoIDStartsWith(t, []string{a}, "fix", "Fix", "fix ", " fix")
	nameConversation(t, h.Store, a, str("fix"))
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	for _, text := range []string{"Fix", "fix ", " fix", "FIX"} {
		wantNotSelected(t, c, text, ws, "not_found")
	}
	wantSelected(t, c, "fix", ws, a)
}

func TestConversationSelectWorkspaces(t *testing.T) {
	h := newHarness(t)
	w, other := selectWorkspace, selectElsewhere
	mine := selectConversationIn(t, h.Store, &w)
	theirs := selectConversationIn(t, h.Store, &other)
	loose := selectConversationIn(t, h.Store, nil)
	requireNoIDStartsWith(t, []string{mine, theirs, loose}, "fix", "loose")
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	// Another workspace's name is not found from W; W's own is then found alone.
	nameConversation(t, h.Store, theirs, str("fix"))
	wantNotSelected(t, c, "fix", w, "not_found")
	nameConversation(t, h.Store, mine, str("fix"))
	wantSelected(t, c, "fix", w, mine)
	// The other workspace's conversation is still matched by its id.
	wantSelected(t, c, theirs, w, theirs)

	// A conversation with no workspace is found from any directory, and counts.
	nameConversation(t, h.Store, loose, str("loose"))
	wantSelected(t, c, "loose", w, loose)
	wantSelected(t, c, "loose", "/anywhere/else", loose)
	nameConversation(t, h.Store, loose, str("fix"))
	wantNotSelected(t, c, "fix", w, wire.ErrorCodeAmbiguous)
	wantSelected(t, c, "fix", "/anywhere/else", loose)
}

func TestConversationSelectNameAgainstIDs(t *testing.T) {
	ws := selectWorkspace
	// A fresh store for each attempt, so the two ids are the only ones and
	// the six-character prefix of A is of A alone.
	var h *enginetest.Harness
	var a, b string
	for range 100 {
		h = newHarness(t)
		a = selectConversationIn(t, h.Store, &ws)
		b = selectConversationIn(t, h.Store, &ws)
		if a[:6] != b[:6] {
			break
		}
	}
	if a[:6] == b[:6] {
		t.Fatal("no two ids with different six-character prefixes")
	}
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	prefix := a[:6]

	// B named with a prefix of A's id: the text matches A by prefix and B by name.
	nameConversation(t, h.Store, b, &prefix)
	wantNotSelected(t, c, prefix, ws, wire.ErrorCodeAmbiguous)
	// B named with A's full id: the full id is the answer, whatever is named.
	nameConversation(t, h.Store, b, &a)
	wantSelected(t, c, a, ws, a)
	// B named with its own full id.
	nameConversation(t, h.Store, b, &b)
	wantSelected(t, c, b, ws, b)
	// A conversation named with a prefix of its own id counts once.
	nameConversation(t, h.Store, b, str(b[:6]))
	wantSelected(t, c, b[:6], ws, b)
}

func TestConversationSelectBadRequests(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	for _, body := range []string{
		`{"workspace":"/w"}`,
		`{"selector":"","workspace":"/w"}`,
		`{"selector":5,"workspace":"/w"}`,
		`{"selector":null,"workspace":"/w"}`,
		`{"selector":"x"}`,
		`{"selector":"x","workspace":""}`,
		`{"selector":"x","workspace":7}`,
		`[]`,
	} {
		r.sendRaw(`"s"`, wire.RequestConversationSelect, body)
		r.wantRefusal(wire.ErrorCodeBadRequest, "")
	}
}

// The ordinary decoder takes the last of two selector members; this pins that
// without changing it.
func TestConversationSelectTwoSelectorMembersTakeTheLast(t *testing.T) {
	h := newHarness(t)
	ws := selectWorkspace
	a := selectConversationIn(t, h.Store, &ws)
	b := selectConversationIn(t, h.Store, &ws)
	requireNoIDStartsWith(t, []string{a, b}, "one", "two")
	nameConversation(t, h.Store, a, str("one"))
	nameConversation(t, h.Store, b, str("two"))
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	r.sendRaw(`"s"`, wire.RequestConversationSelect, `{"selector":"one","selector":"two","workspace":`+jsonString(ws)+`}`)
	f := r.read()
	var reply wire.ConversationSelectReply
	if f.Type != "reply" || json.Unmarshal(f.Body, &reply) != nil || reply.ID != b {
		t.Fatalf("frame = %s %s, want a reply naming %s", f.Type, f.Body, b)
	}
}

func TestConversationSelectReadsNothingAndAnswersWhileTurnOpenAndProbing(t *testing.T) {
	h := newHarness(t)
	ws := selectWorkspace
	ids := seedConversations(t, h.Store, 1, 1)
	a := ids[0]
	nameConversation(t, h.Store, a, str("steady"))
	requireNoIDStartsWith(t, ids, "steady")
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	release := h.Hold("author")
	req := reviewReq("select-open")
	req.ConversationID = &a
	turn, err := c.Submit(ctxT(t), req)
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(turn.TurnID, engine.StateAuthorDispatched)
	seqBefore, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}
	nameBefore, err := h.Store.ConversationName(a)
	if err != nil {
		t.Fatal(err)
	}
	wantSelected(t, c, "steady", "/w/"+"x", a)
	wantSelected(t, c, a, ws, a)
	wantNotSelected(t, c, "absent", ws, "not_found")
	seqAfter, err := h.Store.MaxSeq()
	if err != nil {
		t.Fatal(err)
	}
	nameAfter, err := h.Store.ConversationName(a)
	if err != nil {
		t.Fatal(err)
	}
	if seqAfter != seqBefore || *nameAfter.Name != *nameBefore.Name || nameAfter.Seq != nameBefore.Seq {
		t.Fatalf("the request wrote to the journal: seq %d -> %d, name %+v -> %+v", seqBefore, seqAfter, nameBefore, nameAfter)
	}
	release()

	h2 := newHarness(t)
	ids2 := seedConversations(t, h2.Store, 1, 1)
	nameConversation(t, h2.Store, ids2[0], str("probe"))
	s2 := serve(t, probingEngine{h2.Engine}, h2.Store, h2.Hub)
	c2 := s2.dial()
	if hello := c2.Hello(); hello.State != "probing" {
		t.Fatalf("hello state = %q, want probing", hello.State)
	}
	wantSelected(t, c2, "probe", "/w/x", ids2[0])
}

// A conversation renamed while it is looked up is found or not found, never an
// error of another kind.
func TestConversationSelectWhileRenamed(t *testing.T) {
	h := newHarness(t)
	ws := selectWorkspace
	a := selectConversationIn(t, h.Store, &ws)
	requireNoIDStartsWith(t, []string{a}, "fix")
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			name := str("fix")
			if i%2 == 1 {
				name = nil
			}
			if _, err := h.Store.ChangeConversationName(a, name, func(int64) bool { return true }); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	for i := 0; i < 50; i++ {
		got, err := selectID(t, c, "fix", ws)
		if err == nil && got != a {
			t.Errorf("select = %q, want %s", got, a)
		}
		if err != nil {
			var we *wire.Error
			if !errors.As(err, &we) || we.Code != "not_found" {
				t.Errorf("select error = %v, want not_found", err)
			}
		}
	}
	wg.Wait()
}

func TestConversationSelectRequestIsSizedBeforeSending(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	prepared, err := c.PrepareConversationSelect(strings.Repeat("x", wire.MaxFrameBytes), "/w")
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Fits() {
		t.Fatal("a selector longer than a frame fits")
	}
	prepared.Drop()
	wantNotSelected(t, c, "still-open", "/w", "not_found")
}

func hideConversation(t *testing.T, store *journal.Store, id string, hidden bool) {
	t.Helper()
	if _, err := store.ChangeConversationHidden(id, hidden, func(int64) bool { return true }); err != nil {
		t.Fatal(err)
	}
}

// v22 section 6, "Selection, the default and opening", lines one and two, and
// the hello feature name.
func TestConversationSelectHiddenNameIsNotEligible(t *testing.T) {
	h := newHarness(t)
	ws := selectWorkspace
	a := selectConversationIn(t, h.Store, &ws)
	b := selectConversationIn(t, h.Store, &ws)
	requireNoIDStartsWith(t, []string{a, b}, "fix", "Fix", " fix", "fix ")
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	if !c.HelloHasFeature(wire.FeatureConversationHidden) {
		t.Fatalf("hello features = %v, want conversation_hidden", c.Hello().Features)
	}
	nameConversation(t, h.Store, a, str("fix"))
	nameConversation(t, h.Store, b, str("fix"))
	wantNotSelected(t, c, "fix", ws, wire.ErrorCodeAmbiguous)

	hideConversation(t, h.Store, a, true)
	wantSelected(t, c, "fix", ws, b)
	// A full id, hidden or not, and a prefix no name stands in the way of.
	wantSelected(t, c, a, ws, a)
	wantSelected(t, c, a[:len(a)-1], ws, a)

	hideConversation(t, h.Store, b, true)
	wantNotSelected(t, c, "fix", ws, "not_found")

	hideConversation(t, h.Store, a, false)
	wantSelected(t, c, "fix", ws, a)
}

func TestConversationSelectHiddenIDPrefixStaysACandidate(t *testing.T) {
	h := newHarness(t)
	ws := selectWorkspace
	hidden := selectConversationIn(t, h.Store, &ws)
	other := selectConversationIn(t, h.Store, &ws)
	// The shortest prefix of hidden that other does not begin with.
	prefix := ""
	for n := 1; n <= len(hidden); n++ {
		if !strings.HasPrefix(other, hidden[:n]) {
			prefix = hidden[:n]
			break
		}
	}
	if prefix == "" {
		t.Fatalf("ids %s and %s are the same", hidden, other)
	}
	hideConversation(t, h.Store, hidden, true)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	// Only the hidden id begins with the text: it is found.
	wantSelected(t, c, prefix, ws, hidden)
	// The same text is the eligible name of another conversation: ambiguous.
	nameConversation(t, h.Store, other, str(prefix))
	wantNotSelected(t, c, prefix, ws, wire.ErrorCodeAmbiguous)
}

func TestConversationSelectPrefixSharedWithHiddenIDIsAmbiguous(t *testing.T) {
	h := newHarness(t)
	ws := selectWorkspace
	// Conversations are made until two ids share a first character.
	var ids []string
	hidden, shared := "", ""
	for len(ids) < 200 && shared == "" {
		ids = append(ids, selectConversationIn(t, h.Store, &ws))
		seen := map[string]string{}
		for _, id := range ids {
			if first, ok := seen[id[:1]]; ok {
				hidden, shared = first, id[:1]
				break
			}
			seen[id[:1]] = id
		}
	}
	if shared == "" {
		t.Fatalf("no two ids share a first character in %d ids", len(ids))
	}
	hideConversation(t, h.Store, hidden, true)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	wantNotSelected(t, c, shared, ws, wire.ErrorCodeAmbiguous)
}

// v22 section 6, "Nothing for a model, and compatibility": hiding does not
// change the bytes of the reply to conversation{id}.
func TestConversationReplyIsTheSameWhenHidden(t *testing.T) {
	h := newHarness(t)
	ws := selectWorkspace
	id := selectConversationIn(t, h.Store, &ws)
	err := h.Store.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun([]byte(`{}`))
		if err != nil {
			return err
		}
		for i := 0; i < 3; i++ {
			turn, err := tx.CreateTurnWithConversation(run, "solo", nil, id)
			if err != nil {
				return err
			}
			if err := tx.EndTurn(turn, engine.StateIncomplete, "cancelled"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	read := func() string {
		t.Helper()
		r.sendRaw(`"same"`, wire.RequestConversation, `{"id":`+jsonString(id)+`}`)
		f, err := r.r.Read()
		if err != nil {
			t.Fatalf("read frame: %v", err)
		}
		if f.Type != "reply" {
			t.Fatalf("frame = %s %s", f.Type, f.Body)
		}
		return string(f.Body)
	}
	before := read()
	// The bytes are those of an engine from before the delta: the id and the
	// turns, each turn's id and state, and no member for hiding.
	var shape struct {
		Turns []struct {
			ID string `json:"id"`
		} `json:"turns"`
	}
	if err := json.Unmarshal([]byte(before), &shape); err != nil || len(shape.Turns) != 3 {
		t.Fatalf("reply = %s, %v", before, err)
	}
	pre := `{"id":` + jsonString(id) + `,"turns":[`
	for i, turn := range shape.Turns {
		if i > 0 {
			pre += ","
		}
		pre += `{"id":` + jsonString(turn.ID) + `,"state":"incomplete"}`
	}
	if pre += `]}`; before != pre {
		t.Fatalf("reply is not the bytes from before the delta:\n%s\n%s", before, pre)
	}
	hideConversation(t, h.Store, id, true)
	if after := read(); after != before {
		t.Fatalf("reply changed by hiding:\n%s\n%s", before, after)
	}
}
