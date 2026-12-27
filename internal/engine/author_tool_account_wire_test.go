package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// authorToolsEvents reads a turn's author_tools events in order.
func authorToolsEvents(t *testing.T, h *enginetest.Harness, turn string) []wire.EvAuthorTools {
	t.Helper()
	evs, err := h.Store.TurnEventsOfKinds(turn, []string{wire.EventKindAuthorTools}, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []wire.EvAuthorTools
	for _, ev := range evs {
		var body wire.EvAuthorTools
		if err := json.Unmarshal(ev.Data, &body); err != nil {
			t.Fatal(err)
		}
		out = append(out, body)
	}
	return out
}

// The event is emitted once, at the round's first author request, with the
// account the journal holds and no figures.
func TestAuthorToolsEventAtTheFirstAuthorRequest(t *testing.T) {
	h := enginetest.New(t, toolRoster("5"), map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}, refereeOpts()...)
	turn := submitAccountSolo(t, h, "s1", "readsolo", workspaceDir(t))
	evs := authorToolsEvents(t, h, turn)
	if len(evs) != 1 {
		t.Fatalf("%d author_tools events, want 1", len(evs))
	}
	ev := evs[0]
	acct, _ := accountOf(t, h, turn, 0)
	if ev.TurnID != turn || ev.Round != 0 || ev.Participant != "author" || ev.Line != acct.Line {
		t.Errorf("event %+v", ev)
	}
	if len(ev.Offered) != len(acct.Offered) || len(ev.Offered) == 0 || ev.Withdrawn == nil || ev.Withheld == nil {
		t.Errorf("event lists %+v do not match the account %+v", ev, acct)
	}
	if ev.Calls != nil || ev.Bound != nil || ev.Limit != "" || ev.AccountRef != "" {
		t.Errorf("event carries figures or a ref: %+v", ev)
	}
}

// Each revision round emits its own event at its first author request, and
// nothing else adds one.
func TestAuthorToolsEventForEachRevisionRound(t *testing.T) {
	roster := strings.Replace(toolRoster("5"), "max_rounds = 0", "max_rounds = 2", 1)
	scripts := map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText), enginetest.Reply(revisedText)},
		"reviewer": {blockStep("b1"), v2Verdict("1", "approve", "", "b1 withdrawn")},
	}
	h := enginetest.New(t, roster, scripts, refereeOpts()...)
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	evs := authorToolsEvents(t, h, reply.TurnID)
	if len(evs) != 2 || evs[0].Round != 0 || evs[1].Round != 1 {
		t.Fatalf("author_tools events %+v, want exactly one for round 0 and one for round 1", evs)
	}
}

// A withdrawal emits the event again, in its own transaction, with the tool
// moved to withdrawn.
func TestAuthorToolsEventOnAWithdrawal(t *testing.T) {
	be := passingBackend(allCaps)
	be.Push(sandbox.FakeSelfTestScripts(sandbox.CheckDetach, false)...)
	var h *enginetest.Harness
	opts := execOpts(t, be, fakeShell(t, "bash"), enginetest.WithBeforeToolEffect(func(turnID, _, _ string) {
		h.Engine.ExecBeforeCommand(context.Background(), turnID)
	}))
	h = enginetest.New(t, execRoster("\n[tools]\nmax_calls_per_turn = 5\n"), map[string][]fake.Step{
		"author": {toolStepWith(call("c1", tools.NameListDir, `{"path":"."}`)), enginetest.Reply(authorText)},
	}, opts...)
	turn := submitAccountSolo(t, h, "s1", "exec", workspaceDir(t))
	evs := authorToolsEvents(t, h, turn)
	if len(evs) != 2 {
		t.Fatalf("%d author_tools events, want 2", len(evs))
	}
	if len(evs[0].Withdrawn) != 0 {
		t.Errorf("first event withdrawn %v", evs[0].Withdrawn)
	}
	if len(evs[1].Withdrawn) != 1 || evs[1].Withdrawn[0] != (wire.AuthorToolReason{Name: tools.NameBash, Reason: "self_test_failed"}) {
		t.Errorf("second event withdrawn %v", evs[1].Withdrawn)
	}
	for _, o := range evs[1].Offered {
		if o.Name == tools.NameBash {
			t.Error("bash is still offered in the second event")
		}
	}
}

// bigAccountRound writes round 1 of a turn as an account whose lists encode to more than the inline limit.
func bigAccountRound(t *testing.T, h *enginetest.Harness, turn string) *journal.AuthorToolAccount {
	t.Helper()
	long := strings.Repeat("t", 120)
	var offered []journal.AuthorToolOffered
	for i := 0; i < 150; i++ {
		offered = append(offered, journal.AuthorToolOffered{
			Name:         fmt.Sprintf("srv/%s%03d", long, i),
			ProviderName: fmt.Sprintf("mcp_1_%d", i),
		})
	}
	var withheld []journal.AuthorToolReason
	for i := 0; i < 50; i++ {
		withheld = append(withheld, journal.AuthorToolReason{Name: fmt.Sprintf("other/%s%03d", long, i), Reason: "pin_mismatch"})
	}
	var acct *journal.AuthorToolAccount
	err := h.Store.Tx(func(tx *journal.Tx) error {
		if err := tx.WriteAuthorToolAccount(journal.AuthorToolAccountInput{
			TurnID: turn, Round: 1, Participant: "author", Line: journal.AuthorToolsLineWithheld,
			Offered: offered, Withheld: withheld,
		}); err != nil {
			return err
		}
		if err := tx.WriteAuthorToolFigures(turn, 1, journal.AuthorToolFigures{Calls: 3, Bound: 5, Limit: journal.AuthorToolsLimitNotReached, Allowance: journal.AuthorToolsAllowanceNotExhausted}); err != nil {
			return err
		}
		var err error
		acct, _, err = tx.AuthorToolAccount(turn, 1)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return acct
}

// Lists over 16 KiB are carried by account_ref: the lists are absent, line and
// the figures stay, the frame is under the limit and the ref's bytes are the
// account without its calls and limit lines.
func TestAuthorToolsLargeAccountIsCarriedByRef(t *testing.T) {
	h := enginetest.New(t, toolRoster("5"), map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}, refereeOpts()...)
	turn := submitAccountSolo(t, h, "s1", "readsolo", workspaceDir(t))
	acct := bigAccountRound(t, h, turn)

	var out *wire.AuthorTools
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		out, err = engine.AuthorToolsWire(tx, acct)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if out.AccountRef == "" || out.Line != journal.AuthorToolsLineWithheld || out.Calls == nil || *out.Calls != 3 || *out.Bound != 5 || out.Limit != "not-reached" {
		t.Fatalf("wire account %+v", out)
	}
	frame := wire.NewEvent(1, wire.EventKindAuthorTools, time.Now(), mustJSON(t, out))
	frame.V = wire.ProtocolVersion
	data, _ := json.Marshal(frame)
	if len(data) >= wire.MaxFrameBytes || len(data) > 1<<10 {
		t.Errorf("frame of %d bytes", len(data))
	}
	var generic map[string]any
	if err := json.Unmarshal(mustJSON(t, out), &generic); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"offered", "withdrawn", "withheld"} {
		if _, ok := generic[k]; ok {
			t.Errorf("%s is present beside account_ref", k)
		}
	}
	sum := strings.TrimPrefix(out.AccountRef, "content:")
	var body []byte
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		body, err = tx.Content(sum)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.HasPrefix(text, "syndic-author-tools/v1\noffered 150\n") || !strings.Contains(text, "\nwithdrawn 0\nwithheld 50\n") ||
		strings.Contains(text, "calls ") || strings.Contains(text, "limit ") || !strings.HasSuffix(text, " pin_mismatch\n") {
		t.Errorf("canonical bytes %q ...", text[:min(len(text), 120)])
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A small account stays inline, empty lists included.
func TestAuthorToolsSmallAccountStaysInline(t *testing.T) {
	var out *wire.AuthorTools
	acct := &journal.AuthorToolAccount{TurnID: "t", Participant: "author", Line: "none",
		Offered: []journal.AuthorToolOffered{}, Withdrawn: []journal.AuthorToolReason{}, Withheld: []journal.AuthorToolReason{}}
	h := enginetest.New(t, toolRoster("5"), map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}, refereeOpts()...)
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		out, err = engine.AuthorToolsWire(tx, acct)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got := string(mustJSON(t, out))
	want := `{"turn_id":"t","round":0,"participant":"author","line":"none","offered":[],"withdrawn":[],"withheld":[]}`
	if got != want {
		t.Errorf("got %s", got)
	}
}
