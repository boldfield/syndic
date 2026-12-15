package engine_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

func describePreset(t *testing.T, e *engine.Engine, name string) wire.PresetReply {
	t.Helper()
	reply, err := e.DescribePreset(name)
	if err != nil {
		t.Fatalf("DescribePreset(%q): %v", name, err)
	}
	return reply
}

// A preset granting a tool of an MCP server lists the tool under its own name
// and no read; file_holding is empty, and once another turn's call marks the
// server's destination it names the server, every other member unchanged
// (v24 delta, section 4; section 6, case 24).
func TestDescribePresetFileHoldingGrowsAndNothingElseMoves(t *testing.T) {
	h, _ := mcpCallHarness{roster: mcpTaintRoster("")}.start(t)

	before := describePreset(t, h.Engine, "mcpsolo")
	if !reflect.DeepEqual(before.Tools, []string{"mcp:docs"}) || before.ReviewerTools == nil || len(before.ReviewerTools) != 0 {
		t.Fatalf("grants = %v and %v, want [mcp:docs] and an empty list with no read", before.Tools, before.ReviewerTools)
	}
	if before.FileHolding == nil || len(before.FileHolding) != 0 {
		t.Fatalf("file_holding = %#v, want an empty list", before.FileHolding)
	}
	if before.Name != "mcpsolo" || before.ManifestHash == "" || before.Mode != "solo" || before.Author != "author" {
		t.Fatalf("reply = %+v", before)
	}

	if err := h.Engine.MarkMCPWorkspaceStart("docs", ""); err != nil {
		t.Fatal(err)
	}
	after := describePreset(t, h.Engine, "mcpsolo")
	if !reflect.DeepEqual(after.FileHolding, []string{"docs"}) {
		t.Fatalf("file_holding after the mark = %v, want [docs]", after.FileHolding)
	}
	after.FileHolding = before.FileHolding
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("a mark changed more than file_holding:\n%+v\n%+v", before, after)
	}
}

// Every member but file_holding equals what a turn submitted under the name
// records: its participants (the attempts' and verdicts' participants), the
// tools its requests were offered, its manifest (hello's hash) and its preset
// and mode. Each preset of the roster is read, a deliberate one included, and
// two presets of one roster differ with one manifest_hash.
func TestDescribePresetBoundMembersMatchATurn(t *testing.T) {
	scripts := map[string]map[string][]fake.Step{
		"solo":   {"author": {enginetest.Reply("a1")}},
		"review": {"author": {enginetest.Reply("a1")}, "reviewer": {approveStep()}},
		"deliberate": {
			"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope)},
			"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
		},
	}
	replies := map[string]wire.PresetReply{}
	for _, name := range []string{"solo", "review", "deliberate"} {
		h := enginetest.New(t, deliberateToolRoster("5"), scripts[name])
		reply := describePreset(t, h.Engine, name)
		replies[name] = reply
		if hello := h.Engine.Hello(); hello.ManifestHash == nil || *hello.ManifestHash != reply.ManifestHash {
			t.Fatalf("%s: manifest_hash %q, hello's %v", name, reply.ManifestHash, hello.ManifestHash)
		}
		submitted, err := h.Engine.Submit(toolReq("s-"+name, name, workspaceDir(t)))
		if err != nil {
			t.Fatal(err)
		}
		row := waitEnded(t, h, submitted.TurnID)
		// The journal files a deliberate turn's mode as review.
		wantMode := reply.Mode
		if wantMode == "deliberate" {
			wantMode = "review"
		}
		if row.Preset != reply.Name || row.Mode != wantMode {
			t.Fatalf("%s: turn records preset %q mode %q, reply %q %q", name, row.Preset, row.Mode, reply.Name, reply.Mode)
		}

		// Participants: the turn's attempts and verdicts name exactly the
		// reply's author or proposers and integrator, and its required reviewers.
		wantAll := map[string]bool{}
		wantAuthoring := reply.Author
		if reply.Mode == "deliberate" {
			wantAuthoring = reply.Integrator
			for _, id := range reply.Proposers {
				wantAll[id] = true
			}
		} else {
			wantAll[reply.Author] = true
		}
		wantAll[wantAuthoring] = true
		for _, id := range reply.RequiredReviewers {
			wantAll[id] = true
		}
		attempts, err := h.Store.ListAttempts(submitted.TurnID)
		if err != nil {
			t.Fatal(err)
		}
		gotAll, gotAuthoring := map[string]bool{}, map[string]bool{}
		for _, a := range attempts {
			gotAll[a.Participant] = true
			if a.Phase == "author" {
				gotAuthoring[a.Participant] = true
			}
		}
		if !reflect.DeepEqual(gotAll, wantAll) || !reflect.DeepEqual(gotAuthoring, map[string]bool{wantAuthoring: true}) {
			t.Fatalf("%s: the turn ran %v (authoring %v), the reply says %v (authoring %q)", name, gotAll, gotAuthoring, wantAll, wantAuthoring)
		}
		verdicts := map[string]bool{}
		for _, v := range verdictRows(t, h, submitted.TurnID) {
			for _, a := range attempts {
				if a.ID == v.AttemptID {
					verdicts[a.Participant] = true
				}
			}
		}
		if len(verdicts) != len(reply.RequiredReviewers) || reply.MinReviewers != len(reply.RequiredReviewers) {
			t.Fatalf("%s: verdicts from %v, required %v, min_reviewers %d", name, verdicts, reply.RequiredReviewers, reply.MinReviewers)
		}
		for _, id := range reply.RequiredReviewers {
			if !verdicts[id] {
				t.Fatalf("%s: no verdict from required reviewer %s", name, id)
			}
		}

		// Grants: what each request was offered follows tools for the
		// authoring phase and reviewer_tools for the rest.
		for id, calls := range h.Adapters {
			for _, c := range calls.Calls() {
				grants := reply.ReviewerTools
				if c.Request.Envelope.Phase == "author" {
					grants = reply.Tools
				}
				if hasTool(c.Request, tools.NameReadFile) != slices.Contains(grants, "read") {
					t.Fatalf("%s: %s's %s request offered %q, grants %v", name, id, c.Request.Envelope.Phase, defNames(c.Request), grants)
				}
			}
		}
		if name == "deliberate" && (!slices.Equal(reply.Tools, []string{"read", "write"}) || !slices.Equal(reply.ReviewerTools, []string{"read"})) {
			t.Fatalf("deliberate grants = %v and %v", reply.Tools, reply.ReviewerTools)
		}
		if reply.NetworkAllow == nil {
			t.Fatalf("%s: network_allow is null", name)
		}
	}
	if !slices.Equal(replies["deliberate"].Proposers, []string{"author", "reviewer"}) || replies["deliberate"].Integrator != "author" ||
		replies["deliberate"].Author != "" || !slices.Equal(replies["deliberate"].RequiredReviewers, []string{"reviewer"}) {
		t.Fatalf("deliberate reply = %+v", replies["deliberate"])
	}
	one := enginetest.New(t, deliberateToolRoster("5"), nil)
	solo, review := describePreset(t, one.Engine, "solo"), describePreset(t, one.Engine, "review")
	if solo.ManifestHash != review.ManifestHash || reflect.DeepEqual(solo, review) {
		t.Fatal("two presets of one roster must differ with one manifest_hash")
	}
	c := mcpCallHarness{roster: mcpTaintRoster("")}
	h, _ := c.start(t)
	_, err := h.Engine.DescribePreset("nope")
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.ErrorCodePresetInvalid {
		t.Fatalf("an unknown name = %v, want preset_invalid", err)
	}
	if _, err := h.Engine.DescribePreset("line\nbreak"); !errors.As(err, &we) || we.Code != wire.ErrorCodePresetInvalid {
		t.Fatalf("line\\nbreak = %v, want preset_invalid", err)
	}
}
