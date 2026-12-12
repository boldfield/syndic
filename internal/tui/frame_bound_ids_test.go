package tui

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// These tests pin the one compatibility cost the v21 delta names (section 2,
// "One request more on the connection"): a request more on a connection gives
// later requests a higher id, and a reply that just fit the frame bound can
// then not fit. They hold every other id on the connection fixed, ids given to
// requests that are never written included, and the body of the
// conversation{id} reply the same.

// frameBytes is what a reply to the request id takes on the wire, line end
// included, measured as the server measures a reply it is about to send.
func frameBytes(t *testing.T, id string, body any) int {
	t.Helper()
	f, err := wire.NewReply(id, body)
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

// turnsOfSize is the turn list of a conversation whose reply to the request
// id "99" takes exactly the frame bound: every turn weighs the same
// (cancelled) except the first few, which are one byte heavier (incomplete),
// so that the size is reached to the byte. It reports how many turns end in
// each state.
func turnsOfSize(t *testing.T, idLen int) (cancelled, incomplete int) {
	t.Helper()
	size := func(n, heavy int) int {
		turns := make([]wire.ConversationTurnSummary, n)
		for i := range turns {
			turns[i] = wire.ConversationTurnSummary{ID: strings.Repeat("t", idLen), State: engine.StateCancelled}
			if i < heavy {
				turns[i].State = engine.StateIncomplete
			}
		}
		return frameBytes(t, "99", wire.ConversationReply{ID: strings.Repeat("c", idLen), Turns: turns})
	}
	each := size(3, 0) - size(2, 0)
	n := 2 + (wire.MaxFrameBytes-size(2, 0))/each
	heavy := wire.MaxFrameBytes - size(n, 0)
	if heavy < 0 || heavy >= n || size(n, heavy) != wire.MaxFrameBytes {
		t.Fatalf("%d turns, %d heavy: %d bytes, want %d", n, heavy, size(n, heavy), wire.MaxFrameBytes)
	}
	return n - heavy, heavy
}

// exactConversation creates a conversation of workspace ws, named name unless
// that is empty, whose conversation{id} reply takes the frame bound exactly
// as the reply to request 99, and so one byte over as the reply to request 100.
func (p *proxied) exactConversation(ws, name string) string {
	p.t.Helper()
	id := p.conv(ws, name)
	// Turn ids are as long as conversation ids; the size is checked below with the real ones.
	cancelled, incomplete := turnsOfSize(p.t, len(id))
	err := p.h.Store.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun([]byte(`{}`))
		if err != nil {
			return err
		}
		for i := 0; i < cancelled+incomplete; i++ {
			turn, err := tx.CreateTurnWithConversation(run, "solo", nil, id)
			if err != nil {
				return err
			}
			state := engine.StateCancelled
			if i < incomplete {
				state = engine.StateIncomplete
			}
			if err := tx.EndTurn(turn, state, "fixture"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		p.t.Fatal(err)
	}
	rows, err := p.h.Store.GetConversationTurns(id)
	if err != nil {
		p.t.Fatal(err)
	}
	reply := wire.ConversationReply{ID: id}
	for _, r := range rows {
		state := engine.StateCancelled
		if r.TerminalState != nil {
			state = *r.TerminalState
		}
		reply.Turns = append(reply.Turns, wire.ConversationTurnSummary{ID: r.ID, State: state})
	}
	if got := frameBytes(p.t, "99", reply); got != wire.MaxFrameBytes {
		p.t.Fatalf("the reply as request 99 takes %d bytes, want exactly %d", got, wire.MaxFrameBytes)
	}
	if got := frameBytes(p.t, "100", reply); got != wire.MaxFrameBytes+1 {
		p.t.Fatalf("the reply as request 100 takes %d bytes, want %d", got, wire.MaxFrameBytes+1)
	}
	return id
}

// otherConversations creates a list that fits one page without name and needs
// two with it, every item fitting alone, besides the conversation want, whose
// workspace is the directory the App runs in. Every other conversation belongs
// to another directory, so that want is the one row that can be chosen.
func (p *proxied) otherConversations(want string) {
	p.t.Helper()
	const others, probePad = 120, 1000
	p.conv("/other/"+strings.Repeat("x", probePad), "")
	list, err := dial(p.t, p.paths).Conversations(p.app.ctx, nil, "", wire.MaxConversationListSize, false)
	if err != nil {
		p.t.Fatal(err)
	}
	var wantLen, probeLen int
	for _, it := range list.Items {
		it.Name = wire.ListedName{}
		data, err := json.Marshal(it)
		if err != nil {
			p.t.Fatal(err)
		}
		if it.ID == want {
			wantLen = len(data)
		} else {
			probeLen = len(data)
		}
	}
	// With the items as they are, the reply without names is total(pad) bytes
	// long; a name adds `,"name":null`, twelve bytes, to each. Aim half way.
	empty := frameBytes(p.t, "98", wire.ConversationsReply{Items: []wire.ConversationSummary{}})
	total := func(pad int) int {
		return empty + wantLen + probeLen + (others-1)*(probeLen+pad-probePad) + others
	}
	pad := probePad + (wire.MaxFrameBytes-6*(others+1)-total(probePad))/(others-1)
	for i := 1; i < others; i++ {
		p.conv(fmt.Sprintf("/other/%s", strings.Repeat("x", pad)), "")
	}
	// Every page, on a connection the test does not record, whatever the
	// engine's pages are: the items are the same.
	list = wire.ConversationsReply{}
	direct := dial(p.t, p.paths)
	for cursor := ""; ; {
		page, err := direct.Conversations(p.app.ctx, nil, cursor, wire.MaxConversationListSize, false)
		if err != nil {
			p.t.Fatal(err)
		}
		list.Items = append(list.Items, page.Items...)
		if page.NextCursor == nil {
			break
		}
		cursor = *page.NextCursor
	}
	if len(list.Items) != others+1 {
		p.t.Fatalf("the list has %d items", len(list.Items))
	}
	without := wire.ConversationsReply{Items: list.Items}
	with := wire.ConversationsReply{Items: append([]wire.ConversationSummary(nil), list.Items...)}
	for i := range without.Items {
		without.Items[i].Name = wire.ListedName{}
		with.Items[i].Name = wire.ListedName{Listed: true}
	}
	if n := frameBytes(p.t, "98", without); n > wire.MaxFrameBytes {
		p.t.Fatalf("the list without names takes %d bytes, over the bound", n)
	}
	if n := frameBytes(p.t, "98", with); n <= wire.MaxFrameBytes {
		p.t.Fatalf("the list with names takes %d bytes, within the bound", n)
	}
}

// burnIDsTo gives out the ids of requests that are never written, until the
// next request the App makes has the id next. It reports the ids it gave out,
// and false when the App has already given out that id or a later one.
func burnIDsTo(t *testing.T, a *App, next int) (burned []string, ok bool) {
	t.Helper()
	for {
		prepared, err := a.cl.Prepare(wire.RequestStatus, nil)
		if err != nil {
			t.Fatal(err)
		}
		prepared.Drop()
		id, err := strconv.Atoi(prepared.ID())
		if err != nil {
			t.Fatal(err)
		}
		burned = append(burned, prepared.ID())
		if id >= next {
			return burned, false
		}
		if id == next-1 {
			return burned, true
		}
	}
}

// counterReader yields a different block of bytes at each read, so that the
// ids the store generates are the same in every run that makes the same calls
// in the same order, and never repeat within one.
type counterReader struct{ n uint64 }

func (r *counterReader) Read(b []byte) (int, error) {
	r.n++
	sum := sha256.Sum256(binary.BigEndian.AppendUint64(nil, r.n))
	return copy(b, sum[:]), nil
}

// repeatableIDs makes the ids the store generates, until the test ends, the
// same in each run, so that the conversation{id} reply body is.
func repeatableIDs(t *testing.T) {
	t.Helper()
	t.Cleanup(journal.SetIDReaderForTest(&counterReader{}))
}

// preRead is what the two engines of a pair are compared on: the conversation
// that is read, every request made before the mark with its id and its line,
// and the ids given to requests that were never written.
type preRead struct {
	target string
	body   string // the conversation{id} reply, as request 99 would have it
	sent   []string
	burned []string
}

func (p *proxied) trace(mark int, target string, burned []string) preRead {
	rows, err := p.h.Store.GetConversationTurns(target)
	if err != nil {
		p.t.Fatal(err)
	}
	reply := wire.ConversationReply{ID: target}
	for _, row := range rows {
		state := engine.StateCancelled
		if row.TerminalState != nil {
			state = *row.TerminalState
		}
		reply.Turns = append(reply.Turns, wire.ConversationTurnSummary{ID: row.ID, State: state})
	}
	body, err := json.Marshal(reply)
	if err != nil {
		p.t.Fatal(err)
	}
	r := preRead{target: target, body: string(body), burned: burned}
	for _, s := range p.log.Since(0)[:mark] {
		r.sent = append(r.sent, s.Type+" "+s.ID+" "+string(s.Line))
	}
	return r
}

// outcome runs cmd on the test goroutine, and gives the one message it
// returns to the App, whose commands in answer are not run.
func (p *proxied) outcome(cmd tea.Cmd) tea.Msg {
	p.t.Helper()
	if cmd == nil {
		p.t.Fatal("the key sent no request")
	}
	msg := cmd()
	p.app.Update(msg)
	return msg
}

// key presses key, and the line is typed first when it is not empty.
func (p *proxied) key(line string, key tea.KeyMsg) tea.Cmd {
	p.t.Helper()
	if line != "" {
		p.app.input.SetValue(line)
	}
	_, cmd := p.app.Update(key)
	return cmd
}

// requestsSince is the type and id of each request sent after mark.
func (p *proxied) requestsSince(mark int) []string {
	var got []string
	for _, r := range p.log.Since(mark) {
		got = append(got, r.Type+" "+r.ID)
	}
	return got
}

func sameStrings(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

// attempts runs try until it reports that no call of the App took request ids
// it was not told of; those it asserts nothing about.
func attempts(t *testing.T, name string, try func() bool) {
	t.Helper()
	for range 20 {
		if try() {
			return
		}
	}
	t.Fatalf("%s: another call took request ids on every attempt", name)
}

// A row of the list, and /switch with a full id, are each the same read by id
// as before; against an engine one request sooner on the connection it is
// refused frame. Each is run against an engine with neither feature and one
// with conversation_names alone, the same requests made before it.
func TestFrameBoundOneRequestSooner(t *testing.T) {
	engines := []struct {
		name     string
		names    bool // the engine has conversation_names
		withhold []string
		opened   bool // the read fits, as request 99
	}{
		{"neither feature", false, []string{wire.FeatureConversationNames, wire.FeatureConversationSelect}, true},
		{"conversation_names without conversation_select", true, []string{wire.FeatureConversationSelect}, false},
	}
	for _, via := range []string{"row", "switch"} {
		traces := make([]preRead, len(engines))
		for i, e := range engines {
			t.Run(via+"/"+e.name, func(t *testing.T) {
				attempts(t, via, func() bool {
					repeatableIDs(t)
					p := startProxiedWith(t, true, e.withhold)
					if got := p.app.cl.HelloHasFeature(wire.FeatureConversationNames); got != e.names {
						t.Fatalf("conversation_names in hello = %v, want %v", got, e.names)
					}
					if p.app.cl.HelloHasFeature(wire.FeatureConversationSelect) {
						t.Fatal("conversation_select in hello")
					}
					target := p.exactConversation("/ws/here", "")
					p.otherConversations(target)
					burned, ok := burnIDsTo(t, p.app, 98)
					if !ok {
						return false
					}
					mark := p.log.Mark()
					traces[i] = p.trace(mark, target, burned)

					// The list: request 98, and 99 as well where names need a second page.
					p.outcome(p.key("/conversations", tea.KeyMsg{Type: tea.KeyEnter}))
					if p.app.conv == nil || !p.app.conv.loaded || p.app.conv.err != nil {
						t.Fatalf("the list did not load: %+v", p.app.conv)
					}
					if len(p.app.conv.items) != 121 {
						t.Fatalf("the list holds %d conversations, want 121", len(p.app.conv.items))
					}
					listed := []string{"conversations 98"}
					if e.names {
						listed = append(listed, "conversations 99")
					}
					if got := p.requestsSince(mark); !sameStrings(got, listed) {
						if len(got) > 0 && got[0] != "conversations 98" {
							return false
						}
						t.Fatalf("the list sent %v, want %v", got, listed)
					}

					var read tea.Cmd
					if via == "row" {
						if got := selectedID(p.app); got != target {
							t.Fatalf("the selected row is %q, want %q", got, target)
						}
						read = p.key("", tea.KeyMsg{Type: tea.KeyEnter})
					} else {
						// Esc closes the list, which sends nothing.
						p.key("", tea.KeyMsg{Type: tea.KeyEsc})
						if p.app.conv != nil {
							t.Fatal("Esc left the list open")
						}
						if got := p.requestsSince(mark); !sameStrings(got, listed) {
							t.Fatalf("Esc sent %v", got)
						}
						read = p.key("/switch "+target, tea.KeyMsg{Type: tea.KeyEnter})
					}
					msg, _ := p.outcome(read).(switchMsg)

					want := append(append([]string(nil), listed...), "conversation 99")
					if e.names {
						want = append(append([]string(nil), listed...), "conversation 100")
					}
					if e.opened {
						// the walk that checks the workspace
						want = append(want, "conversations 100")
					}
					if got := p.requestsSince(mark); !sameStrings(got, want) {
						t.Fatalf("the requests sent were %v, want %v", got, want)
					}
					if e.opened {
						if msg.err != nil || p.app.conversationID != target {
							t.Fatalf("not opened: %v, open conversation %q", msg.err, p.app.conversationID)
						}
						return true
					}
					var we *wire.Error
					if !errors.As(msg.err, &we) || we.Code != wire.ErrorCodeFrame {
						t.Fatalf("the read was answered %v, want frame", msg.err)
					}
					if p.app.conversationID != "" {
						t.Fatalf("conversation %q was opened", p.app.conversationID)
					}
					if got := nameNotice(p.app); !strings.Contains(got, "frame") || !strings.Contains(got, "not switched") {
						t.Fatalf("the refusal was reported as %q", got)
					}
					return true
				})
			})
		}
		// The same requests came before the list in both runs, ids given to
		// requests never written included, and the reply to be read is the same.
		a, b := traces[0], traces[1]
		if a.target == "" || a.target != b.target || a.body != b.body {
			t.Errorf("%s: the conversation{id} reply bodies differ: %q and %q", via, a.body, b.body)
		}
		if !sameStrings(a.sent, b.sent) || !sameStrings(a.burned, b.burned) {
			t.Errorf("%s: requests before the list differ: sent %q and %q, never written %v and %v", via, a.sent, b.sent, a.burned, b.burned)
		}
	}
}

// With both features: a conversation whose conversation{id} reply exactly fits
// the frame bound as request 99 opens from the list, where its read is request
// 99; by /switch with its name, conversation_select is 99, the read 100 and
// it is refused frame.
func TestFrameBoundAfterTheLookup(t *testing.T) {
	t.Run("from the list", func(t *testing.T) {
		attempts(t, "from the list", func() bool {
			p := startProxiedWith(t, true, nil)
			target := p.exactConversation("/ws/here", "fix")
			if _, ok := burnIDsTo(t, p.app, 98); !ok {
				return false
			}
			mark := p.log.Mark()
			p.outcome(p.key("/conversations", tea.KeyMsg{Type: tea.KeyEnter}))
			if got := selectedID(p.app); got != target {
				t.Fatalf("the selected row is %q, want %q", got, target)
			}
			msg, _ := p.outcome(p.key("", tea.KeyMsg{Type: tea.KeyEnter})).(switchMsg)
			want := []string{"conversations 98", "conversation 99", "conversations 100"}
			if got := p.requestsSince(mark); !sameStrings(got, want) {
				if len(got) > 0 && got[0] != want[0] {
					return false
				}
				t.Fatalf("the requests sent were %v, want %v", got, want)
			}
			if msg.err != nil || p.app.conversationID != target {
				t.Fatalf("not opened: %v, open conversation %q", msg.err, p.app.conversationID)
			}
			return true
		})
	})
	t.Run("by /switch with its name", func(t *testing.T) {
		attempts(t, "by /switch", func() bool {
			p := startProxiedWith(t, true, nil)
			p.exactConversation("/ws/here", "fix")
			if _, ok := burnIDsTo(t, p.app, 99); !ok {
				return false
			}
			mark := p.log.Mark()
			msg, _ := p.outcome(p.key("/switch fix", tea.KeyMsg{Type: tea.KeyEnter})).(switchMsg)
			want := []string{"conversation_select 99", "conversation 100"}
			if got := p.requestsSince(mark); !sameStrings(got, want) {
				if len(got) > 0 && got[0] != want[0] {
					return false
				}
				t.Fatalf("the requests sent were %v, want %v", got, want)
			}
			var we *wire.Error
			if !errors.As(msg.err, &we) || we.Code != wire.ErrorCodeFrame || msg.lookup {
				t.Fatalf("the read was answered %v (lookup failure %v), want frame", msg.err, msg.lookup)
			}
			if p.app.conversationID != "" {
				t.Fatalf("conversation %q was opened", p.app.conversationID)
			}
			if got := nameNotice(p.app); !strings.Contains(got, "frame") || !strings.Contains(got, "not switched") {
				t.Fatalf("the refusal was reported as %q", got)
			}
			return true
		})
	})
}
