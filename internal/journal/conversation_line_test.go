package journal_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

// lineFixture builds conversations with terminal turns whose ids are named by
// a label, so a line can be compared by the labels of its turns.
type lineFixture struct {
	*convFixture
	run    string
	labels map[string]string // turn id -> label
}

func newLineFixture(t *testing.T) *lineFixture {
	t.Helper()
	f := &lineFixture{convFixture: newConvFixture(t), labels: map[string]string{}}
	run, _, err := f.store.CreateRun([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	f.run = run
	return f
}

// turn adds a terminal turn labelled label, with the input label, to conv.
func (f *lineFixture) turn(t *testing.T, conv, label string) string {
	t.Helper()
	id := f.createTurn(t, f.run, conv)
	f.addMessage(t, id, label)
	if err := f.store.SetTurnTerminal(id, "approved"); err != nil {
		t.Fatal(err)
	}
	f.labels[id] = label
	return id
}

func (f *lineFixture) fork(t *testing.T, from string) string {
	t.Helper()
	return createConv(t, f.store, journal.ConversationCreation{
		CreationID: "fork-" + from, CreationHash: "h", ForkTurnID: &from,
	})
}

func (f *lineFixture) line(t *testing.T, conv string) []string {
	t.Helper()
	var got []journal.LineTurn
	if err := f.store.Tx(func(tx *journal.Tx) (err error) {
		got, err = tx.ConversationLine(conv)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, lt := range got {
		labels = append(labels, f.labels[lt.ID])
	}
	return labels
}

func (f *lineFixture) history(t *testing.T, conv string) []string {
	t.Helper()
	var got []journal.HistoryTurn
	if err := f.store.Tx(func(tx *journal.Tx) (err error) {
		got, err = tx.ConversationHistory(conv)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, h := range got {
		if h.Input != f.labels[h.ID] {
			t.Errorf("history turn %q input = %q", f.labels[h.ID], h.Input)
		}
		labels = append(labels, f.labels[h.ID])
	}
	return labels
}

func (f *lineFixture) inherited(t *testing.T, conv string) int {
	t.Helper()
	var n int
	if err := f.store.Tx(func(tx *journal.Tx) (err error) {
		n, err = tx.InheritedTurnCount(conv)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *lineFixture) tainted(t *testing.T, conv string) bool {
	t.Helper()
	var v bool
	if err := f.store.Tx(func(tx *journal.Tx) (err error) {
		v, err = tx.ConversationFileTainted(conv)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return v
}

func wantLabels(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

// Acceptance 9, 10 and 11, at the journal's level.
func TestConversationLineOfForks(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	ws := "/w"
	parent := f.createConversation(t, &ws)
	f.turn(t, parent, "1")
	two := f.turn(t, parent, "2")
	f.turn(t, parent, "3")

	child := f.fork(t, two)
	wantLabels(t, "root line", f.line(t, parent), "1", "2", "3")
	wantLabels(t, "child line", f.line(t, child), "1", "2")
	wantLabels(t, "child history", f.history(t, child), "1", "2")
	if n := f.inherited(t, child); n != 2 {
		t.Errorf("child inherited = %d, want 2", n)
	}
	if n := f.inherited(t, parent); n != 0 {
		t.Errorf("root inherited = %d, want 0", n)
	}

	// Later turns in both: each line holds its own later turns, not the other's.
	f.turn(t, parent, "4")
	childFirst := f.turn(t, child, "c1")
	wantLabels(t, "parent line", f.line(t, parent), "1", "2", "3", "4")
	wantLabels(t, "child line", f.line(t, child), "1", "2", "c1")
	wantLabels(t, "child history", f.history(t, child), "1", "2", "c1")
	wantLabels(t, "parent history", f.history(t, parent), "1", "2", "3", "4")

	// A fork of the child at its first turn.
	grand := f.fork(t, childFirst)
	wantLabels(t, "grandchild line", f.line(t, grand), "1", "2", "c1")
	if n := f.inherited(t, grand); n != 3 {
		t.Errorf("grandchild inherited = %d, want 3", n)
	}
	if n := f.inherited(t, child); n != 2 {
		t.Errorf("child inherited = %d, want 2", n)
	}
	row, err := f.store.GetConversation(grand)
	if err != nil || row.ParentID == nil || *row.ParentID != child || row.ForkTurnID == nil || *row.ForkTurnID != childFirst {
		t.Fatalf("grandchild row = %+v, %v", row, err)
	}
}

func TestConversationLineIsInTheOrderOfTheLineNotOfSubmission(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	parent := f.createConversation(t, nil)
	a := f.turn(t, parent, "a")
	child := f.fork(t, a)
	f.turn(t, child, "own-before")
	f.turn(t, parent, "later-in-parent")
	// A rowid later than the child's own turn must not interleave inherited ones.
	wantLabels(t, "child line", f.line(t, child), "a", "own-before")
}

func TestConversationLineHistoryReadsRowsAsTheyStand(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	parent := f.createConversation(t, nil)
	a := f.turn(t, parent, "a")
	child := f.fork(t, a)
	if err := f.store.Tx(func(tx *journal.Tx) error { return tx.SetTurnFileTainted(a, true) }); err != nil {
		t.Fatal(err)
	}
	var hist []journal.HistoryTurn
	if err := f.store.Tx(func(tx *journal.Tx) (err error) {
		hist, err = tx.ConversationHistory(child)
		return err
	}); err != nil || len(hist) != 1 || !hist[0].FileTainted {
		t.Fatalf("history = %+v, %v", hist, err)
	}
}

func TestConversationHistoryOfALongChainOfForks(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	conv := f.createConversation(t, nil)
	var want []string
	for i := 0; i < 40; i++ {
		label := fmt.Sprintf("t%02d", i)
		turn := f.turn(t, conv, label)
		want = append(want, label)
		conv = f.fork(t, turn)
	}
	wantLabels(t, "line", f.line(t, conv), want...)
	wantLabels(t, "history", f.history(t, conv), want...)
	if n := f.inherited(t, conv); n != 40 {
		t.Errorf("inherited = %d, want 40", n)
	}
}

func TestConversationHistoryLeavesOutOpenTurnsOfTheLine(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	parent := f.createConversation(t, nil)
	f.turn(t, parent, "a")
	open := f.createTurn(t, f.run, parent)
	f.labels[open] = "open"
	b := f.turn(t, parent, "b")
	child := f.fork(t, b)
	wantLabels(t, "line", f.line(t, child), "a", "open", "b")
	wantLabels(t, "history", f.history(t, child), "a", "b")
	if n := f.inherited(t, child); n != 3 {
		t.Errorf("inherited = %d, want 3", n)
	}
}

// Acceptance 17, at the journal's level.
func TestConversationFileTaintFollowsTheLine(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	parent := f.createConversation(t, nil)
	one := f.turn(t, parent, "1")
	two := f.turn(t, parent, "2")
	three := f.turn(t, parent, "3")
	taint := func(id string) {
		t.Helper()
		if err := f.store.Tx(func(tx *journal.Tx) error { return tx.SetTurnFileTainted(id, true) }); err != nil {
			t.Fatal(err)
		}
	}

	early := f.fork(t, one)
	taint(two)
	atTaint := f.fork(t, two)
	afterTaint := f.fork(t, three)
	if f.tainted(t, early) {
		t.Error("a child forked before the parent's first tainted turn is tainted by it")
	}
	if !f.tainted(t, atTaint) || !f.tainted(t, afterTaint) {
		t.Error("a child forked at or after a tainted turn is not tainted")
	}
	// A turn of the parent after the fork point does not count, also when the
	// parent gains it later.
	taint(three)
	if f.tainted(t, early) {
		t.Error("a tainted turn after the fork point taints the child")
	}
	// A grandchild inherits the taint through the chain.
	if g := f.fork(t, f.turn(t, atTaint, "c1")); !f.tainted(t, g) {
		t.Error("a grandchild of a tainted line is not tainted")
	}
	// The child's own tainted turn counts.
	own := f.turn(t, early, "own")
	taint(own)
	if !f.tainted(t, early) {
		t.Error("a child's own tainted turn does not taint it")
	}
}

// Of acceptance 14 and the list's order.
func TestListConversationsPageNoTurnComesLastOrderedById(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	ws := "/w"
	empty1 := createConv(t, f.store, journal.ConversationCreation{CreationID: "e1", CreationHash: "h", Workspace: &ws})
	withTurn := f.createConversation(t, &ws)
	f.turn(t, withTurn, "x")
	empty2 := createConv(t, f.store, journal.ConversationCreation{CreationID: "e2", CreationHash: "h", Workspace: &ws})
	newest := f.createConversation(t, &ws)
	f.turn(t, newest, "y")

	page, err := f.store.ListConversationsPage(&ws, "", 10, false)
	if err != nil {
		t.Fatal(err)
	}
	empties := []string{empty1, empty2}
	slices.Sort(empties)
	want := append([]string{newest, withTurn}, empties...)
	var got []string
	for _, r := range page.Rows {
		got = append(got, r.ID)
		if r.ID == empty1 || r.ID == empty2 {
			if r.TurnCount != 0 || r.LastSubmittedAt != nil || r.Preview != "" || r.Running {
				t.Errorf("row with no turn = %+v", r)
			}
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

// A child's own turn count and preview ignore inherited turns.
func TestForkWithNoOwnTurnListsAsEmpty(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	parent := f.createConversation(t, nil)
	a := f.turn(t, parent, "a")
	child := f.fork(t, a)
	row, err := f.store.GetConversation(child)
	if err != nil {
		t.Fatal(err)
	}
	if row.TurnCount != 0 || row.Preview != "" || row.LastSubmittedAt != nil || row.Running {
		t.Errorf("row = %+v", row)
	}
}

func walk(t *testing.T, f *lineFixture, ws *string, limit int, between func(page int)) []string {
	t.Helper()
	var ids []string
	cursor := ""
	for page := 0; ; page++ {
		p, err := f.store.ListConversationsPage(ws, cursor, limit, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range p.Rows {
			ids = append(ids, r.ID)
		}
		if p.NextCursor == "" {
			return ids
		}
		cursor = p.NextCursor
		if between != nil {
			between(page)
		}
	}
}

func countOf(ids []string, id string) int {
	n := 0
	for _, x := range ids {
		if x == id {
			n++
		}
	}
	return n
}

// Acceptance 14a, whole, against the journal.
func TestListConversationsWalkWithTurnsArrivingBetweenPages(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	ws := "/w"
	var existing []string
	for i := 0; i < 3; i++ {
		c := f.createConversation(t, &ws)
		f.turn(t, c, "t")
		existing = append(existing, c)
	}
	var empties []string
	for i := 0; i < 4; i++ {
		empties = append(empties, createConv(t, f.store, journal.ConversationCreation{
			CreationID: fmt.Sprintf("e%d", i), CreationHash: "h", Workspace: &ws}))
	}
	slices.Sort(empties)
	var created string
	ids := walk(t, f, &ws, 1, func(page int) {
		switch page {
		case 3: // the first page and those after it have been read
			// The last of the no-turn conversations receives its first turn.
			f.turn(t, empties[3], "first")
			// A conversation created between two pages.
			created = createConv(t, f.store, journal.ConversationCreation{CreationID: "late", CreationHash: "h", Workspace: &ws})
		case 4:
			f.turn(t, empties[1], "first") // already listed: still once
		}
	})
	for _, id := range append(slices.Clone(existing), empties...) {
		if n := countOf(ids, id); n != 1 {
			t.Errorf("conversation %s appears %d times in %v", id, n, ids)
		}
	}
	if n := countOf(ids, created); n > 1 {
		t.Errorf("a conversation created between pages appears %d times", n)
	}
	if len(ids) != len(slices.Compact(slices.Sorted(slices.Values(ids)))) {
		t.Errorf("a conversation appears twice in %v", ids)
	}
}

// Acceptance 14a, second half: the null-workspace listing.
func TestListConversationsNullWorkspaceWalkWhenAnUnseenOneAdoptsAWorkspace(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	var ids []string
	for i := 0; i < 4; i++ {
		ids = append(ids, createConv(t, f.store, journal.ConversationCreation{CreationID: fmt.Sprintf("n%d", i), CreationHash: "h"}))
	}
	withTurn := f.createConversation(t, nil)
	f.turn(t, withTurn, "x")
	slices.Sort(ids)
	adopter := ids[3] // the last in the walk, unseen after the first pages
	empty := ""
	got := walk(t, f, &empty, 1, func(page int) {
		if page == 1 {
			if err := f.store.Tx(func(tx *journal.Tx) error {
				_, err := tx.AdoptConversation(&adopter, "/adopted")
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
	})
	if countOf(got, adopter) != 0 {
		t.Errorf("the conversation that adopted a workspace is listed: %v", got)
	}
	for _, id := range append([]string{withTurn}, ids[:3]...) {
		if n := countOf(got, id); n != 1 {
			t.Errorf("conversation %s appears %d times in %v", id, n, got)
		}
	}
}

func TestListWorkspacesCountsConversationsWithNoTurn(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	ws := "/only-empty"
	createConv(t, f.store, journal.ConversationCreation{CreationID: "e", CreationHash: "h", Workspace: &ws})
	other := "/other"
	c := f.createConversation(t, &other)
	f.turn(t, c, "x")
	createConv(t, f.store, journal.ConversationCreation{CreationID: "e2", CreationHash: "h", Workspace: &other})

	page, err := f.store.ListWorkspacesPage("", 10, false)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, r := range page.Rows {
		counts[*r.Workspace] = r.Conversations
	}
	if counts[ws] != 1 || counts[other] != 2 {
		t.Errorf("counts = %v", counts)
	}
	for _, r := range page.Rows {
		if *r.Workspace == ws && (r.LastSubmittedAt != nil || r.Running) {
			t.Errorf("workspace of a conversation with no turn = %+v", r)
		}
	}
}

// Carried from review: a workspace whose only conversation has no turn.
func TestMostRecentConversationNeverHasNoTurn(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	ws := "/w"
	createConv(t, f.store, journal.ConversationCreation{CreationID: "e", CreationHash: "h", Workspace: &ws})
	got, err := f.store.GetMostRecentConversationForWorkspace(ws)
	if err != nil || got != nil {
		t.Fatalf("most recent = %+v, %v; want none", got, err)
	}
	withTurn := f.createConversation(t, &ws)
	f.turn(t, withTurn, "x")
	createConv(t, f.store, journal.ConversationCreation{CreationID: "e2", CreationHash: "h", Workspace: &ws})
	got, err = f.store.GetMostRecentConversationForWorkspace(ws)
	if err != nil || got == nil || got.ID != withTurn {
		t.Fatalf("most recent = %+v, %v; want %s", got, err, withTurn)
	}
}

// Acceptance 14 and v5: a conversation with no turn is read, selected and adopted.
func TestConversationWithNoTurnIsReadSelectedAndAdopted(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	ws := "/w"
	id := createConv(t, f.store, journal.ConversationCreation{CreationID: "e", CreationHash: "h", Workspace: &ws, Name: strPtr("nm")})
	row, err := f.store.GetConversation(id)
	if err != nil || row.ID != id || row.TurnCount != 0 {
		t.Fatalf("GetConversation = %+v, %v", row, err)
	}
	if sel, err := f.store.SelectConversation("nm", ws); err != nil || sel != id {
		t.Fatalf("SelectConversation = %q, %v", sel, err)
	}
	if sel, err := f.store.SelectConversation(id[:8], ""); err != nil || sel != id {
		t.Fatalf("SelectConversation by prefix = %q, %v", sel, err)
	}

	err = f.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.AdoptConversation(&id, "/other")
		return err
	})
	if !errors.Is(err, journal.ErrWorkspaceMismatch) {
		t.Fatalf("adopt with another workspace = %v, want ErrWorkspaceMismatch", err)
	}
	var adopted string
	if err := f.store.Tx(func(tx *journal.Tx) (err error) {
		adopted, err = tx.AdoptConversation(&id, ws)
		return err
	}); err != nil || adopted != id {
		t.Fatalf("adopt with the same workspace = %q, %v", adopted, err)
	}

	// Created with a null workspace: the first submit's is adopted.
	null := createConv(t, f.store, journal.ConversationCreation{CreationID: "e-null", CreationHash: "h"})
	if err := f.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.AdoptConversation(&null, "/adopted")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	row, err = f.store.GetConversation(null)
	if err != nil || row.Workspace == nil || *row.Workspace != "/adopted" {
		t.Fatalf("after adoption = %+v, %v", row, err)
	}
}
