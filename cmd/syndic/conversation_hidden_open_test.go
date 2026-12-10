package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// legacyClient is a client built as before v22: it does not know
// conversation_hidden, so it sends no include_hidden. (v22 section 5.)
type legacyClient struct{ *client.Client }

func (l legacyClient) HelloHasFeature(name string) bool {
	return name != wire.FeatureConversationHidden && l.Client.HelloHasFeature(name)
}

func hideConv(t *testing.T, h *enginetest.Harness, id string) {
	t.Helper()
	if _, err := h.Store.ChangeConversationHidden(id, true, func(int64) bool { return true }); err != nil {
		t.Fatal(err)
	}
}

func isHiddenConv(t *testing.T, h *enginetest.Harness, id string) bool {
	t.Helper()
	got, err := h.Store.ConversationHidden(id)
	if err != nil {
		t.Fatal(err)
	}
	return got.Hidden
}

// listKinds is the include_hidden member of each conversations request after mark.
func listKinds(t *testing.T, log *enginetest.RequestLog, mark int) []bool {
	t.Helper()
	var kinds []bool
	for _, r := range log.Since(mark) {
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
			t.Fatal(err)
		}
		kinds = append(kinds, req.IncludeHidden || req.Body.IncludeHidden)
	}
	return kinds
}

// hiddenOnSecondPage creates a full page and one conversation more, of
// workspace w, and hides the one the inclusive listing's first page leaves out,
// so that only its second page reaches it.
func hiddenOnSecondPage(t *testing.T, h *enginetest.Harness, w *string) string {
	t.Helper()
	ids := map[string]bool{}
	for i := 0; i <= wire.MaxConversationListSize; i++ {
		var id string
		err := h.Store.Tx(func(tx *journal.Tx) (err error) {
			id, err = tx.CreateConversation(w)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		ids[id] = true
	}
	page, err := h.Store.ListConversationsPage(nil, "", wire.MaxConversationListSize, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range page.Rows {
		delete(ids, r.ID)
	}
	if len(ids) != 1 {
		t.Fatalf("%d conversations off the first page, want 1", len(ids))
	}
	for id := range ids {
		hideConv(t, h, id)
		return id
	}
	return ""
}

// v22 section 6, "Selection, the default and opening", fifth line.
func TestConversationFlagOpensHiddenConversationOnSecondPage(t *testing.T) {
	for name, w := range map[string]*string{"workspace": ws("/w/here"), "no workspace": nil} {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t, enginetest.RosterTOML, nil)
			sock, log := serveRecorded(t, h, true)
			hidden := hiddenOnSecondPage(t, h, w)
			m := log.Mark()
			open, code, stderr := chooseWith(t, sock, hidden)
			if code != 0 || open == nil || open.id != hidden {
				t.Fatalf("%+v, code %d, %q; want %s opened", open, code, stderr, hidden)
			}
			kinds := listKinds(t, log, m)
			if len(kinds) < 2 {
				t.Fatalf("%d pages walked, want at least 2", len(kinds))
			}
			for i, k := range kinds {
				if !k {
					t.Errorf("page %d sent no include_hidden: true", i+1)
				}
			}
			if !isHiddenConv(t, h, hidden) {
				t.Error("opening showed the conversation again")
			}
		})
	}
}

func TestConversationFlagRefusesHiddenConversationOfAnotherWorkspace(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, _ := serveRecorded(t, h, true)
	hidden := hiddenOnSecondPage(t, h, ws("/w/elsewhere"))
	open, code, stderr := chooseWith(t, sock, hidden)
	if open != nil || code != 2 || !strings.Contains(stderr, "belongs to /w/elsewhere") {
		t.Errorf("%+v, code %d, %q; want exit 2, another workspace", open, code, stderr)
	}
}

func TestConversationFlagHiddenReadAndWalkFailing(t *testing.T) {
	f := &hidingFake{fakeAPI: fakeAPI{convs: []wire.ConversationSummary{conv("c1", ws("/w/here"))}}}
	f.err = errors.New("walk failed")
	if _, err := selectByPrefix(context.Background(), f, "c1", "/w/here"); err == nil || !strings.Contains(err.Error(), "walk failed") {
		t.Errorf("walk failing: %v", err)
	}
	if len(f.kinds) != 1 || !f.kinds[0] {
		t.Errorf("walk kinds %v, want [true]", f.kinds)
	}
	g := &hidingFake{fakeAPI: fakeAPI{}}
	if _, err := selectByPrefix(context.Background(), g, "zz", "/w/here"); !errors.Is(err, errSelection) || len(g.kinds) != 0 {
		t.Errorf("read failing: %v, %d walks", err, len(g.kinds))
	}
}

// hidingFake is a fakeAPI of an engine whose hello has conversation_hidden;
// it records the kind of each listing request.
type hidingFake struct {
	fakeAPI
	kinds []bool
}

func (f *hidingFake) HelloHasFeature(name string) bool { return name == wire.FeatureConversationHidden }

func (f *hidingFake) Conversations(ctx context.Context, w *string, cursor string, limit int, includeHidden bool) (wire.ConversationsReply, error) {
	f.kinds = append(f.kinds, includeHidden)
	return f.fakeAPI.Conversations(ctx, w, cursor, limit, includeHidden)
}

// Without the feature the walk is as before: the default listing.
func TestConversationFlagWithoutHidingWalksTheDefaultListing(t *testing.T) {
	f := &fakeAPI{convs: []wire.ConversationSummary{conv("c1", ws("/w/here"))}}
	if _, err := selectByPrefix(context.Background(), f, "c1", "/w/here"); err != nil {
		t.Fatal(err)
	}
}

// The conversation opened when none is named is chosen from the default listing.
func TestSelectLatestWalksTheDefaultListing(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	older := namedConv(t, h, "/w/here", "")
	newer := namedConv(t, h, "/w/here", "")
	hideConv(t, h, newer)
	m := log.Mark()
	cl, err := client.Dial(context.Background(), sock, "syndic-tui", "0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	open, err := selectConversation(context.Background(), cl, startupFlags{}, "/w/here")
	if err != nil || open == nil || open.id != older {
		t.Fatalf("%+v, %v; want %s", open, err, older)
	}
	for _, k := range listKinds(t, log, m) {
		if k {
			t.Error("the default choice sent include_hidden: true")
		}
	}
	hideConv(t, h, older)
	open, err = selectConversation(context.Background(), cl, startupFlags{}, "/w/here")
	if err != nil || open != nil {
		t.Errorf("all hidden: %+v, %v; want none", open, err)
	}
}

// v22 section 6, "Nothing for a model, and compatibility": a client from
// before the delta, each of the three paths to a hidden conversation by id.
func TestLegacyClientPathsToAHiddenConversation(t *testing.T) {
	h, sock, log := runSelectHarness(t, true)
	dir := realDir(t)
	t.Chdir(dir)
	hidden := namedConv(t, h, dir, "")
	hideConv(t, h, hidden)

	// syndic --conversation: the read succeeds, the default walk does not find it.
	cl, err := client.Dial(context.Background(), sock, "syndic-tui", "0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	m := log.Mark()
	_, err = selectConversation(context.Background(), legacyClient{cl}, startupFlags{conversation: hidden}, dir)
	if !errors.Is(err, errSelection) || !strings.Contains(err.Error(), "unknown") {
		t.Errorf("--conversation: %v, want unknown", err)
	}
	if k := listKinds(t, log, m); len(k) == 0 || k[0] {
		t.Errorf("--conversation walk kinds %v, want default", k)
	}

	// syndic run --conversation: reads by id, walks no list, and its submit shows it again.
	m = log.Mark()
	r, got := selectRun(t, sock, log, runOptions{conversation: hidden})
	if c := submittedTo(t, r); c != hidden {
		t.Errorf("run went to %s, want %s", c, hidden)
	}
	if k := listKinds(t, log, m); len(k) != 0 {
		t.Errorf("run walked a list: %v (%v)", k, got)
	}
	if isHiddenConv(t, h, hidden) {
		t.Error("the submit did not show the conversation again")
	}
}
