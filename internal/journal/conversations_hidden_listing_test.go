package journal_test

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

// hiddenListingFixture has n conversations, each with one turn, the last
// created being the most recent; ids[0] is the newest.
func hiddenListingFixture(t *testing.T, n int) (*convFixture, []string) {
	t.Helper()
	f := newConvFixture(t)
	runID, _, err := f.store.CreateRun([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, n)
	for i := n - 1; i >= 0; i-- {
		ids[i] = f.createConversation(t, nil)
		f.addMessage(t, f.createTurn(t, runID, ids[i]), "input")
	}
	return f, ids
}

func pageIDs(page journal.ConversationPage) []string {
	var ids []string
	for _, r := range page.Rows {
		ids = append(ids, r.ID)
	}
	return ids
}

func sameIDs(got, want []string) bool { return strings.Join(got, ",") == strings.Join(want, ",") }

// v22 section 6, "The lists": default conversations; five conversations of
// which two are hidden and limit 2: the pages hold two and one, and the first
// carries a cursor.
func TestListConversationsPageDefaultLeavesHiddenOutBeforeLimit(t *testing.T) {
	t.Parallel()
	f, ids := hiddenListingFixture(t, 5)
	mustHide(t, f.store, ids[1], true)
	mustHide(t, f.store, ids[2], true)

	first, err := f.store.ListConversationsPage(nil, "", 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if !sameIDs(pageIDs(first), []string{ids[0], ids[3]}) || first.NextCursor == "" {
		t.Fatalf("first page = %v cursor %q, want %v and a cursor", pageIDs(first), first.NextCursor, []string{ids[0], ids[3]})
	}
	second, err := f.store.ListConversationsPage(nil, first.NextCursor, 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if !sameIDs(pageIDs(second), []string{ids[4]}) || second.NextCursor != "" {
		t.Fatalf("second page = %v cursor %q, want [%s] and no cursor", pageIDs(second), second.NextCursor, ids[4])
	}
	for _, r := range append(first.Rows, second.Rows...) {
		if r.Hidden {
			t.Fatalf("a default listing row carries hidden: %s", r.ID)
		}
	}
}

// With only hidden conversations after the last visible one, "more" is false:
// hidden conversations do not make the engine say more remain.
func TestListConversationsPageDefaultHiddenTailIsNotMore(t *testing.T) {
	t.Parallel()
	f, ids := hiddenListingFixture(t, 3)
	mustHide(t, f.store, ids[2], true)
	page, err := f.store.ListConversationsPage(nil, "", 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 2 || page.NextCursor != "" {
		t.Fatalf("page = %v cursor %q, want two rows and no cursor", pageIDs(page), page.NextCursor)
	}
}

func TestListConversationsPageInclusiveListsEveryConversationWithHidden(t *testing.T) {
	t.Parallel()
	f, ids := hiddenListingFixture(t, 5)
	mustHide(t, f.store, ids[1], true)
	mustHide(t, f.store, ids[2], true)
	mustHide(t, f.store, ids[2], false)

	var got []string
	hidden := map[string]bool{}
	cursor := ""
	for {
		page, err := f.store.ListConversationsPage(nil, cursor, 2, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range page.Rows {
			got = append(got, r.ID)
			hidden[r.ID] = r.Hidden
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if !sameIDs(got, ids) {
		t.Fatalf("inclusive walk = %v, want %v", got, ids)
	}
	for i, id := range ids {
		if hidden[id] != (i == 1) {
			t.Fatalf("hidden of %d = %v", i, hidden[id])
		}
	}
}

// A cursor belongs to its kind; one of a kind sent with the other is
// malformed; a cursor from before the delta is a default one; the marker of an
// inclusive cursor is not readable by the three-field parser of before.
func TestListConversationsPageCursorsBelongToTheirKind(t *testing.T) {
	t.Parallel()
	f, ids := hiddenListingFixture(t, 4)

	def, err := f.store.ListConversationsPage(nil, "", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	inc, err := f.store.ListConversationsPage(nil, "", 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if def.NextCursor == "" || inc.NextCursor == "" {
		t.Fatal("expected cursors")
	}
	if _, err := f.store.ListConversationsPage(nil, def.NextCursor, 1, true); !errors.Is(err, journal.ErrMalformedCursor) {
		t.Fatalf("default cursor in an inclusive listing: %v", err)
	}
	if _, err := f.store.ListConversationsPage(nil, inc.NextCursor, 1, false); !errors.Is(err, journal.ErrMalformedCursor) {
		t.Fatalf("inclusive cursor in a default listing: %v", err)
	}

	// The form before the delta: "snapshot,key,id" with nothing in front.
	parts := strings.SplitN(def.NextCursor, ",", 3)
	if len(parts) != 3 {
		t.Fatalf("default cursor %q is not of the form before the delta", def.NextCursor)
	}
	if _, err := strconv.ParseInt(parts[0], 10, 64); err != nil {
		t.Fatalf("default cursor %q: first field is not a number", def.NextCursor)
	}
	cont, err := f.store.ListConversationsPage(nil, def.NextCursor, 10, false)
	if err != nil || !sameIDs(pageIDs(cont), ids[1:]) {
		t.Fatalf("a cursor of the form before the delta = %v, %v; want %v", pageIDs(cont), err, ids[1:])
	}

	// What the old parser did with a cursor: split in three, the first two
	// fields numbers, the rest the id. An inclusive cursor must fail that.
	old := strings.SplitN(inc.NextCursor, ",", 3)
	if len(old) == 3 {
		if _, err := strconv.ParseInt(old[0], 10, 64); err == nil {
			t.Fatalf("inclusive cursor %q parses as a cursor of the form before the delta", inc.NextCursor)
		}
	}
	// And it is not an id suffix either: nothing is appended to the id.
	if !strings.HasSuffix(inc.NextCursor, ","+ids[0]) {
		t.Fatalf("inclusive cursor %q does not end with the id", inc.NextCursor)
	}
}

// Between two pages of a default listing: the cursor is a position, not an
// item that must still be listed.
func TestListConversationsPageDefaultBetweenPages(t *testing.T) {
	t.Parallel()
	f, ids := hiddenListingFixture(t, 6)
	first, err := f.store.ListConversationsPage(nil, "", 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if !sameIDs(pageIDs(first), ids[:2]) {
		t.Fatalf("first = %v", pageIDs(first))
	}
	// One not yet reached is hidden (not returned); one already returned is
	// hidden (the walk continues from its place, the one the cursor names).
	mustHide(t, f.store, ids[3], true)
	mustHide(t, f.store, ids[1], true)
	// One behind the cursor shown after: it was hidden before the walk.
	second, err := f.store.ListConversationsPage(nil, first.NextCursor, 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if !sameIDs(pageIDs(second), []string{ids[2], ids[4]}) {
		t.Fatalf("second = %v, want %v", pageIDs(second), []string{ids[2], ids[4]})
	}
	// One passed is shown: not returned again; the last page has the rest.
	mustHide(t, f.store, ids[1], false)
	third, err := f.store.ListConversationsPage(nil, second.NextCursor, 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if !sameIDs(pageIDs(third), []string{ids[5]}) {
		t.Fatalf("third = %v, want [%s]", pageIDs(third), ids[5])
	}
}

// A conversation behind the cursor (hidden before its page was made) that is
// shown is not returned; one ahead that is shown is, at its place in the
// pinned order, however it was shown.
func TestListConversationsPageDefaultShownBetweenPages(t *testing.T) {
	t.Parallel()
	f, ids := hiddenListingFixture(t, 4)
	mustHide(t, f.store, ids[0], true)
	mustHide(t, f.store, ids[3], true)
	first, err := f.store.ListConversationsPage(nil, "", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if !sameIDs(pageIDs(first), []string{ids[1]}) {
		t.Fatalf("first = %v", pageIDs(first))
	}
	mustHide(t, f.store, ids[0], false) // behind the cursor
	mustHide(t, f.store, ids[3], false) // ahead
	rest, err := f.store.ListConversationsPage(nil, first.NextCursor, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	if !sameIDs(pageIDs(rest), []string{ids[2], ids[3]}) {
		t.Fatalf("rest = %v, want %v", pageIDs(rest), []string{ids[2], ids[3]})
	}
}
