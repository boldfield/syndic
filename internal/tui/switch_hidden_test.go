package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

func (p *proxied) hide(id string) {
	p.t.Helper()
	if _, err := p.h.Store.ChangeConversationHidden(id, true, func(int64) bool { return true }); err != nil {
		p.t.Fatal(err)
	}
}

func (p *proxied) isHidden(id string) bool {
	p.t.Helper()
	got, err := p.h.Store.ConversationHidden(id)
	if err != nil {
		p.t.Fatal(err)
	}
	return got.Hidden
}

// listKinds is the include_hidden member of each conversations request after mark.
func (p *proxied) listKinds(mark int) []bool {
	p.t.Helper()
	var kinds []bool
	for _, r := range p.log.Since(mark) {
		if r.Type != wire.RequestConversations {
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

// hiddenOnSecondPage creates a full page and one conversation more of ws and
// hides the one the inclusive listing's first page leaves out.
func (p *proxied) hiddenOnSecondPage(ws string) string {
	p.t.Helper()
	ids := map[string]bool{}
	for i := 0; i <= wire.MaxConversationListSize; i++ {
		var id string
		if err := p.h.Store.Tx(func(tx *journal.Tx) (err error) {
			id, err = tx.CreateConversation(&ws)
			return err
		}); err != nil {
			p.t.Fatal(err)
		}
		ids[id] = true
	}
	page, err := p.h.Store.ListConversationsPage(nil, "", wire.MaxConversationListSize, true)
	if err != nil {
		p.t.Fatal(err)
	}
	for _, r := range page.Rows {
		delete(ids, r.ID)
	}
	if len(ids) != 1 {
		p.t.Fatalf("%d conversations off the first page, want 1", len(ids))
	}
	for id := range ids {
		p.hide(id)
		return id
	}
	return ""
}

// v22 section 6, "Selection, the default and opening", fifth line: /switch
// to a hidden conversation the inclusive listing reaches on its second page.
func TestSwitchOpensHiddenConversationOnSecondPage(t *testing.T) {
	p := startProxied(t, true)
	hidden := p.hiddenOnSecondPage("/ws/here")
	m := p.log.Mark()
	p.enter("/switch " + hidden)
	p.wantOpen(hidden)
	kinds := p.listKinds(m)
	if len(kinds) < 2 {
		t.Fatalf("%d pages walked, want at least 2", len(kinds))
	}
	for i, k := range kinds {
		if !k {
			t.Errorf("page %d sent no include_hidden: true", i+1)
		}
	}
	if !p.isHidden(hidden) {
		t.Error("opening showed the conversation again")
	}
}

func TestSwitchHiddenConversationWithNoWorkspaceOpensAndOfAnotherIsRefused(t *testing.T) {
	p := startProxied(t, true)
	var none string
	if err := p.h.Store.Tx(func(tx *journal.Tx) (err error) {
		none, err = tx.CreateConversation(nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p.hide(none)
	foreign := p.conv("/ws/elsewhere", "")
	p.hide(foreign)
	p.refused("/switch "+foreign, "belongs to /ws/elsewhere", true)
	p.enter("/switch " + none)
	p.wantOpen(none)
	if !p.isHidden(none) || !p.isHidden(foreign) {
		t.Error("a conversation was shown again")
	}
}

// v22 section 6, "Selection, the default and opening", fifth line: /switch
// with the read failing.
func TestSwitchHiddenReadFailing(t *testing.T) {
	p := startProxied(t, true)
	hidden := p.hiddenOnSecondPage("/ws/here")
	p.log.Fail(func(r enginetest.SentRequest) bool { return r.Type == wire.RequestConversation })
	m := p.log.Mark()
	p.refused("/switch "+hidden, "not switched", true)
	if kinds := p.listKinds(m); len(kinds) != 0 {
		t.Errorf("the walk went on after the read failed: %v", kinds)
	}
	if !p.isHidden(hidden) {
		t.Error("the conversation was shown")
	}
}

// ... and with the walk failing on its second page.
func TestSwitchHiddenWalkFailing(t *testing.T) {
	p := startProxied(t, true)
	hidden := p.hiddenOnSecondPage("/ws/here")
	pages := 0
	p.log.Fail(func(r enginetest.SentRequest) bool {
		if r.Type != wire.RequestConversations {
			return false
		}
		pages++
		return pages == 2
	})
	m := p.log.Mark()
	p.refused("/switch "+hidden, "not switched", true)
	kinds := p.listKinds(m)
	if len(kinds) != 2 || !kinds[0] || !kinds[1] {
		t.Errorf("walk kinds %v, want [true true]", kinds)
	}
	if !p.isHidden(hidden) {
		t.Error("the conversation was shown")
	}
}

// Without conversation_hidden the walks of /switch and of a chosen row are as
// before: the default listing.
func TestSwitchWithoutHidingWalksTheDefaultListing(t *testing.T) {
	p := startProxied(t, false)
	id := p.conv("/ws/here", "")
	m := p.log.Mark()
	p.enter("/switch " + id)
	p.wantOpen(id)
	kinds := p.listKinds(m)
	if len(kinds) == 0 {
		t.Fatal("no listing was walked")
	}
	for _, k := range kinds {
		if k {
			t.Error("the walk sent include_hidden: true without the feature")
		}
	}
}

// A row chosen in the conversation list is checked by a walk of the inclusive
// listing where the engine has hiding.
func TestListRowWalksTheInclusiveListing(t *testing.T) {
	p := startProxied(t, true)
	id := p.conv("/ws/here", "row")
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
	var inclusive int
	for _, r := range p.log.Since(m) {
		if r.Type == wire.RequestConversations && strings.Contains(string(r.Line), `"include_hidden":true`) {
			inclusive++
		}
	}
	kinds := p.listKinds(m)
	if len(kinds) == 0 || inclusive != len(kinds) {
		t.Errorf("walk kinds %v, want every page include_hidden: true", kinds)
	}
}

// A client from before v22 sends no include_hidden: its /switch, entered by the
// key path against an engine whose hello names no conversation_hidden, walks
// the default listing and does not find a hidden conversation (v22 section 5).
func TestLegacySwitchDoesNotFindAHiddenConversation(t *testing.T) {
	p := startProxiedWith(t, true, []string{wire.FeatureConversationHidden})
	hidden := p.conv("/ws/here", "")
	p.hide(hidden)
	m := p.log.Mark()
	p.refused("/switch "+hidden, "is not listed", true)
	kinds := p.listKinds(m)
	if len(kinds) == 0 {
		t.Fatal("no listing was walked")
	}
	for _, k := range kinds {
		if k {
			t.Error("the legacy walk sent include_hidden: true")
		}
	}
}
