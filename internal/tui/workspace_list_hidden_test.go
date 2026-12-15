package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/wire"
)

// workspaceKinds is the include_hidden member of each workspaces request after mark.
func (p *proxied) workspaceKinds(mark int) []bool {
	p.t.Helper()
	var kinds []bool
	for _, r := range p.log.Since(mark) {
		if r.Type != wire.RequestWorkspaces {
			continue
		}
		var req struct {
			Body struct {
				IncludeHidden bool `json:"include_hidden"`
			} `json:"body"`
			IncludeHidden bool `json:"include_hidden"`
		}
		if err := json.Unmarshal(r.Line, &req); err != nil {
			p.t.Fatal(err)
		}
		kinds = append(kinds, req.IncludeHidden || req.Body.IncludeHidden)
	}
	return kinds
}

func (p *proxied) workspaceListLoaded() {
	p.t.Helper()
	p.until("workspace list", func(string) bool { return p.app.conv != nil && p.app.conv.loaded })
}

// v22 section 4, /workspaces: h changes to the inclusive listing and back, read
// again from the first page, with the counts of hidden conversations shown in
// the inclusive one where they are not zero.
func TestWorkspacesHTogglesKindAndShowsHiddenCounts(t *testing.T) {
	p := startProxied(t, true)
	p.conv("/ws/here", "visible")
	p.hide(p.conv("/ws/here", "gone one"))
	p.hide(p.conv("/ws/here", "gone two"))
	p.hide(p.conv("/ws/only", "alone"))
	p.enter("/workspaces")
	p.workspaceListLoaded()
	if v := ansi.Strip(p.app.View()); strings.Contains(v, "hidden,") || strings.Contains(v, "/ws/only") || !strings.Contains(v, "1 conversation  /ws/here") {
		t.Fatalf("default listing:\n%s", v)
	}
	m := p.log.Mark()
	cmd := p.key("", runesKey("h"))
	if v := ansi.Strip(p.app.View()); !strings.Contains(v, "loading") || strings.Contains(v, "conversation") {
		t.Fatalf("while loading:\n%s", v)
	}
	p.outcome(cmd)
	v := ansi.Strip(p.app.View())
	for _, want := range []string{"3 conversations, 2 hidden", "1 conversation, 1 hidden", "/ws/only"} {
		if !strings.Contains(v, want) {
			t.Errorf("inclusive view lacks %q:\n%s", want, v)
		}
	}
	p.outcome(p.key("", runesKey("h")))
	v = ansi.Strip(p.app.View())
	if strings.Contains(v, "hidden,") || strings.Contains(v, "/ws/only") {
		t.Errorf("default again:\n%s", v)
	}
	if got := p.workspaceKinds(m); len(got) != 2 || !got[0] || got[1] {
		t.Errorf("kinds after h and h again: %v", got)
	}
}

// A reply of a reading that is not the current one is not drawn: h starts a new
// reading, and the reply of the one before it, let through late, is dropped.
func TestWorkspacesHDropsReplyOfEarlierReading(t *testing.T) {
	p := startProxied(t, true)
	p.conv("/ws/here", "visible")
	p.hide(p.conv("/ws/only", "alone"))
	p.enter("/workspaces")
	p.workspaceListLoaded()
	inclusive := p.key("", runesKey("h")) // held
	p.outcome(p.key("", runesKey("h")))   // back to the default listing
	p.app.Update(inclusive())             // the held reply of the inclusive reading
	v := ansi.Strip(p.app.View())
	if strings.Contains(v, "/ws/only") || strings.Contains(v, "hidden,") || p.app.conv.inclusive {
		t.Errorf("a reply of an earlier reading was drawn:\n%s", v)
	}
}

// While an h reading fails the list shows the error, and no row of the other kind.
func TestWorkspacesHShowsErrorOfFailedReading(t *testing.T) {
	p := startProxied(t, true)
	p.conv("/ws/here", "visible")
	p.enter("/workspaces")
	p.workspaceListLoaded()
	p.log.Fail(func(r enginetest.SentRequest) bool { return r.Type == wire.RequestWorkspaces })
	p.outcome(p.key("", runesKey("h")))
	v := ansi.Strip(p.app.View())
	if p.app.conv.err == nil || len(p.app.conv.workspaces.items) != 0 || strings.Contains(v, "conversation  /ws/here") {
		t.Errorf("err %v, items %+v, view:\n%s", p.app.conv.err, p.app.conv.workspaces.items, v)
	}
	if want := formatRefusal(p.app.conv.err); !strings.Contains(v, want) {
		t.Errorf("the error %q is not drawn:\n%s", want, v)
	}
}

// n and x do nothing in the list; h is not text and sends nothing without the feature.
func TestWorkspacesHWithoutTheFeatureSendsNothing(t *testing.T) {
	p := startProxiedWith(t, true, []string{wire.FeatureConversationHidden})
	p.conv("/ws/here", "one")
	p.enter("/workspaces")
	p.workspaceListLoaded()
	m := p.log.Mark()
	for _, k := range []string{"h", "n", "x"} {
		if _, cmd := p.app.Update(runesKey(k)); cmd != nil {
			t.Errorf("%q returned a command", k)
		}
	}
	sent := p.sentOfTypes(m, wire.RequestWorkspaces, wire.RequestWorkspaceHidden)
	if len(sent) != 0 || p.app.conv.inclusive || !strings.Contains(p.app.View(), "does not support hiding") {
		t.Errorf("requests %v, inclusive %v", sent, p.app.conv.inclusive)
	}
	if !strings.Contains(ansi.Strip(p.app.View()), "/ws/here") {
		t.Error("the list does not work as in v21")
	}
}

func TestWorkspacesHintLineAndHelpNameH(t *testing.T) {
	a := workspacesApp(t, wire.WorkspaceItem{Workspace: str("/a"), Conversations: 1})
	if v := a.View(); !strings.Contains(v, "h hidden") {
		t.Errorf("hint line lacks h:\n%s", v)
	}
	if !strings.Contains(strings.Join(keyHelp, "\n"), "h (workspaces)") {
		t.Error("/help does not name h for the list of workspaces")
	}
}

// Over a draft with steps of undo, h and back, n and x leave the draft and its
// steps as they are, with the engine reading the list each time.
func TestWorkspacesHLeavesDraftAndUndoSteps(t *testing.T) {
	p := startProxied(t, true)
	p.conv("/ws/here", "visible")
	p.enter("/workspaces")
	p.workspaceListLoaded()
	a := p.app
	a.input.SetValue("first")
	a.undo.push(a.saveInput())
	a.input.SetValue("draft")
	steps := len(a.undo.steps)
	if steps == 0 {
		t.Fatal("no step of undo to keep")
	}
	m := p.log.Mark()
	p.outcome(p.key("", runesKey("h")))
	p.outcome(p.key("", runesKey("h")))
	for _, k := range []string{"n", "x"} {
		if cmd := p.key("", runesKey(k)); cmd != nil {
			t.Errorf("%q returned a command", k)
		}
	}
	if got := p.workspaceKinds(m); len(got) != 2 || !got[0] || got[1] {
		t.Errorf("kinds: %v", got)
	}
	wantInput(t, a, "draft")
	if len(a.undo.steps) != steps || a.conv == nil {
		t.Fatalf("undo steps %d, want %d; list open %v", len(a.undo.steps), steps, a.conv != nil)
	}
}
