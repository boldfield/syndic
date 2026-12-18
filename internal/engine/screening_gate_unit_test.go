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

	fetched := make(chan tools.Verdict, 1)
	searched := make(chan tools.Verdict, 1)
	err = e.store.Tx(func(*journal.Tx) error {
		started := make(chan struct{}, 2)
		go func() { started <- struct{}{}; fetched <- s.Screen(fetchURL) }()
		go func() { started <- struct{}{}; searched <- s.ScreenQuery(queryURL) }()
		<-started
		<-started
		for i := 0; i < 1000; i++ {
			runtime.Gosched()
		}
		select {
		case <-fetched:
			t.Error("a fetch was screened while a result was being recorded")
		case <-searched:
			t.Error("a search was screened while a result was being recorded")
		default:
		}
		s.AddPublicResult([]byte(name), "https://other.test/")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if v := <-fetched; !v.Allowed {
		t.Errorf("fetch after the result: %+v, want allowed", v)
	}
	if v := <-searched; !v.Allowed {
		t.Errorf("search after the result: %+v, want allowed", v)
	}
}
