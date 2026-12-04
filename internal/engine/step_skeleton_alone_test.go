package engine

import (
	"testing"
)

// The skeleton of a step can fail in one carrier while every other carrier of
// the same participant passes: the repair of the integrator, which carries the
// stand-in of its own output, and the repair of a reviewer without tools,
// which carries the stand-in of the reviewer's output and has no reserve to
// make its review the larger. At one token under what the repair needs only
// the repair fails.
func TestSkeletonFailsInTheRepairAlone(t *testing.T) {
	for _, tc := range []struct {
		name   string
		build  func(t *testing.T) (*reviewerCarrierFixture, []allowanceCarrier)
		target string
	}{
		{"integrator", func(t *testing.T) (*reviewerCarrierFixture, []allowanceCarrier) {
			f := deliberateFixture(t, 0)
			return f, f.stepCarriers(t, roleIntegrator, "author", rcAuthorMaxOut)
		}, "author/repair"},
		{"reviewer", func(t *testing.T) (*reviewerCarrierFixture, []allowanceCarrier) {
			f := newReviewerCarrierFixture(t, nil, 0)
			return f, f.carriers(t)
		}, "r1/review_repair"},
		{"reviewer of a deliberate turn", func(t *testing.T) (*reviewerCarrierFixture, []allowanceCarrier) {
			f := deliberateFixture(t, 0)
			f.t.eff.Preset.ReviewerTools = nil
			return f, f.stepCarriers(t, roleIntegrator, "author", rcAuthorMaxOut)
		}, "r1/review_repair"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, cs := tc.build(t)
			var target allowanceCarrier
			for _, c := range cs {
				if c.participant+"/"+c.name == tc.target {
					target = c
				}
			}
			if target.render == nil {
				t.Fatalf("no carrier %s in %s", tc.target, names(cs))
			}
			shrunk := target.pb
			shrunk.contextBound = need(t, target, f.calls) - 1
			for _, c := range cs {
				if c.participant != target.participant {
					continue
				}
				c.pb = shrunk
				slots := stepSlots(f.calls, nil)
				if got, want := c.passes(slots), c.name != target.name; got != want {
					t.Errorf("%s/%s passes = %v at one token under what %s needs, want %v", c.participant, c.name, got, tc.target, want)
				}
			}
		})
	}
}
