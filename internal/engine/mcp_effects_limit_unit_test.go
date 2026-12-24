package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/tools"
)

// stagingFixture is an engine with one offered MCP effect tool and a journaled
// attempt to hang calls on, so the staging effects can be run under a limit
// that an allowance set (the engine-level allowance never falls below the
// floor, which is longer than any of these acknowledgements).
type stagingFixture struct {
	e       *Engine
	t       *openTurn
	store   *journal.Store
	attempt string
	next    int
}

func newStagingFixture(t *testing.T) *stagingFixture {
	t.Helper()
	db, err := journal.Open(t.TempDir() + "/j.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := journal.NewStore(db)
	f := &stagingFixture{store: store}
	var turn string
	if err := store.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun(json.RawMessage(`{}`))
		if err != nil {
			return err
		}
		if turn, err = tx.CreateTurn(run, "review", nil); err != nil {
			return err
		}
		f.attempt, err = tx.BeginAttempt(turn, "author", "author", 1, nil, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	roster := &config.Roster{MCP: &config.MCPConfig{Servers: map[string]config.MCPServer{
		"docs": {Transport: config.MCPTransportHTTP, Tools: map[string]string{"act": config.MCPClassEffect}},
	}}}
	schema, err := compileMCPSchema(schemaDef(`{"type":"object"}`))
	if err != nil {
		t.Fatal(err)
	}
	mt := &mcpTurn{offered: map[mcp.Tool]mcpOffered{
		{Server: "docs", Tool: "act"}: {server: "docs", tool: "act", class: config.MCPClassEffect, identity: "id", schema: schema},
	}}
	f.e = &Engine{roster: roster, store: store}
	f.t = &openTurn{id: turn, author: "author", mcp: mt}
	return f
}

// call journals an accepted call and returns it.
func (f *stagingFixture) call(t *testing.T, name string) journal.ToolCall {
	t.Helper()
	var c journal.ToolCall
	if err := f.store.Tx(func(tx *journal.Tx) error {
		var err error
		c, err = tx.RecordToolCall(f.attempt, f.next, fmt.Sprintf("p%d", f.next), name, "read", []byte(`{}`))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.next++
	return c
}

// result is the journaled result of the call.
func (f *stagingFixture) result(t *testing.T, c journal.ToolCall) journal.ToolCall {
	t.Helper()
	var got journal.ToolCall
	if err := f.store.Tx(func(tx *journal.Tx) error {
		var err error
		got, err = tx.GetToolCall(c.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got.Result == nil {
		t.Fatal("call has no result")
	}
	return got
}

func wantRefusal(t *testing.T, got journal.ToolCall, res tools.Result, code, text string, limit int64, source string) {
	t.Helper()
	if res.ErrorCode != code || string(res.Content) != text {
		t.Errorf("result %q %q, want %q %q", res.ErrorCode, res.Content, code, text)
	}
	r := got.Result
	if r.ErrorCode != code || r.Entered == nil || !*r.Entered || r.ResultLimit == nil || *r.ResultLimit != limit || r.LimitSource == nil || *r.LimitSource != source {
		t.Errorf("recorded %+v, want %s entered under a limit of %d from %s", r, code, limit, source)
	}
}

var noRecheck = func() error { return nil }

// A staged MCP effect whose acknowledgement is over an allowance-set limit
// stages nothing: the result is context_limit with the fixed text, entered is
// true with the allowance recorded, and the turn's effects are unchanged.
func TestMCPStageEffectOverAllowanceIsContextLimit(t *testing.T) {
	f := newStagingFixture(t)
	eff := f.e.mcpStageEffect(f.t, "author", f.attempt, mcp.Entry{Name: "mcp_0_act", Server: "docs", Tool: "act"}, nil, false)
	c := f.call(t, "mcp_0_act")
	ack := "Staged as e1. Nothing was sent: the call will run only if the candidate is approved and the human applies it. To remove it, call " + tools.NameUnstageEffect + ` with effect_id "e1".`
	res, err := eff(c, tools.CallLimit{Bytes: 100, FromAllowance: true}, json.RawMessage(`{}`), noRecheck)
	if err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, f.result(t, c), res, tools.ErrCodeContextLimit, tools.StagingRefusalText(len(ack), 100), 100, journal.LimitSourceAllowance)
	if !strings.Contains(string(res.Content), "the allowance is 100; nothing was staged") || len(f.t.effects) != 0 || f.t.effectSeq != 0 {
		t.Errorf("text %q, effects %d, seq %d: want a refusal that staged nothing", res.Content, len(f.t.effects), f.t.effectSeq)
	}

	// Within the limit the same call stages and delivers the acknowledgement.
	c2 := f.call(t, "mcp_0_act")
	res, err = eff(c2, tools.CallLimit{Bytes: len(ack), FromAllowance: true}, json.RawMessage(`{}`), noRecheck)
	if err != nil || res.ErrorCode != "" || string(res.Content) != ack || len(f.t.effects) != 1 || f.t.effects[0].ID != "e1" {
		t.Fatalf("within the limit: %q %q %v, effects %d", res.ErrorCode, res.Content, err, len(f.t.effects))
	}
}

// An unstage_effect whose acknowledgement is over the limit removes nothing:
// the effect stays staged, with context_limit under an allowance and
// too_large under the configured limit, and entered is true.
func TestMCPUnstageEffectOverTheLimitRemovesNothing(t *testing.T) {
	f := newStagingFixture(t)
	f.t.effects = []stagedEffect{{ID: "e1", Server: "docs", Tool: "act"}}
	f.t.effectSeq = 1
	eff := f.e.mcpUnstageEffect(f.t, f.attempt, nil)
	args := json.RawMessage(`{"effect_id":"e1"}`)
	ack := "Effect e1 is removed and will not run."

	c := f.call(t, tools.NameUnstageEffect)
	res, err := eff(c, tools.CallLimit{Bytes: 10, FromAllowance: true}, args, noRecheck)
	if err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, f.result(t, c), res, tools.ErrCodeContextLimit, tools.StagingRefusalText(len(ack), 10), 10, journal.LimitSourceAllowance)
	if len(f.t.effects) != 1 {
		t.Fatalf("effects %d after an allowance refusal, want e1 still staged", len(f.t.effects))
	}

	c = f.call(t, tools.NameUnstageEffect)
	res, err = eff(c, tools.CallLimit{Bytes: 16}, args, noRecheck)
	if err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, f.result(t, c), res, tools.ErrCodeTooLarge, tools.TooLargeText(16), 16, journal.LimitSourceConfigured)
	if len(f.t.effects) != 1 {
		t.Fatalf("effects %d after a configured refusal, want e1 still staged", len(f.t.effects))
	}

	// Within the limit it removes the effect and delivers the acknowledgement.
	c = f.call(t, tools.NameUnstageEffect)
	res, err = eff(c, tools.CallLimit{Bytes: len(ack), FromAllowance: true}, args, noRecheck)
	if err != nil || res.ErrorCode != "" || string(res.Content) != ack || len(f.t.effects) != 0 {
		t.Fatalf("within the limit: %q %q %v, effects %d", res.ErrorCode, res.Content, err, len(f.t.effects))
	}
}
