package tui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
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
	srv   *serving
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
	srv := startServer(t, paths, h.Engine, h)
	// The TUI starts on a new conversation, as `syndic tui` does without one to open.
	d := attachDriver(t, paths, dir, WithConversation("", nil))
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
	r := &stagedRig{d: d, h: h, srv: srv, paths: paths, dir: dir, turn: turn}
	r.quiesce()
	return r
}

// quiesce waits until the engine has emitted every event of the staged turn,
// the TUI has processed them all, and the turn's record is settled. Every
// change-set event, terminal turn state and late result begins a read that
// leaves the change set unsettled until it lands, and a command sent meanwhile
// is refused; after this nothing is in flight to invalidate the record under
// the test's next command.
func (r *stagedRig) quiesce() {
	r.d.t.Helper()
	stable := 0
	r.d.until("the staged turn's events to be processed and its record settled", func(string) bool {
		target, err := r.h.Store.MaxSeq()
		if err != nil {
			r.d.t.Fatal(err)
		}
		if !r.deliveriesEnded() || r.d.app.state.LastSeq < target || !r.d.app.settled(r.turn) {
			stable = 0
			return false
		}
		// Twice in a row: once more after a message or an idle pause changed nothing.
		stable++
		return stable >= 2
	})
}

// deliveriesEnded reports whether every terminal delivery of the staged turn
// has ended. The turn reads approved while they may still be in flight, and
// each one ending is an attempt the TUI reads the record for.
func (r *stagedRig) deliveriesEnded() bool {
	r.d.t.Helper()
	recipients := -1
	for _, ev := range r.h.Events() {
		if vd, ok := ev.Payload.(*wire.EvVerdictsDelivered); ok && vd.TurnID == r.turn {
			recipients = len(vd.Recipients)
		}
	}
	attempts, err := r.h.Store.ListAttempts(r.turn)
	if err != nil {
		r.d.t.Fatal(err)
	}
	ended := 0
	for _, a := range attempts {
		if a.Phase != "terminal_delivery" {
			continue
		}
		if a.State == "pending" {
			return false
		}
		ended++
	}
	return ended == recipients
}

// chooseOnForm makes a choice on the open apply form once its change set is
// settled and the form shows the settled state, so the choice is let through
// and not refused for a record still being read.
func chooseOnForm(r *stagedRig, choice string) {
	r.d.t.Helper()
	r.d.until("the form to show the settled state", func(v string) bool {
		return r.d.app.applyForm != nil && r.d.app.settled(r.turn) && strings.Contains(flat(v), "· state appliable")
	})
	for _, k := range huhChoiceKeys(choice) {
		r.d.send(k)
	}
}

func attachDriver(t *testing.T, paths lockfile.Paths, dir string, opts ...Option) *driver {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	opts = append([]Option{WithWorkDir(dir), WithTerminalCapabilities(TerminalCapabilities{Color: true, AltScreen: true})}, opts...)
	d := &driver{t: t, app: NewApp(ctx, paths.Socket, opts...), msgs: make(chan tea.Msg, 1024)}
	d.app.Update(resizeMsg(200, 60))
	d.run(d.app.Init())
	return d
}

// changesTab is the rendered changes tab, every entry expanded so its paths
// and base check show.
func changesTab(d *driver) string {
	for _, turn := range d.app.changeEntries() {
		if !d.app.entryExpanded(turn) {
			d.run(d.app.setEntryExpanded(turn, true))
		}
	}
	d.app.tab = tabChanges
	return flat(d.app.View())
}

func TestApplyThroughTheFormShowsAppliedOnTheChangesTab(t *testing.T) {
	r := startStagedRig(t)
	d := r.d
	d.until("the changes tab loaded", func(string) bool {
		return strings.Contains(changesTab(d), "base check: every path is at its base")
	})
	openForm(d)
	chooseOnForm(r, applyChoiceApply)
	d.until("the tab to read applied", func(string) bool { return strings.Contains(changesTab(d), "· applied ·") })
	v := changesTab(d)
	for _, want := range []string{"· applied · 1 path · 1 of 1 applied", "README.md (modify): applied"} {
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
	// A command on a record that is still being read is refused, so wait
	// for the opening read to settle first.
	d.until("the record to settle", func(string) bool {
		t := d.app.changesTurn()
		return t != "" && d.app.settled(t)
	})
	d.typeLine("/apply")
	d.until("the apply form with its diff", func(v string) bool {
		return d.app.applyForm != nil && strings.Contains(flat(v), "+new readme") && strings.Contains(flat(v), "base check: every")
	})
	// The form shows the diff and the check before the App lets an Apply
	// through; a key sent in between is refused and the select starts again.
	d.until("the apply to be allowed", func(v string) bool {
		f := d.app.applyForm
		return f != nil && applyBlock(d.app.state.Turns[f.turn], changesInput{content: d.app.content, check: d.app.baseChecks[f.turn]}) == "" &&
			d.app.settled(f.turn) && strings.Contains(flat(v), "· state appliable")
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
		// An applied entry draws no base check (v6 addendum 3, section 2).
		return strings.Contains(v, "· applied · 1 path · 1 of 1 applied") &&
			strings.Contains(v, "README.md (modify): applied") &&
			!strings.Contains(v, "base check:")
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
	// The keys go at once, racing the other client's event on purpose. Either
	// the event's read settles the change set first and the form closes saying
	// nothing is left to apply, or the discard goes out and is refused in
	// words, or the choice lands while the event's read is pending, is refused
	// as being refreshed, and the read then closes the form; each ends in the
	// addendum's sentence.
	for _, k := range huhChoiceKeys(applyChoiceDiscard) {
		d.send(k)
	}
	id := d.app.state.Turns[r.turn].ChangeSet.ID
	d.until("the refusal in words", func(v string) bool {
		return strings.Contains(flat(v), "change set "+id+" is applied; nothing to discard") || strings.Contains(flat(v), "change set "+id+" is applied; nothing to apply")
	})
	d.until("the tab to read applied", func(string) bool { return strings.Contains(changesTab(d), "· applied · 1 path · 1 of 1 applied") })
}

func TestDiscardThroughTheFormShowsDiscardedOnTheChangesTab(t *testing.T) {
	r := startStagedRig(t)
	d := r.d
	d.until("the changes tab loaded", func(string) bool {
		return strings.Contains(changesTab(d), "base check: every path is at its base")
	})
	openForm(d)
	chooseOnForm(r, applyChoiceDiscard)
	d.until("the tab to read discarded", func(string) bool {
		v := changesTab(d)
		return strings.Contains(v, "· discarded · 1 path") && strings.Contains(v, "README.md (modify): not applied")
	})
}

func TestAttachedAfterAnApplyShowsApplied(t *testing.T) {
	r := startStagedRig(t)
	applyElsewhere(t, r)
	// The second client opens the conversation the first one created.
	second := attachDriver(t, r.paths, r.dir, WithConversation(r.d.app.state.Scope.ConversationID, []string{r.turn}))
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
		return strings.Contains(changesTab(second), "· applied · 1 path · 1 of 1 applied")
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
		return strings.Contains(v, "· applied · 1 path · 1 of 1 applied") &&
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
		return strings.Contains(changesTab(d), "· discarded · 1 path")
	})
}

// A TUI that attaches while a restarted engine is still opening its run sees
// the recovery of an apply the crash left unfinished, without acting itself.
func TestAttachedDuringStartupTabReadsTheRecoveredApply(t *testing.T) {
	r := startStagedRig(t)
	d := r.d
	d.until("the changes tab loaded", func(string) bool {
		return strings.Contains(changesTab(d), "base check: every path is at its base")
	})
	cs, err := r.h.Store.ChangeSetForTurn(r.turn)
	if err != nil {
		t.Fatal(err)
	}

	// The turn's terminal deliveries may still be in flight once it reads
	// approved. The engine stops only after each has ended, so the restart
	// recovers the apply and nothing else.
	for deadline := time.Now().Add(10 * time.Second); !r.deliveriesEnded(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the turn's terminal deliveries never ended")
		}
	}
	if err := r.h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	<-r.srv.done
	// The engine died mid-apply: the file is written, its outcome is not.
	if err := os.WriteFile(filepath.Join(r.dir, stagedPath), []byte("new readme\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.h.Store.Tx(func(tx *journal.Tx) error { return tx.BeginApply(cs.ID, false) }); err != nil {
		t.Fatal(err)
	}

	// The restarted engine serves clients from run_opened, as the daemon
	// does, and holds there until the TUI has attached and read the turn.
	opened, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan struct{})
	var srv *server.Server
	eng, err := engine.New(engine.Options{
		Store:           r.h.Store,
		Hub:             r.h.Hub,
		RosterPath:      r.h.RosterPath,
		EngineVersion:   enginetest.EngineVersion,
		Clock:           r.h.Clock,
		NoStartupProbes: true,
		NewAdapter: func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error) {
			return fake.New(nil, fake.Options{DefaultReportedModel: enginetest.DefaultReportedModel}), enginetest.AdapterVersion, nil
		},
		OnRunOpened: func() error {
			if err := srv.Listen(); err != nil {
				return err
			}
			go func() {
				_ = srv.Serve(ctx)
				close(served)
			}()
			close(opened)
			<-release
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv = server.New(server.Options{Paths: r.paths, Engine: eng, Store: r.h.Store, Hub: r.h.Hub})
	t.Cleanup(func() {
		cancel()
		select {
		case <-opened:
			<-served
		default:
		}
		_ = srv.Close()
		_ = eng.Stop(context.Background())
	})
	started := make(chan error, 1)
	go func() { started <- eng.Start() }()
	select {
	case <-opened:
	case err := <-started:
		t.Fatalf("the restarted engine stopped before opening its run: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("the restarted engine never opened its run")
	}

	d.until("the TUI to attach during startup and read the unfinished apply", func(string) bool {
		v := changesTab(d)
		return d.app.state.ConnState == ConnStateConnected && strings.Contains(v, "· partial · 1 path · 0 of 1 applied") &&
			strings.Contains(v, "README.md (modify): pending")
	})
	close(release)
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	d.until("the tab to read the recovered apply without any action here", func(string) bool {
		v := changesTab(d)
		// Recovery records each path's outcome and leaves the set partial;
		// the human decides whether to apply again.
		return strings.Contains(v, "· partial · 1 path · 1 of 1 applied") &&
			strings.Contains(v, "README.md (modify): applied") &&
			strings.Contains(v, "base check: every path is at its new content")
	})
}
