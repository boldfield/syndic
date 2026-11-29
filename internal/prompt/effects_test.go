package prompt

import (
	"errors"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/history"
)

var testEffects = []Effect{
	{ID: "e1", Server: "docs", Tool: "alpha", Definition: []byte(`{"name":"alpha"}`), Arguments: []byte(`{"q":"a"}`)},
	{ID: "e2", Server: "docs", Tool: "beta", Definition: []byte(`{"name":"beta"}`), Arguments: []byte(`{"q":"b"}`)},
}

func wantEffects(t *testing.T, system, user string) {
	t.Helper()
	for _, want := range []string{
		"===== D1 BEGIN EFFECT e1 =====\nEffect: e1\nServer: docs\nTool: alpha\nPinned definition:\n{\"name\":\"alpha\"}\nArguments:\n{\"q\":\"a\"}\n===== D1 END EFFECT e1 =====",
		"===== D1 BEGIN EFFECT e2 =====", "{\"q\":\"b\"}",
	} {
		if !strings.Contains(user, want) {
			t.Fatalf("missing %q in %q", want, user)
		}
	}
	if strings.Index(user, "EFFECT e1") > strings.Index(user, "EFFECT e2") {
		t.Fatal("effects are out of order")
	}
	if !strings.Contains(system, reviewerEffectsNote) {
		t.Fatal("system message lacks the effects note")
	}
}

func TestReviewerRequestsCarryEffects(t *testing.T) {
	in := ReviewInput{Request: "req", Candidate: "cand", CandidateHash: "h", AttemptID: "a", Delimiter: "D1", Effects: testEffects}
	msgs, err := Reviewer(in)
	if err != nil {
		t.Fatal(err)
	}
	wantEffects(t, msgs[0].Content, msgs[1].Content)
	rep, err := Repair(in, "out", "r")
	if err != nil || !strings.Contains(rep[0].Content, reviewerEffectsNote) {
		t.Fatalf("repair: %v", err)
	}

	rin := ReviewerRevisionInput{Request: "req", Candidate: "cand", CandidateHash: "h", AttemptID: "a", Delimiter: "D1",
		Round: 1, HistoryDoc: history.New(), Effects: testEffects}
	msgs, err = ReviewerRevision(rin)
	if err != nil {
		t.Fatal(err)
	}
	wantEffects(t, msgs[0].Content, msgs[1].Content)
	rep, err = RepairRevision(rin, "out", "r")
	if err != nil || !strings.Contains(rep[0].Content, reviewerEffectsNote) {
		t.Fatalf("repair revision: %v", err)
	}

	// Deliberate mode's requests are these with the context added.
	props, crits := []string{"p"}, []string{"c"}
	msgs, err = DeliberateReview(in, props, crits, "disp", -1, strings.NewReader(strings.Repeat("x", 4096)))
	if err != nil {
		t.Fatal(err)
	}
	wantEffects(t, msgs[0].Content, msgs[1].Content)
	msgs, err = DeliberateReReview(rin, props, crits, "disp", -1, strings.NewReader(strings.Repeat("x", 4096)))
	if err != nil {
		t.Fatal(err)
	}
	wantEffects(t, msgs[0].Content, msgs[1].Content)
}

func TestReviewerWithoutEffectsAddsNoBlock(t *testing.T) {
	msgs, err := Reviewer(ReviewInput{Request: "req", Candidate: "cand", CandidateHash: "h", AttemptID: "a", Delimiter: "D1"})
	if err != nil || strings.Contains(msgs[1].Content, "EFFECT") || strings.Contains(msgs[0].Content, reviewerEffectsNote) {
		t.Fatalf("empty effects added a block: %v", err)
	}
}

func TestEffectsDelimiterCollision(t *testing.T) {
	for _, e := range []Effect{{ID: "e1", Arguments: []byte("D1")}, {ID: "e1", Definition: []byte("xD1")}, {ID: "e1", Tool: "D1"}} {
		in := ReviewInput{Request: "req", Candidate: "cand", CandidateHash: "h", AttemptID: "a", Delimiter: "D1", Effects: []Effect{e}}
		if _, err := Reviewer(in); !errors.Is(err, ErrDelimiterCollision) {
			t.Fatalf("err = %v", err)
		}
	}
}
