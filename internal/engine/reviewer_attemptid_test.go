package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// selfNamingLookup is a reviewer's lookup step whose own text names the
// attempt it answers.
func selfNamingLookup(callID string) fake.Step {
	s := lookupStep(readCall(callID))
	s.Build = func(req transport.CompleteRequest) string {
		return "my attempt was " + req.Envelope.AttemptID
	}
	return s
}

// wantCurrentAttemptIDOnly checks a continuation request: the system message
// names the request's own attempt, and neither a system message nor an engine
// note names an id in earlier.
func wantCurrentAttemptIDOnly(t *testing.T, req transport.CompleteRequest, earlier []string) {
	t.Helper()
	cur := req.Envelope.AttemptID
	if got := req.Messages[0]; got.Role != "system" || !strings.Contains(got.Content, "The attempt ID is: "+cur+"\n") {
		t.Fatalf("system message does not name the current attempt %s: %q", cur, got.Content)
	}
	notes := 0
	for _, m := range req.Messages {
		isNote := m.Role == "user" && strings.Contains(m.Content, "The attempt ID for your reply to this message is now: ")
		if isNote && strings.Contains(m.Content, cur) {
			notes++
		}
		if m.Role != "system" && !isNote {
			continue
		}
		for _, id := range earlier {
			if strings.Contains(m.Content, id) {
				t.Fatalf("%s message names earlier attempt %s: %q", m.Role, id, m.Content)
			}
		}
	}
	// The allowance line, when there is one, follows the note on a line of its own.
	last := req.Messages[len(req.Messages)-1]
	body, _, _ := strings.Cut(last.Content, "\nallowance: about ")
	if last.Role != "user" || !strings.HasSuffix(body, "now: "+cur+". It replaces any attempt ID given earlier.") {
		t.Fatalf("last message is not the current attempt's note: %+v", last)
	}
	if notes == 0 {
		t.Fatal("no note names the current attempt")
	}
}

func TestReviewerContinuationNamesOnlyCurrentAttempt(t *testing.T) {
	for _, steps := range []int{1, 2} {
		for _, revision := range []bool{false, true} {
			name := map[bool]string{false: "first", true: "revision"}[revision]
			t.Run(name+"/"+string(rune('0'+steps)), func(t *testing.T) {
				dir := workspaceDir(t)
				var lookups []fake.Step
				for i := 0; i < steps; i++ {
					lookups = append(lookups, selfNamingLookup("c"+string(rune('a'+i))))
				}
				var script []fake.Step
				rounds := "0"
				author := []fake.Step{enginetest.Reply(authorText)}
				if revision {
					rounds = "2"
					author = append(author, enginetest.Reply(revisedText))
					script = append(script, blockStep("b1"))
					script = append(script, lookups...)
					script = append(script, v2Verdict("1", "approve", "", "b1 withdrawn"))
				} else {
					script = append(script, lookups...)
					script = append(script, approveStep())
				}
				h := enginetest.New(t, reviewerToolRoster("3", rounds), map[string][]fake.Step{
					"author": author, "reviewer": script,
				})
				reply, err := h.Engine.Submit(toolReq("s1", "readreview", dir))
				if err != nil {
					t.Fatal(err)
				}
				wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

				reqs := requestsOf(h, "reviewer")
				start := 0
				if revision {
					start = 1
				}
				var earlier []string
				for i := 0; i < len(reqs); i++ {
					if i < start {
						earlier = append(earlier, reqs[i].Envelope.AttemptID)
						continue
					}
					if i > start {
						wantCurrentAttemptIDOnly(t, reqs[i], earlier)
						// The reviewer's own text is sent as it wrote it.
						var found bool
						for _, m := range reqs[i].Messages {
							if m.Role == "assistant" && m.Content == "my attempt was "+reqs[start].Envelope.AttemptID {
								found = true
							}
						}
						if !found {
							t.Fatalf("request %d lacks the reviewer's unchanged assistant text", i)
						}
					}
					earlier = append(earlier, reqs[i].Envelope.AttemptID)
				}
			})
		}
	}
}

// A verdict echoing the first attempt's id after a lookup step is rejected.
func TestReviewerContinuationEchoOfFirstAttemptRejected(t *testing.T) {
	dir := workspaceDir(t)
	var h *enginetest.Harness
	stale := verdictStep(func(hash, _ string) string {
		return fake.VerdictApprove(hash, h.Adapters["reviewer"].Calls()[0].Request.Envelope.AttemptID)
	})
	h = enginetest.New(t, reviewerToolRoster("3", "0"), map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": {lookupStep(readCall("r1")), stale},
	})
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "reviewer_failed:reviewer:rejected")
}
