package tui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	tea "github.com/charmbracelet/bubbletea"
)

const stagedRoster = enginetest.RosterTOML + `
[presets.stage]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "write"]

[tools]
max_calls_per_turn = 10
`

const stagedPath = "README.md"

// stagedRig is a real engine, server and App with one approved turn whose
// change set modifies README.md, and the workspace it applies in.
type stagedRig struct {
	d     *driver
	h     *enginetest.Harness
	paths lockfile.Paths
	dir   string
	turn  string
}

func stagedWriteStep(content string) fake.Step {
	args, _ := json.Marshal(map[string]string{"path": stagedPath, "content": content})
	return fake.Step{
		Kind:            fake.StepKindReply,
		Status:          transport.StatusToolCalls,
		TransportStatus: transport.TransportStatusOK,
		ToolCalls:       []transport.ToolCall{{ID: "w1", Type: "function", Function: transport.ToolCallFunction{Name: "write_file", Arguments: string(args)}}},
		Build:           func(transport.CompleteRequest) string { return "using tools" },
	}
}

func startStagedRig(t *testing.T) *stagedRig {
	t.Helper()
	asciiProfile(t)
	h := enginetest.New(t, stagedRoster, map[string][]fake.Step{
		"author":   {stagedWriteStep("new readme\n"), enginetest.Reply(answerText), enginetest.Reply(answerText)},
		"reviewer": {approve(), approve()},
	})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, stagedPath), []byte("old readme\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	paths := newPaths(t)
	startServer(t, paths, h.Engine, h)
	d := attachDriver(t, paths, dir)
	d.until("connected", func(string) bool { return d.app.state.ConnState == ConnStateConnected && d.strip() != "" })
	d.typeLine("/mode stage")
	d.typeLine("change the readme")
	d.until("the turn approved with a change set", func(string) bool {
		for _, ti := range d.app.state.Turns {
			if ti.State == "approved" && ti.ChangeSet != nil {
				return true
			}
		}
		return false
	})
	var turn string
	for id := range d.app.state.Turns {
		turn = id
	}
	h.WaitTurnState(turn, engine.StateApproved)
	return &stagedRig{d: d, h: h, paths: paths, dir: dir, turn: turn}
}

func attachDriver(t *testing.T, paths lockfile.Paths, dir string) *driver {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d := &driver{t: t, app: NewApp(ctx, paths.Socket, WithWorkDir(dir), WithTerminalCapabilities(TerminalCapabilities{Color: true, AltScreen: true})), msgs: make(chan tea.Msg, 1024)}
	d.app.Update(resizeMsg(200, 60))
	d.run(d.app.Init())
	return d
}

// changesTab is the rendered changes tab of the turn on screen.
func changesTab(d *driver) string {
	d.app.tab = tabChanges
	return flat(d.app.View())
}

func TestApplyThroughTheFormShowsAppliedOnTheChangesTab(t *testing.T) {
	r := startStagedRig(t)
	d := r.d
	d.until("the changes tab loaded", func(string) bool {
		return strings.Contains(changesTab(d), "base check: every path is at its base")
	})
	d.typeLine("/apply")
	d.until("the apply form with its diff", func(v string) bool {
		return d.app.applyForm != nil && strings.Contains(flat(v), "+new readme") && strings.Contains(flat(v), "base check: every")
	})
	d.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	d.until("the tab to read applied", func(string) bool { return strings.Contains(changesTab(d), "state: applied") })
	v := changesTab(d)
	for _, want := range []string{"state: applied · 1 of 1 paths applied", "README.md (modify): applied"} {
		if !strings.Contains(v, want) {
			t.Errorf("tab lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "every path is at its base") {
		t.Errorf("tab keeps the base check from before the apply:\n%s", v)
	}
	if body, _ := os.ReadFile(filepath.Join(r.dir, stagedPath)); string(body) != "new readme\n" {
		t.Fatalf("README.md holds %q", body)
	}
}

// openForm types /apply and waits until the form shows the diff and the base check.
func openForm(d *driver) {
	d.typeLine("/apply")
	d.until("the apply form with its diff", func(v string) bool {
		return d.app.applyForm != nil && strings.Contains(flat(v), "+new readme") && strings.Contains(flat(v), "base check: every")
	})
}

// applyElsewhere applies the turn's change set through a second client, as
// another TUI attached to the same engine would.
func applyElsewhere(t *testing.T, r *stagedRig) {
	t.Helper()
	if _, err := dial(t, r.paths).Apply(context.Background(), r.turn); err != nil {
		t.Fatal(err)
	}
}

func TestDiscardAfterAnotherClientAppliedSaysSoAndShowsApplied(t *testing.T) {
	r := startStagedRig(t)
	d := r.d
	d.until("the changes tab loaded", func(string) bool {
		return strings.Contains(changesTab(d), "base check: every path is at its base")
	})
	applyElsewhere(t, r)
	d.typeLine("/discard")
	want := "change set " + d.app.state.Turns[r.turn].ChangeSet.ID + " is applied; nothing to discard"
	d.until("the refusal in words", func(v string) bool { return strings.Contains(flat(v), want) })
	d.until("the tab to read applied", func(string) bool {
		v := changesTab(d)
		return strings.Contains(v, "state: applied · 1 of 1 paths applied") &&
			strings.Contains(v, "README.md (modify): applied") &&
			strings.Contains(v, "base check: every path is at its new content")
	})
	if strings.Contains(flat(d.app.View()), "not_appliable") {
		t.Errorf("the bare code is shown:\n%s", d.app.View())
	}
}

func TestApplyFormAfterAnotherClientAppliedSaysSoAndShowsApplied(t *testing.T) {
	r := startStagedRig(t)
	d := r.d
	d.until("the changes tab loaded", func(string) bool {
		return strings.Contains(changesTab(d), "base check: every path is at its base")
	})
	openForm(d)
	applyElsewhere(t, r)
	d.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	want := "is applied; nothing to discard"
	d.until("the refusal in words", func(v string) bool { return strings.Contains(flat(v), want) })
	d.until("the tab to read applied", func(string) bool { return strings.Contains(changesTab(d), "state: applied · 1 of 1 paths applied") })
}

func TestDiscardThroughTheFormShowsDiscardedOnTheChangesTab(t *testing.T) {
	r := startStagedRig(t)
	d := r.d
	d.until("the changes tab loaded", func(string) bool {
		return strings.Contains(changesTab(d), "base check: every path is at its base")
	})
	openForm(d)
	d.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	d.until("the tab to read discarded", func(string) bool {
		v := changesTab(d)
		return strings.Contains(v, "state: discarded · 0 of 1 paths applied") && strings.Contains(v, "README.md (modify): not applied")
	})
}

func TestAttachedAfterAnApplyShowsApplied(t *testing.T) {
	r := startStagedRig(t)
	applyElsewhere(t, r)
	second := attachDriver(t, r.paths, r.dir)
	second.until("the second client to know the change set", func(string) bool {
		for _, ti := range second.app.state.Turns {
			if ti.ChangeSet != nil {
				second.app.state.CurrentTurn = ""
				return true
			}
		}
		return false
	})
	second.until("the tab to read applied", func(string) bool {
		return strings.Contains(changesTab(second), "state: applied · 1 of 1 paths applied")
	})
}

func TestAttachedTabReadsAppliedWhenAnotherClientApplies(t *testing.T) {
	r := startStagedRig(t)
	d := r.d
	d.until("the changes tab loaded", func(string) bool {
		return strings.Contains(changesTab(d), "base check: every path is at its base")
	})
	applyElsewhere(t, r)
	d.until("the tab to read applied without any action here", func(string) bool {
		v := changesTab(d)
		return strings.Contains(v, "state: applied · 1 of 1 paths applied") &&
			strings.Contains(v, "README.md (modify): applied") &&
			!strings.Contains(v, "every path is at its base")
	})
}

func TestAttachedTabReadsDiscardedWhenAnotherClientDiscards(t *testing.T) {
	r := startStagedRig(t)
	d := r.d
	d.until("the changes tab loaded", func(string) bool {
		return strings.Contains(changesTab(d), "base check: every path is at its base")
	})
	if _, err := dial(t, r.paths).Discard(context.Background(), r.turn); err != nil {
		t.Fatal(err)
	}
	d.until("the tab to read discarded without any action here", func(string) bool {
		return strings.Contains(changesTab(d), "state: discarded · 0 of 1 paths applied")
	})
}
