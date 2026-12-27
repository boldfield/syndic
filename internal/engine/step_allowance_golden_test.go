package engine_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"regexp"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

var updateStepAllowanceGolden = flag.Bool("update-step-allowance-golden", false, "rewrite the step allowance golden file")

const stepAllowanceGolden = "testdata/step_allowance_requests.golden"

var (
	goldenUUID  = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	goldenHash  = regexp.MustCompile(`[0-9a-f]{64}`)
	goldenDelim = regexp.MustCompile(`[0-9a-f]{32}`)
)

// goldenRequests is every request an adapter received, as the model sees it,
// with the values drawn at random for each run (ids, hashes, delimiters)
// replaced by placeholders of their own kind.
func goldenRequests(t *testing.T, h *enginetest.Harness, participant string) []byte {
	t.Helper()
	type request struct {
		Model    string
		Messages []transport.Message
		Max      int
		Tools    []transport.Tool
	}
	var reqs []request
	for _, r := range requestsOf(h, participant) {
		reqs = append(reqs, request{r.Model, r.Messages, r.MaxOutputTokens, r.Tools})
	}
	b, err := json.MarshalIndent(reqs, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	b = goldenUUID.ReplaceAll(b, []byte("UUID"))
	b = goldenHash.ReplaceAll(b, []byte("HASH64"))
	return goldenDelim.ReplaceAll(b, []byte("DELIM32"))
}

// With every allowance at tools.max_result_bytes, the requests of a review turn
// with tool steps of the author and of the reviewer are what they were before
// the engine priced results: the golden file was written by the engine without
// the allowance.
func TestStepRequestsAreUnchangedWhileTheAllowanceIsTheConfiguredBound(t *testing.T) {
	dir := workspaceDir(t)
	h := enginetest.New(t, reviewerToolRoster("3", "0"), map[string][]fake.Step{
		"author":   {toolStepWith(readCall("c1"), call("c2", "list_dir", `{"path":"."}`)), toolStepWith(readCall("c3")), enginetest.Reply(authorText)},
		"reviewer": {lookupStep(readCall("r1")), approveStep()},
	})
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, "approved", "all_approved")
	var got []byte
	for _, p := range []string{"author", "reviewer"} {
		got = append(got, goldenRequests(t, h, p)...)
		got = append(got, '\n')
	}
	// The file holds the account as it was before it gained its allowance
	// figure: the account's line and the reviewer paragraph's clause naming
	// it (v18 delta, change C6) are the differences, and they are named here.
	// Its allowance lines are the residuals with the round's account in the
	// reviewer's speculative request, as section 2 has it.
	got = bytes.ReplaceAll(got, []byte(`\nallowance not-exhausted\n`), []byte(`\n`))
	got = bytes.ReplaceAll(got, []byte("neither the evidence, `limit reached` nor `allowance exhausted` shows"), []byte("neither the evidence nor `limit reached` shows"))
	if *updateStepAllowanceGolden {
		if err := os.WriteFile(stepAllowanceGolden, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(stepAllowanceGolden)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("the requests differ from %s (run with -update-step-allowance-golden to rewrite it)", stepAllowanceGolden)
	}
}
