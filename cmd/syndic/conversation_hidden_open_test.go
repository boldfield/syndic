package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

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

// v22 section 6, "Selection, the default and opening", fifth line: with the
// read failing, and with the walk failing, through the command's own entry.
func TestConversationFlagHiddenReadFailing(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	hidden := hiddenOnSecondPage(t, h, ws("/w/here"))
	log.Fail(func(r enginetest.SentRequest) bool { return r.Type == wire.RequestConversation })
	m := log.Mark()
	open, code, stderr := chooseWith(t, sock, hidden)
	if open != nil || code != 1 || !strings.Contains(stderr, "error: conversation") {
		t.Errorf("%+v, code %d, %q; want exit 1 and the read's error", open, code, stderr)
	}
	if kinds := listKinds(t, log, m); len(kinds) != 0 {
		t.Errorf("the walk went on after the read failed: %v", kinds)
	}
	if !isHiddenConv(t, h, hidden) {
		t.Error("the conversation was shown")
	}
}

func TestConversationFlagHiddenWalkFailing(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	hidden := hiddenOnSecondPage(t, h, ws("/w/here"))
	pages := 0
	log.Fail(func(r enginetest.SentRequest) bool {
		if r.Type != wire.RequestConversations {
			return false
		}
		pages++
		return pages == 2
	})
	m := log.Mark()
	open, code, stderr := chooseWith(t, sock, hidden)
	if open != nil || code != 1 || stderr == "" {
		t.Errorf("%+v, code %d, %q; want exit 1 and an error", open, code, stderr)
	}
	kinds := listKinds(t, log, m)
	if len(kinds) != 2 || !kinds[0] || !kinds[1] {
		t.Errorf("walk kinds %v, want [true true]", kinds)
	}
	if !isHiddenConv(t, h, hidden) {
		t.Error("the conversation was shown")
	}
}

// Without the feature the walk is as before: every page is the default listing.
func TestConversationFlagWithoutHidingWalksTheDefaultListing(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, false)
	id := namedConv(t, h, "/w/here", "")
	m := log.Mark()
	open, code, stderr := chooseWith(t, sock, id)
	if code != 0 || open == nil || open.id != id {
		t.Fatalf("%+v, code %d, %q", open, code, stderr)
	}
	kinds := listKinds(t, log, m)
	if len(kinds) == 0 {
		t.Fatal("no listing was walked")
	}
	for i, k := range kinds {
		if k {
			t.Errorf("page %d sent include_hidden: true without the feature", i+1)
		}
	}
}

// The conversation opened when none is named is chosen from the default listing.
func TestSelectLatestWalksTheDefaultListing(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecorded(t, h, true)
	older := namedConv(t, h, "/w/here", "")
	newer := namedConv(t, h, "/w/here", "")
	// Each has a turn: the choice at start never chooses one with none (v24
	// delta, section 3, amendment 1).
	submitAt(t, h, older, "2026-12-01T00:00:00Z")
	submitAt(t, h, newer, "2026-12-02T00:00:00Z")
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
// before the delta, each of the three paths to a hidden conversation by id. The
// engine's hello names no conversation_hidden, so the client sends no
// include_hidden, as one built before the delta does not.
func TestLegacyClientPathsToAHiddenConversation(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, log := serveRecordedWithholding(t, h, true, []string{wire.FeatureConversationHidden})
	hidden := namedConv(t, h, "/w/here", "")
	hideConv(t, h, hidden)

	// syndic --conversation: the read succeeds, the default walk does not find
	// it: reported as unknown, exit code 2.
	m := log.Mark()
	open, code, stderr := chooseWith(t, sock, hidden)
	if open != nil || code != 2 || !strings.Contains(stderr, "unknown") {
		t.Errorf("--conversation: %+v, code %d, %q; want exit 2, unknown", open, code, stderr)
	}
	kinds := listKinds(t, log, m)
	if len(kinds) == 0 {
		t.Error("--conversation walked no listing")
	}
	for _, k := range kinds {
		if k {
			t.Error("--conversation sent include_hidden: true")
		}
	}
}

// syndic run --conversation of a client from before the delta: it reads by id,
// walks no list, and its submit shows the conversation again.
func TestLegacyClientRunToAHiddenConversation(t *testing.T) {
	h, sock, log := runSelectHarness(t, true)
	dir := realDir(t)
	t.Chdir(dir)
	hidden := namedConv(t, h, dir, "")
	hideConv(t, h, hidden)
	m := log.Mark()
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

// v22 section 6, "Selection, the default and opening": in a workspace whose
// latest submit is to a hidden conversation, the conversation opened when none
// is named is the one v5 would choose among the others; where the others have
// no submit it is still one of them, and a conversation with no workspace is
// not opened by default.
func TestSelectLatestSkipsAHiddenConversationWithTheLatestSubmit(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	sock, _ := serveRecorded(t, h, true)
	older := namedConv(t, h, "/w/here", "")
	newer := namedConv(t, h, "/w/here", "")
	latest := namedConv(t, h, "/w/here", "")
	none := func() string {
		var id string
		if err := h.Store.Tx(func(tx *journal.Tx) (err error) { id, err = tx.CreateConversation(nil); return err }); err != nil {
			t.Fatal(err)
		}
		return id
	}()
	for i, id := range []string{older, newer, none, latest} {
		submitAt(t, h, id, "2026-12-0"+string(rune('1'+i))+"T00:00:00Z")
	}
	hideConv(t, h, latest)
	cl, err := client.Dial(context.Background(), sock, "syndic-tui", "0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	open, err := selectConversation(context.Background(), cl, startupFlags{}, "/w/here")
	if err != nil || open == nil || open.id != newer {
		t.Fatalf("%+v, %v; want %s, the latest submit among those not hidden", open, err, newer)
	}
	hideConv(t, h, newer)
	hideConv(t, h, older)
	open, err = selectConversation(context.Background(), cl, startupFlags{}, "/w/here")
	if err != nil || open != nil {
		t.Errorf("all hidden: %+v, %v; want none, and never the conversation with no workspace (%s)", open, err, none)
	}
}

// submitAt writes a finished turn in the conversation, submitted at the time.
func submitAt(t *testing.T, h *enginetest.Harness, conv, at string) {
	t.Helper()
	var turn string
	err := h.Store.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun([]byte(`{}`))
		if err != nil {
			return err
		}
		if turn, err = tx.CreateTurnWithConversation(run, "solo", nil, conv); err != nil {
			return err
		}
		return tx.EndTurn(turn, engine.StateIncomplete, "cancelled")
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.DB.Conn().Exec(`UPDATE turns SET submitted_at = ? WHERE id = ?`, at, turn); err != nil {
		t.Fatal(err)
	}
}
