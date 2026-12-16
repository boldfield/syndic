package acceptance

import (
	"encoding/json"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// v25 delta section 9, "Usage": the journal holds the cache figures a result
// carries, the turn reply shows them exactly when the journal holds them, an
// attempt with no figure is shown byte for byte as before, the budget charges
// the prompt count in full, and hello.features holds cache_usage.
func TestCacheUsage_JournalReplyAndBudget(t *testing.T) {
	t.Parallel()
	cacheRead := int64(77)
	cacheWrite := int64(13)
	authorUsage := &transport.Usage{Prompt: 77, Completion: 8, CacheRead: &cacheRead, CacheWrite: &cacheWrite}
	reviewUsage := &transport.Usage{Prompt: 1234, Completion: 56}
	s := newSuite(t, budgetsOK(), map[string][]fake.Step{
		"author":   budgetsScript(4, budgetsStep(budgetsReplyText, "", authorUsage)),
		"reviewer": budgetsScript(4, budgetsStep(budgetsReplyText, "", reviewUsage)),
	})
	c := s.Dial(t)
	if !c.HelloHasFeature(wire.FeatureCacheUsage) {
		t.Fatalf("hello features %v lack %q", c.Hello().Features, wire.FeatureCacheUsage)
	}
	reply := s.budgetsSubmit(t, c, "s1", budgetsInput, "", "")
	turn := s.budgetsSettled(t, c, reply.TurnID)
	wantTurn(t, turn, engine.StateApproved, "all_approved")

	author := budgetsOne(t, turn, "author", "author")
	if author.Usage == nil || author.Usage.CacheReadTokens == nil || *author.Usage.CacheReadTokens != 77 || author.Usage.CacheWriteTokens == nil || *author.Usage.CacheWriteTokens != 13 {
		t.Fatalf("author usage = %+v, want cache read 77 and cache write 13", author.Usage)
	}
	gotAuthor, err := json.Marshal(author.Usage)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"prompt_tokens":77,"completion_tokens":8,"cache_read_tokens":77,"cache_write_tokens":13}`; string(gotAuthor) != want {
		t.Fatalf("author usage JSON = %s, want %s", gotAuthor, want)
	}
	reviewer := budgetsOne(t, turn, "reviewer", "review")
	gotReviewer, err := json.Marshal(reviewer.Usage)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"prompt_tokens":1234,"completion_tokens":56}`; string(gotReviewer) != want {
		t.Fatalf("reviewer usage JSON = %s, want %s", gotReviewer, want)
	}

	rows, err := s.Store.ListAttempts(reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		switch r.ID {
		case author.ID:
			if r.UsageCacheRead == nil || *r.UsageCacheRead != 77 || r.UsageCacheWrite == nil || *r.UsageCacheWrite != 13 {
				t.Fatalf("author row holds cache read %v write %v, want 77 and 13", r.UsageCacheRead, r.UsageCacheWrite)
			}
		default:
			if r.UsageCacheRead != nil || r.UsageCacheWrite != nil {
				t.Fatalf("attempt %s holds cache figures it never reported", r.ID)
			}
		}
	}

	// A cache read is charged in full: the author's 77 prompt tokens count
	// as 77 although all 77 were read from the cache.
	if turn.Budget.Charged == nil || *turn.Budget.Charged != budgetsCharged(turn) {
		t.Fatalf("charged = %d, want %d from the attempts", budgetsInt(turn.Budget.Charged), budgetsCharged(turn))
	}
}

// v25 delta section 9, "Usage": a response that reports a cache-read figure
// and no cache-write figure leaves the write column null, and the turn reply
// carries cache_read_tokens with cache_write_tokens omitted.
func TestCacheUsage_ReadOnlyFigure(t *testing.T) {
	t.Parallel()
	cacheRead := int64(1200)
	authorUsage := &transport.Usage{Prompt: 1500, Completion: 9, CacheRead: &cacheRead}
	reviewUsage := &transport.Usage{Prompt: 20, Completion: 5}
	s := newSuite(t, budgetsOK(), map[string][]fake.Step{
		"author":   budgetsScript(4, budgetsStep(budgetsReplyText, "", authorUsage)),
		"reviewer": budgetsScript(4, budgetsStep(budgetsReplyText, "", reviewUsage)),
	})
	c := s.Dial(t)
	reply := s.budgetsSubmit(t, c, "s1", budgetsInput, "", "")
	turn := s.budgetsSettled(t, c, reply.TurnID)
	wantTurn(t, turn, engine.StateApproved, "all_approved")

	author := budgetsOne(t, turn, "author", "author")
	got, err := json.Marshal(author.Usage)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"prompt_tokens":1500,"completion_tokens":9,"cache_read_tokens":1200}`; string(got) != want {
		t.Fatalf("author usage JSON = %s, want %s", got, want)
	}
	rows, err := s.Store.ListAttempts(reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rows {
		if r.ID != author.ID {
			continue
		}
		found = true
		if r.UsageCacheRead == nil || *r.UsageCacheRead != 1200 || r.UsageCacheWrite != nil {
			t.Fatalf("author row holds cache read %v write %v, want 1200 and null", r.UsageCacheRead, r.UsageCacheWrite)
		}
	}
	if !found {
		t.Fatal("author attempt row not found")
	}
}

// v25 delta section 9, "Usage": an attempt whose response reports no usage
// holds no cache figure in either column, the turn reply shows it without
// usage, and its reservation is not reconciled: the budget keeps charging the
// reservation.
func TestCacheUsage_NoUsageLeavesColumnsNullAndReservationCharged(t *testing.T) {
	t.Parallel()
	s := newSuite(t, budgetsOK(), budgetsScripts())
	c := s.Dial(t)
	reply := s.budgetsSubmit(t, c, "s1", budgetsInput, "", "")
	turn := s.budgetsSettled(t, c, reply.TurnID)
	wantTurn(t, turn, engine.StateApproved, "all_approved")

	for _, a := range turn.Attempts {
		if a.Usage != nil {
			t.Fatalf("attempt %s shows usage %+v although none was reported", a.ID, a.Usage)
		}
	}
	rows, err := s.Store.ListAttempts(reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.UsageCacheRead != nil || r.UsageCacheWrite != nil {
			t.Fatalf("attempt %s holds cache read %v write %v with no usage reported", r.ID, r.UsageCacheRead, r.UsageCacheWrite)
		}
	}
	if turn.Budget.Charged == nil || *turn.Budget.Charged != budgetsCharged(turn) {
		t.Fatalf("charged = %d, want the reservations %d", budgetsInt(turn.Budget.Charged), budgetsCharged(turn))
	}
}
