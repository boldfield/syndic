package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
)

// deliberateFixture is the carrier fixture as a deliberate turn: the author
// is the integrator, a proposer along with r1 and r2, and the proposals, the
// critiques and a disposition are in place.
func deliberateFixture(t *testing.T, reserve int) *reviewerCarrierFixture {
	t.Helper()
	f := newReviewerCarrierFixture(t, []string{tools.GroupRead}, reserve)
	f.t.mode = config.ModeDeliberate
	f.t.proposers = []string{"author", "r1", "r2"}
	f.t.proposals = []string{"PROPOSAL-A", "PROPOSAL-B", "PROPOSAL-C"}
	f.t.critiques = []string{"CRITIQUE-A", "CRITIQUE-B", "CRITIQUE-C"}
	f.t.disposition = "DISP-MARK-7"
	return f
}

func (f *reviewerCarrierFixture) stepCarriers(t *testing.T, role carrierRole, caller string, maxOut int) []allowanceCarrier {
	t.Helper()
	// A reviewer's own loop is about a frozen candidate.
	f.t.candidate, f.t.candidateHash, f.t.candidateID = "CANDIDATE", standInHash, standInHash
	var out []allowanceCarrier
	err := f.store.Tx(func(tx *journal.Tx) error {
		var err error
		out, err = f.e.stepCarriers(tx, f.t, role, caller, f.req, f.res, nil, maxOut, f.calls)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func names(cs []allowanceCarrier) string {
	var got []string
	for _, c := range cs {
		got = append(got, c.participant+"/"+c.name)
	}
	return strings.Join(got, " ")
}

func TestStepCarriersOfEveryRole(t *testing.T) {
	for _, tc := range []struct {
		role   carrierRole
		caller string
		maxOut int
		want   string
		delib  bool
	}{
		{roleAuthor, "author", rcAuthorMaxOut, "author/next r1/review r1/review_repair r2/review r2/review_repair", false},
		{roleReviewer, "r1", rcReviewerMaxOut, "r1/next r1/repair", false},
		{roleReviewer, "r1", rcReviewerMaxOut, "r1/next r1/repair", true},
		{roleProposer, "r1", rcReviewerMaxOut, "r1/next", true},
		{roleCritic, "r2", rcReviewerMaxOut, "r2/next", true},
		{roleIntegrator, "author", rcAuthorMaxOut, "author/next author/repair r1/review r1/review_repair r2/review r2/review_repair", true},
	} {
		t.Run(fmt.Sprintf("%s deliberate=%v", tc.role, tc.delib), func(t *testing.T) {
			f := newReviewerCarrierFixture(t, []string{tools.GroupRead}, 0)
			if tc.delib {
				f = deliberateFixture(t, 0)
			}
			if got := names(f.stepCarriers(t, tc.role, tc.caller, tc.maxOut)); got != tc.want {
				t.Fatalf("carriers %s, want %s", got, tc.want)
			}
		})
	}
}

func TestStepCarriersRefuseARoleOfAnotherMode(t *testing.T) {
	f := newReviewerCarrierFixture(t, nil, 0)
	err := f.store.Tx(func(tx *journal.Tx) error {
		_, err := f.e.stepCarriers(tx, f.t, roleIntegrator, "author", f.req, f.res, nil, rcAuthorMaxOut, f.calls)
		return err
	})
	if err == nil {
		t.Fatal("an integrator's carriers of a review turn")
	}
}

// Each carrier of every role is rendered whole: a request built at the
// allowance passes admission and one built a byte over does not.
func TestEveryCarrierPassesAtTheAllowanceAndFailsOneOver(t *testing.T) {
	for _, tc := range []struct {
		role   carrierRole
		caller string
		maxOut int
		delib  bool
	}{
		{roleAuthor, "author", rcAuthorMaxOut, false},
		{roleReviewer, "r1", rcReviewerMaxOut, false},
		{roleProposer, "r1", rcReviewerMaxOut, true},
		{roleCritic, "r2", rcReviewerMaxOut, true},
		{roleIntegrator, "author", rcAuthorMaxOut, true},
	} {
		t.Run(tc.role.String(), func(t *testing.T) {
			f := newReviewerCarrierFixture(t, []string{tools.GroupRead}, 300)
			if tc.delib {
				f = deliberateFixture(t, 300)
			}
			for _, c := range f.stepCarriers(t, tc.role, tc.caller, tc.maxOut) {
				c := shrinkTo(c, f.calls, 4000)
				l, fits := allowance([]allowanceCarrier{c}, f.calls, nil, 0, 1<<30)
				if !fits || l <= resultReservation || l >= 1<<30 {
					t.Fatalf("%s/%s: allowance %d, %v", c.participant, c.name, l, fits)
				}
				if !renderedPasses(t, c, f.calls[0], l) {
					t.Errorf("%s/%s: the request at %d does not pass", c.participant, c.name, l)
				}
				if renderedPasses(t, c, f.calls[0], l+1) {
					t.Errorf("%s/%s: the request at %d passes", c.participant, c.name, l+1)
				}
			}
		})
	}
}

// requestAt is the request a carrier renders with the one call's result at l
// bytes.
func requestAt(t *testing.T, c allowanceCarrier, call journal.ToolCall, l int) []transport.Message {
	t.Helper()
	msgs, _, err := c.render([]toolCallOutcome{reservedOutcome(call, l)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

func TestReviewerNextRequestHoldsTheAllowanceLineInTheAttemptIDNote(t *testing.T) {
	f := newReviewerCarrierFixture(t, []string{tools.GroupRead}, 0)
	cs := f.stepCarriers(t, roleReviewer, "r1", rcReviewerMaxOut)
	if cs[0].reserve != 0 || cs[1].reserve != 0 {
		t.Fatalf("the reviewer's own loop reserves %d and %d", cs[0].reserve, cs[1].reserve)
	}
	msgs := requestAt(t, cs[0], f.calls[0], 10)
	last := msgs[len(msgs)-1]
	want := reviewerLimitStatement + "\n" + reviewerAttemptNote(standInToken) + "\n" + allowanceLine()
	if last.Role != "user" || last.Content != want {
		t.Fatalf("last message %q, want %q", last.Content, want)
	}
	if n := len(msgs); msgs[n-2].Role != "tool" {
		t.Fatalf("the allowance line is a message of its own: roles end %s", msgs[n-2].Role)
	}
	// The repair keeps the reviewer's exchange and sends no definitions.
	rmsgs, defs, err := cs[1].render([]toolCallOutcome{reservedOutcome(f.calls[0], 10)}, nil)
	if err != nil || defs != nil {
		t.Fatalf("repair defs %v, %v", defs, err)
	}
	var toolMsgs int
	for _, m := range rmsgs {
		if m.Role == "tool" {
			toolMsgs++
		}
	}
	if toolMsgs != 1 {
		t.Fatalf("the repair holds %d tool messages", toolMsgs)
	}
}

func TestProposerAndCriticNextRequestHasNoRepair(t *testing.T) {
	f := deliberateFixture(t, 0)
	for _, role := range []carrierRole{roleProposer, roleCritic} {
		cs := f.stepCarriers(t, role, "r1", rcReviewerMaxOut)
		if len(cs) != 1 || cs[0].name != carrierNext {
			t.Fatalf("%s carriers %s", role, names(cs))
		}
		msgs := requestAt(t, cs[0], f.calls[0], 10)
		n := len(msgs)
		if msgs[n-2].Content != proposalLimitStatement || msgs[n-1].Content != allowanceLine() {
			t.Errorf("%s request ends %q, %q", role, msgs[n-2].Content, msgs[n-1].Content)
		}
	}
}

func TestIntegratorCarriersAreTheRepairAndTheFinalReviews(t *testing.T) {
	f := deliberateFixture(t, 0)
	cs := f.stepCarriers(t, roleIntegrator, "author", rcAuthorMaxOut)
	next := requestAt(t, carrierNamed(t, cs, "author", carrierNext), f.calls[0], 10)
	repair, defs, err := carrierNamed(t, cs, "author", carrierRepair).render([]toolCallOutcome{reservedOutcome(f.calls[0], 10)}, nil)
	if err != nil || defs != nil {
		t.Fatalf("repair defs %v, %v", defs, err)
	}
	standIn := f.authPB.standIn(rcAuthorMaxOut)
	want := prompt.IntegrationRepair(next, standIn)
	if len(repair) != len(want) || repair[len(repair)-1].Content != want[len(want)-1].Content || repair[len(repair)-2].Content != standIn {
		t.Fatalf("the repair is not the next request, the stand-in and the instruction")
	}
	for _, id := range []string{"r1", "r2"} {
		for _, name := range []string{carrierReview, carrierReviewRepair} {
			user := requestAt(t, carrierNamed(t, cs, id, name), f.calls[0], 10)[1].Content
			for _, part := range append(append([]string{"PROPOSAL-A", "CRITIQUE-B"}, f.t.proposals...), f.t.critiques...) {
				if !strings.Contains(user, part) {
					t.Errorf("%s/%s lacks %q", id, name, part)
				}
			}
			// The stand-in disposition is the second half of the integrator's
			// bound: the answer and the disposition share it.
			half := len(standIn) / 2
			if !strings.Contains(user, standIn[half:]) || strings.Contains(user, "DISP-MARK-7") {
				t.Errorf("%s/%s does not hold a stand-in disposition of %d bytes", id, name, len(standIn)-half)
			}
		}
	}
}
