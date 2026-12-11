package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// plainCalls adds n ordinary author calls named tool0..tool(n-1) starting at seq.
func plainCalls(s State, from, n int) State {
	for i := from; i < from+n; i++ {
		s = authorCall(s, int64(1+2*i), fmt.Sprintf("p%02d", i), fmt.Sprintf("tool%02d", i))
	}
	return s
}

func cappedRig(t *testing.T) State {
	a := progressRig(t)
	s := a.state
	s.Status = nil
	return s
}

func capped(s State) []string { return cappedToolProgressLines(s, "t1", 80, true) }

func TestRunningTurnDrawsAtMostEightToolEntries(t *testing.T) {
	// case 16
	got := capped(plainCalls(cappedRig(t), 0, 8))
	if len(got) != 8 || strings.Contains(strings.Join(got, "\n"), "earlier") {
		t.Fatalf("eight entries:\n%s", strings.Join(got, "\n"))
	}
	// case 17
	got = capped(plainCalls(cappedRig(t), 0, 9))
	if len(got) != 9 || got[0] != "  1 earlier tool call not shown" || !strings.Contains(got[1], "tool01") || !strings.Contains(got[8], "tool08") {
		t.Fatalf("nine entries:\n%s", strings.Join(got, "\n"))
	}
	got = capped(plainCalls(cappedRig(t), 0, 30))
	if len(got) != 9 || got[0] != "  22 earlier tool calls not shown" || !strings.Contains(got[1], "tool22") {
		t.Fatalf("thirty entries:\n%s", strings.Join(got, "\n"))
	}
}

func TestEarlierToolCallsRowIsDimInColourAndOneRowWhenNarrow(t *testing.T) {
	s := plainCalls(cappedRig(t), 0, 12)
	lipgloss.SetColorProfile(termenv.TrueColor) // after the rig, which sets its own
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
	got := cappedToolProgressLines(s, "t1", 80, false)
	if !strings.Contains(got[0], "\x1b[") || strings.Contains(got[0], "\x1b[2m") {
		t.Errorf("dim colour, not Faint: %q", got[0])
	}
	if p := cappedToolProgressLines(s, "t1", 80, true); strings.Contains(p[0], "\x1b") {
		t.Errorf("plain row styled: %q", p[0])
	}
	narrow := cappedToolProgressLines(s, "t1", 10, true)
	if len(narrow) < 1 || strings.Contains(narrow[0], "\n") || narrow[1] == "" {
		t.Errorf("narrow: %q", narrow)
	}
	if !strings.HasPrefix(narrow[0], "  4 earl") && !strings.HasPrefix(narrow[0], "  4") {
		t.Errorf("narrow row: %q", narrow[0])
	}
}

func TestHiddenEntryStatusChangeChangesNothing(t *testing.T) {
	// case 18: the first of nine is running; its status changes while it stays an entry.
	s := cappedRig(t)
	s = applyEvidence(s, "t1", 1, wire.EventKindToolCallAccepted, evBody(map[string]any{
		"call_id": "p00", "attempt_id": "at1", "participant": "alice", "name": "tool00", "class": "none"}))
	s = plainCalls(s, 1, 8)
	before := capped(s)
	if len(before) != 9 || strings.Contains(strings.Join(before, "\n"), "tool00") {
		t.Fatalf("first drawn:\n%s", strings.Join(before, "\n"))
	}
	s = applyEvidence(s, "t1", 100, wire.EventKindToolResult, evBody(map[string]any{"call_id": "p00", "result_id": "rp00", "status": "executed", "byte_len": 9}))
	after := capped(s)
	if strings.Join(before, "\n") != strings.Join(after, "\n") {
		t.Errorf("rows changed:\n%v\n%v", before, after)
	}
}

func TestLastEntryStatusChangeReplacesItsRowsInPlace(t *testing.T) {
	// case 19
	s := plainCalls(cappedRig(t), 0, 8)
	s = applyEvidence(s, "t1", 50, wire.EventKindToolCallAccepted, evBody(map[string]any{
		"call_id": "p99", "attempt_id": "at1", "participant": "alice", "name": "tool99", "class": "none"}))
	before := capped(s)
	s = applyEvidence(s, "t1", 51, wire.EventKindToolResult, evBody(map[string]any{"call_id": "p99", "result_id": "rp99", "status": "executed", "byte_len": 9}))
	after := capped(s)
	if len(before) != len(after) || before[0] != after[0] {
		t.Fatalf("shape changed:\n%v\n%v", before, after)
	}
	for i := 1; i < len(before)-1; i++ {
		if before[i] != after[i] {
			t.Errorf("row %d changed", i)
		}
	}
	if before[len(before)-1] == after[len(after)-1] {
		t.Errorf("last row not replaced: %q", after[len(after)-1])
	}
}

func TestWrappedEntryCountsAsOne(t *testing.T) {
	// case 20
	s := plainCalls(cappedRig(t), 1, 7)
	s = authorCall(s, 1, "long", "t"+strings.Repeat("x", 170))
	got := capped(s)
	if len(got) < 10 || strings.Contains(strings.Join(got, "\n"), "earlier") {
		t.Fatalf("a wrapped entry is one of the eight:\n%s", strings.Join(got, "\n"))
	}
}

func TestCallsThatDrawNoRowAreNotCounted(t *testing.T) {
	// case 21: eight entries and two removed stagings
	s := cappedRig(t)
	s.Status = progressRig(t).state.Status
	s = authorCall(s, 1, "u1", "mcp_1_create_issue")
	s = authorCall(s, 3, "u2", "mcp_0_close_issue")
	s = unstageCall(s, 5, "x1", "e1")
	s = unstageCall(s, 7, "x2", "e2")
	s = plainCalls(s, 10, 6)
	// the two unstage_effect calls draw a line each: eight entries
	if n := len(toolEntryTexts(s, "t1")); n != 8 {
		t.Fatalf("entries %d", n)
	}
	got := capped(s)
	if strings.Contains(strings.Join(got, "\n"), "earlier") {
		t.Errorf("uncounted calls were counted:\n%s", strings.Join(got, "\n"))
	}
}

func unstageCall(s State, seq int64, id, target string) State {
	s = applyEvidence(s, "t1", seq, wire.EventKindToolCallAccepted, evBody(map[string]any{
		"call_id": id, "attempt_id": "at1", "participant": "alice", "name": "unstage_effect", "class": "none"}))
	s = applyEvidence(s, "t1", seq+1, wire.EventKindToolResult, evBody(map[string]any{"call_id": id, "result_id": "r" + id, "status": "executed"}))
	c := s.ToolCalls[id]
	c.Target = target
	s.ToolCalls[id] = c
	return s
}

func TestRunningItemKeepsOneItemAndCountsCappedRows(t *testing.T) {
	// case 5: ten one-row entries: progress row, earlier row, eight entries.
	s := plainCalls(cappedRig(t), 0, 10)
	items := answerItems(s, "t1", answerInput{plainMode: true, width: 80, content: NewContentCache()})
	n := 0
	for _, it := range items {
		if it.id == "progress" {
			n++
			if len(it.lines) != 10 {
				t.Errorf("progress item has %d rows: %v", len(it.lines), it.lines)
			}
		}
	}
	if n != 1 {
		t.Errorf("progress items: %d", n)
	}
}

func TestEntryLeavingBecauseAStagingIsUnstagedUpdatesTheCount(t *testing.T) {
	// case 18a, staged effect unstaged: the staging's line stops being drawn
	// when the unstage_effect call becomes executed; no call is added.
	for _, plain := range []int{7, 8} {
		s := cappedRig(t)
		s.Status = progressRig(t).state.Status
		s = authorCall(s, 1, "u1", "mcp_1_create_issue")
		s = plainCalls(s, 10, plain)
		s = applyEvidence(s, "t1", 5, wire.EventKindToolCallAccepted, evBody(map[string]any{
			"call_id": "x1", "attempt_id": "at1", "participant": "alice", "name": "unstage_effect", "class": "none"}))
		c := s.ToolCalls["x1"]
		c.Target = "e1"
		s.ToolCalls["x1"] = c
		total := plain + 2
		if n := len(toolEntryTexts(s, "t1")); n != total {
			t.Fatalf("first frame entries %d, want %d", n, total)
		}
		first := cappedToolProgressLines(s, "t1", 80, true)
		s = applyEvidence(s, "t1", 6, wire.EventKindToolResult, evBody(map[string]any{"call_id": "x1", "result_id": "rx1", "status": "executed"}))
		if n := len(toolEntryTexts(s, "t1")); n != total-1 {
			t.Fatalf("second frame entries %d, want %d", n, total-1)
		}
		second := cappedToolProgressLines(s, "t1", 80, true)
		if total == 9 && (first[0] != "  1 earlier tool call not shown" || len(second) != 8 || strings.Contains(strings.Join(second, "\n"), "earlier")) {
			t.Errorf("nine to eight:\n%v\n%v", first, second)
		}
		if total == 10 && (first[0] != "  2 earlier tool calls not shown" || second[0] != "  1 earlier tool call not shown" || len(second) != 9) {
			t.Errorf("ten to nine:\n%v\n%v", first, second)
		}
	}
}
