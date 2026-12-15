package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

// noTurnConv is a conversation made by conversation_create: no turn, so a
// null last_submitted_at and an empty preview.
func noTurnConv(id string, workspace *string) wire.ConversationSummary {
	return wire.ConversationSummary{ID: id, Workspace: workspace}
}

// v24 section 5, last paragraph: `syndic conversations` draws an item with no
// turn with `-` for its time and an empty preview.
func TestListConversationsDrawsAConversationWithNoTurn(t *testing.T) {
	api := &fakeAPI{convs: []wire.ConversationSummary{conv("c1", ws("/a")), noTurnConv("c2", ws("/a"))}}
	var out bytes.Buffer
	if err := listConversations(context.Background(), api, nil, false, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines:\n%s", len(lines), out.String())
	}
	if want := "c2  -  0 turns  /a  "; lines[1] != want {
		t.Errorf("line = %q, want %q", lines[1], want)
	}
}

// v24 section 3, amendment 1: the choice at start never chooses a conversation
// with no turn.
func TestSelectLatestNeverChoosesAConversationWithNoTurn(t *testing.T) {
	w := ws("/w")
	t.Run("the only conversation has no turn", func(t *testing.T) {
		api := &fakeAPI{convs: []wire.ConversationSummary{noTurnConv("empty", w)}}
		open, err := selectConversation(context.Background(), api, startupFlags{}, "/w")
		if open != nil || err != nil {
			t.Errorf("got %+v, %v; want an empty start", open, err)
		}
	})
	t.Run("both kinds", func(t *testing.T) {
		// The engine lists a conversation with no turn after every one with a
		// turn; the choice is the first with a turn even if one is listed first.
		for name, convs := range map[string][]wire.ConversationSummary{
			"listed last":  {conv("mine", w), noTurnConv("empty", w)},
			"listed first": {noTurnConv("empty", w), conv("mine", w)},
		} {
			api := &fakeAPI{convs: convs, turns: map[string]int{"mine": 2}}
			open, err := selectConversation(context.Background(), api, startupFlags{}, "/w")
			if err != nil || open == nil || open.id != "mine" {
				t.Errorf("%s: got %+v, %v; want mine", name, open, err)
			}
		}
	})
}

// An explicit selection may open a conversation with no turn.
func TestSelectByPrefixOpensAConversationWithNoTurn(t *testing.T) {
	api := &fakeAPI{convs: []wire.ConversationSummary{noTurnConv("empty1", ws("/w"))}}
	open, err := selectConversation(context.Background(), api, startupFlags{conversation: "empty"}, "/w")
	if err != nil || open == nil || open.id != "empty1" || len(open.turns) != 0 {
		t.Fatalf("got %+v, %v", open, err)
	}
}
