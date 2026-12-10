package tui

import (
	"encoding/json"
	"strings"
	"testing"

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

// A client from before v22 sends no include_hidden: its /switch walks the
// default listing and does not find a hidden conversation (v22 section 5).
func TestLegacyWalkDoesNotFindAHiddenConversation(t *testing.T) {
	p := startProxied(t, true)
	hidden := p.conv("/ws/here", "")
	p.hide(hidden)
	m := p.log.Mark()
	_, err := resolveConversationKind(p.app.ctx, p.app.cl, hidden, "/ws/here", false)
	if err == nil || !strings.Contains(err.Error(), "is not listed") {
		t.Errorf("legacy walk: %v, want not listed", err)
	}
	for _, k := range p.listKinds(m) {
		if k {
			t.Error("the legacy walk sent include_hidden: true")
		}
	}
}
