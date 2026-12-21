package engine_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// A local server that cannot be confirmed gone closes the run's gate (v9
// delta, section 6, "Containment unverified").

const mcpGateRoster = `
[mcp]
max_argument_bytes = 64
max_calls = 20
max_effects = 8
max_reviewer_calls = 1

[mcp.docs]
transport = "http"
url = "https://mcp.example.com/mcp"
timeout_s = 1
[mcp.docs.tools]
alpha = "effect"

[mcp.loc]
transport = "stdio"
command = "loc-server"
timeout_s = 1
[mcp.loc.tools]
alpha = "effect"

[presets.mcpreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["mcp:docs", "mcp:loc"]

[tools]
max_result_bytes = 1000
`

func TestApplyContainmentUnverifiedStopsAndTheGateSkipsLaterLocalEffects(t *testing.T) {
	reply := func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		if req.Server == "loc" {
			// The fake backend never confirms: the instance's end fails.
			return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "ok"},
				Err: errors.Join(errors.New("end"), mcp.ErrContainmentUnverified)}
		}
		return okReply(ctx, req)
	}
	c := mcpCallHarness{reply: reply, pin: []string{"docs", "loc"}, roster: mcpGateRoster}
	// Provider names are numbered by server in name order: docs is 0, loc 1.
	c.scripts = mcpAuthorCalls(nil, `mcp_1_alpha|{"q":"a"}`, `mcp_1_alpha|{"q":"b"}`, `mcp_0_alpha|{"q":"c"}`)
	c.scripts["reviewer"] = []fake.Step{approveStep()}
	h, seam := c.start(t)
	sub, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn := sub.TurnID
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	set := effectSet(t, h, turn)
	wantStates(t, set, journal.EffectSetStopped, journal.EffectUncertain, journal.EffectPending, journal.EffectPending)
	if seam.sent() != 1 {
		t.Fatalf("sent %d, want 1", seam.sent())
	}
	if reason := h.Engine.ExecOffReason(); !strings.Contains(reason, "containment_unverified") || !strings.Contains(reason, "loc") {
		t.Fatalf("gate reason %q", reason)
	}
	// The participants reply says why the local tool is not offered.
	if got := authorOff(t, h)["loc/alpha"]; !strings.HasPrefix(got, "containment_unverified") {
		t.Fatalf("participants reply off %q", got)
	}

	if _, err := h.Engine.ApplyAfter(turn, set.Effects[0].ID); err != nil {
		t.Fatal(err)
	}
	set = effectSet(t, h, turn)
	wantStates(t, set, journal.EffectSetStopped, journal.EffectUncertain, journal.EffectSkipped, journal.EffectPending)
	if set.Effects[1].SkippedRule != "execution_gate_closed" || seam.sent() != 1 {
		t.Fatalf("skip rule %q, sent %d", set.Effects[1].SkippedRule, seam.sent())
	}
	if _, err := h.Engine.ApplyAfter(turn, set.Effects[1].ID); err != nil {
		t.Fatal(err)
	}
	wantStates(t, effectSet(t, h, turn), journal.EffectSetClosed, journal.EffectUncertain, journal.EffectSkipped, journal.EffectDone)
	if seam.sent() != 2 {
		t.Fatalf("sent %d, want the remote effect sent", seam.sent())
	}
}

// The listing an apply makes just before a local effect is sent runs its own
// instance. When that instance is not confirmed gone, nothing was sent, so
// the effect is skipped, but the gate closes all the same: after
// acknowledgement a later local effect is skipped by the gate and a later
// remote effect is sent.
func TestApplyListingContainmentUnverifiedClosesTheGate(t *testing.T) {
	var applying atomic.Bool
	c := mcpCallHarness{pin: []string{"docs", "loc"}, roster: mcpGateRoster,
		listErr: func(_ context.Context, server string) error {
			if server == "loc" && applying.Load() {
				// The fake backend never confirms: the listing's end fails.
				return errors.Join(errors.New("end"), mcp.ErrContainmentUnverified)
			}
			return nil
		}}
	c.scripts = mcpAuthorCalls(nil, `mcp_1_alpha|{"q":"a"}`, `mcp_1_alpha|{"q":"b"}`, `mcp_0_alpha|{"q":"c"}`)
	c.scripts["reviewer"] = []fake.Step{approveStep()}
	h, seam := c.start(t)
	sub, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn := sub.TurnID
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	if reason := h.Engine.ExecOffReason(); strings.Contains(reason, "containment_unverified") {
		t.Fatalf("gate closed before the apply: %q", reason)
	}
	applying.Store(true)
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	set := effectSet(t, h, turn)
	wantStates(t, set, journal.EffectSetStopped, journal.EffectSkipped, journal.EffectPending, journal.EffectPending)
	if set.Effects[0].SkippedRule != "listing_failed" || seam.sent() != 0 {
		t.Fatalf("skip rule %q, sent %d", set.Effects[0].SkippedRule, seam.sent())
	}
	if reason := h.Engine.ExecOffReason(); !strings.Contains(reason, "containment_unverified") || !strings.Contains(reason, "loc") {
		t.Fatalf("gate reason %q", reason)
	}
	if got := authorOff(t, h)["loc/alpha"]; !strings.HasPrefix(got, "containment_unverified") {
		t.Fatalf("participants reply off %q", got)
	}

	if _, err := h.Engine.ApplyAfter(turn, set.Effects[0].ID); err != nil {
		t.Fatal(err)
	}
	set = effectSet(t, h, turn)
	wantStates(t, set, journal.EffectSetStopped, journal.EffectSkipped, journal.EffectSkipped, journal.EffectPending)
	if set.Effects[1].SkippedRule != "execution_gate_closed" || seam.sent() != 0 {
		t.Fatalf("skip rule %q, sent %d", set.Effects[1].SkippedRule, seam.sent())
	}
	if _, err := h.Engine.ApplyAfter(turn, set.Effects[1].ID); err != nil {
		t.Fatal(err)
	}
	wantStates(t, effectSet(t, h, turn), journal.EffectSetClosed, journal.EffectSkipped, journal.EffectSkipped, journal.EffectDone)
	if seam.sent() != 1 {
		t.Fatalf("sent %d, want the remote effect sent", seam.sent())
	}
}

// The next start resolves an instance an unclean stop left through the
// backend's recovery and v7's sequence. An instance journaled with no
// supervisor lock, as before an instance's lock existed from its start, is
// never confirmed, even by a backend that finds nothing.
func TestStartResolvesUnresolvedInstances(t *testing.T) {
	for _, tc := range []struct {
		never  bool
		kind   string
		noLock bool
	}{{false, "fresh", false}, {false, "persistent", false}, {true, "fresh", false}, {false, "fresh", true}} {
		never := tc.never || tc.noLock
		var id string
		var listed []string
		dir, state := t.TempDir(), filepath.Join(t.TempDir(), tc.kind, "state-1")
		if err := os.MkdirAll(state, 0o700); err != nil {
			t.Fatal(err)
		}
		if !tc.noLock {
			if err := os.WriteFile(mcp.InstanceLock(dir), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		be := sandbox.NewFake(allCaps, append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)...)
		left := be.AddLeftover(state, sandbox.FakeScript{NeverConfirm: tc.never})
		c := mcpCallHarness{roster: mcpGateRoster + "\n[tools.exec]\nkill_grace_s = 1\ncleanup_deadline_s = 1\n", pin: []string{"docs", "loc"},
			listErr: func(_ context.Context, server string) error { listed = append(listed, server); return nil },
			opts: []enginetest.Option{enginetest.WithExec(engine.ExecOptions{
				Backend:  be,
				Shells:   []string{fakeShell(t, "bash")},
				SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
				TempDir:  t.TempDir(),
			})},
			marks: func(tx *journal.Tx) error {
				in, err := tx.RecordMCPInstanceStarted(journal.MCPInstanceInput{Server: "loc", Kind: journal.MCPInstanceTurn, Owner: "t/author", StateDir: state, TempDir: dir})
				id = in.ID
				return err
			}}
		h, _ := c.start(t)
		var open []journal.MCPInstance
		if err := h.Store.Tx(func(tx *journal.Tx) (err error) {
			open, err = tx.UnresolvedMCPInstances("")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		_, statErr := os.Stat(dir)
		_, stateErr := os.Stat(state)
		_, lockErr := os.Stat(mcp.InstanceLock(dir))
		reason, closed := h.Engine.ExecGate().Closed()
		if !never {
			if left.Alive() || len(open) != 0 || !os.IsNotExist(statErr) || !os.IsNotExist(lockErr) || closed || (tc.kind == "fresh") != os.IsNotExist(stateErr) {
				t.Fatalf("confirmed %s: alive %v, open %v, dir err %v, lock err %v, state err %v, gate %q", tc.kind, left.Alive(), open, statErr, lockErr, stateErr, reason)
			}
			continue
		}
		if slices.Contains(listed, "loc") {
			t.Fatalf("listed %v: a local server started before recovery closed the gate", listed)
		}
		if len(open) != 1 || open[0].ID != id || !open[0].ContainmentUnverified() || statErr != nil || !closed || !strings.Contains(reason, "loc") {
			t.Fatalf("unconfirmed: open %v, dir err %v, gate %q", open, statErr, reason)
		}
		if got := authorOff(t, h)["loc/alpha"]; !strings.HasPrefix(got, "containment_unverified") {
			t.Fatalf("participants reply off %q", got)
		}
	}
}

// Deliverable 7 of CS-11 (v26 delta, section 4, "Recovery reads the
// recorded state"; section 6, "Which process serves"): under a roster with
// sandbox = "required", an earlier run started the listing and turn
// instances of a turn recorded none unconfined and a sandboxed turn's turn
// instance confined. Recovery hands each to the backend that started it,
// told by the container its supervisor lock records: the unconfined
// leftovers are found and ended by the unconfined backend, the confined one
// by the confined backend, and all three are journaled ended. An unconfined
// leftover its backend cannot confirm gone is not journaled ended while its
// fake reports it alive: it is journaled containment unverified and the gate
// closes, as for any instance, while the others are still confirmed.
func TestRecoveryUsesTheBackendThatStartedEachInstance(t *testing.T) {
	for _, never := range []bool{false, true} {
		name := "all_confirmed"
		if never {
			name = "unconfined_turn_instance_survives"
		}
		t.Run(name, func(t *testing.T) {
			type leftover struct {
				kind, owner string
				confined    bool
				never       bool
				state, temp string
				left        *sandbox.FakeLeftover
			}
			lefts := []*leftover{
				{kind: journal.MCPInstanceListing, owner: "listing"},
				{kind: journal.MCPInstanceTurn, owner: "t1/author", never: never},
				{kind: journal.MCPInstanceTurn, owner: "t2/author", confined: true},
			}
			conf := sandbox.NewFake(allCaps, append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)...)
			unconf := sandbox.NewFakeUnconfined()
			for i, l := range lefts {
				l.temp = t.TempDir()
				l.state = filepath.Join(t.TempDir(), "fresh", fmt.Sprintf("state-%d", i))
				if err := os.MkdirAll(l.state, 0o700); err != nil {
					t.Fatal(err)
				}
				be := unconf
				if l.confined {
					be = conf
				}
				if err := be.WriteLockRecord(mcp.InstanceLock(l.temp)); err != nil {
					t.Fatal(err)
				}
				l.left = be.AddLeftover(l.state, sandbox.FakeScript{NeverConfirm: l.never})
			}
			c := mcpCallHarness{roster: mcpGateRoster + "\n[tools.exec]\nkill_grace_s = 1\ncleanup_deadline_s = 1\n", pin: []string{"docs", "loc"},
				opts: []enginetest.Option{enginetest.WithExecFakes(engine.ExecOptions{
					Shells:   []string{fakeShell(t, "bash")},
					SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
					TempDir:  t.TempDir(),
				}, conf, unconf)},
				marks: func(tx *journal.Tx) error {
					for _, l := range lefts {
						if _, err := tx.RecordMCPInstanceStarted(journal.MCPInstanceInput{Server: "loc", Kind: l.kind, Owner: l.owner, StateDir: l.state, TempDir: l.temp}); err != nil {
							return err
						}
					}
					return nil
				}}
			h, _ := c.start(t)
			var open []journal.MCPInstance
			if err := h.Store.Tx(func(tx *journal.Tx) (err error) {
				open, err = tx.UnresolvedMCPInstances("")
				return err
			}); err != nil {
				t.Fatal(err)
			}
			reason, closed := h.Engine.ExecGate().Closed()
			for _, l := range lefts {
				_, tempErr := os.Stat(l.temp)
				_, stateErr := os.Stat(l.state)
				if l.never {
					if !l.left.Alive() || tempErr != nil || stateErr != nil {
						t.Fatalf("%s %s: alive %v, temp err %v, state err %v: an unconfirmed instance was ended or its directories removed", l.kind, l.owner, l.left.Alive(), tempErr, stateErr)
					}
					continue
				}
				// A leftover handed to the other backend is never found, so
				// it is never ended: a fake knows only what it started.
				if l.left.Alive() {
					t.Fatalf("%s %s (confined %v): still alive: not recovered by the backend that started it", l.kind, l.owner, l.confined)
				}
				if !os.IsNotExist(tempErr) || !os.IsNotExist(stateErr) {
					t.Fatalf("%s %s: directories of a confirmed instance remain: temp err %v, state err %v", l.kind, l.owner, tempErr, stateErr)
				}
			}
			ended := func(f *sandbox.Fake) int {
				n := 0
				for _, term := range f.Terminations() {
					if term.Call < 0 {
						n++
					}
				}
				return n
			}
			if ended(conf) == 0 || ended(unconf) == 0 {
				t.Fatalf("leftover terminations: confined %d, unconfined %d, want each backend to end its own", ended(conf), ended(unconf))
			}
			if !never {
				if len(open) != 0 || closed {
					t.Fatalf("open %v, gate %q: want none open and the gate open", open, reason)
				}
				return
			}
			if len(open) != 1 || open[0].Owner != "t1/author" || !open[0].ContainmentUnverified() || !closed || !strings.Contains(reason, "loc") {
				t.Fatalf("open %v, gate closed %v %q: want the surviving unconfined turn instance alone, containment unverified, and the gate closed", open, closed, reason)
			}
		})
	}
}

// A listing instance that cannot be confirmed gone closes the gate. The
// start-time listing succeeds; the turn's listing is the one that fails, so
// the gate is open when the turn is submitted and closed once it has ended.
func TestListingContainmentUnverifiedClosesTheGate(t *testing.T) {
	var unconfirmed atomic.Bool
	c := mcpCallHarness{roster: mcpGateRoster, pin: []string{"docs", "loc"},
		listErr: func(_ context.Context, server string) error {
			if server == "loc" && unconfirmed.Load() {
				return fmt.Errorf("list: %w", mcp.ErrContainmentUnverified)
			}
			return nil
		}}
	c.scripts = map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}
	h, _ := c.start(t)
	if reason, closed := h.Engine.ExecGate().Closed(); closed {
		t.Fatalf("gate closed before the turn: %q", reason)
	}
	unconfirmed.Store(true)
	sub, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, h, sub.TurnID)
	if reason, closed := h.Engine.ExecGate().Closed(); !closed || !strings.Contains(reason, "loc") {
		t.Fatalf("gate closed %v, reason %q", closed, reason)
	}
}

// A gate a command closed stops server starts: a local server is not listed
// and its tool is not offered, while a remote one is unaffected. The turn
// lists on its own goroutine, so the test waits for it to end and takes the
// remote server's listing as proof that the turn reached its listing.
func TestGateClosedByCommandStopsServerStarts(t *testing.T) {
	var mu sync.Mutex
	var listed []string
	c := mcpCallHarness{roster: mcpGateRoster, pin: []string{"docs", "loc"},
		listErr: func(_ context.Context, server string) error {
			mu.Lock()
			defer mu.Unlock()
			listed = append(listed, server)
			return nil
		}}
	c.scripts = map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}
	h, _ := c.start(t)
	mu.Lock()
	listed = nil
	mu.Unlock()
	h.Engine.ExecGate().Close("call c1: containment not confirmed empty")
	sub, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, h, sub.TurnID)
	mu.Lock()
	got := slices.Clone(listed)
	mu.Unlock()
	if !slices.Contains(got, "docs") {
		t.Fatalf("listed %v: the turn did not list the remote server", got)
	}
	if slices.Contains(got, "loc") {
		t.Fatalf("listed %v: the local server was listed with the gate closed", got)
	}
	if off := authorOff(t, h)["loc/alpha"]; !strings.HasPrefix(off, "containment_unverified") {
		t.Fatalf("participants reply off %q", off)
	}
}
