package engine_test

import (
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

var updateSelectorGolden = flag.Bool("update-selector-golden", false, "rewrite the selector request golden files")

const selectorLabel = "selector:local:llama3"

// turnAttempts reads the attempts of a turn in the order they began.
func turnAttempts(t *testing.T, h *enginetest.Harness, turnID string) []journal.AttemptRow {
	t.Helper()
	var rows []journal.AttemptRow
	if err := h.Store.Tx(func(tx *journal.Tx) (err error) {
		rows, err = tx.ListAttempts(turnID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return rows
}

// selectorAttempt is the turn's one attempt in the selector's phase.
func selectorAttempt(t *testing.T, h *enginetest.Harness, turnID string) journal.AttemptRow {
	t.Helper()
	var found []journal.AttemptRow
	for _, a := range turnAttempts(t, h, turnID) {
		if a.Phase == "selector" {
			found = append(found, a)
		}
	}
	if len(found) != 1 {
		t.Fatalf("turn %s has %d selector attempts, want 1", turnID, len(found))
	}
	return found[0]
}

// holdsOf lists the capacity holds of the journal: attempt, and how it was
// released, empty while it is held.
func holdsOf(t *testing.T, h *enginetest.Harness) map[string]string {
	t.Helper()
	rows, err := h.DB.Conn().Query(`SELECT attempt_id, COALESCE(released_how, '') FROM capacity_holds`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var id, how string
		if err := rows.Scan(&id, &how); err != nil {
			t.Fatal(err)
		}
		out[id] = how
	}
	return out
}

// otherSelectorRoster puts the selector on a model of its own, whose probe
// record the test shapes.
func otherSelectorRoster(selectorExtra, extra string) string {
	toml := selectorRoster(selectorExtra, extra)
	toml = strings.Replace(toml, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "llama5"]`, 1)
	return strings.Replace(toml, `model = "llama3"
endpoint = "local"
candidates`, `model = "llama5"
endpoint = "local"
candidates`, 1)
}

func llama5Options(opts ...enginetest.Option) []enginetest.Option {
	return append([]enginetest.Option{enginetest.WithModelToolCalls("local", "llama5", transport.TriYes)}, opts...)
}

// A valid answer naming deliberate yields a turn whose participant requests
// equal those of the same input submitted with the preset, apart from
// identities and delimiters; its transcript and totals also hold the
// selector's attempt.
func TestSelectorAnswerNamingDeliberateRunsAsADeliberateSubmit(t *testing.T) {
	scripts := func() map[string][]fake.Step {
		return map[string][]fake.Step{
			"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope)},
			"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
		}
	}
	requests := func(h *enginetest.Harness, norm *idNormalizer) map[string][]string {
		out := map[string][]string{}
		for _, id := range []string{"author", "reviewer"} {
			for _, c := range h.Adapters[id].Calls() {
				if c.Request.Envelope.Phase == "selector" {
					continue
				}
				out[id] = append(out[id], norm.json(t, struct {
					Envelope        transport.AttemptEnvelope
					Model           string
					Messages        []transport.Message
					MaxOutputTokens int
					Tools           []transport.Tool
					Deadline        time.Time
				}{c.Request.Envelope, c.Request.Model, c.Request.Messages, c.Request.MaxOutputTokens, c.Request.Tools, c.Request.Deadline}))
			}
		}
		return out
	}

	explicit := enginetest.New(t, selectorRoster("", ""), scripts(), enginetest.WithRand(constReader(0)))
	preset := "deliberate"
	want, err := explicit.Engine.Submit(wire.SubmitRequest{SubmissionID: "p1", Input: "q", Preset: &preset})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, explicit, want.TurnID, engine.StateApproved, "all_approved")

	h := enginetest.New(t, selectorRoster("", ""), withSelectorSteps(scripts(), selectorAnswer("deliberate", "a design question")), enginetest.WithRand(constReader(0)))
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	sel := selectionOf(t, h, reply.TurnID)
	if sel.Preset != "deliberate" || sel.By != "selector" || sel.Cause != "" {
		t.Fatalf("selection = %+v", sel)
	}

	a, b := requests(explicit, newIDNormalizer()), requests(h, newIDNormalizer())
	if len(a["author"]) != 3 || len(a["reviewer"]) != 3 {
		t.Fatalf("explicit requests = %v", a)
	}
	for _, id := range []string{"author", "reviewer"} {
		if strings.Join(a[id], "\n") != strings.Join(b[id], "\n") {
			t.Errorf("%s requests differ:\n%s\n---\n%s", id, strings.Join(a[id], "\n"), strings.Join(b[id], "\n"))
		}
	}

	// The selector's attempt is in the transcript, and its charge in the totals.
	att := selectorAttempt(t, h, reply.TurnID)
	if att.Participant != selectorLabel || att.State != "completed" || att.Quarantined {
		t.Fatalf("selector attempt = %+v", att)
	}
	selectorCharge := *att.EstimatedPromptTokens + *att.MaxOutputTokens
	got, base := budgetOf(t, h, reply.TurnID), budgetOf(t, explicit, want.TurnID)
	if got.Charged != base.Charged+selectorCharge || got.Reserved != 0 {
		t.Fatalf("charged %d (reserved %d), want %d + the selector's %d", got.Charged, got.Reserved, base.Charged, selectorCharge)
	}
	var transcript int
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM messages WHERE turn_id = ? AND phase = 'selector'`, reply.TurnID).Scan(&transcript); err != nil || transcript != 1 {
		t.Fatalf("selector messages = %d, %v", transcript, err)
	}
	// The stored request is the one sent, and the reason is by reference.
	var stored []transport.Message
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		var ok bool
		var err error
		stored, _, ok, err = tx.RefereeRequest(att.ID)
		if err == nil && !ok {
			err = os.ErrNotExist
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sent := selectorRequests(h)
	if len(sent) != 1 || len(stored) != 2 || !reflect.DeepEqual(stored, sent[0].Messages) {
		t.Fatalf("stored request = %+v, sent %+v", stored, sent)
	}
	var reasonSHA string
	if err := h.DB.Conn().QueryRow(`SELECT reason_sha256 FROM turn_selections WHERE turn_id = ?`, reply.TurnID).Scan(&reasonSHA); err != nil {
		t.Fatal(err)
	}
	var reason []byte
	if err := h.Store.Tx(func(tx *journal.Tx) (err error) {
		reason, err = tx.Content(reasonSHA)
		return err
	}); err != nil || string(reason) != "a design question" {
		t.Fatalf("reason = %q, %v", reason, err)
	}
}

// Each result that is not a valid answer chooses the fallback with a named
// cause, on the record and in the turn's totals.
func TestSelectorResultThatIsNotAValidAnswerChoosesTheFallback(t *testing.T) {
	good := `{"preset": "solo", "reason": "easy"}`
	reply := func(text string) fake.Step { return enginetest.Reply(text) }
	with := func(mutate func(s *fake.Step)) fake.Step {
		s := reply(good)
		mutate(&s)
		return s
	}
	for _, tc := range []struct {
		name  string
		step  fake.Step
		cause string
	}{
		{"surrounding prose", reply("Sure: " + good), "malformed"},
		{"code fence", reply("```json\n" + good + "\n```"), "malformed"},
		{"extra member", reply(`{"preset": "solo", "reason": "easy", "more": "x"}`), "malformed"},
		{"duplicate member", reply(`{"preset": "solo", "preset": "review", "reason": "x"}`), "malformed"},
		{"missing reason", reply(`{"preset": "solo"}`), "malformed"},
		{"201-byte reason", reply(`{"preset": "solo", "reason": "` + strings.Repeat("r", 201) + `"}`), "malformed"},
		{"name not listed", reply(`{"preset": "heavy", "reason": "x"}`), "malformed"},
		{"name differing in case", reply(`{"preset": "Solo", "reason": "x"}`), "malformed"},
		{"wrong type", reply(`{"preset": "solo", "reason": 5}`), "malformed"},
		{"tool calls", with(func(s *fake.Step) {
			s.Status = transport.StatusToolCalls
			s.ToolCalls = []transport.ToolCall{{ID: "c1", Type: "function", Function: transport.ToolCallFunction{Name: "read_file", Arguments: "{}"}}}
		}), "tool_calls"},
		{"truncated", with(func(s *fake.Step) { s.Status = transport.StatusTruncated }), "truncated"},
		{"endpoint refusal", with(func(s *fake.Step) { s.Status = transport.StatusRefused }), "refused"},
		{"mismatched reported model", with(func(s *fake.Step) { s.ReportedModel = "another-model" }), "gate"},
		// A class v10 never retries is final at its first send.
		{"transport failure", fake.Step{Kind: fake.StepKindReply, HTTPStatus: 400, Status: transport.StatusError, TransportStatus: "http_400", FailureClass: transport.FailureClassRejectedRequest}, "transport:rejected_request"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, selectorRoster("", ""), withSelectorSteps(reviewScripts(approveStep()), tc.step))
			r, err := h.Engine.Submit(selectReq("s1", "q"))
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, r.TurnID, engine.StateApproved, "all_approved")
			sel := selectionOf(t, h, r.TurnID)
			if sel.Preset != "review" || sel.By != "fallback" || sel.Cause != tc.cause || sel.ContextSent != "input" ||
				strings.Join(sel.Offered, ",") != "solo,review,deliberate" {
				t.Fatalf("selection = %+v", sel)
			}
			att := selectorAttempt(t, h, r.TurnID)
			if budgetOf(t, h, r.TurnID).Charged < *att.EstimatedPromptTokens {
				t.Fatalf("the selector's attempt is not in the totals: %+v", budgetOf(t, h, r.TurnID))
			}
			var reasonSHA *string
			if err := h.DB.Conn().QueryRow(`SELECT reason_sha256 FROM turn_selections WHERE turn_id = ?`, r.TurnID).Scan(&reasonSHA); err != nil || reasonSHA != nil {
				t.Fatalf("a fallback has the selector's reason %v, %v", reasonSHA, err)
			}
			if n := participantCalls(h, "author"); n != 1 {
				t.Fatalf("author calls = %d", n)
			}
		})
	}
}

// A request too large for the selector's context chooses the fallback and is
// not sent.
func TestSelectorRequestTooLargeForItsContextChoosesTheFallback(t *testing.T) {
	h := enginetest.New(t, otherSelectorRoster("", ""), withSelectorSteps(reviewScripts(approveStep()), selectorAnswer("solo", "x")),
		llama5Options(enginetest.WithContextBound("", 300))...)
	r, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, r.TurnID, engine.StateApproved, "all_approved")
	sel := selectionOf(t, h, r.TurnID)
	if sel.By != "fallback" || sel.Cause != "request_too_large" || sel.ContextSent != "none" {
		t.Fatalf("selection = %+v", sel)
	}
	if n := len(selectorRequests(h)); n != 0 {
		t.Fatalf("the selector was sent %d requests", n)
	}
	for _, a := range turnAttempts(t, h, r.TurnID) {
		if a.Phase == "selector" {
			t.Fatalf("an attempt was recorded for a request never sent: %+v", a)
		}
	}
	// The charge counted at creation is not reserved for a request not sent.
	if got := budgetOf(t, h, r.TurnID); got.Reserved != 0 {
		t.Fatalf("budget = %+v", got)
	}
}

// goldenRequest compares the selector's request with a checked-in fixture,
// the system message and the user message as the engine sent them, with the
// delimiter the harness fixes.
func goldenRequest(t *testing.T, name string, req transport.CompleteRequest, turnIDs ...string) {
	t.Helper()
	if len(req.Messages) != 2 || req.Messages[0].Role != "system" || req.Messages[1].Role != "user" {
		t.Fatalf("request = %+v", req.Messages)
	}
	got := req.Messages[0].Content + "\n=====\n" + req.Messages[1].Content
	for _, id := range turnIDs {
		// A turn's identity is the journal's, different in every run.
		got = strings.ReplaceAll(got, id, "<turn id>")
	}
	path := filepath.Join("testdata", "selector_request_"+name+".golden")
	if *updateSelectorGolden {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("request differs from %s:\n%s", path, got)
	}
}

// The engine's request for each context equals a fixture byte for byte, and
// holds none of what the conversation has beyond what the context names.
func TestSelectorRequestPerContext(t *testing.T) {
	const earlier = "the earlier question about parsers"
	for _, ctx := range []string{"input", "previous_mode", "history"} {
		t.Run(ctx, func(t *testing.T) {
			scripts := map[string][]fake.Step{
				"author":   {enginetest.Reply("EARLIER-ANSWER-TEXT"), selectorAnswer("review", "ok"), enginetest.Reply(authorText)},
				"reviewer": {approveStep()},
			}
			h := enginetest.New(t, selectorRoster(`context = "`+ctx+`"`, ""), scripts, enginetest.WithRand(constReader(0)))
			solo := "solo"
			first, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "e1", Input: earlier, Preset: &solo})
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, first.TurnID, engine.StateSoloComplete, "solo_ok")
			conv := first.ConversationID
			req := selectReq("s1", "change the parser")
			req.ConversationID = &conv
			reply, err := h.Engine.Submit(req)
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
			sent := selectorRequests(h)
			if len(sent) != 1 {
				t.Fatalf("selector requests = %d", len(sent))
			}
			goldenRequest(t, ctx, sent[0], first.TurnID)
			user := sent[0].Messages[1].Content
			if len(sent[0].Tools) != 0 {
				t.Fatalf("tool definitions in the selector's request: %+v", sent[0].Tools)
			}
			if ctx != "history" && (strings.Contains(user, "EARLIER-ANSWER-TEXT") || strings.Contains(user, earlier)) {
				t.Fatalf("a request for context %s carries the conversation: %s", ctx, user)
			}
			if ctx == "history" {
				doc, err := h.Store.HistoryDocument(reply.ContextHash)
				if err != nil || !strings.Contains(user, "\n"+string(doc)) {
					t.Fatalf("the request does not carry the turn's history document %q: %s (%v)", doc, user, err)
				}
			}
			sel := selectionOf(t, h, reply.TurnID)
			if sel.By != "selector" || sel.Context != ctx || sel.ContextSent != ctx {
				t.Fatalf("selection = %+v", sel)
			}
		})
	}
}

// After a turn cancelled while selecting, the next selected turn's request
// carries previous turn: not selected, cancelled.
func TestSelectorRequestNamesAPreviousTurnThatEndedWhileSelecting(t *testing.T) {
	scripts := map[string][]fake.Step{
		"author":   {selectorAnswer("solo", "easy"), selectorAnswer("review", "ok"), enginetest.Reply(authorText)},
		"reviewer": {approveStep()},
	}
	h := enginetest.New(t, selectorRoster(`context = "previous_mode"`, ""), scripts)
	release := h.Hold("author")
	first, err := h.Engine.Submit(selectReq("s1", "one"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	if err := h.Engine.Cancel(first.TurnID); err != nil {
		t.Fatal(err)
	}
	release()
	conv := first.ConversationID
	waitFor(t, "the cancelled turn's attempt to settle", func() bool {
		return selectorAttempt(t, h, first.TurnID).Quarantined
	})
	req := selectReq("s2", "two")
	req.ConversationID = &conv
	second, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, second.TurnID, engine.StateApproved, "all_approved")
	sent := selectorRequests(h)
	if len(sent) != 2 || !strings.Contains(sent[1].Messages[1].Content, "\nprevious turn: not selected, cancelled\n") {
		t.Fatalf("requests = %+v", sent)
	}
}

// A cancel while the request is out chooses no fallback and dispatches no
// participant; the late answer is quarantined and changes nothing.
func TestCancelWhileSelectorRequestIsOutChoosesNothing(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", ""), reviewedScripts())
	release := h.Hold("author")
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	if err := h.Engine.Cancel(reply.TurnID); err != nil {
		t.Fatal(err)
	}
	release()
	waitFor(t, "the late answer", func() bool { return selectorAttempt(t, h, reply.TurnID).Quarantined })
	if hasSelection(t, h, reply.TurnID) {
		t.Fatal("a fallback was chosen for a cancelled turn")
	}
	if n := participantCalls(h, "author") + participantCalls(h, "reviewer"); n != 0 {
		t.Fatalf("participants dispatched %d times", n)
	}
	row, err := h.Store.GetTurn(reply.TurnID)
	if err != nil || row.TerminalState != engine.StateCancelled || row.Preset != "" {
		t.Fatalf("turn = %+v, %v", row, err)
	}
}
