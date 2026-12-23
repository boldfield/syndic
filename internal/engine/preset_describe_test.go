package engine_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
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

	if _, _, err := mcpWorkspaceStart(t, h, true, nil); err != nil {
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

// grantsRoster is a roster whose presets differ in every grant-like member:
// the tools of each list, the web-with-read switch, a network list of the
// preset's own and a min_reviewers below the required count.
func grantsRoster() string {
	return deliberateRoster("") + `
[[participants]]
id = "reviewer2"
model = "llama3"
route = "api"
endpoint = "local"
eligible_roles = ["reviewer"]
pool = "default"
accept_unknown_truncation = true

[tools]
allow_web_with_read = true

[presets.writer]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "write"]
reviewer_tools = ["read"]

[presets.noweb]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["write"]
allow_web_with_read = false

[presets.pair]
mode = "review"
author = "author"
required_reviewers = ["reviewer", "reviewer2"]
min_reviewers = 1
network_allow = ["example.com"]
`
}

// Every member but file_holding equals what a turn submitted under the name
// records or was run under, for each preset of a roster whose presets differ
// in grants, web policy, network list and min_reviewers: the tools its
// requests were offered, the resolution its exec and admission read, the
// approvals it needed, and the manifest hello reports.
func TestDescribePresetBoundMembersFollowGrantsAndPolicy(t *testing.T) {
	scripts := map[string][]fake.Step{
		"author":    {enginetest.Reply("a1")},
		"reviewer":  {approveStep()},
		"reviewer2": {approveStep()},
	}
	wantGrants := map[string][2][]string{
		"writer": {{"read", "write"}, {"read"}},
		"noweb":  {{"write"}, {}},
		"pair":   {{}, {}},
		"review": {{}, {}},
		"solo":   {{}, {}},
	}
	rosterPath := filepath.Join(t.TempDir(), "roster.toml")
	if err := os.WriteFile(rosterPath, []byte(grantsRoster()), 0o600); err != nil {
		t.Fatal(err)
	}
	roster, err := config.Load(rosterPath)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range wantGrants {
		h := enginetest.New(t, grantsRoster(), scripts)
		reply := describePreset(t, h.Engine, name)
		if hello := h.Engine.Hello(); hello.ManifestHash == nil || *hello.ManifestHash != reply.ManifestHash {
			t.Fatalf("%s: manifest_hash %q, hello's %v", name, reply.ManifestHash, hello.ManifestHash)
		}
		if !slices.Equal(reply.Tools, want[0]) || !slices.Equal(reply.ReviewerTools, want[1]) {
			t.Fatalf("%s: grants %v and %v, want %v and %v as the roster spells them", name, reply.Tools, reply.ReviewerTools, want[0], want[1])
		}

		// The resolution the turn holds: the preset's own, its network list,
		// its web policy and its minimum.
		eff, err := roster.Resolve(name, "")
		if err != nil {
			t.Fatal(err)
		}
		if wantNet := nonNilTest(roster.EffectiveNetworkAllow(eff.Preset)); !slices.Equal(reply.NetworkAllow, wantNet) {
			t.Fatalf("%s: network_allow %v, the turn runs under %v", name, reply.NetworkAllow, wantNet)
		}
		if reply.AllowWebWithRead != roster.AllowWebWithFile(eff.Preset) {
			t.Fatalf("%s: allow_web_with_read %v, the turn admits under %v", name, reply.AllowWebWithRead, roster.AllowWebWithFile(eff.Preset))
		}
		if reply.MinReviewers != eff.Preset.EffectiveMinReviewers() {
			t.Fatalf("%s: min_reviewers %d, the turn needs %d", name, reply.MinReviewers, eff.Preset.EffectiveMinReviewers())
		}

		submitted, err := h.Engine.Submit(toolReq("s-"+name, name, workspaceDir(t)))
		if err != nil {
			t.Fatal(err)
		}
		row := waitEnded(t, h, submitted.TurnID)
		if row.Preset != reply.Name || row.Mode != reply.Mode {
			t.Fatalf("%s: turn records preset %q mode %q", name, row.Preset, row.Mode)
		}

		// Grants: each request was offered exactly the definitions of the
		// grants of its phase, the author phase from tools and the rest from
		// reviewer_tools.
		for id, calls := range h.Adapters {
			for _, c := range calls.Calls() {
				grants := reply.ReviewerTools
				if c.Request.Envelope.Phase == "author" {
					grants = reply.Tools
				}
				wantDefs, err := tools.ForGroups(grants, false)
				if err != nil {
					t.Fatal(err)
				}
				var wantNames []string
				for _, d := range wantDefs {
					wantNames = append(wantNames, d.Function.Name)
				}
				if got := defNames(c.Request); got != strings.Join(wantNames, ",") {
					t.Fatalf("%s: %s's %s request offered %q, grants %v offer %q", name, id, c.Request.Envelope.Phase, got, grants, wantNames)
				}
			}
		}

		// Parts: the reviewers who gave verdicts are the required ones, and a
		// minimum below their number is the number the turn needed.
		attempts, err := h.Store.ListAttempts(submitted.TurnID)
		if err != nil {
			t.Fatal(err)
		}
		approved := map[string]bool{}
		for _, v := range verdictRows(t, h, submitted.TurnID) {
			for _, a := range attempts {
				if a.ID == v.AttemptID {
					approved[a.Participant] = true
				}
			}
		}
		if len(approved) < reply.MinReviewers || len(approved) > len(reply.RequiredReviewers) {
			t.Fatalf("%s: %d reviewers gave verdicts, reply requires %v with minimum %d", name, len(approved), reply.RequiredReviewers, reply.MinReviewers)
		}
		for id := range approved {
			if !slices.Contains(reply.RequiredReviewers, id) {
				t.Fatalf("%s: %s reviewed but is not required in %v", name, id, reply.RequiredReviewers)
			}
		}
	}
	h := enginetest.New(t, grantsRoster(), scripts)
	if pair := describePreset(t, h.Engine, "pair"); pair.MinReviewers != 1 || len(pair.RequiredReviewers) != 2 || !slices.Equal(pair.NetworkAllow, []string{"example.com"}) {
		t.Fatalf("pair = %+v, want min 1 of 2 and its own network list", pair)
	}
	if web := describePreset(t, h.Engine, "noweb"); web.AllowWebWithRead {
		t.Fatalf("noweb allow_web_with_read = true, the preset turns it off")
	}
}

func nonNilTest(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// min_reviewers is the number a turn under the preset approves with: with one
// of two required reviewers suspended, a minimum of one gives a reduced
// approval from the other alone, its one verdict, and a minimum of two (or
// none set) ends the turn incomplete with no excusal.
func TestDescribePresetMinReviewersIsWhatTheTurnApprovesWith(t *testing.T) {
	for _, c := range []struct {
		min      string
		wantMin  int
		approved bool
	}{{"1", 1, true}, {"2", 2, false}, {"", 2, false}} {
		h := enginetest.New(t, excusalRoster(c.min), approvers("r1", "r2"))
		reply := describePreset(t, h.Engine, "review")
		if reply.MinReviewers != c.wantMin || !slices.Equal(reply.RequiredReviewers, []string{"r1", "r2"}) {
			t.Fatalf("min_reviewers %q: reply requires %v with minimum %d, want [r1 r2] and %d", c.min, reply.RequiredReviewers, reply.MinReviewers, c.wantMin)
		}
		suspendRow(t, h, "local2", "llama3", "quota")
		submitted, err := h.Engine.Submit(excusalReq())
		if err != nil {
			t.Fatal(err)
		}
		row := waitEnded(t, h, submitted.TurnID)
		if row.Preset != reply.Name {
			t.Fatalf("min_reviewers %q: the turn ran under %q, the reply is %q", c.min, row.Preset, reply.Name)
		}
		excused := excusals(t, h, submitted.TurnID)
		verdicts := verdictRows(t, h, submitted.TurnID)
		if !c.approved {
			if row.TerminalState == engine.StateApproved || len(excused) != 0 {
				t.Fatalf("min_reviewers %q: turn %s %s with excusals %+v, want no approval below the minimum", c.min, row.TerminalState, row.TerminalReason, excused)
			}
			continue
		}
		if row.TerminalState != engine.StateApproved || row.TerminalReason != "approved_reduced:r1" {
			t.Fatalf("min_reviewers %q: turn %s %s, want approved_reduced:r1", c.min, row.TerminalState, row.TerminalReason)
		}
		if len(excused) != len(reply.RequiredReviewers)-reply.MinReviewers || excused[0].Participant != "r1" {
			t.Fatalf("min_reviewers %q: excusals %+v, reply requires %v with minimum %d", c.min, excused, reply.RequiredReviewers, reply.MinReviewers)
		}
		if len(verdicts) != reply.MinReviewers {
			t.Fatalf("min_reviewers %q: %d verdicts, reply's minimum %d", c.min, len(verdicts), reply.MinReviewers)
		}
	}
}

// allow_web_with_read is the rule the turn is admitted under: an attachment
// under a preset giving web is admitted and recorded as web with file content
// when the reply says true, and refused egress on route attachment, with no
// submission recorded, when it says false.
func TestDescribePresetAllowWebWithReadIsWhatTheTurnIsAdmittedUnder(t *testing.T) {
	roster := attachRoster(t) + `
[presets.webonly]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["web"]
allow_web_with_read = true
`
	h := enginetest.New(t, roster, map[string][]fake.Step{"author": {enginetest.Reply("a1")}},
		enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithToolCalls("reviewer", transport.TriYes),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
		enginetest.WithModelToolCalls("lan", "refmodel", transport.TriYes))
	dir := workspaceWith(t, map[string]string{"data.txt": "hello"})

	on := describePreset(t, h.Engine, "webonly")
	if !on.AllowWebWithRead || !slices.Equal(on.Tools, []string{"web"}) {
		t.Fatalf("webonly = %+v, want web with allow_web_with_read true", on)
	}
	admitted := submitSolo(t, h, attachReq("s-on", "webonly", dir, nil, "data.txt"))
	if row, err := h.Store.GetTurn(admitted.TurnID); err != nil || row.WebFileAllowed != on.AllowWebWithRead {
		t.Fatalf("turn records web with file content %v (%v), reply says %v", row.WebFileAllowed, err, on.AllowWebWithRead)
	}

	off := describePreset(t, h.Engine, "noweb")
	if off.AllowWebWithRead || !slices.Equal(off.Tools, []string{"web"}) {
		t.Fatalf("noweb = %+v, want web with allow_web_with_read false", off)
	}
	if off.ManifestHash != on.ManifestHash {
		t.Fatalf("one run, manifest_hash %q and %q", off.ManifestHash, on.ManifestHash)
	}
	_, err := h.Engine.Submit(attachReq("s-off", "noweb", dir, nil, "data.txt"))
	wantEgress(t, err, "author", config.EgressRouteAttachment)
	wantNoSubmission(t, h, "s-off")
}

// network_allow is the list the turn's commands run under: an exec call under
// the preset has a proxy listener exactly when the list is not empty, and the
// policy hash its record carries is the manifest's policy for the preset,
// whose network list is the reply's.
func TestDescribePresetNetworkAllowIsWhatTheTurnsCommandRunsUnder(t *testing.T) {
	for _, c := range []struct {
		extra string
		want  []string
	}{
		{"", []string{}},
		{"\n[tools.exec]\nnetwork_allow = [\"example.com\"]\n", []string{"example.com"}},
	} {
		extra := c.extra
		run := runBashTurn(t, []string{"curl example.com"}, 1, extra)
		wantCalls(t, run.calls, [2]string{journal.ToolCallExecuted, ""})
		reply := describePreset(t, run.h.Engine, "exec")
		if reply.NetworkAllow == nil || !slices.Equal(reply.NetworkAllow, c.want) {
			t.Fatalf("roster %q: network_allow %#v, want %v", extra, reply.NetworkAllow, c.want)
		}

		runs := run.be.seen()
		if len(runs) != 1 || (runs[0].proxy != "") != (len(reply.NetworkAllow) > 0) {
			t.Fatalf("roster %q: runs %+v under network_allow %v", extra, runs, reply.NetworkAllow)
		}
		rec := runSandboxPreset(t, runSandboxMember(t, run.h), "exec")
		var recorded []string
		if raw, ok := rec["network_allow"]; ok {
			if err := json.Unmarshal(raw, &recorded); err != nil {
				t.Fatal(err)
			}
		}
		var policyHash string
		if err := json.Unmarshal(rec["policy_hash"], &policyHash); err != nil {
			t.Fatal(err)
		}
		var execs []journal.ExecCall
		if err := run.h.Store.Tx(func(tx *journal.Tx) error {
			var err error
			execs, err = tx.ExecCallsByTurn(run.turn)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if len(execs) != 1 || execs[0].PolicyHash != policyHash || !slices.Equal(nonNilTest(recorded), reply.NetworkAllow) {
			t.Fatalf("roster %q: the call ran under policy %+v, the manifest's is %s with network list %v; the reply says %v", extra, execs, policyHash, recorded, reply.NetworkAllow)
		}
	}
}

// v26 delta, section 10, line 28 and M10: the preset reply's network_allow is
// the list as configured, whatever any conversation's opt-out is. The reply
// names no conversation; it is the same before any opt-out, while a
// conversation holds one, while a turn recorded none has been admitted in it,
// once it is removed, and under a stored opt-out the roster does not permit
// (which a sandboxed turn runs under).
func TestDescribePresetNetworkAllowIsTheConfiguredListWhateverAnyOptOutIs(t *testing.T) {
	read := func(h *enginetest.Harness) wire.PresetReply { return describePreset(t, h.Engine, "execreview") }
	roster := refereeRoster(turnSandboxRoster)
	conf := sandbox.NewFake(allCaps, append(sandbox.FakeSelfTestScripts("", true), sandbox.FakeSelfTestScripts("", true)...)...)
	h := execHarness(t, turnSandboxRoster, authorAndReviewerBash(t, "n"), conf, sandbox.NewFakeUnconfined(sandbox.FakeScript{}, sandbox.FakeScript{}))

	cfg := writeRoster(t, roster)
	want := nonNilTest(cfg.EffectiveNetworkAllow(cfg.Presets["execreview"]))
	if len(want) == 0 {
		t.Fatalf("the fixture's configured network_allow is empty")
	}
	base := read(h)
	if !slices.Equal(base.NetworkAllow, want) {
		t.Fatalf("network_allow %v, configured %v", base.NetworkAllow, want)
	}
	same := func(when string) {
		t.Helper()
		if got := read(h); !reflect.DeepEqual(got, base) {
			t.Fatalf("%s: the preset reply changed:\n%+v\n%+v", when, base, got)
		}
	}

	conv := newConv(t, h.Engine, "c")
	if _, err := h.Engine.ConversationSandbox(sandboxSet(conv, true)); err != nil {
		t.Fatal(err)
	}
	same("a conversation holds the opt-out")
	reply := submitExecReview(t, h, "s1", conv)
	if reply.Sandbox != journal.TurnSandboxNone {
		t.Fatalf("the turn was admitted as %q, want none", reply.Sandbox)
	}
	same("a turn recorded none was admitted")
	if _, err := h.Engine.ConversationSandbox(sandboxSet(conv, false)); err != nil {
		t.Fatal(err)
	}
	same("the opt-out was removed")
	if _, err := h.Engine.ConversationSandbox(sandboxSet(conv, true)); err != nil {
		t.Fatal(err)
	}
	h.Crash()

	// The key withdrawn and the opt-out stored: the turn would run sandboxed,
	// and the reply is the same.
	withdrawn := strings.Replace(turnSandboxRoster, "conversation_opt_out = true", "conversation_opt_out = false", 1)
	h2 := execHarness(t, withdrawn, nil, sandbox.NewFake(allCaps, sandbox.FakeSelfTestScripts("", true)...), sandbox.NewFakeUnconfined(), enginetest.OnJournalOf(h))
	if got := read(h2); !slices.Equal(got.NetworkAllow, want) {
		t.Fatalf("under a withdrawn key network_allow %v, configured %v", got.NetworkAllow, want)
	}
}

func writeRoster(t *testing.T, text string) *config.Roster {
	t.Helper()
	path := filepath.Join(t.TempDir(), "roster.toml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	roster, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return roster
}
