package engine

import (
	"runtime"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
)

// TestScreeningWaitsForResultRecordingTransaction is the cross-role timing of
// v27 delta section 3, item 3: a call of another role that is screened while a
// result is being recorded is screened after the additions to the public set,
// for a fetch and for a search alike.
func TestScreeningWaitsForResultRecordingTransaction(t *testing.T) {
	const name = "zq-name-0123456789abcdef-qz"
	db, err := journal.Open(t.TempDir() + "/j.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	e := &Engine{store: journal.NewStore(db)}
	s, err := e.newTurnScreener()
	if err != nil {
		t.Fatal(err)
	}
	s.AddBytes(tools.RouteBase, []byte(name))

	fetchURL := "https://example.test/?q=name-0123456789abcdef"
	queryURL := tools.QueryURL("search.example.test", "name-0123456789abcdef")
	if v := s.Screen(fetchURL); v.Allowed {
		t.Fatal("a file-held name must be refused before it is public")
	}

	type screened struct {
		what string
		v    tools.Verdict
	}
	done := make(chan screened, 2)
	started := make(chan struct{}, 2)
	var early []screened
	err = e.store.Tx(func(*journal.Tx) error {
		go func() { started <- struct{}{}; done <- screened{"fetch", s.Screen(fetchURL)} }()
		go func() { started <- struct{}{}; done <- screened{"search", s.ScreenQuery(queryURL)} }()
		<-started
		<-started
		// Both calls are now being screened. Whether a goroutine has reached
		// the journal's lock cannot be observed, so give them the processor
		// before looking: a screening that does not wait for the lock has
		// finished by then.
		for i := 0; i < 1000; i++ {
			runtime.Gosched()
		}
		for len(early) < 2 {
			select {
			case r := <-done:
				early = append(early, r)
				continue
			default:
			}
			break
		}
		s.AddPublicResult([]byte(name), "https://other.test/")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range early {
		t.Errorf("a %s was screened while a result was being recorded: %+v", r.what, r.v)
	}
	for range 2 - len(early) {
		if r := <-done; !r.v.Allowed {
			t.Errorf("%s after the result: %+v, want allowed", r.what, r.v)
		}
	}
}
