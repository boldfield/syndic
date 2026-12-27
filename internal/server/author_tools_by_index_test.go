package server_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// The daemon's turn reply carries by_index for a tool v13 defers and no
// provider name for it, inline; and an account carried by account_ref holds
// the by-index lines in the bytes the content request returns (v5 addendum 1,
// sections 3 and 4).
func TestTurnRecordCarriesByIndexOffers(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)
	r := s.raw()
	r.hello()

	var turnID string
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun(json.RawMessage(`{}`))
		if err != nil {
			return err
		}
		if turnID, err = tx.CreateTurn(run, "solo", nil); err != nil {
			return err
		}
		return tx.WriteAuthorToolAccount(journal.AuthorToolAccountInput{
			TurnID: turnID, Round: 0, Participant: "author", Line: journal.AuthorToolsLineNone,
			Offered: []journal.AuthorToolOffered{
				{Name: "docs/alpha", ByIndex: true},
				{Name: "docs/fanout", ByIndex: true},
				{Name: "wiki/alpha", ProviderName: "mcp_2_alpha"},
			},
		})
	}); err != nil {
		t.Fatal(err)
	}
	r.send("t", wire.RequestTurn, wire.TurnRequest{TurnID: turnID})
	f := r.read()
	if f.Type != "reply" {
		t.Fatalf("reply %s %s", f.Type, f.Body)
	}
	for _, want := range []string{
		`{"name":"docs/alpha","by_index":true}`,
		`{"name":"docs/fanout","by_index":true}`,
		`{"name":"wiki/alpha","provider_name":"mcp_2_alpha"}`,
	} {
		if !strings.Contains(string(f.Body), want) {
			t.Errorf("the turn reply lacks %s: %s", want, f.Body)
		}
	}

	long := strings.Repeat("t", 120)
	var offered []journal.AuthorToolOffered
	for i := 0; i < 200; i++ {
		offered = append(offered, journal.AuthorToolOffered{Name: fmt.Sprintf("srv/%s%03d", long, i), ByIndex: true})
	}
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		return tx.WriteAuthorToolAccount(journal.AuthorToolAccountInput{
			TurnID: turnID, Round: 1, Participant: "author", Line: journal.AuthorToolsLineNone, Offered: offered,
		})
	}); err != nil {
		t.Fatal(err)
	}
	turn, err := c.Turn(ctx, turnID)
	if err != nil {
		t.Fatal(err)
	}
	at := turn.AuthorTools
	if at == nil || at.Round != 1 || at.AccountRef == "" || at.Offered != nil {
		t.Fatalf("author_tools = %+v", at)
	}
	body, err := c.Content(ctx, at.AccountRef)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.HasPrefix(text, "syndic-author-tools/v1\noffered 200\n") || strings.Contains(text, " as ") {
		t.Errorf("account bytes %q", text[:120])
	}
	for i := 0; i < 200; i++ {
		if line := fmt.Sprintf("\nsrv/%s%03d by-index\n", long, i); !strings.Contains(text, line) {
			t.Fatalf("the account bytes lack %q", line)
		}
	}
}
