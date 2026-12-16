package engine_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/selector"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// selectorRoster is the deliberate roster with a [selector] on the reviewer's
// identity, whose seeded probe record it shares, offering solo, review and
// deliberate with review as the fallback.
func selectorRoster(selectorExtra, extra string) string {
	return deliberateRoster(extra) + `
[selector]
model = "llama3"
endpoint = "local"
candidates = ["solo", "review", "deliberate"]
fallback = "review"
` + selectorExtra
}

// presetBudget caps a preset's turn budget.
func presetBudget(preset string, tokens int) string {
	return "\n[presets." + preset + ".budgets]\nturn_max_estimated_tokens = " + itoa(tokens) + "\n"
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func selectReq(id, input string) wire.SubmitRequest {
	return wire.SubmitRequest{SubmissionID: id, Input: input, Select: true}
}

// reviewedScripts answers a review turn: the author's text and an approval.
func reviewedScripts() map[string][]fake.Step {
	return reviewScripts(approveStep())
}

type selectionRow struct {
	Preset, By, Cause, Fallback, Context, ContextSent string
	Offered                                           []string
	Excluded                                          []journal.ExcludedCandidate
}

func selectionOf(t *testing.T, h *enginetest.Harness, turnID string) selectionRow {
	t.Helper()
	var r selectionRow
	var cause *string
	var offered, excluded string
	err := h.DB.Conn().QueryRow(`SELECT preset, by, cause, offered, excluded, fallback, context, context_sent FROM turn_selections WHERE turn_id = ?`, turnID).
		Scan(&r.Preset, &r.By, &cause, &offered, &excluded, &r.Fallback, &r.Context, &r.ContextSent)
	if err != nil {
		t.Fatalf("selection of %s: %v", turnID, err)
	}
	if cause != nil {
		r.Cause = *cause
	}
	if err := json.Unmarshal([]byte(offered), &r.Offered); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(excluded), &r.Excluded); err != nil {
		t.Fatal(err)
	}
	return r
}

func excludedNames(r selectionRow) string {
	var names []string
	for _, e := range r.Excluded {
		names = append(names, e.Preset)
	}
	return strings.Join(names, ",")
}

func hasSelection(t *testing.T, h *enginetest.Harness, turnID string) bool {
	t.Helper()
	var n int
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM turn_selections WHERE turn_id = ?`, turnID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

func turnsOf(t *testing.T, h *enginetest.Harness) int {
	t.Helper()
	var n int
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM turns`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// holdSelection makes the engine wait while a selected turn is selecting.
func holdSelection(h *enginetest.Harness) (release func()) {
	gate := make(chan struct{})
	var once sync.Once
	h.Engine.SetBeforeSelectionHook(func() { <-gate })
	return func() { once.Do(func() { close(gate) }) }
}

func TestSelectedSubmitIsRefusedWithTheNamedDetail(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", ""), nil)
	preset, quick := "solo", "fast"
	for _, tc := range []struct {
		name   string
		mutate func(r *wire.SubmitRequest)
		detail string
	}{
		{"preset", func(r *wire.SubmitRequest) { r.Preset = &preset }, "select_with_preset"},
		{"quick profile", func(r *wire.SubmitRequest) { r.QuickProfile = &quick }, "select_with_quick_profile"},
		{"attachments", func(r *wire.SubmitRequest) { r.Attachments = []string{"a.txt"} }, "select_with_attachments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := selectReq("s-"+tc.name, "q")
			tc.mutate(&req)
			_, err := h.Engine.Submit(req)
			_ = wantRefusalDetail(t, err, wire.ErrorCodePresetInvalid, tc.detail)
		})
	}
	if n := turnsOf(t, h); n != 0 {
		t.Fatalf("%d turns after refused submits", n)
	}

	bare := enginetest.New(t, enginetest.RosterTOML, nil)
	_, err := bare.Engine.Submit(selectReq("s1", "q"))
	_ = wantRefusalDetail(t, err, wire.ErrorCodePresetInvalid, "no_selector")
}

func TestSelectedSubmitRepliesSelectingAndIsTheOpenTurn(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", ""), reviewedScripts())
	release := holdSelection(h)
	defer release()

	reply, err := h.Engine.Submit(selectReq("s1", "what is the answer?"))
	if err != nil {
		t.Fatal(err)
	}
	if reply.State != wire.StateSelecting || reply.TurnID == "" || reply.ConversationID == "" || reply.Preset != "" || reply.EstimatedTokens != 0 {
		t.Fatalf("reply = %+v", reply)
	}
	body, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(body, &members); err != nil {
		t.Fatal(err)
	}
	if len(members) != 4 {
		t.Fatalf("reply members = %s", body)
	}

	// The turn exists, with its input and no preset, and is the open turn.
	row, err := h.Store.GetTurn(reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Preset != "" || row.Input == nil || *row.Input != "what is the answer?" {
		t.Fatalf("selecting turn = preset %q input %v", row.Preset, row.Input)
	}
	if hasSelection(t, h, reply.TurnID) {
		t.Fatal("a selecting turn has a selection record")
	}
	_, err = h.Engine.Submit(selectReq("s2", "another"))
	we := wantRefusal(t, err, wire.ErrorCodeBusy)
	if we.TurnID == nil || *we.TurnID != reply.TurnID {
		t.Fatalf("busy = %+v", we)
	}
	preset := "solo"
	_, err = h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s3", Input: "x", Preset: &preset})
	_ = wantRefusal(t, err, wire.ErrorCodeBusy)

	// A retry, also two racing, replays the reply first given.
	var wg sync.WaitGroup
	replays := make([]wire.SubmitReply, 2)
	errs := make([]error, 2)
	for i := range replays {
		wg.Add(1)
		go func() {
			defer wg.Done()
			replays[i], errs[i] = h.Engine.Submit(selectReq("s1", "what is the answer?"))
		}()
	}
	wg.Wait()
	for i := range replays {
		if errs[i] != nil || !reflect.DeepEqual(replays[i], reply) {
			t.Fatalf("replay %d = %+v, %v; want %+v", i, replays[i], errs[i], reply)
		}
	}

	release()
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	again, err := h.Engine.Submit(selectReq("s1", "what is the answer?"))
	if err != nil || !reflect.DeepEqual(again, reply) {
		t.Fatalf("replay after selecting = %+v, %v", again, err)
	}
	if n := turnsOf(t, h); n != 1 {
		t.Fatalf("%d turns", n)
	}
	// A retry differing only in select is a conflict.
	plain := selectReq("s1", "what is the answer?")
	plain.Select = false
	_, err = h.Engine.Submit(plain)
	_ = wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
}

// Until the selector's request exists a path that would ask it chooses the
// fallback with the cause not_implemented; mode_selected precedes
// turn_submitted and every participant attempt.
func TestSelectedSubmitChoosesTheFallbackWhereTheSelectorWouldBeAsked(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", ""), reviewedScripts())
	reply, err := h.Engine.Submit(selectReq("s1", "what is the answer?"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

	sel := selectionOf(t, h, reply.TurnID)
	if sel.Preset != "review" || sel.By != "fallback" || sel.Cause != "not_implemented" || sel.Fallback != "review" ||
		sel.Context != "input" || sel.ContextSent != "none" || strings.Join(sel.Offered, ",") != "solo,review,deliberate" || len(sel.Excluded) != 0 {
		t.Fatalf("selection = %+v", sel)
	}
	var kinds []string
	for _, ev := range h.Events() {
		if ev.TurnID == reply.TurnID {
			kinds = append(kinds, ev.Kind)
		}
	}
	selected, submitted, begun := -1, -1, -1
	for i, k := range kinds {
		switch k {
		case wire.EventKindModeSelected:
			selected = i
		case wire.EventKindTurnSubmitted:
			submitted = i
		case wire.EventKindAttemptBegun:
			if begun < 0 {
				begun = i
			}
		}
	}
	if selected < 0 || submitted != selected+1 || begun < submitted {
		t.Fatalf("events = %v", kinds)
	}
	row, err := h.Store.GetTurn(reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Preset != "review" || row.ContextHash != nil {
		t.Fatalf("turn = %+v", row)
	}
}

// The chosen preset's turn deadline is measured from the turn's creation,
// not from the choice.
func TestSelectedTurnDeadlineIsMeasuredFromCreation(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", ""), reviewedScripts())
	release := holdSelection(h)
	defer release()
	created := h.Clock.Now().UTC()
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	h.Clock.Advance(100 * time.Second)
	release()
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	row, err := h.Store.GetTurn(reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if row.TurnDeadline == nil || !row.TurnDeadline.Equal(created.Add(900*time.Second)) {
		t.Fatalf("turn deadline = %v, want %v", row.TurnDeadline, created.Add(900*time.Second))
	}
}

// A turn deadline that passes while the turn is selecting ends the turn, with
// no fallback chosen and nothing dispatched.
func TestSelectingTurnEndsAtItsDeadlineChoosingNothing(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", ""), reviewedScripts())
	done := make(chan struct{})
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	h.Engine.SetBeforeSelectionHook(func() { <-gate })
	h.Engine.SetAfterSelectionHook(func() { close(done) })
	defer release()
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	h.Clock.Advance(901 * time.Second)
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "deadline:turn")
	release()
	<-done
	if hasSelection(t, h, reply.TurnID) {
		t.Fatal("a fallback was chosen for an ended turn")
	}
	if n := len(h.Adapters["author"].Calls()); n != 0 {
		t.Fatalf("author dispatched %d times", n)
	}
}

// A chosen preset whose author became unavailable between the choice and its
// dispatch ends the turn incomplete with the refusal.
func TestChosenPresetIsCheckedAgainBeforeDispatch(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", ""), reviewedScripts())
	release := holdSelection(h)
	defer release()
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	suspendRow(t, h, "local", "llama2", "quota")
	release()
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "submit_check:author_unavailable:author:quota")
	if n := len(h.Adapters["author"].Calls()); n != 0 {
		t.Fatalf("author dispatched %d times", n)
	}
	if !hasSelection(t, h, reply.TurnID) {
		t.Fatal("no selection record before the refusal")
	}
}

// An inadmissible fallback refuses the submit with the fallback's refusal; no
// turn exists, and the turn is never handed to a lighter mode.
func TestSelectedSubmitRefusedWhenTheFallbackIsInadmissible(t *testing.T) {
	t.Run("over budget", func(t *testing.T) {
		h := enginetest.New(t, selectorRoster("", presetBudget("review", 100)), reviewedScripts())
		_, err := h.Engine.Submit(selectReq("s1", "q"))
		_ = wantBudgetError(t, err, "turn_max_estimated_tokens")
		if n := turnsOf(t, h); n != 0 {
			t.Fatalf("%d turns", n)
		}
		if n := len(h.Adapters["author"].Calls()); n != 0 {
			t.Fatalf("author called %d times", n)
		}
	})
	t.Run("unprobed reviewer", func(t *testing.T) {
		h := enginetest.New(t, selectorRoster("", ""), reviewedScripts(), enginetest.SkipProbe("reviewer"))
		_, err := h.Engine.Submit(selectReq("s1", "q"))
		we := wantRefusal(t, err, wire.ErrorCodeUnprobed)
		if we.Participant == nil || *we.Participant != "reviewer" {
			t.Fatalf("refusal = %+v", we)
		}
		if n := turnsOf(t, h); n != 0 {
			t.Fatalf("%d turns", n)
		}
	})
	t.Run("provisional deadlines", func(t *testing.T) {
		h := enginetest.New(t, selectorRoster("", "\n[presets.review.deadlines]\nprovisional = true\n"), reviewedScripts())
		_, err := h.Engine.Submit(selectReq("s1", "q"))
		_ = wantRefusal(t, err, wire.ErrorCodeProvisional)
		if n := turnsOf(t, h); n != 0 {
			t.Fatalf("%d turns", n)
		}
		allow := true
		req := selectReq("s2", "q")
		req.AllowProvisional = &allow
		reply, err := h.Engine.Submit(req)
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	})
}

func TestSelectedSubmitRecordsExcludedCandidates(t *testing.T) {
	t.Run("deliberate inadmissible", func(t *testing.T) {
		h := enginetest.New(t, selectorRoster("", presetBudget("deliberate", 100)), reviewedScripts())
		reply, err := h.Engine.Submit(selectReq("s1", "q"))
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		sel := selectionOf(t, h, reply.TurnID)
		if strings.Join(sel.Offered, ",") != "solo,review" || excludedNames(sel) != "deliberate" || !strings.HasPrefix(sel.Excluded[0].Refusal, "budget:") {
			t.Fatalf("selection = %+v", sel)
		}
	})
	t.Run("only the fallback admissible", func(t *testing.T) {
		h := enginetest.New(t, selectorRoster("", presetBudget("solo", 100)+presetBudget("deliberate", 100)), reviewedScripts())
		reply, err := h.Engine.Submit(selectReq("s1", "q"))
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		sel := selectionOf(t, h, reply.TurnID)
		if sel.By != "only_candidate" || sel.Cause != "" || sel.Preset != "review" || strings.Join(sel.Offered, ",") != "review" || excludedNames(sel) != "solo,deliberate" {
			t.Fatalf("selection = %+v", sel)
		}
	})
	t.Run("fits only without the selector's charge", func(t *testing.T) {
		plain := enginetest.New(t, selectorRoster("", ""), nil)
		est, err := plain.Engine.ProjectBudget("solo", "q")
		if err != nil {
			t.Fatal(err)
		}
		h := enginetest.New(t, selectorRoster("", presetBudget("solo", int(est.EstimatedTokens))), reviewedScripts())
		// The preset on its own fits exactly.
		solo := "solo"
		if _, err := h.Engine.ProjectBudget(solo, "q"); err != nil {
			t.Fatalf("solo without the charge: %v", err)
		}
		reply, err := h.Engine.Submit(selectReq("s1", "q"))
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		sel := selectionOf(t, h, reply.TurnID)
		if excludedNames(sel) != "solo" || !strings.HasPrefix(sel.Excluded[0].Refusal, "budget:") {
			t.Fatalf("selection = %+v", sel)
		}
	})
	t.Run("max_rounds above a candidate's ceiling", func(t *testing.T) {
		h := enginetest.New(t, selectorRoster("", "\n[presets.solo.revision]\nmax_rounds_ceiling = 1\n"), reviewedScripts())
		req := selectReq("s1", "q")
		rounds := 2
		req.MaxRounds = &rounds
		reply, err := h.Engine.Submit(req)
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		sel := selectionOf(t, h, reply.TurnID)
		if excludedNames(sel) != "solo" || sel.Excluded[0].Refusal != "max_rounds" {
			t.Fatalf("selection = %+v", sel)
		}
	})
	t.Run("suspended author", func(t *testing.T) {
		toml := selectorRoster("", "")
		toml = strings.Replace(toml, "[[endpoints]]", "[[participants]]\nid = \"other\"\nmodel = \"llama4\"\nroute = \"api\"\nendpoint = \"local\"\neligible_roles = [\"author\"]\npool = \"default\"\n\n[[endpoints]]", 1)
		toml = strings.Replace(toml, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "llama4"]`, 1)
		toml += "\n[presets.solo2]\nmode = \"solo\"\nauthor = \"other\"\nrequired_reviewers = []\n"
		toml = strings.Replace(toml, `candidates = ["solo", "review", "deliberate"]`, `candidates = ["solo2", "review", "deliberate"]`, 1)

		// A candidate's suspended author excludes it with v10's refusal.
		h := enginetest.New(t, toml, reviewedScripts())
		suspendRow(t, h, "local", "llama4", "quota")
		reply, err := h.Engine.Submit(selectReq("s1", "q"))
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		sel := selectionOf(t, h, reply.TurnID)
		if excludedNames(sel) != "solo2" || sel.Excluded[0].Refusal != "author_unavailable:other:quota" {
			t.Fatalf("selection = %+v", sel)
		}

		// The fallback's own refuses the submit.
		refused := enginetest.New(t, toml, reviewedScripts())
		suspendRow(t, refused, "local", "llama2", "quota")
		_, err = refused.Engine.Submit(selectReq("s1", "q"))
		we := wantRefusal(t, err, wire.ErrorCodeAuthorUnavailable)
		if we.Participant == nil || *we.Participant != "author" || we.Cause == nil || *we.Cause != "quota" {
			t.Fatalf("refusal = %+v", we)
		}
		if n := turnsOf(t, refused); n != 0 {
			t.Fatalf("%d turns", n)
		}
	})
}

// candidateProjections reads the projected figure the turn stored for each
// candidate it evaluated.
func candidateProjections(t *testing.T, h *enginetest.Harness, turnID string) map[string]int {
	t.Helper()
	var raw string
	if err := h.DB.Conn().QueryRow(`SELECT selection_candidates FROM turns WHERE id = ?`, turnID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var recs []struct {
		Preset     string `json:"preset"`
		Admissible bool   `json:"admissible"`
		Projected  int    `json:"projected"`
	}
	if err := json.Unmarshal([]byte(raw), &recs); err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, r := range recs {
		if r.Admissible {
			out[r.Preset] = r.Projected
		}
	}
	return out
}

// An ordinary capacity hold on a pool excludes nothing: the turn waits.
func TestSelectedSubmitIgnoresACapacityHold(t *testing.T) {
	scripts := map[string][]fake.Step{"author": {{Kind: fake.StepKindHang}, enginetest.Reply(authorText)}, "reviewer": {approveStep()}}
	h := enginetest.New(t, selectorRoster("", ""), scripts, enginetest.CancelUnconfirmed(), enginetest.ClockStart(farFuture))
	first, err := h.Engine.Submit(soloReq("held"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	if err := h.Engine.Cancel(first.TurnID); err != nil {
		t.Fatal(err)
	}
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	if reply.State != wire.StateSelecting {
		t.Fatalf("reply = %+v", reply)
	}
	deadline := time.Now().Add(enginetest.WaitTimeout)
	for !hasSelection(t, h, reply.TurnID) {
		if time.Now().After(deadline) {
			t.Fatal("the turn never left selecting")
		}
		time.Sleep(2 * time.Millisecond)
	}
	sel := selectionOf(t, h, reply.TurnID)
	if strings.Join(sel.Offered, ",") != "solo,review,deliberate" || len(sel.Excluded) != 0 {
		t.Fatalf("selection = %+v", sel)
	}
	row, err := h.Store.GetTurn(reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if row.TerminalState != "" || row.Preset != "review" {
		t.Fatalf("turn = %q %q under %q, want it waiting behind the hold", row.TerminalState, row.TerminalReason, row.Preset)
	}
	if n := len(h.Adapters["author"].Calls()); n != 1 {
		t.Fatalf("author calls = %d, want only the held turn's", n)
	}
	if err := h.Engine.Cancel(reply.TurnID); err != nil {
		t.Fatal(err)
	}
}

// The selector's charge is one figure, under the roster-level values, whatever
// the candidates override.
func TestSelectorChargeIsOneFigureUnderRosterValues(t *testing.T) {
	overrides := "\n[presets.solo.budgets]\ncalibration_safety = 0.5\nmessage_overhead_tokens = 50\n" +
		"\n[presets.deliberate.budgets]\ncontext_margin = 0.2\nrequest_overhead_tokens = 99\n"
	h := enginetest.New(t, selectorRoster("", overrides), reviewedScripts())
	release := holdSelection(h)
	defer release()
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	release()
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")

	// The request listing every configured candidate, estimated under the
	// roster's values and the selector's calibrated measure, plus its output
	// bound.
	msgs, err := selector.Render(selector.Params{
		Candidates: []selector.Candidate{{Name: "solo", Mode: "solo"}, {Name: "review", Mode: "review"}, {Name: "deliberate", Mode: "deliberate"}},
		Context:    "input",
		Input:      []byte("q"),
		Delimiter:  strings.Repeat("0", 32),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := estimate([]transport.Message{{Role: "system", Content: msgs.System}, {Role: "user", Content: msgs.User}}) + 128

	projected := candidateProjections(t, h, reply.TurnID)
	if len(projected) != 3 {
		t.Fatalf("projections = %v", projected)
	}
	for name, got := range projected {
		plain, err := h.Engine.ProjectBudget(name, "q")
		if err != nil {
			t.Fatal(err)
		}
		if delta := got - int(plain.EstimatedTokens); delta != want {
			t.Errorf("%s: charge in projection = %d, want %d", name, delta, want)
		}
	}
	// After selection the chosen preset's record holds its own figure, the
	// charge counted once.
	row, err := h.Store.GetTurn(reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	var rec struct{ Projected, Limit, Reserved, Charged int }
	if err := json.Unmarshal(row.BudgetJSON, &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Projected != projected["review"] || rec.Limit != 2000000 {
		t.Fatalf("budget record = %s", row.BudgetJSON)
	}
}

// With no token measure the selector is not usable: no charge is counted and
// the fallback is chosen with the cause.
func TestSelectedSubmitCountsNoChargeForAnUnusableSelector(t *testing.T) {
	toml := selectorRoster("", "")
	toml = strings.Replace(toml, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "llama5"]`, 1)
	toml = strings.Replace(toml, `model = "llama3"
endpoint = "local"
candidates`, `model = "llama5"
endpoint = "local"
candidates`, 1)
	h := enginetest.New(t, toml, reviewedScripts(), enginetest.WithModelToolCalls("local", "llama5", transport.TriYes), enginetest.WithCalibration("", 0))
	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.Selector == nil || st.Selector.Usable || st.Selector.Detail != "no_token_measure" {
		t.Fatalf("selector = %+v", st.Selector)
	}
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	sel := selectionOf(t, h, reply.TurnID)
	if sel.By != "fallback" || sel.Cause != "selector_unusable:no_token_measure" || sel.ContextSent != "none" {
		t.Fatalf("selection = %+v", sel)
	}
	for name, got := range candidateProjections(t, h, reply.TurnID) {
		plain, err := h.Engine.ProjectBudget(name, "q")
		if err != nil {
			t.Fatal(err)
		}
		if got != int(plain.EstimatedTokens) {
			t.Errorf("%s: projection %d, want %d with no charge", name, got, plain.EstimatedTokens)
		}
	}
}

// A suspended selector, and one cooling past its deadline, are not asked and
// are charged nothing; one cooling for less is asked, so charged.
func TestSelectedSubmitCountsNoChargeForASuspendedOrCoolingSelector(t *testing.T) {
	toml := selectorRoster("", "")
	toml = strings.Replace(toml, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "llama5"]`, 1)
	toml = strings.Replace(toml, `model = "llama3"
endpoint = "local"
candidates`, `model = "llama5"
endpoint = "local"
candidates`, 1)
	newHarness := func() *enginetest.Harness {
		return enginetest.New(t, toml, reviewedScripts(), enginetest.WithModelToolCalls("local", "llama5", transport.TriYes))
	}

	suspended := newHarness()
	suspendRow(t, suspended, "local", "llama5", "quota")
	reply, err := suspended.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, suspended, reply.TurnID, engine.StateApproved, "all_approved")
	if sel := selectionOf(t, suspended, reply.TurnID); sel.By != "fallback" || sel.Cause != "selector_unavailable:quota" {
		t.Fatalf("suspended: selection = %+v", sel)
	}

	for _, tc := range []struct {
		name  string
		until time.Duration
		cause string
	}{
		{"past the selector's deadline", time.Hour, "selector_unavailable:rate_limited"},
		{"ending before the selector's deadline", 2 * time.Second, "not_implemented"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			coolModel(t, h, localKey, "llama5", h.Clock.Now().UTC().Add(tc.until))
			reply, err := h.Engine.Submit(selectReq("s1", "q"))
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
			sel := selectionOf(t, h, reply.TurnID)
			if sel.By != "fallback" || sel.Cause != tc.cause {
				t.Fatalf("selection = %+v", sel)
			}
			charged := false
			for name, got := range candidateProjections(t, h, reply.TurnID) {
				plain, err := h.Engine.ProjectBudget(name, "q")
				if err != nil {
					t.Fatal(err)
				}
				charged = charged || got > int(plain.EstimatedTokens)
			}
			if charged != (tc.cause == "not_implemented") {
				t.Fatalf("charge counted = %v with cause %s", charged, tc.cause)
			}
		})
	}
}

// A preset the selector chooses that grants read makes a clean conversation
// tainted before its author is dispatched.
func TestSelectedTurnTaintIncludesWhatTheChosenPresetGrants(t *testing.T) {
	toml := selectorRoster("", "\n[presets.readrev]\nmode = \"review\"\nauthor = \"author\"\nrequired_reviewers = [\"reviewer\"]\ntools = [\"read\"]\n")
	toml = strings.Replace(toml, `candidates = ["solo", "review", "deliberate"]
fallback = "review"`, `candidates = ["solo", "readrev"]
fallback = "readrev"`, 1)
	h := enginetest.New(t, toml, reviewedScripts())
	release := holdSelection(h)
	defer release()
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	if tainted(t, h, reply.TurnID) {
		t.Fatal("a selecting turn in a clean conversation is tainted")
	}
	release()
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	if !tainted(t, h, reply.TurnID) {
		t.Fatal("the turn is not tainted")
	}
	var tx bool
	if err := h.Store.Tx(func(j *journal.Tx) (err error) {
		tx, err = j.ConversationFileTainted(reply.ConversationID)
		return err
	}); err != nil || !tx {
		t.Fatalf("conversation tainted = %v, %v", tx, err)
	}
}

// History a tainted conversation may not send to the selector's endpoint is
// withheld: the selector is not asked, so nothing is charged.
func TestSelectedSubmitWithholdsHistoryBarredByEgress(t *testing.T) {
	roster := egressRoster(t, "lan")
	roster = strings.Replace(roster, "[[endpoints]]\nname = \"lan\"", `[[endpoints]]
name = "far"
base_url = "http://203.0.113.9:11434/v1"
declared_location = "cloud"
declared_execution = "remote"
declared_billing = "none"
network_dependency = "none"
dialect = "chat_completions_v1"
models = ["fmodel"]
tokens_per_byte_max = 1.0

[[endpoints]]
name = "lan"`, 1)
	roster = strings.Replace(roster, "allowed_destinations = []", `allowed_destinations = ["far"]`, 1)
	// A participant on the endpoint gives the selector its adapter.
	roster = strings.Replace(roster, "[[endpoints]]\nname = \"far\"", "[[participants]]\nid = \"spare\"\nmodel = \"fmodel\"\nroute = \"api\"\nendpoint = \"far\"\neligible_roles = [\"reviewer\"]\npool = \"default\"\n\n[[endpoints]]\nname = \"far\"", 1)
	roster += `
[selector]
model = "fmodel"
endpoint = "far"
candidates = ["solo", "review"]
fallback = "review"
context = "history"
`
	scripts := map[string][]fake.Step{"author": {enginetest.Reply("read it"), enginetest.Reply(authorText)}, "reviewer": {approveStep()}}
	h := enginetest.New(t, roster, scripts,
		enginetest.WithToolCalls("author", transport.TriYes), enginetest.WithToolCalls("reviewer", transport.TriYes),
		enginetest.WithModelToolCalls("lan", "refmodel", transport.TriYes))
	read := submitSolo(t, h, presetIn("read", "reader", nil))
	conv := read.ConversationID
	if !tainted(t, h, read.TurnID) {
		t.Fatal("the reading turn is not tainted")
	}
	req := selectReq("s1", "q")
	req.ConversationID = &conv
	reply, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	sel := selectionOf(t, h, reply.TurnID)
	if sel.By != "fallback" || sel.Cause != "history_withheld:egress" || sel.Context != "history" || sel.ContextSent != "none" {
		t.Fatalf("selection = %+v", sel)
	}
	if charge, cause, err := h.Engine.SelectorCharge(conv, "q"); err != nil || charge != 0 || cause != "history_withheld:egress" {
		t.Fatalf("charge = %d %q, %v", charge, cause, err)
	}
}

// A failed journal read while evaluating a candidate aborts the submit with
// that error: no candidate is removed and no turn is created.
func TestSelectedSubmitAbortsOnAJournalFailureWhileEvaluating(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", ""), reviewedScripts())
	if _, err := h.DB.Conn().Exec(`ALTER TABLE member_health RENAME TO member_health_gone`); err != nil {
		t.Fatal(err)
	}
	_, err := h.Engine.Submit(selectReq("s1", "q"))
	if err == nil {
		t.Fatal("submit succeeded with an unreadable journal")
	}
	if _, ok := err.(*wire.Error); ok {
		t.Fatalf("a journal failure became a refusal: %v", err)
	}
	if n := turnsOf(t, h); n != 0 {
		t.Fatalf("turns = %d, want 0", n)
	}
}

// A cooldown that ends after the turn's deadline, which runs from the turn's
// creation, refuses the chosen preset on the repeated check however much
// time has passed since the creation.
func TestChosenPresetRecheckUsesTheCreationDeadline(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", ""), reviewedScripts())
	release := holdSelection(h)
	defer release()
	created := h.Clock.Now().UTC()
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	h.Clock.Advance(100 * time.Second)
	// Ends before a deadline measured from the choice (created+1000s) but
	// after the one measured from the creation (created+900s).
	coolModel(t, h, localKey, "llama2", created.Add(950*time.Second))
	release()
	row := waitEnded(t, h, reply.TurnID)
	if row.TerminalState != engine.StateIncomplete || !strings.HasPrefix(row.TerminalReason, "submit_check:author_unavailable:author:rate_limited") {
		t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
	}
	if n := len(h.Adapters["author"].Calls()); n != 0 {
		t.Fatalf("author dispatched %d times", n)
	}
}

// With a [selector] in the roster, a submit without select is built and
// behaves as it does with none.
func TestSubmitWithoutSelectBehavesTheSameWithASelector(t *testing.T) {
	run := func(toml string) (wire.SubmitReply, []string, int) {
		h := enginetest.New(t, toml, reviewedScripts())
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "p1", Input: "q"})
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		var kinds []string
		for _, ev := range h.Events() {
			kinds = append(kinds, ev.Kind)
		}
		if hasSelection(t, h, reply.TurnID) {
			t.Fatal("a turn without select has a selection")
		}
		return reply, kinds, len(h.Adapters["author"].Calls())
	}
	plainReply, plainKinds, plainCalls := run(deliberateRoster(""))
	selReply, selKinds, selCalls := run(selectorRoster("", ""))
	if plainReply.State != selReply.State || plainReply.ContextHash != selReply.ContextHash {
		t.Fatalf("replies differ: %+v vs %+v", plainReply, selReply)
	}
	if !reflect.DeepEqual(plainKinds, selKinds) || plainCalls != selCalls {
		t.Fatalf("events %v (%d calls) vs %v (%d calls)", plainKinds, plainCalls, selKinds, selCalls)
	}
}

// Candidates with different turn budgets: while selecting the turn's limit is
// the smallest among the admissible candidates, and on leaving it is the
// chosen preset's.
func TestSelectingBudgetLimitIsTheSmallestThenTheChosens(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", presetBudget("solo", 60000)+presetBudget("review", 90000)), reviewedScripts())
	release := holdSelection(h)
	defer release()
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	limit := func() int {
		row, err := h.Store.GetTurn(reply.TurnID)
		if err != nil {
			t.Fatal(err)
		}
		var rec struct{ Limit int }
		if err := json.Unmarshal(row.BudgetJSON, &rec); err != nil {
			t.Fatal(err)
		}
		return rec.Limit
	}
	if got := limit(); got != 60000 {
		t.Fatalf("limit while selecting = %d, want 60000", got)
	}
	release()
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	if got := limit(); got != 90000 {
		t.Fatalf("limit after leaving = %d, want the chosen preset's 90000", got)
	}
}

// A clean conversation is recorded tainted before the author of a chosen
// preset that grants read is dispatched, and a later turn's history is then
// refused to an endpoint outside the file egress destinations (the refusal
// itself is the existing egress tests', on the taint recorded here).
func TestSelectedTurnIsTaintedBeforeItsAuthorAndLaterHistoryIsRefused(t *testing.T) {
	toml := egressRoster(t, "lan") + `
[presets.readrev]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read"]

[selector]
model = "llama3"
endpoint = "lan"
candidates = ["readrev", "review"]
fallback = "readrev"
`
	scripts := map[string][]fake.Step{"author": {{Kind: fake.StepKindHang}}, "reviewer": {approveStep()}}
	h := enginetest.New(t, toml, scripts, enginetest.CancelUnconfirmed(),
		enginetest.WithToolCalls("author", transport.TriYes), enginetest.WithToolCalls("reviewer", transport.TriYes),
		enginetest.WithModelToolCalls("lan", "refmodel", transport.TriYes))
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	if !tainted(t, h, reply.TurnID) {
		t.Fatal("the turn is not tainted when its author is dispatched")
	}
	// The author's attempt may end the turn on its own; either way the
	// conversation's taint is what a later turn reads.
	if err := h.Engine.Cancel(reply.TurnID); err != nil {
		_ = wantRefusalDetail(t, err, wire.ErrorCodeNotOpen, "")
	}
	// What a later turn's egress check reads: the conversation is tainted.
	var convTainted bool
	if err := h.Store.Tx(func(j *journal.Tx) (err error) {
		convTainted, err = j.ConversationFileTainted(reply.ConversationID)
		return err
	}); err != nil || !convTainted {
		t.Fatalf("conversation tainted = %v, %v", convTainted, err)
	}
}
