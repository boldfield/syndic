package journal_test

import (
	"errors"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

// tip reads the conversation's tip and checks it against the last element of
// its line.
func (f *lineFixture) tip(t *testing.T, conv string) (string, bool) {
	t.Helper()
	var id string
	var has bool
	var line []journal.LineTurn
	if err := f.store.Tx(func(tx *journal.Tx) (err error) {
		if id, has, err = tx.ConversationTip(conv); err != nil {
			return err
		}
		line, err = tx.ConversationLine(conv)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(line) == 0 {
		if has || id != "" {
			t.Errorf("tip = %q, %v for an empty line", id, has)
		}
		return id, has
	}
	if want := line[len(line)-1].ID; !has || id != want {
		t.Errorf("tip = %q, %v, want last of line %q", id, has, want)
	}
	return id, has
}

func (f *lineFixture) wantTip(t *testing.T, conv, want string) {
	t.Helper()
	if id, has := f.tip(t, conv); !has || id != want {
		t.Errorf("tip = %q, %v, want %q", id, has, want)
	}
}

// Acceptance line 16, at the journal: none.
func TestConversationTipOfARootWithNoTurnIsNone(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	if _, has := f.tip(t, f.createConversation(t, nil)); has {
		t.Error("a new conversation has a tip")
	}
}

// Acceptance line 16, at the journal: the last own turn.
func TestConversationTipIsTheLastTurnInAnyState(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)

	one := f.createConversation(t, nil)
	a := f.turn(t, one, "a")
	f.wantTip(t, one, a)

	open := f.createConversation(t, nil)
	f.turn(t, open, "x")
	o := f.createTurn(t, f.run, open)
	f.wantTip(t, open, o)

	selecting := f.createConversation(t, nil)
	f.turn(t, selecting, "y")
	s := f.createTurn(t, f.run, selecting)
	if _, err := f.db.Conn().Exec(`UPDATE turns SET began_selecting = 1 WHERE id = ?`, s); err != nil {
		t.Fatal(err)
	}
	f.wantTip(t, selecting, s)
}

// Acceptance line 5, at the journal: a child with no turn of its own has its
// fork point as its tip, and a child's turns are not in its parent's line.
func TestConversationTipOfForks(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	parent := f.createConversation(t, nil)
	f.turn(t, parent, "a")
	b := f.turn(t, parent, "b")
	c := f.turn(t, parent, "c")

	// A fork point that is not the parent's last turn.
	child := f.fork(t, b)
	f.wantTip(t, child, b)
	f.wantTip(t, parent, c)

	own := f.turn(t, child, "d")
	f.wantTip(t, child, own)
	f.wantTip(t, parent, c)

	f.turn(t, child, "e")
	last := f.turn(t, child, "f")
	f.wantTip(t, child, last)
	f.wantTip(t, parent, c)

	// A grandchild, with and without a turn of its own.
	grand := f.fork(t, own)
	f.wantTip(t, grand, own)
	g := f.turn(t, grand, "g")
	f.wantTip(t, grand, g)
	f.wantTip(t, child, last)
}

func TestConversationTipOfAnUnknownConversationIsAnError(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	err := f.store.Tx(func(tx *journal.Tx) error {
		_, has, err := tx.ConversationTip("no-such-conversation")
		if has {
			t.Error("hasTip for an unknown conversation")
		}
		return err
	})
	if !errors.Is(err, journal.ErrNoSuchConversation) {
		t.Errorf("err = %v, want ErrNoSuchConversation", err)
	}
}

// Acceptance line 16, at the journal: the tip a page carries with a row is the
// one ConversationTip gives, for every case above, in both kinds of listing:
// each of a child and a grandchild before and after it has a turn of its own,
// and a fork at a turn that is not the parent's last.
func TestListConversationsPageCarriesTheTipOfConversationTip(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	none := f.createConversation(t, nil)
	one := f.createConversation(t, nil)
	f.turn(t, one, "a")
	open := f.createConversation(t, nil)
	f.turn(t, open, "x")
	f.createTurn(t, f.run, open)
	selecting := f.createConversation(t, nil)
	f.turn(t, selecting, "y")
	s := f.createTurn(t, f.run, selecting)
	if _, err := f.db.Conn().Exec(`UPDATE turns SET began_selecting = 1 WHERE id = ?`, s); err != nil {
		t.Fatal(err)
	}
	parent := f.createConversation(t, nil)
	a := f.turn(t, parent, "a")
	b := f.turn(t, parent, "b")
	f.turn(t, parent, "c")
	all := []string{none, one, open, selecting, parent}

	compare := func(stage string, wantTips map[string]string) {
		t.Helper()
		for _, include := range []bool{false, true} {
			var rows []journal.ConversationRow
			want := map[string]string{}
			if err := f.store.Tx(func(tx *journal.Tx) error {
				page, err := tx.ListConversationsPage(nil, "", 200, include)
				if err != nil {
					return err
				}
				rows = page.Rows
				for _, id := range all {
					tip, _, err := tx.ConversationTip(id)
					if err != nil {
						return err
					}
					want[id] = tip
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if len(rows) != len(all) {
				t.Fatalf("%s include_hidden=%v: %d rows, want %d", stage, include, len(rows), len(all))
			}
			for _, r := range rows {
				if r.Tip != want[r.ID] {
					t.Errorf("%s include_hidden=%v: row %s tip = %q, ConversationTip = %q", stage, include, r.ID, r.Tip, want[r.ID])
				}
			}
			for id, tip := range wantTips {
				if want[id] != tip {
					t.Errorf("%s: ConversationTip(%s) = %q, want %q", stage, id, want[id], tip)
				}
			}
		}
	}

	// Children with no turn of their own: the fork point is the tip.
	child := f.fork(t, b)
	early := f.fork(t, a)
	grand := f.fork(t, f.turn(t, child, "e"))
	f.turn(t, child, "f")
	all = append(all, child, early, grand)
	grandFork, _ := f.tip(t, grand)
	compare("no own turn", map[string]string{none: "", early: a, grand: grandFork})

	// The same conversations once each has a turn of its own.
	earlyOwn := f.turn(t, early, "d")
	grandOwn := f.turn(t, grand, "g")
	compare("own turns", map[string]string{early: earlyOwn, grand: grandOwn})
	if earlyOwn == a || grandOwn == grandFork {
		t.Fatal("fixture: tips did not move")
	}
}
