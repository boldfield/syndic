package server_test

import (
	"os"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Section 10, line 4: a set is accepted while an apply runs, for the very
// conversation the apply belongs to, stores its row, and the apply completes.
func TestConversationSandboxAcceptedForTheConversationBeingApplied(t *testing.T) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	h := enginetest.New(t, toolRoster+optOutRoster, map[string][]fake.Step{
		"author":   {toolStep(writeCall("w-n1.txt", "n1.txt", "one\n")), enginetest.Reply(authorText)},
		"reviewer": {approve()},
	}, enginetest.WithBeforeApply(func(string) {
		entered <- struct{}{}
		<-release
	}))
	dir := workspaceDir(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	reply, err := h.Engine.Submit(toolSubmit("s1", dir))
	if err != nil {
		t.Fatal(err)
	}
	awaitTurnEnd(t, h, reply.TurnID)
	if row, err := h.Store.GetTurn(reply.TurnID); err != nil || row.TerminalState != engine.StateApproved {
		t.Fatalf("turn = %+v, %v, want approved", row, err)
	}
	t.Cleanup(unblock)
	type result struct {
		reply wire.ApplyReply
		err   error
	}
	done := make(chan result, 1)
	go func() {
		r, err := s.dial().Apply(ctxT(t), reply.TurnID)
		done <- result{r, err}
	}()
	select {
	case <-entered:
	case res := <-done:
		t.Fatalf("apply returned before it reached the hook: %+v, %v", res.reply, res.err)
	case <-time.After(enginetest.WaitTimeout):
		t.Fatal("apply never reached the hook")
	}
	got, err := s.dial().SetConversationSandbox(ctxT(t), reply.ConversationID, true)
	if err != nil || !got.OptOut || got.Seq == 0 {
		t.Fatalf("set for the applying conversation = %+v, %v", got, err)
	}
	if state, err := h.Store.ConversationSandbox(reply.ConversationID); err != nil || !state.OptOut {
		t.Fatalf("stored = %+v, %v", state, err)
	}
	unblock()
	res := <-done
	if res.err != nil || res.reply.State != journal.ChangeSetApplied {
		t.Fatalf("apply = %+v, %v, want applied", res.reply, res.err)
	}
	if b, err := os.ReadFile(dir + "/n1.txt"); err != nil || string(b) != "one\n" {
		t.Fatalf("n1.txt = %q, %v", b, err)
	}
}

// asBeforeTheMigration makes a finished turn one from before the migration:
// its state columns are emptied and its run's manifest is replaced by
// manifest.
func asBeforeTheMigration(t *testing.T, h *enginetest.Harness, turnID, manifest string) {
	t.Helper()
	conn := h.DB.Conn()
	for _, trigger := range []string{"turns_sandbox_state_immutable", "turns_opt_out_not_applied_immutable", "runs_manifest_immutable"} {
		if _, err := conn.Exec(`DROP TRIGGER IF EXISTS ` + trigger); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.Exec(`UPDATE turns SET sandbox_state = NULL, opt_out_not_applied = NULL WHERE id = ?`, turnID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE runs SET manifest = ? WHERE id = (SELECT run_id FROM turns WHERE id = ?)`, manifest, turnID); err != nil {
		t.Fatal(err)
	}
}

// wantStateColumnEmpty asserts the turn's state column was not written.
func wantStateColumnEmpty(t *testing.T, h *enginetest.Harness, turnID string) {
	t.Helper()
	var empty int
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM turns WHERE id = ? AND sandbox_state IS NULL`, turnID).Scan(&empty); err != nil || empty != 1 {
		t.Fatalf("the state column was written (%d, %v)", empty, err)
	}
}

// Section 10, lines 24 and 27a: the turn reply carries sandbox "unknown" for a
// turn from before the migration whose admitting run's manifest gives no
// setting, an empty manifest included, and the turn's state column stays empty.
func TestTurnReplyCarriesSandboxUnknownWhenTheRunsManifestGivesNoSetting(t *testing.T) {
	for name, manifest := range map[string]string{
		"a manifest without exec_sandbox": `{"roster":{}}`,
		"an empty manifest":               ``,
	} {
		t.Run(name, func(t *testing.T) {
			scripts := map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}
			h := enginetest.New(t, enginetest.RosterTOML+optOutRoster, scripts)
			s := serveWith(t, h.Engine, h.Store, h.Hub, nil)
			reply, err := s.dial().Submit(ctxT(t), soloReq("s1"))
			if err != nil {
				t.Fatal(err)
			}
			awaitTurnEnd(t, h, reply.TurnID)
			wantTurnSandbox(t, s, reply.TurnID, "")
			asBeforeTheMigration(t, h, reply.TurnID, manifest)
			wantTurnSandbox(t, s, reply.TurnID, "unknown")
			wantStateColumnEmpty(t, h, reply.TurnID)
		})
	}
}

// Section 10, line 27a's last clause, on the wire: a turn from before the
// migration under an unchanged roster with sandbox = "required", whose
// admitting run's manifest has an exec_sandbox (a preset granted exec), reads
// required, so the turn reply omits sandbox, and the state column stays empty.
func TestTurnReplyOmitsSandboxForARequiredTurnFromBeforeTheMigration(t *testing.T) {
	for name, manifest := range map[string]string{
		"a confining backend": `{"exec_sandbox":{"backend":"linux-namespaces","config":{},"presets":{},"proxy":false}}`,
		"no backend found":    `{"exec_sandbox":{"backend":null,"config":{},"presets":{},"proxy":false}}`,
	} {
		t.Run(name, func(t *testing.T) {
			scripts := map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}
			h := enginetest.New(t, enginetest.RosterTOML, scripts)
			s := serveWith(t, h.Engine, h.Store, h.Hub, nil)
			reply, err := s.dial().Submit(ctxT(t), soloReq("s1"))
			if err != nil {
				t.Fatal(err)
			}
			awaitTurnEnd(t, h, reply.TurnID)
			asBeforeTheMigration(t, h, reply.TurnID, manifest)
			members := turnMembers(t, s, reply.TurnID)
			if raw, ok := members["sandbox"]; ok {
				t.Errorf("turn reply has sandbox %s", raw)
			}
			if _, ok := members["turn_id"]; !ok {
				t.Errorf("turn reply %v is not the turn's", members)
			}
			wantStateColumnEmpty(t, h, reply.TurnID)
		})
	}
}
