package acceptance

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// End-to-end acceptance of v5 addendum 1 (docs/design/v5-addendum-1-author-tools.md),
// through the daemon's socket with the fake adapter. docs/acceptance/v5-addendum-1-author-tools.md
// maps every line of section 7 to the tests that prove it.

var addendumBlock = regexp.MustCompile(`(?s)===== ([0-9a-f]{32}) BEGIN AUTHOR TOOLS =====\n(.*?)===== ([0-9a-f]{32}) END AUTHOR TOOLS =====`)

const (
	addendumNoteStart      = "The block between BEGIN AUTHOR TOOLS and END AUTHOR TOOLS"
	addendumDeliberateNote = "This account is the integrator's, for integration and revision; the proposals and critiques were written with other tools, which are not shown."
	addendumCannotLookUp   = "I cannot look that up: I have no live web access."
)

// addendumBodies are the bodies of the AUTHOR TOOLS blocks in a request's user
// messages, and how many times the opening line appears anywhere in it.
func addendumBodies(req transport.CompleteRequest) (bodies []string, opens int) {
	for _, m := range req.Messages {
		opens += strings.Count(m.Content, " BEGIN AUTHOR TOOLS =====")
		if m.Role != "user" {
			continue
		}
		for _, g := range addendumBlock.FindAllStringSubmatch(m.Content, -1) {
			bodies = append(bodies, g[2])
		}
	}
	return bodies, opens
}

// addendumSystem is the request's system message text.
func addendumSystem(req transport.CompleteRequest) string {
	var b strings.Builder
	for _, m := range req.Messages {
		if m.Role == "system" {
			b.WriteString(m.Content)
		}
	}
	return b.String()
}

// addendumOneBlock is the body of the one block req carries, with its
// instruction once in the system message.
func addendumOneBlock(t *testing.T, name string, req transport.CompleteRequest) string {
	t.Helper()
	bodies, opens := addendumBodies(req)
	if len(bodies) != 1 || opens != 1 {
		t.Fatalf("%s: %d blocks and %d openings, want one of each", name, len(bodies), opens)
	}
	if n := strings.Count(addendumSystem(req), addendumNoteStart); n != 1 {
		t.Fatalf("%s: the instruction is in the system message %d times", name, n)
	}
	return bodies[0]
}

func addendumNoBlock(t *testing.T, name string, req transport.CompleteRequest) {
	t.Helper()
	if _, opens := addendumBodies(req); opens != 0 || strings.Contains(addendumSystem(req), addendumNoteStart) {
		t.Fatalf("%s carries the account or its instruction", name)
	}
}

// addendumWebRoster is the review roster whose referee model is "refmodel" and
// whose "toolreview" preset gives the author the tool groups.
func addendumWebRoster(rounds int, authorTools string) string {
	roster := tlRoster(rounds, 3, 3, authorTools, "")
	return strings.Replace(roster, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1)
}

// addendumNamesWebFetch is the plumbing reviewer: it blocks, naming the tool in
// its remedy, when the block lists web_fetch as offered, and approves when the
// block lists it as withheld.
func addendumNamesWebFetch() fake.Step {
	return enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		bodies, _ := addendumBodies(req)
		offered := len(bodies) == 1 && strings.Contains(strings.SplitN(bodies[0], "withdrawn ", 2)[0], "\nweb_fetch\n")
		if offered {
			return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high",
				"the answer says it cannot look something up", "call web_fetch and answer from the page", "the author had web_fetch")
		}
		return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
	})
}

// addendumBlockStep blocks the candidate, naming block b1.
func addendumBlockStep() fake.Step {
	return verdict(func(hash, attempt string) string {
		return fake.VerdictBlock(hash, attempt, "b1", "high", "evidence", "remedy", "reason")
	})
}

// addendumReApprove approves the revised candidate, withdrawing block b1.
func addendumReApprove() fake.Step {
	return verdict(func(hash, attempt string) string {
		return fake.VerdictV2WithBlockStates(hash, attempt, 1, []string{"block-state: b1 withdrawn"})
	})
}

func addendumSubmit(t *testing.T, s *suite, id, preset, workspace string, rounds *int) string {
	t.Helper()
	c := s.Dial(t)
	reply, err := c.Submit(s.ctx(), wire.SubmitRequest{SubmissionID: id, Input: "when is high tide?", Preset: &preset, Workspace: workspace, MaxRounds: rounds})
	if err != nil {
		t.Fatalf("submit %s: %v", id, err)
	}
	return reply.TurnID
}

func addendumReasons(rs []wire.AuthorToolReason) map[string]string {
	m := map[string]string{}
	for _, r := range rs {
		m[r.Name] = r.Reason
	}
	return m
}

func addendumOfferedNames(a *wire.AuthorTools) []string {
	var out []string
	for _, o := range a.Offered {
		out = append(out, o.Name)
	}
	return out
}

// An author granted web whose referee has no usable budget figure answers that
// it cannot look something up: the reviewer's request holds the block with
// web_fetch withheld referee_budget_unknown, the author_tools event and the
// turn record carry line withheld, and the reviewer approves. With the referee
// usable the same preset offers web_fetch, and the scripted reviewer blocks the
// same answer, naming the tool in its remedy.
func TestV5Addendum1TideTablesCase(t *testing.T) {
	t.Parallel()
	t.Run("the referee has no budget figure", func(t *testing.T) {
		t.Parallel()
		s := newSuite(t, addendumWebRoster(1, `"web"`), map[string][]fake.Step{
			"author":   tlAcks(enginetest.Reply(addendumCannotLookUp)),
			"reviewer": tlAcks(addendumNamesWebFetch()),
		},
			enginetest.WithToolCalls("author", transport.TriYes),
			enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
			enginetest.WithContextBound("", 0),
			enginetest.WithCalibration("", 0))
		turnID := addendumSubmit(t, s, "s1", "toolreview", tlWorkspace(t), nil)
		s.WaitTerminal(turnID)
		turn := s.Turn(t, s.Dial(t), turnID)
		wantTurn(t, turn, engine.StateApproved, "all_approved")

		reqs := s.tlRequests("reviewer")
		if len(reqs) != 1 {
			t.Fatalf("%d reviewer requests, want 1", len(reqs))
		}
		block := addendumOneBlock(t, "the reviewer's request", reqs[0])
		if !strings.Contains(block, "web_fetch referee_budget_unknown\n") {
			t.Errorf("the block does not list web_fetch as withheld referee_budget_unknown:\n%s", block)
		}
		if !strings.Contains(block, "web_search referee_budget_unknown\n") || strings.Contains(strings.SplitN(block, "withdrawn ", 2)[0], "\nweb_fetch\n") {
			t.Errorf("the block lists a web tool as offered, or lacks web_search's reason:\n%s", block)
		}

		if turn.AuthorTools == nil || turn.AuthorTools.Line != "withheld" {
			t.Fatalf("the turn record's author_tools = %+v, want line withheld", turn.AuthorTools)
		}
		if got := addendumReasons(turn.AuthorTools.Withheld)["web_fetch"]; got != "referee_budget_unknown" {
			t.Errorf("the record's withheld reason for web_fetch = %q", got)
		}
		ev := s.WaitEvent(func(e event) bool { _, ok := body[wire.EvAuthorTools](e, wire.EventKindAuthorTools); return ok })
		got, _ := body[wire.EvAuthorTools](ev, wire.EventKindAuthorTools)
		if got.Line != "withheld" || got.TurnID != turnID {
			t.Errorf("author_tools event %+v, want line withheld for the turn", got)
		}
	})

	t.Run("the referee is usable", func(t *testing.T) {
		t.Parallel()
		s := newSuite(t, addendumWebRoster(1, `"web"`), map[string][]fake.Step{
			"author":   tlAcks(enginetest.Reply(addendumCannotLookUp), enginetest.Reply(tlRevise)),
			"reviewer": tlAcks(addendumNamesWebFetch(), addendumReApprove()),
		},
			enginetest.WithToolCalls("author", transport.TriYes),
			enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes))
		turnID := addendumSubmit(t, s, "s1", "toolreview", tlWorkspace(t), nil)
		s.WaitTerminal(turnID)
		turn := s.Turn(t, s.Dial(t), turnID)
		wantTurn(t, turn, engine.StateApproved, "all_approved")

		reqs := s.tlRequests("reviewer")
		if len(reqs) != 2 {
			t.Fatalf("%d reviewer requests, want a review and a re-review", len(reqs))
		}
		block := addendumOneBlock(t, "the reviewer's first request", reqs[0])
		if !strings.Contains(strings.SplitN(block, "withdrawn ", 2)[0], "\nweb_fetch\n") || !strings.HasPrefix(block, "syndic-author-tools/v1\n") {
			t.Errorf("the block does not list web_fetch as offered:\n%s", block)
		}
		// The block named the tool, so the scripted reviewer's block names it in
		// its remedy, and the revision request carries that remedy.
		author := s.tlRequests("author")
		if len(author) != 2 || !strings.Contains(tlText(author[1]), "call web_fetch and answer from the page") {
			t.Fatalf("the revision request does not carry the remedy naming web_fetch (%d author requests)", len(author))
		}
		if turn.AuthorTools == nil || !slices.Contains(addendumOfferedNames(turn.AuthorTools), "web_fetch") || !maps.Equal(addendumReasons(turn.AuthorTools.Withheld), map[string]string{"web_search": "no_search_provider"}) {
			t.Errorf("the turn record's author_tools = %+v, want web_fetch offered and only web_search withheld, no_search_provider", turn.AuthorTools)
		}
	})
}

// addendumDeliberateRoster is a two-proposer deliberate roster whose integrator
// is the author, granted read, with the reviewer's lookups bounded.
func addendumDeliberateRoster() string {
	toml := strings.ReplaceAll(enginetest.RosterTOML, `eligible_roles = ["author"]`, `eligible_roles = ["author", "reviewer"]`)
	toml = strings.ReplaceAll(toml, `eligible_roles = ["reviewer"]`, `eligible_roles = ["author", "reviewer"]`)
	return toml + `
[presets.deliberate]
mode = "deliberate"
proposers = ["author", "reviewer"]
integrator = "author"
tools = ["read"]

[tools]
max_calls_per_turn = 5
`
}

// A deliberate turn: the account is the integrator's. Proposals, critiques and
// the integrator's own requests carry no block; final review and re-review carry
// it with v8's paragraph.
func TestV5Addendum1DeliberateTurn(t *testing.T) {
	t.Parallel()
	const first = "=== SYNDIC ANSWER ===\nthe answer\n=== SYNDIC DISPOSITION ===\nadopted all"
	const revised = "=== SYNDIC ANSWER ===\nthe revised answer\n=== SYNDIC DISPOSITION ===\nadopted all, fixed b1"
	s := newSuite(t, addendumDeliberateRoster(), map[string][]fake.Step{
		"author":   tlAcks(enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(first), enginetest.Reply(revised)),
		"reviewer": tlAcks(enginetest.Reply("p2"), enginetest.Reply("c2"), addendumBlockStep(), addendumReApprove()),
	}, enginetest.WithToolCalls("author", transport.TriYes))
	turnID := addendumSubmit(t, s, "d1", "deliberate", tlWorkspace(t), ptr(2))
	s.WaitTerminal(turnID)
	turn := s.Turn(t, s.Dial(t), turnID)
	wantTurn(t, turn, engine.StateApproved, "all_approved")

	reviewer := s.tlRequests("reviewer")
	if len(reviewer) != 4 {
		t.Fatalf("%d reviewer requests, want proposal, critique, final review and re-review", len(reviewer))
	}
	for i, name := range []string{"the reviewer's proposal", "the reviewer's critique"} {
		addendumNoBlock(t, name, reviewer[i])
	}
	for i, name := range []string{"final review", "re-review"} {
		req := reviewer[2+i]
		addendumOneBlock(t, name, req)
		if n := strings.Count(addendumSystem(req), addendumDeliberateNote); n != 1 || !strings.HasSuffix(addendumSystem(req), addendumDeliberateNote) {
			t.Errorf("%s: v8's paragraph is in the system message %d times, and not last", name, n)
		}
	}
	for _, req := range s.tlRequests("author") {
		addendumNoBlock(t, "an integrator request", req)
	}
	if turn.AuthorTools == nil || turn.AuthorTools.Participant != "author" || turn.AuthorTools.Round != 1 || turn.AuthorTools.Line != "none" {
		t.Errorf("the turn record's author_tools = %+v, want the integrator's, latest round 1", turn.AuthorTools)
	}
}

// A bash withdrawal mid-round: the gate closes after the round's first author
// request, so bash is offered at it and withdrawn before the next. The reviewer's
// block lists it as withdrawn, not offered, and the turn record's lists agree.
func TestV5Addendum1BashWithdrawalReachesTheReviewer(t *testing.T) {
	t.Parallel()
	var s *suite
	step := tlStep(tlNote, tlRead("a1", "a.txt"))
	step.Build = func(transport.CompleteRequest) string {
		s.Engine.ExecGate().Close("another call: containment not confirmed empty")
		return tlNote
	}
	shell := filepath.Join(t.TempDir(), "bash")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	s = newSuite(t, addendumWebRoster(0, `"read", "exec"`), map[string][]fake.Step{
		"author":   tlAcks(step, enginetest.Reply(tlAnswer)),
		"reviewer": tlAcks(tlApprove()),
	},
		enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
		enginetest.WithExec(engine.ExecOptions{
			Backend:  sandbox.NewFake(sandbox.Caps(sandbox.F, sandbox.N1, sandbox.N2, sandbox.P, sandbox.D), sandbox.FakeSelfTestScripts("", false)...),
			Shells:   []string{shell},
			SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
			TempDir:  t.TempDir(),
		}))
	turnID := addendumSubmit(t, s, "b1", "toolreview", tlWorkspace(t), nil)
	s.WaitTerminal(turnID)
	turn := s.Turn(t, s.Dial(t), turnID)
	wantTurn(t, turn, engine.StateApproved, "all_approved")

	author := s.tlRequests("author")
	if len(author) != 2 || !hasDefinition(author[0], tools.NameBash) || hasDefinition(author[1], tools.NameBash) {
		t.Fatalf("want bash offered in the first author request and gone from the second (%d requests)", len(author))
	}
	reqs := s.tlRequests("reviewer")
	if len(reqs) != 1 {
		t.Fatalf("%d reviewer requests, want 1", len(reqs))
	}
	block := addendumOneBlock(t, "the reviewer's request", reqs[0])
	offered, rest, _ := strings.Cut(strings.TrimPrefix(block, "syndic-author-tools/v1\n"), "withdrawn ")
	if strings.Contains(offered, "bash") || !strings.HasPrefix(rest, "1\nbash containment_unverified\n") {
		t.Errorf("the block lists bash as offered, or does not list it as withdrawn containment_unverified:\n%s", block)
	}
	at := turn.AuthorTools
	if at == nil || slices.Contains(addendumOfferedNames(at), tools.NameBash) || addendumReasons(at.Withdrawn)[tools.NameBash] != "containment_unverified" || len(at.Withheld) != 0 {
		t.Errorf("the turn record's author_tools = %+v, want bash withdrawn containment_unverified and nothing withheld", at)
	}
}

func hasDefinition(req transport.CompleteRequest, name string) bool {
	for _, d := range req.Tools {
		if d.Function.Name == name {
			return true
		}
	}
	return false
}

func ptr[T any](v T) *T { return &v }

// addendum1LedgerLines is the number of acceptance lines in section 7 of the
// addendum: its bullets.
const addendum1LedgerLines = 34

// TestV5Addendum1LedgerNamesExist keeps docs/acceptance/v5-addendum-1-author-tools.md
// honest: it has one row for every line of section 7, in order, quoting the line
// verbatim; every row names tests, and a row marked "Open in part:" says so only
// after them; every test a row names exists.
func TestV5Addendum1LedgerNamesExist(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := moduleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v5-addendum-1-author-tools.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 7. Acceptance"):]
	section = section[:strings.Index(section, "\n## 8.")]
	var lines []string
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "- ") {
			lines = append(lines, strings.TrimPrefix(l, "- "))
		}
	}
	if len(lines) != addendum1LedgerLines {
		t.Fatalf("section 7 has %d lines, want %d: the ledger must be revised with it", len(lines), addendum1LedgerLines)
	}

	ledger, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v5-addendum-1-author-tools.md"))
	if err != nil {
		t.Fatal(err)
	}
	cache := map[string]map[string]bool{}
	ref := regexp.MustCompile("`((?:cmd|internal)/[a-z/]+)\\.(Test[A-Za-z0-9_]+)`")
	rows := 0
	for _, line := range strings.Split(string(ledger), "\n") {
		if !strings.HasPrefix(line, "| ") {
			continue
		}
		cells := strings.SplitN(strings.TrimSuffix(strings.TrimPrefix(line, "| "), " |"), " | ", 2)
		if len(cells) != 2 || cells[0] == "Line" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		rows++
		if rows <= len(lines) && cells[0] != lines[rows-1] {
			t.Errorf("row %d does not quote line %d of section 7 verbatim:\n got %q\nwant %q", rows, rows, cells[0], lines[rows-1])
		}
		tests, _, _ := strings.Cut(cells[1], "Open in part:")
		found := ref.FindAllStringSubmatch(tests, -1)
		if len(found) == 0 {
			t.Errorf("row %d names no test", rows)
		}
		if strings.Trim(ref.ReplaceAllString(tests, ""), ", ") != "" {
			t.Errorf("row %d has text before \"Open in part:\" that is not a `pkg.TestName` reference: %q", rows, ref.ReplaceAllString(tests, ""))
		}
		for _, m := range found {
			dir := m[1]
			if cache[dir] == nil {
				cache[dir] = v16TestFuncs(t, filepath.Join(root, filepath.FromSlash(dir)))
			}
			if !cache[dir][m[2]] {
				t.Errorf("row %d: %s has no test %s", rows, dir, m[2])
			}
		}
	}
	if rows != len(lines) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(lines))
	}
}
