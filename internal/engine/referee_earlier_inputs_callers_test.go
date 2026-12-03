package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// End-to-end tests of v5 addendum 2, section 5, "Callers and endpoints": each
// caller of a web call puts it through the engine's own tool path, the referee
// denies it so that nothing is fetched, and the request the referee's adapter
// received is read back.

// seenReferee is one referee request the adapters received, with the
// participant the attempt was accounted to and the adapter that received it.
type seenReferee struct {
	caller  string
	adapter string
	payload string
}

// refereeSeen are the turn's referee requests as the adapters received them,
// in the order of the attempts, whichever participant's adapter carried them.
func refereeSeen(t *testing.T, h *enginetest.Harness, turn string) []seenReferee {
	t.Helper()
	type got struct {
		adapter string
		req     transport.CompleteRequest
	}
	sent := map[string]got{}
	for id := range h.Adapters {
		for _, r := range requestsOf(h, id) {
			if r.Envelope.Phase == "referee" {
				sent[r.Envelope.AttemptID] = got{id, r}
			}
		}
	}
	var out []seenReferee
	for _, a := range refereeAttempts(t, h, turn) {
		g, ok := sent[a.ID]
		if !ok {
			t.Fatalf("no adapter received the request of referee attempt %s", a.ID)
		}
		if len(g.req.Messages) != 2 || g.req.Messages[1].Role != "user" {
			t.Fatalf("referee request of %s has messages %+v", a.Participant, g.req.Messages)
		}
		out = append(out, seenReferee{caller: a.Participant, adapter: g.adapter, payload: g.req.Messages[1].Content})
	}
	return out
}

// wantItem checks that the payload opens with the item of the one earlier
// input, directly before the current input's header and with no count line,
// which is the item every caller is given.
func wantItem(t *testing.T, who, payload, first string) {
	t.Helper()
	want := earlierHeader(1, 1, len(first)) + first + "\n\nuser input["
	if !strings.HasPrefix(payload, want) {
		t.Errorf("%s: payload does not open with the earlier input and then the current one:\n%s", who, payload)
	}
	if strings.Contains(payload, "earlier inputs not shown") {
		t.Errorf("%s: payload carries a count line:\n%s", who, payload)
	}
}

// secondTurn submits the second turn of the conversation of reply.
func secondTurn(t *testing.T, h *enginetest.Harness, id, input, preset, workspace string, first wire.SubmitReply) wire.SubmitReply {
	t.Helper()
	conv := first.ConversationID
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: id, Input: input, Preset: &preset, Workspace: workspace, ConversationID: &conv})
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

func firstTurn(t *testing.T, h *enginetest.Harness, id, input, preset, workspace string) wire.SubmitReply {
	t.Helper()
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: id, Input: input, Preset: &preset, Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

const callersFirstInput = "the first input, about etcd compaction"

// A reviewer's web call in a second turn, a solo author's, and a deliberate
// turn's proposer's, critic's and integrator's are each refereed with the same
// item as a review author's.
func TestRefereeCarriesTheSameItemForEveryCaller(t *testing.T) {
	t.Run("review author and reviewer", func(t *testing.T) {
		fetch := fetchCall("w1", "https://"+fetchHost+"/page")
		sh := newFetchHarness(t, reviewerSearchRoster(t), map[string][]fake.Step{
			"author":   {enginetest.Reply(authorText), toolStepWith(fetch), denyReply(), enginetest.Reply(authorText)},
			"reviewer": {approveStep(), toolStepWith(fetch), denyReply(), approveStep()},
		}, okPage)
		dir := workspaceDir(t)
		first := firstTurn(t, sh.Harness, "s1", callersFirstInput, "bothweb", dir)
		wantEnd(t, sh.Harness, first.TurnID, engine.StateApproved, "all_approved")
		second := secondTurn(t, sh.Harness, "s2", "retry", "bothweb", dir, first)
		wantEnd(t, sh.Harness, second.TurnID, engine.StateApproved, "all_approved")

		seen := refereeSeen(t, sh.Harness, second.TurnID)
		callers := map[string]bool{}
		for _, s := range seen {
			callers[s.caller] = true
			wantItem(t, "review "+s.caller, s.payload, callersFirstInput)
		}
		if len(seen) != 2 || !callers["author"] || !callers["reviewer"] {
			t.Fatalf("referee requests of %+v, want one each of the review author and the reviewer", seen)
		}
		head0, head1 := strings.Index(seen[0].payload, "user input["), strings.Index(seen[1].payload, "user input[")
		if head0 < 0 || head1 < 0 {
			t.Fatalf("a referee payload has no current-input header:\n%s\n%s", seen[0].payload, seen[1].payload)
		}
		if seen[0].payload[:head0] != seen[1].payload[:head1] {
			t.Fatalf("the author's and the reviewer's items differ:\n%s\n%s", seen[0].payload, seen[1].payload)
		}
		if lookups, dials := sh.net.counts(); lookups != 0 || dials != 0 {
			t.Fatalf("lookups %d dials %d: a denied call fetches nothing", lookups, dials)
		}
	})

	t.Run("solo author", func(t *testing.T) {
		sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
			"author": {enginetest.Reply("first answer"), toolStepWith(fetchCall("w1", "https://"+fetchHost+"/page")), denyReply(), enginetest.Reply("final answer")},
		}, okPage)
		first := firstTurn(t, sh.Harness, "s1", callersFirstInput, "webonly", "")
		wantEnd(t, sh.Harness, first.TurnID, engine.StateSoloComplete, "solo_ok")
		second := secondTurn(t, sh.Harness, "s2", "retry", "webonly", "", first)
		wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
		seen := refereeSeen(t, sh.Harness, second.TurnID)
		if len(seen) != 1 || seen[0].caller != "author" {
			t.Fatalf("referee requests %+v, want the solo author's alone", seen)
		}
		wantItem(t, "solo author", seen[0].payload, callersFirstInput)
	})

	t.Run("deliberate proposer, critic and integrator", func(t *testing.T) {
		roster := refereeRosterOver(deliberateRoster(`
[presets.delibweb]
mode = "deliberate"
proposers = ["author", "reviewer"]
integrator = "author"
tools = ["web"]
reviewer_tools = ["web"]
`), "")
		fetch := fetchCall("w1", "https://"+fetchHost+"/page")
		// Both participants run on the endpoint whose first participant is the
		// author, so the author's adapter answers every referee request, in
		// the order the phases ask them: the proposers' and critics' one after
		// the other, the integrator's last.
		sh := newFetchHarness(t, roster, map[string][]fake.Step{
			"author": {
				enginetest.Reply("proposal one"), enginetest.Reply("critique one"), enginetest.Reply(deliberateEnvelope),
				toolStepWith(fetch), denyReply(), enginetest.Reply("proposal one, again"), // the proposer
				denyReply(),                                                               // the other proposer's referee
				toolStepWith(fetch), denyReply(), enginetest.Reply("critique one, again"), // the critic
				denyReply(),                                                            // the other critic's referee
				toolStepWith(fetch), denyReply(), enginetest.Reply(deliberateEnvelope), // the integrator
			},
			"reviewer": {
				enginetest.Reply("proposal two"), enginetest.Reply("critique two"), approveStep(),
				toolStepWith(fetch), enginetest.Reply("proposal two, again"),
				toolStepWith(fetch), enginetest.Reply("critique two, again"),
				approveStep(),
			},
		}, okPage, enginetest.WithToolCalls("reviewer", transport.TriYes))
		dir := workspaceDir(t)
		first := firstTurn(t, sh.Harness, "s1", callersFirstInput, "delibweb", dir)
		wantEnd(t, sh.Harness, first.TurnID, engine.StateApproved, "all_approved")
		second := secondTurn(t, sh.Harness, "s2", "retry", "delibweb", dir, first)
		wantEnd(t, sh.Harness, second.TurnID, engine.StateApproved, "all_approved")

		seen := refereeSeen(t, sh.Harness, second.TurnID)
		var callers []string
		for _, s := range seen {
			callers = append(callers, s.caller)
			wantItem(t, "deliberate "+s.caller, s.payload, callersFirstInput)
		}
		// The proposal, the critique and the integration each put one call
		// from each participant who holds web in that phase.
		if got, want := strings.Join(callers, ","), "author,reviewer,author,reviewer,author"; got != want {
			t.Fatalf("referee requests of %s, want %s", got, want)
		}
	})
}

// With referee_endpoint naming a local endpoint, that endpoint's request
// carries the item, and no other endpoint receives a referee request.
func TestRefereeEndpointRequestCarriesTheItemAndNoOtherEndpointReceivesOne(t *testing.T) {
	h := enginetest.New(t, remoteRefereeRoster(), map[string][]fake.Step{
		"cloudauthor": {enginetest.Reply("first answer"), toolStepWith(call("w1", "web_fetch", `{"url":"https://example.com/"}`)), enginetest.Reply("final answer")},
		"refhost":     {denyReply()},
	}, append(refereeOpts(),
		enginetest.WithToolCalls("cloudauthor", transport.TriYes),
		enginetest.WithModelToolCalls("lan", "refmodel", transport.TriYes))...)
	first := firstTurn(t, h, "s1", callersFirstInput, "cloudweb", "")
	wantEnd(t, h, first.TurnID, engine.StateSoloComplete, "solo_ok")
	second := secondTurn(t, h, "s2", "retry", "cloudweb", "", first)
	wantEnd(t, h, second.TurnID, engine.StateSoloComplete, "solo_ok")

	seen := refereeSeen(t, h, second.TurnID)
	if len(seen) != 1 || seen[0].adapter != "refhost" || seen[0].caller != "cloudauthor" {
		t.Fatalf("referee requests %+v, want one, on the local endpoint's adapter, for the cloud author", seen)
	}
	wantItem(t, "local referee endpoint", seen[0].payload, callersFirstInput)
	for id := range h.Adapters {
		if id == "refhost" {
			continue
		}
		for _, r := range requestsOf(h, id) {
			if r.Envelope.Phase == "referee" || r.Model == "refmodel" {
				t.Fatalf("%s's endpoint received a referee request: %+v", id, r)
			}
		}
	}
}

// A participant not in the roster during the first turn receives the history
// in the second, and its referee request carries the item.
func TestRefereeOfParticipantAddedAfterTheFirstTurnCarriesTheItem(t *testing.T) {
	const latecomerRoster = `
[[participants]]
id = "latecomer"
model = "llama2"
route = "api"
endpoint = "local"
eligible_roles = ["author"]
pool = "default"

[presets.latecomerweb]
mode = "solo"
author = "latecomer"
required_reviewers = []
tools = ["web"]
`
	// The first turn runs on a roster without the latecomer.
	h1 := newFetchHarness(t, refereeRoster(""), map[string][]fake.Step{
		"author": {enginetest.Reply("first answer")},
	}, okPage)
	first := firstTurn(t, h1.Harness, "s1", callersFirstInput, "web", "")
	wantEnd(t, h1.Harness, first.TurnID, engine.StateSoloComplete, "solo_ok")
	h1.Crash()

	// The second runs on the same journal, the roster now naming the latecomer.
	sh := newFetchHarness(t, refereeRoster(latecomerRoster), map[string][]fake.Step{
		// The referee runs on the endpoint's first participant, the author.
		"author":    {denyReply()},
		"latecomer": {toolStepWith(fetchCall("w1", "https://"+fetchHost+"/page")), enginetest.Reply("final answer")},
	}, okPage, enginetest.WithToolCalls("latecomer", transport.TriYes), enginetest.OnJournalOf(h1.Harness))
	second := secondTurn(t, sh.Harness, "s2", "retry", "latecomerweb", "", first)
	wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")

	reqs := requestsOf(sh.Harness, "latecomer")
	if len(reqs) == 0 || !strings.Contains(requestText(reqs[0]), callersFirstInput) {
		t.Fatalf("the latecomer's own request does not carry the history: %+v", reqs)
	}
	seen := refereeSeen(t, sh.Harness, second.TurnID)
	if len(seen) != 1 || seen[0].caller != "latecomer" {
		t.Fatalf("referee requests %+v, want one, for the latecomer", seen)
	}
	wantItem(t, "latecomer", seen[0].payload, callersFirstInput)
}
