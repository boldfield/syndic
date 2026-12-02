package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// Acceptance of milestone H through the daemon's real MCP seam: the real
// client against a fake server, under the real engine and the fake adapter.

const acceptSecret = "accept-credential-value-7f3a9c"
const acceptAuth = `auth = { source = "env", name = "TOK" }`

// journalDump is every column of every table of the journal, as text.
func journalDump(t *testing.T, h *enginetest.Harness) string {
	t.Helper()
	conn := h.DB.Conn()
	rows, err := conn.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	_ = rows.Close()
	var sb strings.Builder
	for _, tbl := range tables {
		r, err := conn.Query(`SELECT * FROM "` + tbl + `"`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := r.Columns()
		for r.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := r.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for _, v := range vals {
				switch x := v.(type) {
				case []byte:
					sb.Write(x)
				case sql.RawBytes:
					sb.Write(x)
				default:
					fmt.Fprint(&sb, x)
				}
				sb.WriteByte('|')
			}
			sb.WriteByte('\n')
		}
		_ = r.Close()
	}
	return sb.String()
}

// staticDigests are the keyed digests of static credentials the login store
// under dir recorded.
func staticDigests(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var d struct {
			Statics map[string]struct {
				Digest string `json:"digest"`
			} `json:"statics"`
		}
		if json.Unmarshal(raw, &d) != nil {
			continue
		}
		for _, s := range d.Statics {
			if s.Digest != "" {
				out = append(out, s.Digest)
			}
		}
	}
	return out
}

// requestsText is every request the adapter received, as text.
func requestsText(t *testing.T, a *fake.Adapter) string {
	t.Helper()
	var sb strings.Builder
	for _, c := range a.Calls() {
		for _, v := range []any{c.Request.Envelope, c.Request.Messages, c.Request.Tools} {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			sb.Write(b)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

// noTrace fails if any needle is in a journal row, an event, or a request any
// participant's adapter received (the transcript is in the journal's rows).
func noTrace(t *testing.T, h *enginetest.Harness, needles ...string) {
	t.Helper()
	var haystacks = map[string]string{"journal rows": journalDump(t, h)}
	evs, err := h.Store.EventsSince(0, 100000)
	if err != nil {
		t.Fatal(err)
	}
	var evb strings.Builder
	for _, e := range evs {
		evb.WriteString(e.Kind)
		evb.Write(e.Data)
		evb.WriteByte('\n')
	}
	haystacks["events"] = evb.String()
	for id, a := range h.Adapters {
		haystacks["requests of "+id] = requestsText(t, a)
	}
	for _, n := range needles {
		if n == "" {
			t.Fatal("empty needle")
		}
		for where, hay := range haystacks {
			if strings.Contains(hay, n) {
				t.Errorf("%q is in the %s", n, where)
			}
		}
	}
}

// A read call in a review turn through the real client: the call is sent
// once, its result reaches the reviewer, and the credential the server
// holds, which the server returns in its result, is in no journal row, event
// or model request.
func TestAcceptReadCallInAReviewTurnLeavesNoCredential(t *testing.T) {
	srv := mcptest.New(mcptest.Config{
		Tools: []json.RawMessage{mcptest.NewTool("alpha", "searches")},
		Calls: map[string][]mcptest.Reply{"alpha": {mcptest.TextResult("found it, token " + acceptSecret)}},
	})
	hs := srv.HTTP(t)
	dir := t.TempDir()
	opts := newMCPOptions(fixedSecrets{acceptSecret}, client.NewLoginStore(dir), nil)
	h := startCall(t, srv, callRoster(hs.URL, acceptAuth), opts, map[string][]fake.Step{
		"author":   {callStep(toolCall("c1", "mcp_0_alpha", `{"q":"a"}`)), allowStep(), enginetest.Reply(callAuthorText)},
		"reviewer": {approveVerdict()},
	})
	turn := submitPreset(t, h, "mcpreview")
	if row := waitTerminal(t, h, turn); row.TerminalState != engine.StateApproved {
		t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
	}
	if n := srv.Count("tools/call"); n != 1 {
		t.Fatalf("server received %d tools/call, want 1", n)
	}
	rows := journaledMCPCalls(t, h, turn)
	if len(rows) != 1 || rows[0].State != journal.MCPStateResult || !strings.Contains(resultOf(t, h, rows[0]), "found it") {
		t.Fatalf("journaled %+v", rows)
	}
	if !strings.Contains(requestsText(t, h.Adapters["reviewer"]), "found it") {
		t.Fatal("the result did not reach the reviewer")
	}
	needles := append([]string{acceptSecret}, staticDigests(t, dir)...)
	if len(needles) < 2 {
		t.Fatal("the login store recorded no digest of the credential")
	}
	noTrace(t, h, needles...)
}

// An effect staged, approved and applied through the real client leaves no
// credential in a journal row, event or model request either, and a set that
// stopped at its first effect is continued by naming that effect.
func TestAcceptEffectAppliedStoppedAndContinuedLeavesNoCredential(t *testing.T) {
	srv := effectServer(mcptest.ErrorReply(-32000, "no, token "+acceptSecret), mcptest.TextResult("two, token "+acceptSecret))
	hs := srv.HTTP(t)
	dir := t.TempDir()
	opts := newMCPOptions(fixedSecrets{acceptSecret}, client.NewLoginStore(dir), nil)
	h := startCall(t, srv, effectRoster(callRoster(hs.URL, acceptAuth)), opts, stagedAuthor(`{"q":"a"}`, `{"q":"b"}`))
	turn, _ := stageAndApprove(t, h)
	if n := srv.Count("tools/call"); n != 0 {
		t.Fatalf("%d tools/call before apply", n)
	}
	reply, err := h.Engine.Apply(turn)
	if err != nil {
		t.Fatal(err)
	}
	if reply.EffectsState != journal.EffectSetStopped || len(reply.Effects) != 2 || srv.Count("tools/call") != 1 {
		t.Fatalf("first apply %+v, %d tools/call", reply, srv.Count("tools/call"))
	}
	if r, err := h.Engine.Apply(turn); err != nil || r.EffectsState != journal.EffectSetStopped || srv.Count("tools/call") != 1 {
		t.Fatalf("apply on a stopped set: %+v, %v, %d tools/call", r, err, srv.Count("tools/call"))
	}
	if _, err := h.Engine.ApplyAfter(turn, reply.Effects[1].EffectID); err == nil {
		t.Fatal("continue_after naming another effect was accepted")
	}
	reply, err = h.Engine.ApplyAfter(turn, reply.Effects[0].EffectID)
	if err != nil {
		t.Fatal(err)
	}
	if reply.EffectsState != journal.EffectSetClosed || srv.Count("tools/call") != 2 {
		t.Fatalf("continued apply %+v, %d tools/call", reply, srv.Count("tools/call"))
	}
	needles := append([]string{acceptSecret}, staticDigests(t, dir)...)
	if len(needles) < 2 {
		t.Fatal("the login store recorded no digest of the credential")
	}
	noTrace(t, h, needles...)
}

// With protocol = "auto" over HTTP the listing sends initialize exactly when
// detection shows the legacy revision, and a server it leaves unoffered is
// sent none.
func TestAcceptAutoDetectionSendsInitializeOnlyForLegacy(t *testing.T) {
	unsupported := func(status int, supported ...string) *mcptest.Reply {
		return &mcptest.Reply{Status: status, Error: &mcptest.RPCError{
			Code: mcptest.CodeUnsupportedVersion, Message: "unsupported",
			Data: map[string]any{"supported": supported, "requested": mcptest.Current},
		}}
	}
	cases := []struct {
		name     string
		discover *mcptest.Reply
		legacy   bool
	}{
		{"400 lists legacy", unsupported(400, mcptest.Legacy), true},
		{"404 lists legacy", unsupported(404, mcptest.Legacy), true},
		{"405 lists legacy", unsupported(405, mcptest.Legacy), true},
		{"400 empty body", &mcptest.Reply{Status: 400, Silent: true}, true},
		{"404 empty body", &mcptest.Reply{Status: 404, Silent: true}, true},
		{"405 empty body", &mcptest.Reply{Status: 405, Silent: true}, true},
		{"400 lists neither", unsupported(400, "2024-11-05"), false},
		{"404 lists neither", unsupported(404, "2024-11-05"), false},
		{"405 lists neither", unsupported(405, "2024-11-05"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := mcptest.New(mcptest.Config{
				Revisions: []string{mcptest.Legacy}, SessionID: "sess", Discover: c.discover,
				Tools: []json.RawMessage{mcptest.NewTool("alpha", "searches")},
			})
			hs := srv.HTTP(t)
			opts := newMCPOptions(noSecrets{}, nil, nil)
			cfg := config.MCPServer{Transport: "http", URL: hs.URL, Protocol: mcp.ProtocolAuto}
			got, err := opts.List(context.Background(), "docs", cfg, mcp.ListOptions{})
			if c.legacy {
				if err != nil || got.Revision != mcptest.Legacy {
					t.Fatalf("listing: %+v, %v", got, err)
				}
				if n := srv.Count("initialize"); n != 1 {
					t.Fatalf("%d initialize, want 1", n)
				}
				return
			}
			if err == nil {
				t.Fatalf("a server listing neither revision was offered: %+v", got)
			}
			if n := srv.Count("initialize"); n != 0 {
				t.Fatalf("%d initialize sent to an unoffered server", n)
			}
		})
	}
}
