package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// plainCalls adds n ordinary author calls named tool0..tool(n-1) starting at seq.
func plainCalls(s State, from, n int) State {
	for i := from; i < from+n; i++ {
		s = authorCall(s, int64(1+2*i), fmt.Sprintf("p%02d", i), fmt.Sprintf("tool%02d", i))
	}
	return s
}

// stateRig is the progress rig's state, built without changing the colour
// profile a frame already set.
func stateRig(t *testing.T) State {
	t.Helper()
	prev := lipgloss.ColorProfile()
	a := progressRig(t)
	lipgloss.SetColorProfile(prev)
	return a.state
}

func cappedRig(t *testing.T) State {
	s := stateRig(t)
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
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor) // after the rig, which sets its own
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	got := cappedToolProgressLines(s, "t1", 80, false)
	if !strings.Contains(got[0], "\x1b[") || strings.Contains(got[0], "\x1b[2m") {
		t.Errorf("dim colour, not Faint: %q", got[0])
	}
	if p := cappedToolProgressLines(s, "t1", 80, true); strings.Contains(p[0], "\x1b") {
		t.Errorf("plain row styled: %q", p[0])
	}
	// cut at the right, not wrapped at a word: one row, the first width cells
	for width, want := range map[int]string{20: "  4 earlier tool cal", 10: "  4 earlie", 5: "  4 e"} {
		narrow := cappedToolProgressLines(s, "t1", width, true)
		if narrow[0] != want {
			t.Errorf("width %d: row %q, want %q", width, narrow[0], want)
		}
		if len(narrow) < 2 || strings.Contains(narrow[1], "earlier") {
			t.Errorf("width %d: rows after the omission row: %q", width, narrow[1:])
		}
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
	s.Status = stateRig(t).Status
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

// colourOn lays a out 80 by 24 with colour on: a colour-capable terminal and
// a true-colour profile, so the chat draws the running item styled.
func colourOn(t *testing.T, a *App) {
	t.Helper()
	a.width, a.height = 80, 24
	a.terminalCapabilities.Color = true
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	if a.plainMode() {
		t.Fatal("the frame is drawn in plain mode")
	}
}

// capApp is the progress rig laid out 80 by 24 with colour on, holding state s.
func capApp(t *testing.T, s State) *App {
	t.Helper()
	a := progressRig(t)
	colourOn(t, a)
	setState(a, s)
	return a
}

func TestEarlierToolCallsRowIsDimNotFaintInTheColourFrame(t *testing.T) {
	a := capApp(t, plainCalls(cappedRig(t), 0, 12))
	raw := a.View()
	var row string
	for _, l := range strings.Split(raw, "\n") {
		if strings.Contains(ansi.Strip(l), "4 earlier tool calls not shown") {
			row = l
		}
	}
	if row == "" {
		t.Fatalf("no omission row:\n%s", ansi.Strip(raw))
	}
	if strings.Contains(row, "\x1b[2m") || strings.Contains(row, ";2m") {
		t.Errorf("omission row uses Faint: %q", row)
	}
	want := lipgloss.NewStyle().Foreground(colourDim).Render("x")
	seq := want[:strings.Index(want, "x")]
	if seq == "" || !strings.Contains(row, seq) {
		t.Errorf("omission row lacks the dim colour %q: %q", seq, row)
	}
	if strings.Contains(ansi.Strip(raw), "tool03") || !strings.Contains(ansi.Strip(raw), "tool11") {
		t.Errorf("colour frame draws the wrong entries:\n%s", ansi.Strip(raw))
	}
}

func setState(a *App, s State) {
	a.state = s
	a.chatLaidOut, a.chatKeptValid = false, false
}

func capFrame(a *App) string { return ansi.Strip(a.View()) }

func countIn(frame, sub string) int { return strings.Count(frame, sub) }

func TestRunningTurnFrameDrawsTheLastEightEntries(t *testing.T) {
	// cases 16 and 17, by the frame the App draws
	a := capApp(t, plainCalls(cappedRig(t), 0, 8))
	f := capFrame(a)
	if countIn(f, "tool0") != 8 || strings.Contains(f, "earlier tool call") {
		t.Fatalf("eight entries:\n%s", f)
	}
	setState(a, plainCalls(cappedRig(t), 0, 9))
	f = capFrame(a)
	if countIn(f, "1 earlier tool call not shown") != 1 || strings.Contains(f, "tool00") || !strings.Contains(f, "tool01") || !strings.Contains(f, "tool08") {
		t.Fatalf("nine entries:\n%s", f)
	}
	if strings.Index(f, "earlier tool call") > strings.Index(f, "tool01") || strings.Index(f, "tool01") > strings.Index(f, "tool08") {
		t.Errorf("order:\n%s", f)
	}
	setState(a, plainCalls(cappedRig(t), 0, 30))
	f = capFrame(a)
	if !strings.Contains(f, "22 earlier tool calls not shown") || strings.Contains(f, "tool21") || !strings.Contains(f, "tool22") || !strings.Contains(f, "tool29") {
		t.Fatalf("thirty entries:\n%s", f)
	}
}

func TestHiddenEntryStatusChangeChangesNoRowOfTheFrame(t *testing.T) {
	// case 18: the first of nine is running, so hidden; it stays an entry
	s := cappedRig(t)
	s = applyEvidence(s, "t1", 1, wire.EventKindToolCallAccepted, evBody(map[string]any{
		"call_id": "p00", "attempt_id": "at1", "participant": "alice", "name": "tool00", "class": "none"}))
	s = plainCalls(s, 1, 8)
	a := capApp(t, s)
	before := a.View()
	if strings.Contains(ansi.Strip(before), "tool00") || !strings.Contains(ansi.Strip(before), "1 earlier tool call not shown") {
		t.Fatalf("first drawn:\n%s", before)
	}
	s = applyEvidence(s, "t1", 100, wire.EventKindToolResult, evBody(map[string]any{"call_id": "p00", "result_id": "rp00", "status": "executed", "byte_len": 9}))
	setState(a, s)
	if after := a.View(); after != before {
		t.Errorf("a row of the frame changed:\n%s\n%s", ansi.Strip(before), ansi.Strip(after))
	}
}

func TestLastEntryStatusChangeReplacesItsRowsInFrame(t *testing.T) {
	// case 19: nine entries, the ninth running then executed
	s := plainCalls(cappedRig(t), 0, 8)
	s = applyEvidence(s, "t1", 50, wire.EventKindToolCallAccepted, evBody(map[string]any{
		"call_id": "p99", "attempt_id": "at1", "participant": "alice", "name": "tool99", "class": "none"}))
	a := capApp(t, s)
	before := strings.Split(capFrame(a), "\n")
	setState(a, applyEvidence(s, "t1", 51, wire.EventKindToolResult, evBody(map[string]any{"call_id": "p99", "result_id": "rp99", "status": "executed", "byte_len": 9})))
	after := strings.Split(capFrame(a), "\n")
	if len(before) != len(after) {
		t.Fatalf("frame height changed")
	}
	changed := 0
	for i := range before {
		if before[i] != after[i] {
			changed++
			if !strings.Contains(after[i], "tool99") {
				t.Errorf("row %d changed but is not the ninth entry: %q", i, after[i])
			}
		}
	}
	if changed == 0 {
		t.Error("the ninth entry's row was not replaced")
	}
	for _, f := range [][]string{before, after} {
		if !strings.Contains(strings.Join(f, "\n"), "1 earlier tool call not shown") || strings.Contains(strings.Join(f, "\n"), "tool00") {
			t.Errorf("the eight drawn are not the same eight:\n%s", strings.Join(f, "\n"))
		}
	}
}

func TestWrappedEntryCountsAsOneInFrame(t *testing.T) {
	// case 20: at 80 columns the entry wraps to three rows
	s := plainCalls(cappedRig(t), 1, 7)
	s = authorCall(s, 1, "long", "t"+strings.Repeat("x", 170))
	if n := len(wrapProgress(toolEntryTexts(s, "t1")[0], 80)); n != 3 {
		t.Fatalf("the long entry wraps to %d rows", n)
	}
	f := capFrame(capApp(t, s))
	if strings.Contains(f, "earlier tool call") || !strings.Contains(f, "tool07") {
		t.Fatalf("a wrapped entry is one of the eight:\n%s", f)
	}
}

func TestCallsThatDrawNoRowAreNotCountedInFrame(t *testing.T) {
	// case 21: eight entries and two removed stagings
	s := cappedRig(t)
	s.Status = stateRig(t).Status
	s = authorCall(s, 1, "u1", "mcp_1_create_issue")
	s = authorCall(s, 3, "u2", "mcp_0_close_issue")
	s = unstageCall(s, 5, "x1", "e1")
	s = unstageCall(s, 7, "x2", "e2")
	s = plainCalls(s, 10, 6)
	if n := len(toolEntryTexts(s, "t1")); n != 8 {
		t.Fatalf("entries %d", n)
	}
	f := capFrame(capApp(t, s))
	if strings.Contains(f, "earlier tool call") || strings.Contains(f, "staged e") {
		t.Errorf("uncounted calls were counted or drawn:\n%s", f)
	}
}

func TestTranscriptTabShowsEveryCallOfTheNineEntryTurn(t *testing.T) {
	// case 22: unchanged, no omission row
	a := capApp(t, plainCalls(cappedRig(t), 0, 9))
	in := a.transcriptIn()
	in.items = []wire.TranscriptItem{{Ref: "attempt:at1"}}
	text := strings.Join(transcriptLines(a.state, "t1", in, 80), "\n")
	for i := 0; i < 9; i++ {
		if !strings.Contains(text, fmt.Sprintf("tool%02d", i)) {
			t.Errorf("tool%02d missing:\n%s", i, text)
		}
	}
	if strings.Contains(text, "earlier tool call") {
		t.Errorf("omission row in the transcript:\n%s", text)
	}
}

func unstageCall(s State, seq int64, id, target string) State {
	s = unstageAccepted(s, seq, id, target)
	return applyEvidence(s, "t1", seq+1, wire.EventKindToolResult, evBody(map[string]any{"call_id": id, "result_id": "r" + id, "status": "executed"}))
}

// unstageAccepted is an unstage_effect call that has not yet been answered.
func unstageAccepted(s State, seq int64, id, target string) State {
	s = applyEvidence(s, "t1", seq, wire.EventKindToolCallAccepted, evBody(map[string]any{
		"call_id": id, "attempt_id": "at1", "participant": "alice", "name": "unstage_effect", "class": "none"}))
	c := s.ToolCalls[id]
	c.Target = target
	s.ToolCalls[id] = c
	return s
}

// readAccepted is a provider read whose tool call is not yet answered, with the
// MCP call that shows it, as the engine journals it.
func readAccepted(s State, seq int64, id string) State {
	s = applyEvidence(s, "t1", seq, wire.EventKindToolCallAccepted, evBody(map[string]any{
		"call_id": id, "attempt_id": "at1", "participant": "alice", "name": "mcp_2_search", "class": "none"}))
	s = applyEvidence(s, "t1", seq+1, wire.EventKindMCPCall, evBody(map[string]any{
		"call_id": "m" + id, "attempt_id": "at1", "participant": "alice", "server": "tracker", "tool": "search", "referee_decision": "allow"}))
	return applyEvidence(s, "t1", seq+2, wire.EventKindMCPResult, evBody(map[string]any{"call_id": "m" + id, "state": "result", "byte_len": 9}))
}

func TestEntryLeavesAndTheCountFollows(t *testing.T) {
	// case 18a, four fixtures: nine to eight and ten to nine, each with a
	// provider read whose line stops being drawn and with a staged effect
	// unstaged. No call is added between the two frames; the call that leaves
	// is among the last eight.
	type fixture struct {
		name   string
		build  func(s State, plain int) State // the first frame, with plain ordinary calls first
		finish func(s State) State            // what turns the first frame into the second
	}
	unstage := fixture{"unstaged effect",
		func(s State, plain int) State {
			s = plainCalls(s, 0, plain/2)
			s = authorCall(s, 500, "u1", "mcp_1_create_issue")
			s = plainCalls(s, plain, plain-plain/2)
			return unstageAccepted(s, 900, "x1", "e1")
		},
		func(s State) State {
			return applyEvidence(s, "t1", 901, wire.EventKindToolResult, evBody(map[string]any{"call_id": "x1", "result_id": "rx1", "status": "executed"}))
		}}
	read := fixture{"provider read",
		func(s State, plain int) State {
			s = plainCalls(s, 0, plain)
			return readAccepted(s, 900, "r1")
		},
		func(s State) State {
			return applyEvidence(s, "t1", 904, wire.EventKindToolResult, evBody(map[string]any{"call_id": "r1", "result_id": "rr1", "status": "executed", "byte_len": 9}))
		}}
	for _, fx := range []fixture{unstage, read} {
		// the plain calls plus the two calls of the fixture make the total
		for _, total := range []int{9, 10} {
			t.Run(fmt.Sprintf("%s/%d", fx.name, total), func(t *testing.T) {
				base := cappedRig(t)
				base.Status = stateRig(t).Status
				s := fx.build(base, total-2)
				if n := len(toolEntryTexts(s, "t1")); n != total {
					t.Fatalf("first frame has %d entries, want %d", n, total)
				}
				a := capApp(t, s)
				first := capFrame(a)
				hidden := total - 8
				if want := fmt.Sprintf("%d earlier tool call", hidden); !strings.Contains(first, want) {
					t.Fatalf("first frame lacks %q:\n%s", want, first)
				}
				setState(a, fx.finish(s))
				if n := len(toolEntryTexts(a.state, "t1")); n != total-1 {
					t.Fatalf("second frame has %d entries, want %d", n, total-1)
				}
				second := capFrame(a)
				rows := cappedToolProgressLines(a.state, "t1", 80, true)
				if total == 9 {
					if strings.Contains(second, "earlier tool call") || len(rows) != 8 {
						t.Errorf("nine to eight:\n%s", second)
					}
					// every remaining entry is drawn, by name
					for _, name := range toolEntryTexts(a.state, "t1") {
						if !strings.Contains(second, strings.TrimSpace(name)) {
							t.Errorf("entry %q not drawn:\n%s", name, second)
						}
					}
				} else {
					// exactly the last eight of the nine, in order
					entries := toolEntryTexts(a.state, "t1")
					if len(entries) != 9 {
						t.Fatalf("entries %d", len(entries))
					}
					last := -1
					for i, name := range entries {
						at := strings.Index(second, strings.TrimSpace(name))
						if i == 0 {
							if at >= 0 {
								t.Errorf("first entry %q drawn:\n%s", name, second)
							}
							continue
						}
						if at < 0 || at < last {
							t.Errorf("entry %d %q missing or out of order:\n%s", i, name, second)
						}
						last = at
					}
					if !strings.Contains(second, "  1 earlier tool call not shown") || strings.Contains(second, "2 earlier") || len(rows) != 9 {
						t.Errorf("ten to nine:\n%s", second)
					}
					if !strings.Contains(first, "2 earlier tool calls not shown") {
						t.Errorf("first frame of ten:\n%s", first)
					}
				}
			})
		}
	}
}

// chatItemApp is a chat laid out 80 by 24 with colour on, with an earlier
// tall turn above the running turn t1.
func chatItemApp(t *testing.T) *App {
	t.Helper()
	a := progressRig(t)
	colourOn(t, a)
	a.workDir, a.conversationID, a.convTurns = "/ws", "0123456789abcdef", 2
	a.state.Scope = nil
	a.state.Status = nil
	addTurn(a, "t0", 0, "approved", "earlier", numbered("ans line", 30))
	if h := a.answerHeight(); h >= 30 {
		t.Fatalf("answer height = %d, the earlier turn fills it", h)
	}
	return a
}

// longCalls is plainCalls with names that wrap to three rows at 80 columns,
// so the item is taller than the chat.
func longCalls(s State, from, n int) State {
	for i := from; i < from+n; i++ {
		s = authorCall(s, int64(1+2*i), fmt.Sprintf("p%02d", i), fmt.Sprintf("tool%02d%s", i, strings.Repeat("x", 170)))
	}
	return s
}

func progressItemRows(a *App) (first, last int, rows []FollowRow) {
	_, rows, _, _ = chatRows(a.state, a.chatIn())
	first, last = -1, -1
	for i, r := range rows {
		if r.Item == "t1/progress" {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	return
}

func TestTenOneRowEntriesCountTenNewLines(t *testing.T) {
	// case 5: the seen mark is before the progress row, the turn having
	// arrived while the chat was scrolled up; with ten one-row entries the
	// item is ten rows and the new-lines count holds every one of them
	a := chatItemApp(t)
	running := a.state.Turns["t1"]
	delete(a.state.Turns, "t1")
	a.layoutChat()
	a.moveChat(func(f *Follow) { f.Home() })
	if l := a.layoutChat(); l.bottom || l.count != 0 {
		t.Fatalf("before the turn: bottom %t, count %d", l.bottom, l.count)
	}
	a.state.Turns["t1"] = running
	setState(a, plainCalls(a.state, 0, 10))
	_, rows, _, _ := chatRows(a.state, a.chatIn())
	var item, turn int
	for _, r := range rows {
		if r.Item == "t1/progress" {
			item++
		}
		if strings.HasPrefix(r.Item, "t1/") {
			turn++
		}
	}
	if item != 10 {
		t.Fatalf("the item has %d rows, want the progress row, the omission row and eight entries", item)
	}
	l := a.layoutChat()
	if l.bottom || l.count != turn {
		t.Fatalf("count %d (bottom %t), want the %d rows of the turn, ten of them the item's", l.count, l.bottom, turn)
	}
	if want := fmt.Sprintf("↓ %d new lines", l.count); !strings.Contains(conversationLine(a), want) {
		t.Errorf("conversation line %q lacks %q", conversationLine(a), want)
	}
}

func TestAnchorAndSeenMarkInTheItemResolveAfterEntriesChange(t *testing.T) {
	inItem := func(t *testing.T, a *App, what string) FollowRow {
		t.Helper()
		l := a.layoutChat()
		_, rows, _, _ := chatRows(a.state, a.chatIn())
		if l.bottom || l.first >= len(rows) || rows[l.first].Item != "t1/progress" {
			t.Fatalf("%s: first row %d (bottom %t) is not a row of the progress item", what, l.first, l.bottom)
		}
		if seen := len(rows) - 1 - l.count; seen < 0 || rows[seen].Item != "t1/progress" {
			t.Fatalf("%s: the seen mark resolves to row %d, outside the item", what, seen)
		}
		return rows[l.first]
	}
	away := func(t *testing.T, build func(a *App) State) *App {
		a := chatItemApp(t)
		setState(a, build(a))
		a.layoutChat()
		a.moveChat(func(f *Follow) { f.Home() })
		a.layoutChat()
		f, _, _ := progressItemRows(a)
		a.moveChat(func(fl *Follow) { fl.Scroll(f + 2) }) // the first shown row is the third of the item
		return a
	}
	// 9 not shown becomes 10: the omission row gains a digit, the item's rows stay
	a := away(t, func(a *App) State { return longCalls(a.state, 0, 17) })
	r := inItem(t, a, "before")
	if r.Char == 0 {
		t.Fatalf("the anchor is at the start of the item: %+v", r)
	}
	setState(a, longCalls(a.state, 17, 1))
	if got := inItem(t, a, "9 to 10 not shown"); got.Char > r.Char+1 || r.Char > got.End {
		t.Errorf("anchor, in characters, does not hold its place across the digit: %+v to %+v", r, got)
	}
	// entries leave: an unstaged effect among the last eight stops drawing
	a = away(t, func(a *App) State {
		a.state.Status = stateRig(t).Status
		s := authorCall(longCalls(a.state, 0, 4), 500, "u1", "mcp_1_create_issue")
		return unstageAccepted(longCalls(s, 10, 4), 900, "x1", "e1")
	})
	s := a.state
	inItem(t, a, "ten entries")
	setState(a, applyEvidence(s, "t1", 901, wire.EventKindToolResult, evBody(map[string]any{"call_id": "x1", "result_id": "rx1", "status": "executed"})))
	inItem(t, a, "an entry left")
}
