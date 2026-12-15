package engine_test

import (
	"os"
	"path/filepath"

	"errors"
	"github.com/boldfield/syndic/internal/config"
	"reflect"
	"slices"
	"strings"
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
