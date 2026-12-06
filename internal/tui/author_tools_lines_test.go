package tui

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/boldfield/syndic/internal/wire"
)

func reasons(pairs ...string) []wire.AuthorToolReason {
	out := []wire.AuthorToolReason{}
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, wire.AuthorToolReason{Name: pairs[i], Reason: pairs[i+1]})
	}
	return out
}

func accountOf(turn, line string, withheld, withdrawn []wire.AuthorToolReason) wire.AuthorTools {
	return wire.AuthorTools{TurnID: turn, Participant: "argon", Line: line, Offered: []wire.AuthorToolOffered{}, Withdrawn: withdrawn, Withheld: withheld}
}

func setAccount(a *App, at wire.AuthorTools) {
	ti := a.state.Turns[at.TurnID]
	ti.AuthorTools = &at
	a.state.Turns[at.TurnID] = ti
	a.chatLaidOut, a.chatKeptValid = false, false
}

func TestAuthorToolsLineTexts(t *testing.T) {
	asciiProfile(t)
	for _, c := range []struct {
		name string
		at   wire.AuthorTools
		want []string
	}{
		{"one reason", accountOf("t1", "withheld", reasons("web_fetch", "referee_budget_unknown"), nil),
			[]string{"  withheld from argon: web_fetch (referee_budget_unknown)"}},
		{"two reasons", accountOf("t1", "withheld", reasons("web_search", "no_search_provider", "web_fetch", "referee_budget_unknown"), nil),
			[]string{"  withheld from argon: web_search (no_search_provider); web_fetch (referee_budget_unknown)"}},
		{"several names under one reason", accountOf("t1", "withheld", reasons("web_search", "no_workspace", "read_file", "no_workspace", "fs/read", "no_workspace", "bash", "containment_unverified"), nil),
			[]string{"  withheld from argon: bash (containment_unverified); fs/read, read_file, web_search (no_workspace)"}},
		{"nothing withheld", accountOf("t1", "nothing_withheld", nil, nil), []string{"  nothing withheld from argon"}},
		{"withdrawn after withheld", accountOf("t1", "withheld", reasons("web_fetch", "referee_unprobed"), reasons("bash", "self_test_failed")),
			[]string{"  withheld from argon: web_fetch (referee_unprobed)", "  withdrawn from argon: bash (self_test_failed)"}},
		{"withdrawn whatever line is", accountOf("t1", "none", nil, reasons("bash", "containment_unverified")),
			[]string{"  withdrawn from argon: bash (containment_unverified)"}},
		{"none draws nothing", accountOf("t1", "none", reasons("web_fetch", "referee_unprobed"), nil), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := chatApp(t)
			addTurn(a, "t1", 1, "approved", "q", "answer")
			setAccount(a, c.at)
			// A line that wraps takes several rows; each line begins with its own word.
			var lines []string
			for _, l := range plainChat(a) {
				switch {
				case strings.HasPrefix(l, "  withheld from"), strings.HasPrefix(l, "  withdrawn from"), strings.HasPrefix(l, "  nothing withheld"):
					lines = append(lines, l)
				case len(lines) > 0 && strings.HasPrefix(l, "  ") && !strings.HasPrefix(l, "  answer"):
					lines[len(lines)-1] += " " + strings.TrimPrefix(l, "  ")
				}
			}
			if strings.Join(lines, "\n") != strings.Join(c.want, "\n") {
				t.Fatalf("lines %q, want %q", lines, c.want)
			}
		})
	}
}

func TestAuthorToolsLinesWrapAsThePromptDoes(t *testing.T) {
	asciiProfile(t)
	long := reasons()
	for _, n := range []string{"alpha_one", "alpha_two", "alpha_three", "alpha_four", "alpha_five", "alpha_six", "alpha_seven", "alpha_eight", "alpha_nine"} {
		long = append(long, reasons("srv/"+n, "no_workspace")...)
	}
	a := chatApp(t)
	addTurn(a, "t1", 1, "approved", "q", "answer")
	setAccount(a, accountOf("t1", "withheld", long, nil))
	text := "withheld from argon: " + groupedReasons(long)
	want, _ := promptLines(text, 80)
	for i := range want {
		want[i] = strings.TrimRight(want[i], " ")
	}
	if len(want) < 2 {
		t.Fatalf("test text does not wrap: %q", want)
	}
	got := plainChat(a)
	i := rowIndex(t, got, 0, want[0])
	if i < 0 || strings.Join(got[i:i+len(want)], "\n") != strings.Join(want, "\n") {
		t.Fatalf("rows %q, want %q", got, want)
	}
}

func TestAuthorToolsLinesPlaceAndOrder(t *testing.T) {
	asciiProfile(t)
	a := runningApp(t, TerminalCapabilities{Color: true, AltScreen: true}, 80, 24)
	a.drafts = ptr(true)
	a.state.Attempts["au"] = AttemptInfo{ID: "au", TurnID: "t1", Phase: "author", Status: "complete"}
	a.content.Store("text:au", "draft body", nil)
	ti := a.state.Turns["t1"]
	ti.Attachments = []wire.AttachmentRecord{attachRecord("a.txt", 5, attachHash)}
	a.state.Turns["t1"] = ti
	// The event arrives in a running turn and draws.
	a.state = apply(a.state, chatFrame(t, 5, wire.EventKindAuthorTools, accountOf("t1", "withheld", reasons("web_fetch", "referee_unprobed"), nil)))
	a.chatLaidOut, a.chatKeptValid = false, false
	rows := plainChat(a)
	wantOrder(t, "running turn", rows, "› question", "  attachment a.txt", "  withheld from argon: web_fetch (referee_unprobed)", "· UNREVIEWED DRAFT", "  draft body")
	// A later event of the turn changes the lines and a repeat changes nothing.
	later := accountOf("t1", "withheld", reasons("web_fetch", "referee_unprobed"), reasons("bash", "self_test_failed"))
	a.state = apply(a.state, chatFrame(t, 6, wire.EventKindAuthorTools, later))
	a.state = apply(a.state, chatFrame(t, 6, wire.EventKindAuthorTools, later))
	a.chatLaidOut, a.chatKeptValid = false, false
	rows = plainChat(a)
	wantOrder(t, "after withdrawal", rows, "  attachment a.txt", "  withheld from argon: web_fetch (referee_unprobed)", "  withdrawn from argon: bash (self_test_failed)", "· UNREVIEWED DRAFT")
	if n := strings.Count(strings.Join(rows, "\n"), "withdrawn from"); n != 1 {
		t.Fatalf("withdrawn line drawn %d times", n)
	}
}

func TestAuthorToolsEndedTurnLinesAboveOutcome(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	addTurn(a, "t1", 1, "approved", "q", "the answer")
	approveBy(a, "t1", "alpha")
	setAccount(a, accountOf("t1", "withheld", reasons("web_fetch", "referee_unprobed"), nil))
	wantOrder(t, "ended turn", plainChat(a), "› q", "  withheld from argon", "✓", "  the answer")
}

func TestAuthorToolsStyleAndDimming(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	row := func(a *App, sub string) string {
		for _, l := range drawnRows(a) {
			if strings.Contains(ansi.Strip(l), sub) {
				return l
			}
		}
		t.Fatalf("no row with %q", sub)
		return ""
	}
	a := chatApp(t)
	addTurn(a, "t1", 1, "approved", "q", "answer")
	setAccount(a, accountOf("t1", "withheld", reasons("web_fetch", "referee_unprobed"), reasons("bash", "self_test_failed")))
	for _, sub := range []string{"withheld from argon", "withdrawn from argon"} {
		l := row(a, sub)
		want := outcomeStyles[markIncomplete].Render(strings.TrimRight(ansi.Strip(l), " "))
		if !strings.HasPrefix(l, want) {
			t.Errorf("%s row %q is not in the incomplete outcome style %q", sub, l, want)
		}
	}
	setAccount(a, accountOf("t1", "nothing_withheld", nil, nil))
	if l := row(a, "nothing withheld"); strings.TrimRight(l, " ") != "  nothing withheld from argon" {
		t.Errorf("nothing withheld is styled: %q", l)
	}
	// A turn not in context dims the lines with the rest of the turn.
	addTurn(a, "t2", 2, "approved", "q2", "a2")
	approveBy(a, "t2", "alpha")
	ti := a.state.Turns["t2"]
	ti.ContextFrom = "t2"
	a.state.Turns["t2"] = ti
	a.state.ContextFrom = "t2"
	setAccount(a, accountOf("t1", "withheld", reasons("web_fetch", "referee_unprobed"), nil))
	l := row(a, "withheld from argon")
	if want := dimmed.Render(outcomeStyles[markIncomplete].Render("  withheld from argon: web_fetch (referee_unprobed)")); !strings.HasPrefix(l, want) {
		t.Errorf("not-in-context row %q, want prefix %q", l, want)
	}
}

func TestAuthorToolsAccountRefFetchedAndRecordReplacesEvent(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	addTurn(a, "t1", 1, "approved", "q", "answer")
	ref := "content:account1"
	at := wire.AuthorTools{TurnID: "t1", Participant: "argon", Line: "withheld", AccountRef: ref}
	a.state = apply(a.state, chatFrame(t, 3, wire.EventKindAuthorTools, at))
	a.chatLaidOut, a.chatKeptValid = false, false
	if got := strings.Join(plainChat(a), "\n"); strings.Contains(got, "withheld from") {
		t.Fatalf("lists drew before they were fetched:\n%s", got)
	}
	if refs := chatRefs(a.state, a.chatIn()); !slices.Contains(refs, ref) {
		t.Fatalf("chat does not ask for %s: %v", ref, refs)
	}
	body := "syndic-author-tools/v1\noffered 1\nread_file\nwithdrawn 1\nbash self_test_failed\nwithheld 2\nweb_fetch referee_unprobed\nfs/read no_workspace\n"
	a.content.Store(ref, body, nil)
	a.chatLaidOut, a.chatKeptValid = false, false
	got := plainChat(a)
	wantOrder(t, "ref", got, "  withheld from argon: fs/read (no_workspace); web_fetch (referee_unprobed)", "  withdrawn from argon: bash (self_test_failed)")
	// The turn record replaces the event's account.
	rec := accountOf("t1", "nothing_withheld", nil, nil)
	a.state = MergeTurn(a.state, "t1", &wire.TurnReply{State: "approved", AuthorTools: &rec}, chatNow)
	a.chatLaidOut, a.chatKeptValid = false, false
	got = plainChat(a)
	if s := strings.Join(got, "\n"); !strings.Contains(s, "nothing withheld from argon") || strings.Contains(s, "withdrawn from") {
		t.Fatalf("record did not replace the event:\n%s", s)
	}
	// A record is never replaced by an event of an earlier round.
	old := accountOf("t1", "withheld", reasons("web_fetch", "x"), nil)
	rec.Round = 2
	a.state = MergeTurn(a.state, "t1", &wire.TurnReply{State: "approved", AuthorTools: &rec}, chatNow)
	a.state = apply(a.state, chatFrame(t, 9, wire.EventKindAuthorTools, old))
	if a.state.Turns["t1"].AuthorTools.Line != "nothing_withheld" {
		t.Fatalf("an earlier round replaced a later one")
	}
}

func TestAuthorToolsPastTurnsAreNotRedrawnByOthers(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	addTurn(a, "t1", 1, "approved", "q1", "a1")
	addTurn(a, "t2", 2, "approved", "q2", "a2")
	setAccount(a, accountOf("t1", "withheld", reasons("web_fetch", "referee_unprobed"), nil))
	setAccount(a, accountOf("t2", "none", reasons("web_fetch", "referee_unprobed"), nil))
	before := strings.Join(plainChat(a), "\n")
	// Replaying the same frames and re-merging records leaves the rows as they were.
	for i := 0; i < 2; i++ {
		raw, _ := json.Marshal(accountOf("t1", "withheld", reasons("web_fetch", "referee_unprobed"), nil))
		a.state = apply(a.state, wire.Frame{Type: "event", Seq: 4, Kind: wire.EventKindAuthorTools, Body: raw})
	}
	a.chatLaidOut, a.chatKeptValid = false, false
	if after := strings.Join(plainChat(a), "\n"); after != before {
		t.Fatalf("rows changed:\n%s\n---\n%s", before, after)
	}
	if n := strings.Count(before, "withheld from"); n != 1 {
		t.Fatalf("withheld line drawn %d times, want once", n)
	}
}

func TestAuthorToolsReferenceFrames(t *testing.T) {
	asciiProfile(t)
	build := func(caps TerminalCapabilities) *App {
		a := runningApp(t, caps, 80, 24)
		a.workDir = "/work/space"
		a.drafts = ptr(true)
		a.state.Attempts["au"] = AttemptInfo{ID: "au", TurnID: "t1", Phase: "author", Status: "complete"}
		a.content.Store("text:au", "draft body", nil)
		ti := a.state.Turns["t1"]
		ti.Attachments = []wire.AttachmentRecord{attachRecord("docs/a.txt", 1536, attachHash)}
		a.state.Turns["t1"] = ti
		setAccount(a, accountOf("t1", "withheld", reasons("web_fetch", "referee_budget_unknown", "web_search", "no_search_provider"), reasons("bash", "self_test_failed")))
		return a
	}
	color := TerminalCapabilities{Color: true, AltScreen: true}
	assertGolden(t, "author-tools-running-80x24", build(color).View())
	assertGolden(t, "author-tools-plain-80x24", build(TerminalCapabilities{}).View())

	a := chatApp(t)
	a.workDir = "/work/space"
	addTurn(a, "t1", 1, "approved", "which tides?", "It cannot be looked up.")
	approveBy(a, "t1", "alpha")
	setAccount(a, accountOf("t1", "withheld", reasons("web_fetch", "referee_budget_unknown", "web_search", "no_search_provider"), nil))
	assertGolden(t, "author-tools-ended-80x24", a.View())

	typeRunes(a, "/raw on")
	press(a, keyEnter)
	assertGolden(t, "author-tools-raw-80x24", a.View())

	n := chatApp(t)
	n.workDir = "/work/space"
	addTurn(n, "t1", 1, "approved", "old question", "old answer")
	approveBy(n, "t1", "alpha")
	addTurn(n, "t2", 2, "approved", "new question", "new answer")
	approveBy(n, "t2", "alpha")
	setAccount(n, accountOf("t1", "withheld", reasons("web_fetch", "referee_budget_unknown"), nil))
	ti := n.state.Turns["t2"]
	ti.ContextFrom = "t2"
	n.state.Turns["t2"] = ti
	n.state.ContextFrom = "t2"
	n.chatLaidOut, n.chatKeptValid = false, false
	assertGolden(t, "author-tools-not-in-context-80x24", n.View())
}

// authorToolsRows are the rows of the chat that draw a withheld, withdrawn or
// nothing withheld line.
func authorToolsRows(rows []string) []string {
	var out []string
	for _, l := range rows {
		if strings.HasPrefix(l, "  withheld from") || strings.HasPrefix(l, "  withdrawn from") || strings.HasPrefix(l, "  nothing withheld") {
			out = append(out, l)
		}
	}
	return out
}

func TestAuthorToolsSoloTurnDrawsTheLines(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	addTurn(a, "t1", 1, "solo_complete", "solo question", "")
	a.state.Attempts["a1"] = AttemptInfo{ID: "a1", TurnID: "t1", Phase: "author", Status: "complete"}
	a.content.Store("text:a1", "solo answer", nil)
	solo := accountOf("t1", "withheld", reasons("web_fetch", "referee_unprobed"), reasons("bash", "self_test_failed"))
	a.state = MergeTurn(a.state, "t1", &wire.TurnReply{State: "solo_complete", Mode: "solo", AuthorTools: &solo}, chatNow)
	a.chatLaidOut, a.chatKeptValid = false, false
	wantOrder(t, "solo turn", plainChat(a), "› solo question",
		"  withheld from argon: web_fetch (referee_unprobed)", "  withdrawn from argon: bash (self_test_failed)",
		"· UNREVIEWED (solo)", "  solo answer")

	setAccount(a, accountOf("t1", "nothing_withheld", nil, nil))
	wantOrder(t, "solo nothing withheld", plainChat(a), "› solo question", "  nothing withheld from argon", "· UNREVIEWED (solo)")
}

func TestAuthorToolsSequenceDrawsEachLineOnce(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	set := reasons("web_fetch", "referee_unprobed")
	other := reasons("web_search", "no_search_provider")
	// The engine sets line; the client draws each turn's line once and a
	// turn whose line is none draws nothing, whatever its lists hold.
	turns := []wire.AuthorTools{
		accountOf("t1", "withheld", set, nil),
		accountOf("t2", "none", set, nil),
		accountOf("t3", "none", set, nil),
		accountOf("t4", "withheld", other, nil),
		accountOf("t5", "nothing_withheld", nil, nil),
		accountOf("t6", "none", nil, nil),
		accountOf("t7", "withheld", set, nil),
	}
	for i, at := range turns {
		addTurn(a, at.TurnID, int64(i+1), "approved", "q"+at.TurnID, "a"+at.TurnID)
		approveBy(a, at.TurnID, "alpha")
		setAccount(a, at)
	}
	got := authorToolsRows(plainChat(a))
	want := []string{
		"  withheld from argon: web_fetch (referee_unprobed)",
		"  withheld from argon: web_search (no_search_provider)",
		"  nothing withheld from argon",
		"  withheld from argon: web_fetch (referee_unprobed)",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("lines %q, want %q", got, want)
	}
	rows := plainChat(a)
	for _, c := range []struct{ turn, line string }{{"t1", want[0]}, {"t4", want[1]}, {"t5", want[2]}, {"t7", want[3]}} {
		at := rowIndex(t, rows, 0, "› q"+c.turn)
		if rows[at+1] != c.line {
			t.Errorf("turn %s: row after the prompt %q, want %q", c.turn, rows[at+1], c.line)
		}
	}
}

func TestAuthorToolsOnlyTheCurrentTurnLoaded(t *testing.T) {
	asciiProfile(t)
	// The fetched body withholds a tool and withdraws none, so only line
	// decides whether the withheld or nothing withheld line is drawn.
	body := "syndic-author-tools/v1\noffered 0\nwithdrawn 0\nwithheld 1\nweb_fetch referee_unprobed\n"
	for _, c := range []struct {
		name, line string
		want       []string
	}{
		{"after a predecessor with a non-empty list", "nothing_withheld", []string{"  nothing withheld from argon"}},
		{"after a predecessor with no account", "none", nil},
	} {
		t.Run(c.name+" inline", func(t *testing.T) {
			a := chatApp(t)
			addTurn(a, "t9", 9, "approved", "q", "answer")
			a.state = apply(a.state, chatFrame(t, 3, wire.EventKindAuthorTools, accountOf("t9", c.line, reasons("web_fetch", "referee_unprobed"), []wire.AuthorToolReason{})))
			a.chatLaidOut, a.chatKeptValid = false, false
			if got := authorToolsRows(plainChat(a)); strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Fatalf("lines %q, want %q", got, c.want)
			}
		})
		t.Run(c.name+" account_ref", func(t *testing.T) {
			a := chatApp(t)
			addTurn(a, "t9", 9, "approved", "q", "answer")
			ref := "content:account9"
			a.state = apply(a.state, chatFrame(t, 3, wire.EventKindAuthorTools, wire.AuthorTools{TurnID: "t9", Participant: "argon", Line: c.line, AccountRef: ref}))
			a.chatLaidOut, a.chatKeptValid = false, false
			if got := authorToolsRows(plainChat(a)); strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Fatalf("before the fetch: lines %q, want %q", got, c.want)
			}
			if refs := chatRefs(a.state, a.chatIn()); !slices.Contains(refs, ref) {
				t.Fatalf("chat does not ask for %s: %v", ref, refs)
			}
			a.content.Store(ref, body, nil)
			a.chatLaidOut, a.chatKeptValid = false, false
			if got := authorToolsRows(plainChat(a)); strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Fatalf("after the fetch: lines %q, want %q", got, c.want)
			}
		})
	}
}

func TestAuthorToolsReconnectReplayAndScrollKeepPastLines(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	accounts := map[string]wire.AuthorTools{
		"t1": accountOf("t1", "withheld", reasons("web_fetch", "referee_unprobed"), nil),
		"t2": accountOf("t2", "nothing_withheld", nil, reasons("bash", "self_test_failed")),
		"t3": accountOf("t3", "none", reasons("web_fetch", "referee_unprobed"), nil),
	}
	ids := []string{"t1", "t2", "t3", "t4", "t5", "t6"}
	for i, id := range ids {
		addTurn(a, id, int64(i+1), "approved", "question "+id, "answer "+id+"\n\nline two\n\nline three")
		approveBy(a, id, "alpha")
	}
	// The events arrive while the turns run, then the records are merged.
	for i, id := range []string{"t1", "t2", "t3"} {
		a.state = apply(a.state, chatFrame(t, int64(10+i), wire.EventKindAuthorTools, accounts[id]))
	}
	for _, id := range []string{"t1", "t2", "t3"} {
		rec := accounts[id]
		a.state = MergeTurn(a.state, id, &wire.TurnReply{State: "approved", AuthorTools: &rec}, chatNow)
	}
	a.chatLaidOut, a.chatKeptValid = false, false
	before := plainChat(a)
	wantLines := []string{
		"  withheld from argon: web_fetch (referee_unprobed)",
		"  nothing withheld from argon",
		"  withdrawn from argon: bash (self_test_failed)",
	}
	if got := authorToolsRows(before); strings.Join(got, "\n") != strings.Join(wantLines, "\n") {
		t.Fatalf("lines %q, want %q", got, wantLines)
	}

	// Reconnecting rebuilds the turns from their records, then replays the
	// events after the last seq seen: the past turns' rows are as they were.
	turns := a.state.Turns
	a.state.Turns = map[string]TurnInfo{}
	for _, id := range ids {
		ti := turns[id]
		ti.AuthorTools = nil
		a.state.Turns[id] = ti
	}
	for _, id := range []string{"t1", "t2", "t3"} {
		rec := accounts[id]
		a.state = MergeTurn(a.state, id, &wire.TurnReply{State: "approved", AuthorTools: &rec}, chatNow)
	}
	for i, id := range []string{"t1", "t2", "t3"} {
		a.state = apply(a.state, chatFrame(t, int64(10+i), wire.EventKindAuthorTools, accounts[id]))
	}
	a.chatLaidOut, a.chatKeptValid = false, false
	if after := plainChat(a); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("reconnect and replay changed the rows:\n%s\n---\n%s", strings.Join(before, "\n"), strings.Join(after, "\n"))
	}

	// Scrolling to the top and back leaves every row as it was, and the
	// past turns' lines are on screen at the top.
	pressN(a, tea.KeyHome, 1)
	if v := a.View(); !strings.Contains(v, "withheld from argon: web_fetch (referee_unprobed)") {
		t.Fatalf("scrolled to the top, the first turn's line is not shown:\n%s", v)
	}
	pressN(a, tea.KeyPgDown, 2)
	pressN(a, tea.KeyPgUp, 1)
	pressN(a, tea.KeyEnd, 1)
	if after := plainChat(a); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("scrolling changed the rows:\n%s\n---\n%s", strings.Join(before, "\n"), strings.Join(after, "\n"))
	}
}
