package engine_test

import (
	"encoding/json"
	"reflect"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of the lines of section 6 of
// docs/design/v24-delta-forks-and-submissions.md that FS-13 owns:
// require_manifest_hash and configuration_changed (cases 24 in part, 25, 26).

func manifestOf(t *testing.T, h *enginetest.Harness) string {
	t.Helper()
	hello := h.Engine.Hello()
	if hello.ManifestHash == nil || *hello.ManifestHash == "" {
		t.Fatal("the run has no manifest_hash")
	}
	return *hello.ManifestHash
}

func wantConfigurationChanged(t *testing.T, err error, current string) {
	t.Helper()
	we := wantRefusal(t, err, wire.ErrorCodeConfigChanged)
	if we.ManifestHash == nil || *we.ManifestHash != current {
		t.Fatalf("configuration_changed names %v, want the current hash %s", we.ManifestHash, current)
	}
}

func dispatchCount(h *enginetest.Harness) int {
	n := 0
	for _, a := range h.Adapters {
		n += len(a.Calls())
	}
	return n
}

// Case 25: a matching hash is admitted as without it; another value is
// refused naming the current hash with no turn, conversation, event or
// dispatch; a replay with the same member returns the stored reply and with
// another value, none or a changed one is submission_conflict.
func TestRequireManifestHashAdmitsRefusesAndReplays(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
	current := manifestOf(t, h)

	counts, calls := tableCounts(t, h), dispatchCount(h)
	for _, wrong := range []string{"sha256:other", "x"} {
		req := soloIn("w1", "q", nil)
		req.RequireManifestHash = strRef(wrong)
		_, err := h.Engine.Submit(req)
		wantConfigurationChanged(t, err, current)
	}
	wantUnchanged(t, h, counts)
	wantNoSubmission(t, h, "w1")
	if dispatchCount(h) != calls {
		t.Fatal("a refused submit dispatched")
	}

	req := soloIn("m1", "q", nil)
	req.RequireManifestHash = strRef(current)
	first := submitSolo(t, h, req)
	waitEnded(t, h, first.TurnID)
	row, err := h.Store.GetTurn(first.TurnID)
	if err != nil || row.Preset != "solo" {
		t.Fatalf("admitted turn = %+v, %v", row, err)
	}

	again, err := h.Engine.Submit(req)
	if err != nil || !reflect.DeepEqual(again, first) {
		t.Fatalf("replay = %+v, %v; want %+v", again, err, first)
	}
	changed := req
	changed.RequireManifestHash = strRef("x")
	removed := req
	removed.RequireManifestHash = nil
	for name, r := range map[string]wire.SubmitRequest{"changed": changed, "removed": removed} {
		_, err := h.Engine.Submit(r)
		if we := wantRefusal(t, err, wire.ErrorCodeSubmissionConflict); we.TurnID == nil || *we.TurnID != first.TurnID {
			t.Fatalf("%s: conflict = %+v", name, we)
		}
	}

	// Added to a replay of a submit made without it.
	plain := soloIn("m2", "q2", nil)
	second := submitSolo(t, h, plain)
	waitEnded(t, h, second.TurnID)
	plain.RequireManifestHash = strRef(current)
	_, err = h.Engine.Submit(plain)
	_ = wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
}

// A request without the member hashes as before, and one with it does not.
func TestRequireManifestHashIsInTheRequestIdentity(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1"))
	req := soloIn("i1", "q", nil)
	first := submitSolo(t, h, req)
	row, err := h.Store.GetTurn(first.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	with := req
	with.RequireManifestHash = strRef(manifestOf(t, h))
	// The member changes the identity; its absence leaves the stored hash valid.
	if _, err := h.Engine.Submit(req); err != nil {
		t.Fatalf("replay without the member: %v", err)
	}
	_, err = h.Engine.Submit(with)
	_ = wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
	if row.SubmissionHash == "" {
		t.Fatal("no stored hash")
	}
}

// Carried from review: a submit without the member replays against a hash
// stored before this task, with the four-member legacy fallback included;
// adding the member to a replay of such a row is submission_conflict, whether
// the stored hash is the legacy four-member one or the full one.
func TestRequireManifestHashAgainstLegacyHashedRows(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
	current := manifestOf(t, h)

	req := soloIn("s1", "q1", nil)
	first := submitSolo(t, h, req)
	legacy, err := engine.LegacySubmissionHash(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.DB.Conn().Exec(`UPDATE turns SET submission_hash = ? WHERE id = ?`, legacy, first.TurnID); err != nil {
		t.Fatal(err)
	}
	again, err := h.Engine.Submit(req)
	if err != nil || again.TurnID != first.TurnID {
		t.Fatalf("legacy replay without the member = %+v, %v", again, err)
	}
	with := req
	with.RequireManifestHash = strRef(current)
	_, err = h.Engine.Submit(with)
	_ = wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
	with.RequireManifestHash = strRef("x")
	_, err = h.Engine.Submit(with)
	_ = wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)

	// Deduplication comes before the condition: a wrong value on a replay is
	// a conflict, not configuration_changed.
	stored := soloIn("s2", "q2", nil)
	stored.RequireManifestHash = strRef(current)
	second := submitSolo(t, h, stored)
	waitEnded(t, h, second.TurnID)
	stored.RequireManifestHash = strRef("x")
	_, err = h.Engine.Submit(stored)
	_ = wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
}

// Of 24: two presets of one roster give different replies with one
// manifest_hash, and a submit naming the second with that hash required is
// admitted and runs under the second.
func TestRequireManifestHashRunsUnderTheSecondPreset(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
		"author": {enginetest.Reply("a1")}, "reviewer": {approveStep()},
	})
	solo, review := describePreset(t, h.Engine, "solo"), describePreset(t, h.Engine, "review")
	if solo.ManifestHash != review.ManifestHash || reflect.DeepEqual(solo, review) {
		t.Fatalf("replies: %+v and %+v", solo, review)
	}
	req := wire.SubmitRequest{SubmissionID: "p2", Input: "q", Preset: strRef("review"), RequireManifestHash: strRef(review.ManifestHash)}
	reply := submitReply(t, h, req)
	row := waitEnded(t, h, reply.TurnID)
	if reply.Preset != "review" || row.Preset != "review" {
		t.Fatalf("ran under %q / %q, want review", reply.Preset, row.Preset)
	}
}

// Of 24, last sentence: a submit under the preset granting an MCP tool and no
// read passes the condition and is admitted while the server holds no file;
// once another turn's start of that server's instance marks its destination
// (the call path cmd/syndicd binds), the same submit with the same hash passes
// the condition and is refused egress, where a participant is on an endpoint
// v5's rule does not accept.
func TestRequireManifestHashPassesThenEgressRefuses(t *testing.T) {
	roster := egressRoster(t) + `
[mcp.docs]
transport = "stdio"
command = "docs-server"
args = ["--serve"]
[mcp.docs.tools]
alpha = "read"

[presets.mcpreview2]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
reviewer_tools = ["mcp:docs"]
`
	h := newEgressHarness(t, roster, map[string][]fake.Step{"author": {enginetest.Reply("a1")}, "reviewer": {approveStep()}})
	before := describePreset(t, h.Engine, "mcpreview2")
	if !reflect.DeepEqual(before.ReviewerTools, []string{"mcp:docs"}) || len(before.Tools) != 0 {
		t.Fatalf("grants = %v and %v, want the tool under its own name and no read", before.Tools, before.ReviewerTools)
	}
	if len(before.FileHolding) != 0 {
		t.Fatalf("file_holding before the mark = %v", before.FileHolding)
	}
	control := submitReply(t, h, wire.SubmitRequest{SubmissionID: "e0", Input: "q", Preset: strRef("mcpreview2"), RequireManifestHash: strRef(before.ManifestHash)})
	waitEnded(t, h, control.TurnID)

	if _, _, err := mcpWorkspaceStart(t, h, true, nil); err != nil {
		t.Fatal(err)
	}
	after := describePreset(t, h.Engine, "mcpreview2")
	if after.ManifestHash != before.ManifestHash || len(after.FileHolding) != 1 {
		t.Fatalf("before %+v, after %+v", before, after)
	}
	counts := tableCounts(t, h)
	_, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "e1", Input: "q", Preset: strRef("mcpreview2"), RequireManifestHash: strRef(before.ManifestHash)})
	_ = wantRefusal(t, err, wire.ErrorCodeEgress)
	wantUnchanged(t, h, counts)
}

// Of 26: a closed id with a wrong hash is submission_closed; a wrong hash
// while a turn is open is configuration_changed, not busy; the same two for a
// retry; an id that passes the condition is still busy.
func TestRequireManifestHashOrderAgainstClosedAndBusy(t *testing.T) {
	h := closedHarness(t)
	current := manifestOf(t, h)
	open := submitReply(t, h, wire.SubmitRequest{SubmissionID: "o", Input: "q"})
	if _, err := h.Engine.CloseSubmission("c"); err != nil {
		t.Fatal(err)
	}
	for _, req := range []wire.SubmitRequest{
		{SubmissionID: "c", Input: "q", RequireManifestHash: strRef("wrong")},
		{SubmissionID: "c", RetryOf: open.TurnID, RequireManifestHash: strRef("wrong")},
		{SubmissionID: "c", RetryOf: "no-such-turn", RequireManifestHash: strRef("wrong")},
	} {
		_, err := h.Engine.Submit(req)
		_ = wantRefusal(t, err, wire.ErrorCodeSubmissionClosed)
	}
	for _, req := range []wire.SubmitRequest{
		{SubmissionID: "n1", Input: "q", RequireManifestHash: strRef("wrong")},
		{SubmissionID: "n2", RetryOf: open.TurnID, RequireManifestHash: strRef("wrong")},
		{SubmissionID: "n3", RetryOf: "no-such-turn", RequireManifestHash: strRef("wrong")},
	} {
		_, err := h.Engine.Submit(req)
		wantConfigurationChanged(t, err, current)
	}
	for _, req := range []wire.SubmitRequest{
		{SubmissionID: "n4", Input: "q", RequireManifestHash: strRef(current)},
		{SubmissionID: "n5", RetryOf: open.TurnID, RequireManifestHash: strRef(current)},
	} {
		_, err := h.Engine.Submit(req)
		_ = wantRefusal(t, err, wire.ErrorCodeBusy)
	}
}

// Of 26: a submit while the engine is probing is probing whatever its id and
// hash.
func TestRequireManifestHashWhileProbingIsProbing(t *testing.T) {
	var turnID string
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	if err := env.store.Tx(func(tx *journal.Tx) error {
		if _, err := tx.CloseSubmission("x", env.clock.Now()); err != nil {
			return err
		}
		runID, _, err := tx.CreateRun(json.RawMessage(`{}`))
		if err != nil {
			return err
		}
		turnID, err = tx.CreateTurn(runID, "review", nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// An id already admitted, to be replayed while probing: the probing test
	// comes before deduplication (section 1).
	if _, err := env.db.Conn().Exec(`UPDATE turns SET submission_id = ? WHERE id = ?`, "admitted-early", turnID); err != nil {
		t.Fatal(err)
	}
	eng := env.newEngine(nil)
	var once sync.Once
	var ran bool
	var errs []error
	env.spies["author"].onProbe = func(string) {
		once.Do(func() {
			ran = true
			for _, id := range []string{"x", "never-closed", "admitted-early"} {
				for _, hash := range []string{"wrong", ""} {
					_, err := eng.Submit(wire.SubmitRequest{SubmissionID: id, Input: "q", RequireManifestHash: strRef(hash)})
					errs = append(errs, err)
				}
				_, err := eng.Submit(wire.SubmitRequest{SubmissionID: id, RetryOf: "t", RequireManifestHash: strRef("wrong")})
				errs = append(errs, err)
			}
		})
	}
	if err := eng.Start(); err != nil {
		t.Fatal(err)
	}
	if !ran {
		t.Fatal("the probe hook never ran")
	}
	for _, err := range errs {
		_ = wantRefusal(t, err, wire.ErrorCodeProbing)
	}
}

// A member present with the empty string is present: it differs from the
// run's manifest_hash and is refused, and it is part of the request identity
// (v24 delta, section 4).
func TestRequireManifestHashExplicitEmptyIsPresent(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1"))
	current := manifestOf(t, h)

	counts, calls := tableCounts(t, h), dispatchCount(h)
	req := soloIn("e0", "q", nil)
	req.RequireManifestHash = strRef("")
	_, err := h.Engine.Submit(req)
	wantConfigurationChanged(t, err, current)
	wantUnchanged(t, h, counts)
	wantNoSubmission(t, h, "e0")
	if dispatchCount(h) != calls {
		t.Fatal("a refused submit dispatched")
	}

	// Added as empty to a replay of a submit made without it.
	plain := soloIn("e1", "q", nil)
	first := submitSolo(t, h, plain)
	waitEnded(t, h, first.TurnID)
	plain.RequireManifestHash = strRef("")
	_, err = h.Engine.Submit(plain)
	_ = wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
}
