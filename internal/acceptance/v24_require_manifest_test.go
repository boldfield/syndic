package acceptance

import (
	"errors"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

// Acceptance of case 25 of section 6 of
// docs/design/v24-delta-forks-and-submissions.md, over the control socket.
// The engine's tests (internal/engine/submit_require_manifest_test.go) hold
// cases 24 and 26 and the legacy-hash lines.
//
//	Case  Clause                                                       Test
//	25    equal hash admitted; another value refused configuration_    TestV24RequireManifestHash
//	      changed with the current hash and nothing written; a replay
//	      with the same member returns the stored reply, with another
//	      value is submission_conflict
func TestV24RequireManifestHash(t *testing.T) {
	t.Parallel()
	s := submissionSuite(t)
	c := s.Dial(t)
	hello := c.Hello()
	if hello.ManifestHash == nil {
		t.Fatal("hello has no manifest_hash")
	}
	current := *hello.ManifestHash

	before := s.counts(t)
	_, err := c.Submit(s.ctx(), wire.SubmitRequest{SubmissionID: "r1", Input: "q", RequireManifestHash: strPtr("other")})
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.ErrorCodeConfigChanged || we.ManifestHash == nil || *we.ManifestHash != current {
		t.Fatalf("submit with another hash = %v, want configuration_changed naming %s", err, current)
	}
	if s.counts(t) != before {
		t.Fatal("a refused submit changed the journal")
	}

	req := wire.SubmitRequest{SubmissionID: "r1", Input: "q", RequireManifestHash: strPtr(current)}
	first, err := c.Submit(s.ctx(), req)
	if err != nil {
		t.Fatalf("submit with the run's hash: %v", err)
	}
	s.WaitTerminal(first.TurnID)
	again, err := c.Submit(s.ctx(), req)
	if err != nil || again.TurnID != first.TurnID {
		t.Fatalf("replay = %+v, %v", again, err)
	}
	req.RequireManifestHash = strPtr("other")
	_, err = c.Submit(s.ctx(), req)
	if !errors.As(err, &we) || we.Code != wire.ErrorCodeSubmissionConflict {
		t.Fatalf("replay with another value = %v, want submission_conflict", err)
	}
}
