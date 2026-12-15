package engine_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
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
// records, and an unknown name is preset_invalid with a manifest.
func TestDescribePresetBoundMembersMatchATurn(t *testing.T) {
	c := mcpCallHarness{roster: mcpTaintRoster("")}
	for _, name := range []string{"mcpsolo", "mcpreview"} {
		h, _ := c.start(t)
		reply := describePreset(t, h.Engine, name)
		submitted, err := h.Engine.Submit(toolReq("s-"+name, name, workspaceDir(t)))
		if err != nil {
			t.Fatal(err)
		}
		row, err := h.Store.GetTurn(submitted.TurnID)
		if err != nil {
			t.Fatal(err)
		}
		if row.Preset != reply.Name || row.Mode != reply.Mode {
			t.Fatalf("%s: turn records preset %q mode %q, reply %q %q", name, row.Preset, row.Mode, reply.Name, reply.Mode)
		}
		if (name == "mcpreview" && !reflect.DeepEqual(reply.RequiredReviewers, []string{"reviewer"})) || reply.MinReviewers != len(reply.RequiredReviewers) {
			t.Fatalf("%s: reviewers = %v, min %d", name, reply.RequiredReviewers, reply.MinReviewers)
		}
	}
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
