package engine_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// What a client reads of MCP: the participants reply's servers, the turn
// reply's effect set and the evidence of an MCP call (v9 delta, sections 8
// and 10).

func mcpStatusServer(t *testing.T, h *enginetest.Harness, name string) wire.MCPServerStatus {
	t.Helper()
	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range st.MCPServers {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("server %q not in %+v", name, st.MCPServers)
	return wire.MCPServerStatus{}
}

// The participants reply gives a remote server's destination and settings.
func TestParticipantsReplyListsAnHTTPServer(t *testing.T) {
	h, _ := mcpCallHarness{}.start(t)
	s := mcpStatusServer(t, h, "docs")
	if s.Transport != "http" || s.URL != "https://mcp.example.com/mcp" || s.Command != "" ||
		s.Classes["alpha"] != "read" || s.FileEgress || s.FileHolding || s.ServerIdentity != mcpCallIdentity ||
		s.Pins["alpha"] != "pinned" {
		t.Fatalf("docs: %+v", s)
	}
}

// A local server's reply carries its command and settings, the file-holding
// reason when it can have workspace content, and the lines the operator reads.
func TestParticipantsReplyListsALocalServer(t *testing.T) {
	scratch := strings.Replace(mcpGateRoster, "[mcp.loc.tools]\nalpha = \"effect\"", "workspace = \"scratch\"\nnetwork_allow = [\"example.com\"]\n[mcp.loc.tools]\nalpha = \"read\"", 1)
	h, _ := mcpCallHarness{roster: scratch}.start(t)
	s := mcpStatusServer(t, h, "loc")
	if s.Transport != "stdio" || s.Command != "loc-server" || s.URL != "" || s.Workspace != "scratch" ||
		len(s.NetworkAllow) != 1 || !s.FileHolding || s.FileHoldingWhy == "" {
		t.Fatalf("loc: %+v", s)
	}
	if !strings.Contains(s.WorkspaceLine, `"loc"`) || !strings.Contains(s.NetworkLine, "example.com") {
		t.Fatalf("lines: %+v", s)
	}

	shared := strings.Replace(mcpGateRoster, "[mcp.loc.tools]", "instance = \"run\"\nstate = \"persistent\"\n[mcp.loc.tools]", 1)
	h, _ = mcpCallHarness{roster: shared}.start(t)
	s = mcpStatusServer(t, h, "loc")
	if s.Instance != "run" || s.State != "persistent" ||
		!strings.Contains(s.SharedLine, "shared by every participant") || !strings.Contains(s.SharedLine, "state directory is shared") {
		t.Fatalf("shared: %+v", s)
	}
}

// Under a roster with sandbox = "none" a local server's reply carries v9's
// unconfined line whether or not any preset grants exec (v26 delta, section
// 7, "Participants reply"): the local backend follows the roster's setting
// alone, and the TUI's /sandbox off question says what a run instance runs as
// from this line. Under "required" the line is absent.
func TestParticipantsReplyLocalServerUnconfinedLineFollowsTheRosterSandbox(t *testing.T) {
	none := strings.Replace(mcpGateRoster, "[tools]\n", "[tools.exec]\nsandbox = \"none\"\n\n[tools]\n", 1)
	none = strings.Replace(none, "[mcp.loc.tools]", "instance = \"run\"\n[mcp.loc.tools]", 1)
	h, _ := mcpCallHarness{roster: none}.start(t)
	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.Exec == nil || st.Exec.Offered || st.Exec.OptOut != "" {
		t.Fatalf("exec is not granted by any preset, so its account carries no opt-out line: %+v", st.Exec)
	}
	s := mcpStatusServer(t, h, "loc")
	if s.Instance != "run" || !strings.Contains(s.UnconfinedLine, `"loc"`) || !strings.Contains(s.UnconfinedLine, "filesystem and network confinement are unenforced") {
		t.Fatalf("under sandbox = none: %+v", s)
	}
	if r := mcpStatusServer(t, h, "docs"); r.UnconfinedLine != "" {
		t.Fatalf("a remote server carries no unconfined line: %+v", r)
	}

	h, _ = mcpCallHarness{roster: mcpGateRoster}.start(t)
	if s := mcpStatusServer(t, h, "loc"); s.UnconfinedLine != "" {
		t.Fatalf("under sandbox = required: %+v", s)
	}
}

// Pin states and the identity are those of the last listing: a pin made
// while the engine runs, and a changed identity, show after the next turn.
func TestParticipantsReplyServerFollowsTheLastListing(t *testing.T) {
	identity := mcpCallIdentity
	c := mcpCallHarness{
		pin:     []string{"nothing"},
		scripts: map[string][]fake.Step{"author": {enginetest.Reply(authorText)}},
		listed:  func(l engine.MCPListed) engine.MCPListed { l.Identity = identity; return l },
	}
	h, _ := c.start(t)
	if s := mcpStatusServer(t, h, "docs"); s.Pins["alpha"] != "unpinned" || s.ServerIdentity != mcpCallIdentity {
		t.Fatalf("at start: %+v", s)
	}
	mcpPinFile(t, h.RosterPath, mcpToolJSON("alpha", "searches"))
	identity = "other-identity"
	turn := mcpSubmit(t, h, "s1")
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
	if s := mcpStatusServer(t, h, "docs"); s.Pins["alpha"] != "pinned" || s.ServerIdentity != "other-identity" {
		t.Fatalf("after a turn: %+v", s)
	}
}

func mcpServe(t *testing.T, h *enginetest.Harness) *client.Client {
	t.Helper()
	dir, err := os.MkdirTemp("", "srv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	paths := lockfile.Paths{Dir: dir, Socket: filepath.Join(dir, "engine.sock"), Lock: filepath.Join(dir, "engine.lock")}
	srv := server.New(server.Options{Paths: paths, Engine: h.Engine, Store: h.Store, Hub: h.Hub})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Serve(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("Serve did not return")
		}
		_ = srv.Close()
	})
	dctx, dcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer dcancel()
	c, err := client.Dial(dctx, paths.Socket, "test", "0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// The turn reply carries the effect set; ApplyAfter sends continue_after and
// the acknowledgement shows in the apply and the turn replies.
func TestTurnReplyCarriesEffectSetAndContinueAfterAcknowledges(t *testing.T) {
	c := mcpCallHarness{reply: failFirst(mcp.CallServerError)}
	h, seam, turn := effectApprovedTurn(t, c, `{"q":"a"}`, `{"q":"b"}`)
	cl := mcpServe(t, h)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	before, err := cl.Turn(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	if before.EffectsState != journal.EffectSetAppliable || len(before.Effects) != 2 ||
		before.Effects[0].Server != "docs" || before.Effects[0].Tool != "alpha" || before.Effects[0].State != journal.EffectPending ||
		before.Effects[0].Arguments == nil || before.Effects[0].Arguments.Text != `{"q":"a"}` {
		t.Fatalf("before apply: %+v", before)
	}

	if _, err := cl.Apply(ctx, turn); err != nil {
		t.Fatal(err)
	}
	set := effectSet(t, h, turn)
	if set.State() != journal.EffectSetStopped || seam.sent() != 1 {
		t.Fatalf("set %s, sent %d", set.State(), seam.sent())
	}
	stopped, err := cl.Turn(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.EffectsState != journal.EffectSetStopped || stopped.Effects[0].Acknowledged != "" {
		t.Fatalf("stopped: %+v", stopped)
	}

	reply, err := cl.ApplyAfter(ctx, turn, stopped.Effects[0].EffectID)
	if err != nil {
		t.Fatal(err)
	}
	if reply.EffectsState != journal.EffectSetClosed || len(reply.Effects) != 2 || reply.Effects[0].Acknowledged == "" || reply.Effects[1].State != journal.EffectDone {
		t.Fatalf("apply reply: %+v", reply)
	}
	after, err := cl.Turn(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	if after.Effects[0].Acknowledged != reply.Effects[0].Acknowledged || after.EffectsState != journal.EffectSetClosed {
		t.Fatalf("after: %+v", after)
	}
}

// A turn with no effect set has no effect fields.
func TestTurnReplyHasNoEffectsWithoutASet(t *testing.T) {
	c := mcpCallHarness{}
	h, _, turn, _ := mcpSolo(t, c, "mcp_0_alpha|"+`{"q":"a"}`)
	cl := mcpServe(t, h)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	reply, err := cl.Turn(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	if reply.EffectsState != "" || reply.Effects != nil {
		t.Fatalf("effects on a turn with no set: %+v", reply)
	}
}

// An MCP call's outcome in the evidence names its server, tool, referee
// decision and state.
func TestEvidenceMCPOutcomeNamesServerToolDecisionAndState(t *testing.T) {
	h, _, turn, _ := mcpSolo(t, mcpCallHarness{}, "mcp_0_alpha|"+`{"q":"a"}`)
	cl := mcpServe(t, h)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var found bool
	cursor := ""
	for {
		page, err := cl.Evidence(ctx, turn, cursor, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range page.Items {
			if it.Kind != wire.EventKindMCPResult {
				continue
			}
			var d map[string]any
			if err := json.Unmarshal(it.Data, &d); err != nil {
				t.Fatal(err)
			}
			if d["server"] != "docs" || d["tool"] != "alpha" || d["state"] != journal.MCPStateResult || d["referee_decision"] == "" || d["referee_decision"] == nil {
				t.Fatalf("mcp_result: %v", d)
			}
			found = true
		}
		if page.NextCursor == nil {
			break
		}
		cursor = *page.NextCursor
	}
	if !found {
		t.Fatal("no mcp_result in the evidence")
	}
}
