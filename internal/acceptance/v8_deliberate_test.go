package acceptance

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Acceptance of the "Budgets" and "Records and TUI" lines of section 7 of
// docs/design/v8-delta-deliberate-mode.md that milestone G's last task owns.
// Each runs the real engine behind its control socket against the fake
// adapter; none contacts a model endpoint.
//
//	Clause                                                              Test
//	twelve dispatches for three proposers approved without revision     TestV8DeliberateTwelveDispatches
//	no proposal is truncated for any recipient                          TestV8DeliberateNoProposalTruncated
//	a later turn's requests carry nothing of an earlier turn's          TestV8DeliberateLaterTurnCarriesNoDeliberation
//
// docs/acceptance/milestone-g.md maps every clause of section 7.

// v8Participants are the three proposers, in roster order. The first is the
// integrator; the other two are the default required reviewers.
var v8Participants = []string{"author", "reviewer", "critic"}

// v8Roster is the deliberate roster with three proposers.
func v8Roster() string {
	toml := strings.ReplaceAll(enginetest.RosterTOML, `eligible_roles = ["author"]`, `eligible_roles = ["author", "reviewer"]`)
	toml = strings.ReplaceAll(toml, `eligible_roles = ["reviewer"]`, `eligible_roles = ["author", "reviewer"]`)
	toml = strings.Replace(toml, "[[endpoints]]", `[[participants]]
id = "critic"
model = "llama3"
route = "api"
endpoint = "local"
eligible_roles = ["author", "reviewer"]
pool = "default"
accept_unknown_truncation = true

[[endpoints]]`, 1)
	return toml + `
[pools.default]
concurrency = 10

[presets.deliberate]
mode = "deliberate"
proposers = ["author", "reviewer", "critic"]
integrator = "author"
`
}

const v8Answer = "=== SYNDIC ANSWER ===\n%s\n=== SYNDIC DISPOSITION ===\n%s"

// v8Turn is what one turn's participants say: a proposal and a critique each,
// and the integrator's answer and disposition.
type v8Turn struct {
	proposals, critiques []string
	answer, disposition  string
}

// v8Scripts is turns approved without revision, repair or tool call: each
// participant proposes and critiques, the integrator integrates, each other
// participant reviews, and each is sent the terminal delivery.
func v8Scripts(turns ...v8Turn) map[string][]fake.Step {
	scripts := map[string][]fake.Step{}
	for i, id := range v8Participants {
		var steps []fake.Step
		for _, turn := range turns {
			steps = append(steps, enginetest.Reply(turn.proposals[i]), enginetest.Reply(turn.critiques[i]))
			if i == 0 {
				steps = append(steps, enginetest.Reply(fmt.Sprintf(v8Answer, turn.answer, turn.disposition)))
			} else {
				steps = append(steps, verdict(fake.VerdictApprove))
			}
			steps = append(steps, enginetest.Reply("ok"))
		}
		scripts[id] = steps
	}
	return scripts
}

// v8Texts is one text of size bytes for each participant, each carrying its
// own marker.
func v8Texts(prefix string, size int) []string {
	out := make([]string, len(v8Participants))
	for i := range out {
		head := fmt.Sprintf("%s-marker-%d ", prefix, i+1)
		out[i] = head + strings.Repeat("x", size-len(head))
	}
	return out
}

func v8Calls(s *suite) map[string][]fake.CompleteCall {
	out := map[string][]fake.CompleteCall{}
	for _, id := range v8Participants {
		out[id] = s.Adapters[id].Calls()
	}
	return out
}

// v8Request is the whole text of a request's messages.
func v8Request(c fake.CompleteCall) string {
	var b strings.Builder
	for _, m := range c.Request.Messages {
		b.WriteString(m.Content)
		b.WriteString("\n")
	}
	return b.String()
}

// v8Suite starts the engine on the three-proposer roster with a context bound
// wide enough for the largest proposals.
func v8Suite(t *testing.T, turns ...v8Turn) *suite {
	t.Helper()
	return newSuite(t, v8Roster(), v8Scripts(turns...),
		enginetest.WithContextBound("author", 400000),
		enginetest.WithContextBound("reviewer", 400000),
		enginetest.WithContextBound("critic", 400000))
}

// v8Approved submits the deliberate preset, waits for the turn to be approved
// and for the terminal deliveries to be dispatched, so that the adapters have
// seen want requests in all.
// The turn joins the conversation named, or starts one; the reply says which.
func v8Approved(t *testing.T, s *suite, submission string, want int) wire.SubmitReply {
	t.Helper()
	return v8Submit(t, s, submission, "what is the answer?", nil, want)
}

func v8Submit(t *testing.T, s *suite, submission, input string, conversation *string, want int) wire.SubmitReply {
	t.Helper()
	c := s.Dial(t)
	preset := "deliberate"
	reply, err := c.Submit(s.ctx(), wire.SubmitRequest{SubmissionID: submission, Input: input, Preset: &preset, ConversationID: conversation})
	if err != nil {
		t.Fatalf("submit %s: %v", submission, err)
	}
	turnID := reply.TurnID
	if st := s.WaitTerminal(turnID); st.State != "approved" {
		t.Fatalf("turn %s ended %q (%v), want approved", submission, st.State, st.Reason)
	}
	for deadline := time.Now().Add(waitLimit); ; time.Sleep(2 * time.Millisecond) {
		total := 0
		for _, calls := range v8Calls(s) {
			total += len(calls)
		}
		if total >= want {
			return reply
		}
		if time.Now().After(deadline) {
			t.Fatalf("turn %s: %d requests dispatched, want %d", submission, total, want)
		}
	}
}

// Three proposers approved without revision, repair or tool call make twelve
// dispatches: three proposals, three critiques, one integration, two reviews
// and three terminal deliveries.
func TestV8DeliberateTwelveDispatches(t *testing.T) {
	s := v8Suite(t, v8Turn{v8Texts("proposal", 200), v8Texts("critique", 100), "the integrated answer", "adopted all"})
	v8Approved(t, s, "v8-1", 12)
	total := 0
	for id, calls := range v8Calls(s) {
		if len(calls) != 4 {
			t.Errorf("%s was dispatched %d times, want 4", id, len(calls))
		}
		total += len(calls)
	}
	if total != 12 {
		t.Fatalf("%d dispatches, want 12", total)
	}
}

// With the largest proposals the proposer bound allows, every recipient's
// critique request carries each proposal whole, and so do the integration and
// each final review.
func TestV8DeliberateNoProposalTruncated(t *testing.T) {
	// The engine estimates at 3 bytes per token under the default calibration.
	size := budget.StandInBytes(4096, enginetest.DefaultCalibration*0.75)
	proposals := v8Texts("proposal", size)
	s := v8Suite(t, v8Turn{proposals, v8Texts("critique", 100), "the integrated answer", "adopted all"})
	v8Approved(t, s, "v8-1", 12)
	calls := v8Calls(s)
	// Each participant's calls are its proposal, critique, integration or
	// final review, and delivery; the second and third carry the proposals.
	for _, id := range v8Participants {
		for idx, what := range map[int]string{1: "critique", 2: "integration or review"} {
			text := v8Request(calls[id][idx])
			for n, p := range proposals {
				if !strings.Contains(text, p) {
					t.Errorf("%s's %s request lacks proposal %d whole (%d bytes)", id, what, n+1, len(p))
				}
			}
		}
	}
}

// A later turn's requests contain no proposal, critique or disposition of an
// earlier turn.
func TestV8DeliberateLaterTurnCarriesNoDeliberation(t *testing.T) {
	first := v8Turn{v8Texts("first-proposal", 200), v8Texts("first-critique", 100), "first-approved-answer", "first-disposition adopted all"}
	second := v8Turn{v8Texts("second-proposal", 200), v8Texts("second-critique", 100), "second-approved-answer", "second-disposition adopted all"}
	s := v8Suite(t, first, second)
	one := v8Submit(t, s, "v8-1", "first-input-marker", nil, 12)
	before := map[string]int{}
	for id, calls := range v8Calls(s) {
		before[id] = len(calls)
	}
	v8Submit(t, s, "v8-2", "second-input-marker", &one.ConversationID, 24)

	later := 0
	for id, calls := range v8Calls(s) {
		for n, call := range calls[before[id]:] {
			later++
			text := v8Request(call)
			// Positive control: the history is rendered at all. The terminal
			// delivery, each participant's fourth request, carries none.
			for _, want := range []string{"first-input-marker", "first-approved-answer"} {
				if n < 3 && !strings.Contains(text, want) {
					t.Errorf("%s's request of the second turn lacks %q of the first", id, want)
				}
			}
			for _, marker := range []string{"first-proposal-marker-", "first-critique-marker-", "first-disposition"} {
				if strings.Contains(text, marker) {
					t.Errorf("%s's request of the second turn carries %q of the first", id, marker)
				}
			}
		}
	}
	if later != 12 {
		t.Fatalf("the second turn made %d dispatches, want 12", later)
	}
}

// ledgerName matches a test the ledger names, as `<package>.<Test>`.
var ledgerName = regexp.MustCompile("`([a-z]+)\\.(Test[A-Za-z0-9_]+)`")

// The ledger of milestone G names only tests that exist.
func TestV8LedgerNamesExist(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := moduleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "milestone-g.md"))
	if err != nil {
		t.Fatal(err)
	}
	refs := ledgerName.FindAllStringSubmatch(string(doc), -1)
	if len(refs) == 0 {
		t.Fatal("the ledger names no test")
	}
	tests := map[string]map[string]bool{}
	for _, ref := range refs {
		pkg, name := ref[1], ref[2]
		if tests[pkg] == nil {
			files, err := parseFiles(filepath.Join(root, "internal", pkg), "*_test.go")
			if err != nil {
				t.Fatalf("package %s: %v", pkg, err)
			}
			tests[pkg] = testFuncs(files)
		}
		if !tests[pkg][name] {
			t.Errorf("%s.%s: no such test", pkg, name)
		}
	}
}
