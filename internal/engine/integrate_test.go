package engine_test

import (
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/deliberate"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

func integrationRoster(extra string) string { return deliberateRoster(extra) }

// A well-formed integration result freezes its answer as the candidate, with
// the disposition journaled for round 1 and the deliberation hash set.
func TestDeliberateIntegrationFreezesCandidate(t *testing.T) {
	raw := "=== SYNDIC ANSWER ===\nthe answer\n=== SYNDIC DISPOSITION ===\nadopted all"
	h := enginetest.New(t, integrationRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(raw)},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2")},
	})
	turnID := submitDeliberate(t, h)
	// Final review is built by a later task: the turn ends with the candidate
	// kept and no reviewer is dispatched after integration.
	wantEnd(t, h, turnID, engine.StateIncomplete, "deliberate_phase_unsupported:review")
	if got := len(h.Adapters["reviewer"].Calls()); got != 2 {
		t.Fatalf("reviewer called %d times; a final review was dispatched", got)
	}

	if eventCount(h, journal.EventIntegrationDispatched) != 1 {
		t.Fatal("integration_dispatched not journaled once")
	}
	atts := phaseAttempts(t, h, turnID, "author")
	if len(atts) != 1 || atts[0].MaxOutputTokens == nil || *atts[0].MaxOutputTokens != 6144 {
		t.Fatalf("integration attempts = %+v", atts)
	}
	if atts[0].RawOutput == nil || *atts[0].RawOutput == "" {
		t.Fatal("raw result not journaled")
	}
	u := lastUser(h.Adapters["author"].Calls()[2])
	if !strings.Contains(u, "p1") || !strings.Contains(u, "p2") || !strings.Contains(u, "c1") || !strings.Contains(u, "c2") {
		t.Fatalf("integration prompt: %s", u)
	}
	err := h.Store.Tx(func(tx *journal.Tx) error {
		id, round, err := tx.LatestCandidate(turnID)
		if err != nil || round != 0 {
			t.Fatalf("candidate %q round %d err %v", id, round, err)
		}
		hash, err := tx.CandidateDeliberationHash(id)
		if err != nil {
			return err
		}
		doc, err := deliberate.Document([][]byte{[]byte("p1"), []byte("p2")}, [][]byte{[]byte("c1"), []byte("c2")}, []byte("adopted all"))
		if err != nil {
			return err
		}
		if hash != deliberate.Hash(doc) {
			t.Fatalf("deliberation hash %q", hash)
		}
		row, err := tx.GetCandidate(id)
		if err != nil {
			return err
		}
		if row.ByteLen != int64(len("the answer")) {
			t.Fatalf("candidate length %d", row.ByteLen)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	items, _, err := h.Store.DeliberationItems(turnID, "", 10)
	if err != nil || len(items) != 5 {
		t.Fatalf("items = %+v, err %v", items, err)
	}
	d := items[4]
	if d.Kind != journal.DeliberationDisposition || d.Round != 1 || d.CandidateID == "" || d.Participant != "author" {
		t.Fatalf("disposition = %+v", d)
	}
}

// An integration attempt that fails the gate, does not complete, carries a
// tool call or is late ends the turn integration_failed:<id>; nothing is
// repaired, and a result that fails the gate is not parsed (a well-formed
// envelope in it changes nothing). The raw result is journaled either way.
func TestDeliberateIntegrationFailureEndsTurn(t *testing.T) {
	good := "=== SYNDIC ANSWER ===\na\n=== SYNDIC DISPOSITION ===\nd"
	truncated := enginetest.Reply(good)
	truncated.Status = transport.StatusTruncated
	cases := map[string]fake.Step{
		"gate":       {Kind: fake.StepKindReply, Text: good, Status: transport.StatusComplete, TransportStatus: "refused"},
		"incomplete": truncated,
		"tool call":  toolStep(),
	}
	for name, step := range cases {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t, integrationRoster(""), map[string][]fake.Step{
				"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), step},
				"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2")},
			})
			turnID := submitDeliberate(t, h)
			wantEnd(t, h, turnID, engine.StateIncomplete, "integration_failed:author")
			atts := phaseAttempts(t, h, turnID, "author")
			if len(atts) != 1 || atts[0].RawOutput == nil {
				t.Fatalf("attempts = %+v", atts)
			}
			if got := len(h.Adapters["author"].Calls()); got != 3 {
				t.Fatalf("author called %d times; a repair was dispatched", got)
			}
			items, _, _ := h.Store.DeliberationItems(turnID, "", 10)
			if len(items) != 4 {
				t.Fatalf("%d items; a disposition was recorded", len(items))
			}
		})
	}
}

func TestDeliberateLateIntegrationEndsTurn(t *testing.T) {
	h := enginetest.New(t, integrationRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), {Kind: fake.StepKindHang}},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2")},
	})
	// The engine clock runs ahead of wall time, so the adapter's own deadline
	// does not fire and the engine's attempt timer is the one exercised.
	h.Clock.Advance(10 * 365 * 24 * time.Hour)
	turnID := submitDeliberate(t, h)
	for deadline := time.Now().Add(10 * time.Second); len(h.Adapters["author"].Calls()) < 3; {
		if time.Now().After(deadline) {
			t.Fatal("the integrator was never asked")
		}
		time.Sleep(2 * time.Millisecond)
	}
	h.Clock.Advance(6 * time.Minute)
	row := waitEnded(t, h, turnID)
	if row.TerminalState != engine.StateIncomplete || row.TerminalReason != "integration_failed:author" {
		t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
	}
}

const goodEnvelope = "=== SYNDIC ANSWER ===\nthe answer\n=== SYNDIC DISPOSITION ===\nadopted all"

// A malformed result is repaired once, by a request that carries the original
// messages and the malformed result, offers no tool and records the attempt
// it repairs; both requests carry the integration bound.
func TestDeliberateIntegrationRepaired(t *testing.T) {
	raw := "no markers here"
	h := enginetest.New(t, integrationRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(raw), enginetest.Reply(goodEnvelope)},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2")},
	})
	turnID := submitDeliberate(t, h)
	wantEnd(t, h, turnID, engine.StateIncomplete, "deliberate_phase_unsupported:review")
	calls := h.Adapters["author"].Calls()
	if len(calls) != 4 {
		t.Fatalf("author called %d times", len(calls))
	}
	orig, rep := calls[2].Request, calls[3].Request
	if len(rep.Tools) != 0 {
		t.Fatalf("repair offers %d tools", len(rep.Tools))
	}
	n := len(orig.Messages)
	if len(rep.Messages) != n+2 {
		t.Fatalf("repair has %d messages, original %d", len(rep.Messages), n)
	}
	for i, m := range orig.Messages {
		if rep.Messages[i].Role != m.Role || rep.Messages[i].Content != m.Content {
			t.Fatalf("message %d changed", i)
		}
	}
	if m := rep.Messages[n]; m.Role != "assistant" || m.Content != raw {
		t.Fatalf("malformed result message = %+v", m)
	}
	if m := rep.Messages[n+1]; m.Role != "user" || !strings.Contains(m.Content, "=== SYNDIC ANSWER ===") {
		t.Fatalf("repair instruction = %+v", m)
	}
	if orig.MaxOutputTokens != 6144 || rep.MaxOutputTokens != 6144 {
		t.Fatalf("bounds %d, %d", orig.MaxOutputTokens, rep.MaxOutputTokens)
	}
	atts := phaseAttempts(t, h, turnID, "author")
	if len(atts) != 2 || atts[0].RepairOf != nil || atts[1].RepairOf == nil || *atts[1].RepairOf != atts[0].ID {
		t.Fatalf("attempts = %+v", atts)
	}
	if atts[1].MaxOutputTokens == nil || *atts[1].MaxOutputTokens != 6144 {
		t.Fatalf("repair attempt bound = %v", atts[1].MaxOutputTokens)
	}
	items, _, _ := h.Store.DeliberationItems(turnID, "", 10)
	if len(items) != 5 {
		t.Fatalf("%d items", len(items))
	}
}

// A tool call in the repair reply is a failure, not a second repair.
func TestDeliberateIntegrationRepairToolCall(t *testing.T) {
	h := enginetest.New(t, integrationRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply("bad"), toolStep()},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2")},
	})
	turnID := submitDeliberate(t, h)
	wantEnd(t, h, turnID, engine.StateIncomplete, "integration_failed:author")
	if got := len(h.Adapters["author"].Calls()); got != 4 {
		t.Fatalf("author called %d times", got)
	}
}

// A second malformed result ends the turn integration_malformed:<id> with
// each raw result journaled whole and no candidate.
func TestDeliberateIntegrationMalformedTwice(t *testing.T) {
	h := enginetest.New(t, integrationRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply("first"), enginetest.Reply("second")},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2")},
	})
	turnID := submitDeliberate(t, h)
	wantEnd(t, h, turnID, engine.StateIncomplete, "integration_malformed:author")
	atts := phaseAttempts(t, h, turnID, "author")
	if len(atts) != 2 || atts[0].RawOutput == nil || !strings.Contains(*atts[0].RawOutput, "first") ||
		atts[1].RawOutput == nil || !strings.Contains(*atts[1].RawOutput, "second") {
		t.Fatalf("attempts = %+v", atts)
	}
	if got := len(h.Adapters["author"].Calls()); got != 4 {
		t.Fatalf("author called %d times", got)
	}
	items, _, _ := h.Store.DeliberationItems(turnID, "", 10)
	if len(items) != 4 {
		t.Fatalf("%d items; a disposition was recorded", len(items))
	}
}

// The repair runs no tool: the turn's tool calls, staged writes and observations
// are exactly what the original attempt left, which is nothing, and no change
// set is frozen, whether the repair succeeds or fails.
func TestDeliberateIntegrationRepairStagesNothing(t *testing.T) {
	for name, second := range map[string]fake.Step{"repaired": enginetest.Reply(goodEnvelope), "malformed": enginetest.Reply("still bad")} {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t, integrationRoster(""), map[string][]fake.Step{
				"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply("bad"), second},
				"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2")},
			})
			turnID := submitDeliberate(t, h)
			if row := waitEnded(t, h, turnID); row.TerminalState != engine.StateIncomplete {
				t.Fatalf("turn ended %q", row.TerminalState)
			}
			calls, err := h.Store.ToolCallsByTurn(turnID, "")
			if err != nil || len(calls) != 0 {
				t.Fatalf("tool calls = %v, %v", calls, err)
			}
			staged, err := h.Store.Staging(turnID)
			if err != nil || len(staged) != 0 {
				t.Fatalf("staging = %v, %v", staged, err)
			}
			obs, err := h.Store.Observations(turnID)
			if err != nil || len(obs) != 0 {
				t.Fatalf("observations = %v, %v", obs, err)
			}
			if cs, err := h.Store.ChangeSetForTurn(turnID); err == nil {
				t.Fatalf("change set frozen: %+v", cs)
			}
		})
	}
}
