package tui

import (
	"context"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/wire"
)

// proxied is an App on an engine, with every request it sends logged by a
// proxy. The engine has the features of the build, or none.
type proxied struct {
	*driver
	h   *enginetest.Harness
	log *enginetest.RequestLog
}

func startProxied(t *testing.T, features bool) *proxied {
	t.Helper()
	p := startProxiedWith(t, features, nil)
	if got := p.app.cl.HelloHasFeature(wire.FeatureConversationSelect); got != features {
		t.Fatalf("conversation_select in hello = %v, want %v", got, features)
	}
	return p
}

// startProxiedWith is startProxied for a server that withholds the named
// features, which the server does itself (server.Options.WithholdFeatures),
// and not only in hello. With features false the engine answers hello with
// none, as the older tests of this file expect.
func startProxiedWith(t *testing.T, features bool, withhold []string) *proxied {
	t.Helper()
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	paths := newPaths(t)
	var eng server.Engine = h.Engine
	if !features {
		eng = noFeaturesEngine{h.Engine}
	}
	srv := server.New(server.Options{Paths: paths, Engine: eng, Store: h.Store, Hub: h.Hub, WithholdFeatures: withhold})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	sctx, scancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Serve(sctx); close(done) }()
	t.Cleanup(func() { scancel(); <-done; _ = srv.Close() })
	socket, log := enginetest.RecordingProxy(t, paths.Socket)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d := &driver{t: t, paths: paths, app: NewApp(ctx, socket, WithWorkDir("/ws/here"), WithConversation("", nil)), msgs: make(chan tea.Msg, 1024)}
	d.app.Update(resizeMsg(80, 24))
	d.run(d.app.Init())
	d.until("connected", func(string) bool { return d.app.state.ConnState == ConnStateConnected && d.strip() != "" })
	return &proxied{driver: d, h: h, log: log}
}

// conv creates a conversation of workspace ws, named name unless that is empty.
func (p *proxied) conv(ws, name string) string {
	p.t.Helper()
	var id string
	if err := p.h.Store.Tx(func(tx *journal.Tx) (err error) {
		id, err = tx.CreateConversation(&ws)
		return err
	}); err != nil {
		p.t.Fatal(err)
	}
	if name != "" {
		if _, err := p.h.Store.ChangeConversationName(id, &name, func(int64) bool { return true }); err != nil {
			p.t.Fatal(err)
		}
	}
	return id
}

// enter puts line into the input as typed, white space included, and presses Enter.
func (p *proxied) enter(line string) {
	p.t.Helper()
	p.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(line)})
	p.send(tea.KeyMsg{Type: tea.KeyEnter})
}

func (p *proxied) wantOpen(id string) {
	p.t.Helper()
	p.until("conversation "+id[:8]+" to open", func(string) bool { return p.app.conversationID == id })
}

// openOther opens a conversation other than id, so that opening id is a change.
func (p *proxied) openOther(id string) {
	p.t.Helper()
	other := p.conv("/ws/here", "")
	p.enter("/switch " + other)
	p.wantOpen(other)
	if other == id {
		p.t.Fatal("the same conversation")
	}
}

// requested is how many requests of typ were sent after mark.
func (p *proxied) requested(mark int, typ string) int { return p.log.Count(mark, typ) }

// sentOfTypes is each request of one of typs sent after mark, as its type and
// id. A key judged by this is judged by the requests its handler can write; a
// request of another type may come from a command an earlier step started and
// is not the key's.
func (p *proxied) sentOfTypes(mark int, typs ...string) []string {
	var got []string
	for _, r := range p.log.Since(mark) {
		for _, typ := range typs {
			if r.Type == typ {
				got = append(got, r.Type+" "+r.ID)
			}
		}
	}
	return got
}

// refused waits for the message, then checks the conversation did not
// change; with readAfter false, also that no read followed the lookup.
func (p *proxied) refused(line, part string, readAfter bool) {
	p.t.Helper()
	before := p.app.conversationID
	m := p.log.Mark()
	p.enter(line)
	p.until(line+" to say "+part, func(v string) bool { return strings.Contains(v, part) })
	if p.app.conversationID != before {
		p.t.Errorf("%s: the conversation changed", line)
	}
	if n := p.requested(m, wire.RequestConversation); n != 0 && !readAfter {
		p.t.Errorf("%s: %d reads were sent after the refusal", line, n)
	}
}

func TestSwitchByNameOpensIt(t *testing.T) {
	p := startProxied(t, true)
	fix := p.conv("/ws/here", "fix")
	spaced := p.conv("/ws/here", "a  b")
	for line, want := range map[string]string{"/switch fix": fix, "/switch a  b": spaced, "/switch fix  ": fix, "/switch " + fix: fix} {
		p.openOther(want)
		m := p.log.Mark()
		p.enter(line)
		p.wantOpen(want)
		if p.requested(m, wire.RequestConversationSelect) != 1 {
			t.Errorf("%q: the lookup was not sent", line)
		}
	}
}

func TestSwitchWithNothingIsTheUsageRefusal(t *testing.T) {
	for _, features := range []bool{true, false} {
		p := startProxied(t, features)
		m := p.log.Mark()
		for _, line := range []string{"/switch", "/switch   ", "/switch  \t"} {
			p.app.refusal = ""
			p.enter(line)
			if !strings.Contains(p.app.refusal, "usage: /switch <id or name>") {
				t.Errorf("%q: refusal = %q, want the usage text", line, p.app.refusal)
			}
		}
		if sent := p.sentOfTypes(m, wire.RequestConversation, wire.RequestConversationSelect, wire.RequestConversations); len(sent) != 0 {
			t.Errorf("features %v: requests were sent: %v", features, sent)
		}
	}
}

// A line break, a tab or U+00A0 at either end of a full id is white space, and
// the id is opened, by the lookup with the feature and without it without.
func TestSwitchIDWithOtherWhiteSpace(t *testing.T) {
	for _, features := range []bool{true, false} {
		p := startProxied(t, features)
		id := p.conv("/ws/here", "")
		p.conv("/ws/here", id+" ") // a conversation named as the id and U+00A0
		for _, sp := range []string{"\n", "\t", " "} {
			for _, line := range []string{"/switch " + id + sp, "/switch " + sp + id} {
				p.openOther(id)
				m := p.log.Mark()
				p.enter(line)
				p.wantOpen(id)
				want := 0
				if features {
					want = 1
				}
				if n := p.requested(m, wire.RequestConversationSelect); n != want {
					t.Errorf("features %v, %q: %d lookups sent, want %d", features, line, n, want)
				}
			}
		}
	}
}

func TestSwitchWithoutTheFeatureReadsWordsAsBefore(t *testing.T) {
	p := startProxied(t, false)
	fix := p.conv("/ws/here", "fix")
	second := p.conv("/ws/here", "")
	p.conv("/ws/here", second[:8]) // the name of one, and a prefix of the other's id
	m := p.log.Mark()

	p.app.refusal = ""
	p.enter("/switch a b")
	if !strings.Contains(p.app.refusal, "usage: /switch") {
		t.Errorf("refusal = %q, want usage", p.app.refusal)
	}
	if sent := p.sentOfTypes(m, wire.RequestConversation, wire.RequestConversationSelect, wire.RequestConversations); len(sent) != 0 {
		t.Errorf("requests were sent for a refused line: %v", sent)
	}
	p.refused("/switch fix", "not_found", true)
	p.enter("/switch " + second[:8])
	p.wantOpen(second)
	p.openOther(fix)
	p.enter("/switch " + fix)
	p.wantOpen(fix)
	if n := p.requested(m, wire.RequestConversationSelect); n != 0 {
		t.Errorf("conversation_select was sent %d times", n)
	}
}

func TestSwitchNotConnected(t *testing.T) {
	a := offlineApp(t)
	for line, want := range map[string]string{"/switch a b": "usage: /switch", "/switch x": "engine: not connected", "/switch": "usage: /switch"} {
		a.refusal = ""
		if cmd := dispatch(a, line); cmd != nil {
			t.Errorf("%q built a command", line)
		}
		if !strings.Contains(a.refusal, want) {
			t.Errorf("%q: refusal = %q, want %q", line, a.refusal, want)
		}
	}
}

// The name of a conversation of another workspace is not found; a prefix of
// the id of one that is also the name of a conversation here is ambiguous, and
// nothing is read after either.
func TestSwitchOtherWorkspace(t *testing.T) {
	p := startProxied(t, true)
	far := p.conv("/ws/elsewhere", "far")
	p.conv("/ws/here", far[:8])
	m := p.log.Mark()
	p.refused("/switch far", "not_found", false)
	p.refused("/switch "+far[:8], "ambiguous", false)
	if n := p.requested(m, wire.RequestConversationSelect); n != 2 {
		t.Errorf("%d lookups sent, want 2", n)
	}
}

// A selector one byte over the frame bound is not sent, nor is the read that
// would have followed, and the connection stays usable; at the bound it is
// sent and answered.
func TestSwitchSelectorTooLongToSend(t *testing.T) {
	p := startProxied(t, true)
	fix := p.conv("/ws/here", "fix")
	// The selector that makes the request total bytes long, with the id it will carry.
	sized := func(total int) string {
		probe, err := p.app.cl.PrepareConversationSelect("x", p.app.workDir)
		if err != nil {
			t.Fatal(err)
		}
		probe.Drop()
		k, err := strconv.Atoi(probe.ID())
		if err != nil {
			t.Fatal(err)
		}
		next := len(strconv.Itoa(k+1)) - len(strconv.Itoa(k))
		return strings.Repeat("x", total-probe.Size()-next+1)
	}
	m := p.log.Mark()
	p.enter("/switch " + sized(wire.MaxFrameBytes+1))
	p.until("the notice", func(v string) bool { return strings.Contains(v, "selector is too long to send") })
	if n := p.requested(m, wire.RequestConversationSelect) + p.requested(m, wire.RequestConversation); n != 0 {
		t.Errorf("%d lookups or reads were sent for a selector too long", n)
	}
	if p.app.conversationID == fix {
		t.Fatal("opened")
	}
	p.enter("/switch fix")
	p.wantOpen(fix)

	m = p.log.Mark()
	p.enter("/switch " + sized(wire.MaxFrameBytes))
	p.until("not_found", func(v string) bool { return strings.Contains(v, "not_found") })
	var sent []enginetest.SentRequest
	for _, r := range p.log.Since(m) {
		if r.Type == wire.RequestConversationSelect || r.Type == wire.RequestConversation {
			sent = append(sent, r)
		}
	}
	if len(sent) != 1 || sent[0].Type != wire.RequestConversationSelect || sent[0].Size != wire.MaxFrameBytes {
		t.Errorf("at the bound: sent %+v, want one lookup of %d bytes", sent, wire.MaxFrameBytes)
	}
}

// A row of the list opens by its full id, with no lookup, though another
// conversation is named with that id.
func TestListRowOpensDirectly(t *testing.T) {
	p := startProxied(t, true)
	id := p.conv("/ws/here", "row")
	decoy := p.conv("/ws/here", id)
	p.enter("/conversations")
	p.until("the row", func(v string) bool {
		return strings.Contains(v, "conversations in /ws/here") && strings.Contains(v, "row")
	})
	for p.app.conv.visible()[p.app.conv.sel].ID != id {
		p.send(tea.KeyMsg{Type: tea.KeyDown})
	}
	m := p.log.Mark()
	p.send(tea.KeyMsg{Type: tea.KeyEnter})
	p.wantOpen(id)
	if p.app.conversationID == decoy {
		t.Error("the conversation named with the row's id was opened")
	}
	if n := p.requested(m, wire.RequestConversationSelect); n != 0 {
		t.Errorf("conversation_select was sent %d times for a row", n)
	}
}

func TestSwitchHelpNamesTheSelector(t *testing.T) {
	var switchLine, flagLine string
	for _, l := range commandHelp {
		if strings.HasPrefix(l, "/switch ") {
			switchLine = l
		}
	}
	for _, l := range flagHelp {
		if strings.HasPrefix(l, "--conversation ") {
			flagLine = l
		}
	}
	if !strings.Contains(switchLine, "/switch <id or name>") || !strings.Contains(switchLine, "name") {
		t.Errorf("/help line for /switch: %q", switchLine)
	}
	if !strings.Contains(flagLine, "name") {
		t.Errorf("/help line for --conversation: %q", flagLine)
	}
	if !strings.Contains(switchUsage, "<id or name>") {
		t.Errorf("usage: %q", switchUsage)
	}
}
