package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// attachBlock is the block length one attachment of n content bytes adds to
// every request, from the shared renderer's length function.
func attachBlock(path string, n int) int {
	return prompt.AttachmentBlockLen([]prompt.AttachmentSize{{Path: path, ByteLen: n}}, 32)
}

// wantGrowth checks the estimate growth that a block of the given size causes
// across the requests that carry it, to within the rounding of the message it
// lands in.
func wantGrowth(t *testing.T, what string, got, requests, block int) {
	t.Helper()
	low := requests * (block / 3)
	high := requests * (block/3 + 2)
	if got < low || got > high {
		t.Fatalf("%s grew by %d, want %d to %d (%d requests of a %d-byte block)", what, got, low, high, requests, block)
	}
}

func endOf(preset string) (string, string) {
	if preset == "solo" {
		return engine.StateSoloComplete, "solo_ok"
	}
	return engine.StateApproved, "all_approved"
}

func attachedHarness(t *testing.T, scripts map[string][]fake.Step) *enginetest.Harness {
	t.Helper()
	return newEgressHarness(t, egressRoster(t, "lan"), scripts)
}

func submitReply(t *testing.T, h *enginetest.Harness, req wire.SubmitRequest) wire.SubmitReply {
	t.Helper()
	reply, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

// A solo turn and a tool-free review turn count the attachment the same way:
// each request that carries it grows by the block.
func TestAttachmentBudgetCountsEveryReceivingRole(t *testing.T) {
	body := strings.Repeat("a", 3000)
	block := attachBlock("data.txt", len(body))
	dir := workspaceWith(t, map[string]string{"data.txt": body})
	zero := 0
	estimated := func(preset string, paths ...string) int64 {
		h := attachedHarness(t, map[string][]fake.Step{
			"author":   {enginetest.Reply("a")},
			"reviewer": {approveStep()},
		})
		req := attachReq("s", preset, dir, nil, paths...)
		req.MaxRounds = &zero
		reply := submitReply(t, h, req)
		state, reason := endOf(preset)
		wantEnd(t, h, reply.TurnID, state, reason)
		return reply.EstimatedTokens
	}
	growth := func(preset string) int {
		return int(estimated(preset, "data.txt") - estimated(preset))
	}
	// Solo: the author. Review: the author, the reviewer's review and its repair.
	wantGrowth(t, "solo projection", growth("solo"), 1, block)
	wantGrowth(t, "review projection", growth("review"), 3, block)
}

// Every permitted revision round carries the block again, in the worst case.
func TestAttachmentBudgetWorstCaseGrowsWithRounds(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	body := 3000
	block := attachBlock("data.txt", body)
	worst := func(rounds, att int) int {
		reply, err := h.Engine.ProjectBudgetAttached("review", testInput, rounds, att)
		if err != nil {
			t.Fatal(err)
		}
		return int(reply.WorstCaseEstimatedTokens)
	}
	// A round is the author's revision, a review and a repair: three requests.
	for rounds := 0; rounds <= 3; rounds++ {
		wantGrowth(t, "worst case", worst(rounds, block)-worst(rounds, 0), 3*(rounds+1), block)
	}
}

// Deliberate mode counts the block in every phase but the deliveries, repairs
// included.
func TestAttachmentBudgetDeliberatePhases(t *testing.T) {
	h := enginetest.New(t, deliberateRoster(""), nil)
	block := attachBlock("data.txt", 3000)
	plain, err := h.Engine.ProjectBudgetAttached("deliberate", testInput, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	with, err := h.Engine.ProjectBudgetAttached("deliberate", testInput, 0, block)
	if err != nil {
		t.Fatal(err)
	}
	if len(plain.Phases) != len(with.Phases) || len(plain.Phases) == 0 {
		t.Fatalf("phases %d vs %d", len(plain.Phases), len(with.Phases))
	}
	seen := map[string]bool{}
	for i, p := range with.Phases {
		grew := int(p.EstimatedTokens - plain.Phases[i].EstimatedTokens)
		seen[p.Phase] = true
		if p.Phase == "terminal_delivery" {
			if grew != 0 {
				t.Fatalf("delivery grew by %d, it carries no attachment", grew)
			}
			continue
		}
		wantGrowth(t, p.Phase+" "+p.Participant, grew, 1, block)
	}
	for _, phase := range []string{"proposal", "critique", "integration", "integration_repair", "review", "review_repair"} {
		if !seen[phase] {
			t.Fatalf("phase %s not projected: %v", phase, seen)
		}
	}
}

// An attachment that takes a request past its recipient's context is refused
// naming the participant, though the input alone fits; the refusal creates no
// submission, no turn and no dispatch, on the solo and the review route alike.
func TestAttachmentBudgetBoundaryRefusal(t *testing.T) {
	// 80000 input bytes fit the 115200-token usable bound; adding a
	// 40000-byte file does not (tokens_per_byte_max is 1.0).
	file := strings.Repeat("b", 40000)
	for _, preset := range []string{"solo", "review"} {
		t.Run(preset, func(t *testing.T) {
			h := attachedHarness(t, map[string][]fake.Step{
				"author":   {enginetest.Reply("a"), enginetest.Reply("b")},
				"reviewer": {approveStep()},
			})
			dir := workspaceWith(t, map[string]string{"big.txt": file})
			input := strings.Repeat("i", 80000)

			fits := attachReq("fits", preset, dir, nil)
			fits.Input = input
			zero := 0
			fits.MaxRounds = &zero
			reply := submitReply(t, h, fits)
			state, reason := endOf(preset)
			wantEnd(t, h, reply.TurnID, state, reason)
			calls := len(h.Adapters["author"].Calls())

			over := attachReq("over", preset, dir, nil, "big.txt")
			over.Input = input
			_, err := h.Engine.Submit(over)
			we := wantBudgetError(t, err, "context")
			if we.Participant == nil || *we.Participant != "author" || we.Admission == nil || we.Limit == nil || *we.Admission <= *we.Limit {
				t.Fatalf("refusal = %+v", we)
			}
			wantNoSubmission(t, h, "over")
			if got := len(h.Adapters["author"].Calls()); got != calls {
				t.Fatalf("author dispatched %d times after the refusal, want %d", got-calls, 0)
			}
		})
	}
}

// The admission bound stays a bound: with attachments it never drops below
// the bound of the same request without them.
func TestAttachmentBudgetAdmissionStaysABound(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	block := attachBlock("data.txt", 100000)
	plain := strings.Repeat("a", 80000)
	_, err := h.Engine.ProjectBudgetAttached("review", plain, 0, 0)
	if err != nil {
		t.Fatalf("input alone must fit: %v", err)
	}
	_, err = h.Engine.ProjectBudgetAttached("review", plain, 0, block)
	we := wantBudgetError(t, err, "context")
	if we.Admission == nil || we.Limit == nil || *we.Admission <= *we.Limit || *we.Admission < int64(len(plain)+block) {
		t.Fatalf("admission %+v, want at least the %d counted bytes at 1 token per byte", we, len(plain)+block)
	}
}
