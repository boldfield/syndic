package engine_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/manifest"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const earlierHeaderPrefix = "earlier input "

// conversationRun is a conversation of earlier turns followed by one turn
// whose author puts a call to a referee from inside its tool step.
type conversationRun struct {
	h     *enginetest.Harness
	turn  string // the last turn
	last  wire.SubmitReply
	turns []string // the earlier turns
	outs  []engine.RefereeOutcome
	errs  []error
	mu    sync.Mutex
}

// conversation describes a run: the earlier turns, then the last turn.
type conversation struct {
	roster string
	opts   []enginetest.Option
	// earlier are the inputs of plain solo turns, each ended solo_ok, which
	// prepare replaces when set. earlierScript is the author's steps for the
	// earlier turns; nil is one reply for each of earlier.
	earlier       []string
	earlierScript []fake.Step
	prepare       func(t *testing.T, h *enginetest.Harness, dir string) (conv *string, turns []string)
	// others scripts the participants other than the author.
	others map[string][]fake.Step
	// contextFrom is the 1-based earlier turn the last turn trims to; 0 does not.
	contextFrom int
	last        string
}

// submitWebTurn submits one turn of the web preset in the conversation and
// returns its reply.
func submitWebTurn(t *testing.T, h *enginetest.Harness, id, input, workspace string, conv *string) wire.SubmitReply {
	t.Helper()
	preset := "web"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: id, Input: input, Preset: &preset, Workspace: workspace, ConversationID: conv})
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

// runConversation runs the earlier turns of c, then a last turn whose author
// calls dispatch from the first tool effect. The referee's replies follow the
// tool step in the author's script.
func runConversation(t *testing.T, c conversation, step fake.Step, replies []fake.Step, dispatch func(run *conversationRun, turnID, attemptID string)) *conversationRun {
	t.Helper()
	run := &conversationRun{}
	var armed atomic.Bool
	var once sync.Once
	hook := func(turnID, attemptID, _ string) {
		if !armed.Load() {
			return
		}
		once.Do(func() { dispatch(run, turnID, attemptID) })
	}
	script := c.earlierScript
	if script == nil {
		for range c.earlier {
			script = append(script, enginetest.Reply("earlier answer"))
		}
	}
	script = append(script, step)
	script = append(script, replies...)
	script = append(script, enginetest.Reply("final answer"))
	scripts := map[string][]fake.Step{"author": script}
	for id, steps := range c.others {
		scripts[id] = steps
	}
	run.h = enginetest.New(t, c.roster, scripts,
		append(append(refereeOpts(), c.opts...), enginetest.WithBeforeToolEffect(hook))...)
	dir := workspaceDir(t)
	prepare := c.prepare
	if prepare == nil {
		prepare = func(t *testing.T, h *enginetest.Harness, dir string) (*string, []string) {
			var conv *string
			var turns []string
			for i, in := range c.earlier {
				reply := submitWebTurn(t, h, "e"+strconv.Itoa(i), in, dir, conv)
				wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
				id := reply.ConversationID
				conv = &id
				turns = append(turns, reply.TurnID)
			}
			return conv, turns
		}
	}
	conv, turns := prepare(t, run.h, dir)
	run.turns = turns
	armed.Store(true)
	preset := "web"
	req := wire.SubmitRequest{SubmissionID: "last", Input: c.last, Preset: &preset, Workspace: dir, ConversationID: conv}
	if c.contextFrom > 0 {
		req.ContextFromTurn = &turns[c.contextFrom-1]
	}
	reply, err := run.h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	run.last = reply
	run.turn = reply.TurnID
	return run
}

func webDispatch(t *testing.T) func(*conversationRun, string, string) {
	return func(run *conversationRun, turnID, attemptID string) {
		r := &refereeRun{h: run.h}
		c := webCall{tools.NameWebFetch, "https://example.com/"}
		id := r.journalWeb(t, attemptID, 20, c)
		out, err := run.h.Engine.DispatchReferee(turnID, "author", id, c.name, c.target)
		run.mu.Lock()
		run.outs, run.errs = append(run.outs, out), append(run.errs, err)
		run.mu.Unlock()
	}
}

func commandDispatch(t *testing.T) func(*conversationRun, string, string) {
	return func(run *conversationRun, turnID, attemptID string) {
		r := &commandRun{h: run.h}
		err := run.h.Store.Tx(func(tx *journal.Tx) error {
			_, err := tx.RecordObservation(turnID, attemptID, "a.txt", journal.ObservationFile, []byte("hello from a\n"))
			return err
		})
		if err != nil {
			t.Error(err)
		}
		id := r.journalBash(t, attemptID, 20, "cat a.txt")
		out, err := run.h.Engine.DispatchCommandReferee(turnID, "author", id, "cat a.txt")
		run.mu.Lock()
		run.outs, run.errs = append(run.outs, out), append(run.errs, err)
		run.mu.Unlock()
	}
}

// refereeMessageContents is the requests the adapter received for the turn's
// referee attempts, in order.
func refereeMessageContents(t *testing.T, h *enginetest.Harness, turn string) [][]string {
	t.Helper()
	sent := map[string][]string{}
	for _, r := range requestsOf(h, "author") {
		var contents []string
		for _, m := range r.Messages {
			contents = append(contents, m.Content)
		}
		sent[r.Envelope.AttemptID] = contents
	}
	var out [][]string
	for _, a := range refereeAttempts(t, h, turn) {
		c, ok := sent[a.ID]
		if !ok {
			t.Fatalf("adapter received no request for attempt %s", a.ID)
		}
		out = append(out, c)
	}
	return out
}

// firstPayload is the user message of the turn's first referee request.
func firstPayload(t *testing.T, h *enginetest.Harness, turn string) string {
	t.Helper()
	reqs := refereeMessageContents(t, h, turn)
	if len(reqs) == 0 {
		t.Fatal("no referee request reached the adapter")
	}
	return reqs[0][1]
}

func webRun(t *testing.T, roster string, earlier []string, last string) *conversationRun {
	t.Helper()
	return webRunOf(t, conversation{roster: roster, earlier: earlier, last: last})
}

func webRunOf(t *testing.T, c conversation) *conversationRun {
	t.Helper()
	return runConversation(t, c, toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`)),
		[]fake.Step{allowReply()}, webDispatch(t))
}

func commandRunOf(t *testing.T, roster string, earlier []string, last string, replies ...fake.Step) *conversationRun {
	t.Helper()
	return commandRunWith(t, conversation{roster: roster, earlier: earlier, last: last}, replies...)
}

func commandRunWith(t *testing.T, c conversation, replies ...fake.Step) *conversationRun {
	t.Helper()
	return runConversation(t, c, toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`)), replies, commandDispatch(t))
}

// mcpRunOf runs the earlier inputs as turns of the mcpsolo preset, then a last
// turn whose author makes one MCP call that the referee judges.
func mcpRunOf(t *testing.T, earlier []string, last string) (*enginetest.Harness, string) {
	t.Helper()
	var author []fake.Step
	for range earlier {
		author = append(author, enginetest.Reply("earlier answer"))
	}
	author = append(author, mcpAuthorCalls([]fake.Step{allowReply()}, `mcp_0_alpha|{"q":"first"}`)["author"]...)
	h, _ := mcpCallHarness{scripts: map[string][]fake.Step{"author": author}}.start(t)
	dir := workspaceDir(t)
	preset := "mcpsolo"
	var conv *string
	for i, in := range append(earlier, last) {
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "m" + strconv.Itoa(i), Input: in, Preset: &preset, Workspace: dir, ConversationID: conv})
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
		id := reply.ConversationID
		conv = &id
		if i == len(earlier) {
			return h, reply.TurnID
		}
	}
	return nil, ""
}

func earlierHeader(k, n, length int) string {
	return earlierHeaderPrefix + strconv.Itoa(k) + " of " + strconv.Itoa(n) + "[" + strconv.Itoa(length) + "]:\n"
}

func TestRefereeFirstTurnCarriesNoEarlierInputs(t *testing.T) {
	web := webRun(t, refereeRoster(""), nil, "current input")
	wantEnd(t, web.h, web.turn, engine.StateSoloComplete, "solo_ok")
	cmd := commandRunOf(t, refereeRoster(""), nil, "current input", enginetest.Reply(commandAllow))
	wantEnd(t, cmd.h, cmd.turn, engine.StateSoloComplete, "solo_ok")
	mcpH, mcpTurn := mcpRunOf(t, nil, "current input")
	for name, p := range map[string]string{"web": firstPayload(t, web.h, web.turn), "command": firstPayload(t, cmd.h, cmd.turn), "mcp": firstPayload(t, mcpH, mcpTurn)} {
		if strings.Contains(p, earlierHeaderPrefix) || strings.Contains(p, "earlier inputs not shown") {
			t.Errorf("%s payload of a first turn carries the item:\n%s", name, p)
		}
	}
}

func TestRefereeSecondTurnCarriesFirstInputOnly(t *testing.T) {
	const first = "the first input, about Kubernetes"
	web := webRun(t, refereeRoster(""), []string{first}, "retry")
	wantEnd(t, web.h, web.turn, engine.StateSoloComplete, "solo_ok")
	cmd := commandRunOf(t, refereeRoster(""), []string{first}, "retry", enginetest.Reply(commandAllow))
	wantEnd(t, cmd.h, cmd.turn, engine.StateSoloComplete, "solo_ok")
	mcpH, mcpTurn := mcpRunOf(t, []string{first}, "retry")
	for name, r := range map[string]*conversationRun{"web": web, "command": cmd, "mcp": {h: mcpH, turn: mcpTurn}} {
		p := firstPayload(t, r.h, r.turn)
		item := strings.Index(p, earlierHeader(1, 1, len(first))+first)
		cur := strings.LastIndex(p, "retry")
		if item < 0 || cur < item {
			t.Errorf("%s payload lacks the earlier input before the current one:\n%s", name, p)
		}
		if strings.Contains(p, "earlier answer") || strings.Contains(p, "unreviewed") || strings.Contains(p, "not shown") {
			t.Errorf("%s payload carries more than the input:\n%s", name, p)
		}
	}
}

func TestRefereeEarlierInputsMaxBytesZeroTurnsItOff(t *testing.T) {
	roster := refereeRoster("\n[tools.referee]\nearlier_inputs_max_bytes = 0\n")
	web := webRun(t, roster, []string{"first input"}, "retry")
	wantEnd(t, web.h, web.turn, engine.StateSoloComplete, "solo_ok")
	p := firstPayload(t, web.h, web.turn)
	if strings.Contains(p, earlierHeaderPrefix) || strings.Contains(p, "earlier inputs not shown") {
		t.Fatalf("payload with the bound 0:\n%s", p)
	}
}

// Five earlier inputs over the bound: the first and the most recent that fit
// are carried, and the run between them is left out and counted.
func TestRefereeEarlierInputsOverBound(t *testing.T) {
	roster := refereeRoster("\n[tools.referee]\nearlier_inputs_max_bytes = 24\n")
	inputs := []string{"input-01", "input-02", "input-03", "input-04", "input-05"}
	web := webRun(t, roster, inputs, "retry")
	wantEnd(t, web.h, web.turn, engine.StateSoloComplete, "solo_ok")
	p := firstPayload(t, web.h, web.turn)
	order := []string{
		earlierHeader(1, 5, 8) + "input-01",
		"earlier inputs not shown: 2",
		earlierHeader(4, 5, 8) + "input-04",
		earlierHeader(5, 5, 8) + "input-05",
		"retry",
	}
	at := 0
	for _, want := range order {
		i := strings.Index(p[at:], want)
		if i < 0 {
			t.Fatalf("payload lacks %q in order:\n%s", want, p)
		}
		at += i + len(want)
	}
	for _, left := range []string{"input-02", "input-03"} {
		if strings.Contains(p, left) {
			t.Fatalf("payload carries %s, which was left out:\n%s", left, p)
		}
	}
}

// A command decision's later requests carry the first request's bytes
// unchanged, the item included, and add only the referee's reads and results.
func TestCommandRefereeLaterRequestsKeepFirstRequestBytes(t *testing.T) {
	const first = "the first input"
	read := readStep(call("r1", tools.NameReadFile, `{"path":"a.txt"}`))
	run := commandRunOf(t, refereeRoster(""), []string{first}, "retry", read, enginetest.Reply(commandAllow))
	wantEnd(t, run.h, run.turn, engine.StateSoloComplete, "solo_ok")
	reqs := refereeMessageContents(t, run.h, run.turn)
	if len(reqs) != 2 {
		t.Fatalf("%d referee requests, want 2", len(reqs))
	}
	if !strings.Contains(reqs[0][1], earlierHeader(1, 1, len(first))+first) {
		t.Fatalf("first request lacks the item:\n%s", reqs[0][1])
	}
	if reqs[1][0] != reqs[0][0] || reqs[1][1] != reqs[0][1] {
		t.Fatalf("later request changed the first request's bytes:\n%q\n%q", reqs[1][1], reqs[0][1])
	}
	if len(reqs[1]) <= len(reqs[0]) {
		t.Fatalf("later request adds no read: %d messages", len(reqs[1]))
	}
}

// A referee request that no longer fits ends the turn: with the item the turn
// budget is exhausted, and nothing is dropped to make it fit.
func TestRefereeEarlierInputsExhaustTurnBudget(t *testing.T) {
	earlier := []string{strings.Repeat("e", 4000)}
	off := "\n[tools.referee]\nearlier_inputs_max_bytes = 0\n"
	probe := webRun(t, withBudgets(refereeRoster(off), "turn_max_estimated_tokens = 1000000"), earlier, "retry")
	wantEnd(t, probe.h, probe.turn, engine.StateSoloComplete, "solo_ok")
	limit := budgetOf(t, probe.h, probe.turn).Projected

	run := webRun(t, withBudgets(refereeRoster(""), "turn_max_estimated_tokens = "+strconv.Itoa(limit)), earlier, "retry")
	wantEnd(t, run.h, run.turn, engine.StateIncomplete, "budget:turn")
	waitFor(t, "the referee outcome", func() bool {
		run.mu.Lock()
		defer run.mu.Unlock()
		return len(run.outs) >= 1
	})
	if !errors.Is(run.errs[0], engine.ErrToolAbandoned) || run.outs[0].Allow {
		t.Fatalf("outcome %+v, err %v", run.outs[0], run.errs[0])
	}
	if n := len(refereeAttempts(t, run.h, run.turn)); n != 0 {
		t.Fatalf("%d referee attempts begun for a request that did not fit", n)
	}
}

// wantCarried checks that the payload carries each input, in order, as the
// earlier inputs of n, under the positions given, and that the current input
// follows them.
func wantCarried(t *testing.T, p string, n int, current string, inputs map[int]string) {
	t.Helper()
	at := 0
	for k := 1; k <= n; k++ {
		in, ok := inputs[k]
		if !ok {
			continue
		}
		want := earlierHeader(k, n, len(in)) + in
		i := strings.Index(p[at:], want)
		if i < 0 {
			t.Fatalf("payload lacks %q in order:\n%s", want, p)
		}
		at += i + len(want)
	}
	if !strings.Contains(p[at:], current) {
		t.Fatalf("payload lacks the current input %q after the earlier ones:\n%s", current, p)
	}
}

// A turn's input is carried whatever state the turn ended in.
func TestRefereeCarriesInputOfEarlierTurnInAnyState(t *testing.T) {
	t.Run("incomplete and solo_complete", func(t *testing.T) {
		prepare := func(t *testing.T, h *enginetest.Harness, dir string) (*string, []string) {
			ok := submitWebTurn(t, h, "e0", "input of the solo turn", dir, nil)
			wantEnd(t, h, ok.TurnID, engine.StateSoloComplete, "solo_ok")
			conv := ok.ConversationID
			failed := submitWebTurn(t, h, "e1", "input of the incomplete turn", dir, &conv)
			if row := waitEnded(t, h, failed.TurnID); row.TerminalState != engine.StateIncomplete {
				t.Fatalf("turn ended %q, want incomplete", row.TerminalState)
			}
			return &conv, []string{ok.TurnID, failed.TurnID}
		}
		run := webRunOf(t, conversation{
			roster: refereeRoster(""), prepare: prepare, last: "retry",
			earlierScript: []fake.Step{enginetest.Reply("earlier answer"), transportStep(transport.TransportStatusMalformedBody, transport.StatusError)},
		})
		wantEnd(t, run.h, run.turn, engine.StateSoloComplete, "solo_ok")
		wantCarried(t, firstPayload(t, run.h, run.turn), 2, "retry", map[int]string{1: "input of the solo turn", 2: "input of the incomplete turn"})
	})

	// Not selected: no mode selection exists on main, so there is no turn that
	// ended unselected to carry; that case belongs to the milestone that adds it.

	t.Run("cancelled and before any dispatch", func(t *testing.T) {
		roster := refereeRosterOver(schedRoster("100000h", "100000h", []reviewer{{"r1", "p"}}, nil, ""), "")
		prepare := func(t *testing.T, h *enginetest.Harness, dir string) (*string, []string) {
			first := submitWebTurn(t, h, "e0", "input of the cancelled turn", dir, nil)
			waitCount(t, h, wire.EventKindAttemptBegun, 1)
			attemptID := attemptsOf(h, first.TurnID, "author")[0]
			if err := h.Engine.Cancel(first.TurnID); err != nil {
				t.Fatal(err)
			}
			waitHold(t, h, attemptID, false)
			wantEnd(t, h, first.TurnID, engine.StateCancelled, "cancelled")

			conv := first.ConversationID
			queued := submitWebTurn(t, h, "e1", "input of the turn that never dispatched", dir, &conv)
			waitParticipantState(t, h, "author", engine.ParticipantQueued)
			if n := len(attemptsOf(h, queued.TurnID, "author")); n != 0 {
				t.Fatalf("queued turn has %d attempts", n)
			}
			if err := h.Engine.Cancel(queued.TurnID); err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, queued.TurnID, engine.StateCancelled, "cancelled")
			if _, err := h.Engine.Release(wire.ReleaseRequest{Pool: "default", Reason: "server restarted"}); err != nil {
				t.Fatal(err)
			}
			return &conv, []string{first.TurnID, queued.TurnID}
		}
		run := webRunOf(t, conversation{
			roster: roster, prepare: prepare, last: "retry",
			opts:          []enginetest.Option{enginetest.ClockStart(farFuture), enginetest.CancelUnconfirmed()},
			earlierScript: []fake.Step{{Kind: fake.StepKindHang}},
		})
		wantEnd(t, run.h, run.turn, engine.StateSoloComplete, "solo_ok")
		wantCarried(t, firstPayload(t, run.h, run.turn), 2, "retry", map[int]string{1: "input of the cancelled turn", 2: "input of the turn that never dispatched"})
	})
}

// After a deliberate first turn its input is carried and no byte of a
// proposal, critique or disposition.
func TestRefereeCarriesInputOfDeliberateTurnOnly(t *testing.T) {
	const input = "deliberate input about etcd"
	envelope := "=== SYNDIC ANSWER ===\nANSWER-MARK\n=== SYNDIC DISPOSITION ===\nDISPOSITION-MARK"
	prepare := func(t *testing.T, h *enginetest.Harness, dir string) (*string, []string) {
		name := "deliberate"
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "d1", Input: input, Preset: &name, Workspace: dir})
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		conv := reply.ConversationID
		return &conv, []string{reply.TurnID}
	}
	run := webRunOf(t, conversation{
		roster: refereeRosterOver(deliberateRoster(""), ""), prepare: prepare, last: "retry",
		earlierScript: []fake.Step{enginetest.Reply("PROPOSAL-MARK-A"), enginetest.Reply("CRITIQUE-MARK-A"), enginetest.Reply(envelope)},
		others:        map[string][]fake.Step{"reviewer": {enginetest.Reply("PROPOSAL-MARK-B"), enginetest.Reply("CRITIQUE-MARK-B"), approveStep()}},
	})
	wantEnd(t, run.h, run.turn, engine.StateSoloComplete, "solo_ok")
	p := firstPayload(t, run.h, run.turn)
	wantCarried(t, p, 1, "retry", map[int]string{1: input})
	for _, mark := range []string{"PROPOSAL-MARK", "CRITIQUE-MARK", "ANSWER-MARK", "DISPOSITION-MARK"} {
		if strings.Contains(p, mark) {
			t.Fatalf("payload carries %s of the deliberate turn:\n%s", mark, p)
		}
	}
}

// Nothing but the first turn's input is carried: not its answer, label,
// change lines, effect lines or results.
func TestRefereeCarriesNoMoreThanInputOfEarlierTurn(t *testing.T) {
	const input = "stage a file about etcd"
	prepare := func(t *testing.T, h *enginetest.Harness, dir string) (*string, []string) {
		preset := "stage"
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s0", Input: input, Preset: &preset, Workspace: dir})
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		stageEffect(t, h, reply.TurnID, `{"n":"EFFECT-ARGS-MARK"}`, journal.EffectDone, "EFFECT-RESULT-MARK")
		conv := reply.ConversationID
		return &conv, []string{reply.TurnID}
	}
	stage := `
[presets.stage]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "write"]
`
	cmdScript := func() fake.Step { return enginetest.Reply(commandAllow) }
	c := conversation{
		roster: refereeRoster(stage), prepare: prepare, last: "retry",
		earlierScript: []fake.Step{toolStepWith(writeCall("w1", "CHANGE-PATH-MARK.txt", "CHANGE-BODY-MARK\n")), enginetest.Reply("ANSWER-MARK")},
		others:        map[string][]fake.Step{"reviewer": {approveStep()}},
	}
	web := webRunOf(t, c)
	wantEnd(t, web.h, web.turn, engine.StateSoloComplete, "solo_ok")
	cmd := commandRunWith(t, c, cmdScript())
	wantEnd(t, cmd.h, cmd.turn, engine.StateSoloComplete, "solo_ok")
	for name, r := range map[string]*conversationRun{"web": web, "command": cmd} {
		doc, err := r.h.Store.HistoryDocument(r.last.ContextHash)
		if err != nil {
			t.Fatal(err)
		}
		for _, mark := range []string{"ANSWER-MARK", "CHANGE-PATH-MARK", "EFFECT-ARGS-MARK", "EFFECT-RESULT-MARK"} {
			if !strings.Contains(string(doc), mark) {
				t.Fatalf("%s: the history document lacks %s, so the test proves nothing:\n%s", name, mark, doc)
			}
		}
		p := firstPayload(t, r.h, r.turn)
		wantCarried(t, p, 1, "retry", map[int]string{1: input})
		for _, mark := range []string{"ANSWER-MARK", "CHANGE-PATH-MARK", "CHANGE-BODY-MARK", "EFFECT-ARGS-MARK", "EFFECT-RESULT-MARK", "not applied", "label ", "reviewed"} {
			if strings.Contains(p, mark) {
				t.Fatalf("%s payload carries %q of the earlier turn:\n%s", name, mark, p)
			}
		}
	}
}

// With context_from_turn naming the second of three earlier turns, the first
// turn's input is absent and so is the count line. With a bound that holds two
// of the three kept inputs, the first input the trim kept is the one rule 1
// carries.
func TestRefereeEarlierInputsFollowContextFromTurn(t *testing.T) {
	inputs := []string{"input-01", "input-02", "input-03"}
	run := webRunOf(t, conversation{roster: refereeRoster(""), earlier: inputs, contextFrom: 2, last: "retry"})
	wantEnd(t, run.h, run.turn, engine.StateSoloComplete, "solo_ok")
	p := firstPayload(t, run.h, run.turn)
	wantCarried(t, p, 2, "retry", map[int]string{1: "input-02", 2: "input-03"})
	if strings.Contains(p, "input-01") || strings.Contains(p, "earlier inputs not shown") {
		t.Fatalf("payload after the trim:\n%s", p)
	}

	roster := refereeRoster("\n[tools.referee]\nearlier_inputs_max_bytes = 16\n")
	four := []string{"input-01", "input-02", "input-03", "input-04"}
	bounded := webRunOf(t, conversation{roster: roster, earlier: four, contextFrom: 2, last: "retry"})
	wantEnd(t, bounded.h, bounded.turn, engine.StateSoloComplete, "solo_ok")
	p = firstPayload(t, bounded.h, bounded.turn)
	wantCarried(t, p, 3, "retry", map[int]string{1: "input-02", 3: "input-04"})
	if !strings.Contains(p, "earlier inputs not shown: 1") || strings.Contains(p, "input-01") || strings.Contains(p, "input-03") {
		t.Fatalf("payload with the trim and the bound:\n%s", p)
	}
}

// A turn's attachment content appears in no referee request.
func TestRefereeRequestsCarryNoAttachmentContent(t *testing.T) {
	const content = "ATTACHMENT-CONTENT-MARK"
	prepare := func(t *testing.T, h *enginetest.Harness, dir string) (*string, []string) {
		if err := os.WriteFile(filepath.Join(dir, "data.txt"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		preset := "web"
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "e0", Input: "first input", Preset: &preset, Workspace: dir, Attachments: []string{"data.txt"}})
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
		if atts := attachmentsOf(t, h, reply.TurnID); len(atts) != 1 || string(atts[0].Content) != content {
			t.Fatalf("attachment records = %+v", atts)
		}
		conv := reply.ConversationID
		return &conv, []string{reply.TurnID}
	}
	c := conversation{roster: refereeRoster(""), prepare: prepare, last: "retry", earlierScript: []fake.Step{enginetest.Reply("earlier answer")}}
	web := webRunOf(t, c)
	wantEnd(t, web.h, web.turn, engine.StateSoloComplete, "solo_ok")
	cmd := commandRunWith(t, c, enginetest.Reply(commandAllow))
	wantEnd(t, cmd.h, cmd.turn, engine.StateSoloComplete, "solo_ok")
	for name, r := range map[string]*conversationRun{"web": web, "command": cmd} {
		reqs := refereeMessageContents(t, r.h, r.turn)
		if len(reqs) == 0 {
			t.Fatalf("%s: no referee request; outcomes %+v, errors %v", name, r.outs, r.errs)
		}
		for _, msgs := range reqs {
			for _, m := range msgs {
				if strings.Contains(m, content) {
					t.Fatalf("%s referee request carries attachment content:\n%s", name, m)
				}
			}
		}
		wantCarried(t, firstPayload(t, r.h, r.turn), 1, "retry", map[int]string{1: "first input"})
	}
}

// admissionOf is the admission bound of the request as the roster's constants
// measure it: one token for a byte and the defaults' overheads.
func admissionOf(req transport.CompleteRequest) int {
	return budget.RequestAdmissionTokens(req.Messages, req.Tools, 1.0, budget.Overheads{MessageTokens: 8, RequestTokens: 16})
}

// refereeRequests is the requests the adapter received for the turn's referee
// attempts, in order.
func refereeRequests(t *testing.T, h *enginetest.Harness, turn string) []transport.CompleteRequest {
	t.Helper()
	sent := map[string]transport.CompleteRequest{}
	for _, r := range requestsOf(h, "author") {
		sent[r.Envelope.AttemptID] = r
	}
	var out []transport.CompleteRequest
	for _, a := range refereeAttempts(t, h, turn) {
		out = append(out, sent[a.ID])
	}
	return out
}

// contextRoster is a referee roster with no context margin, so the referee
// model's context bound is exactly what admits a request.
func contextRoster(extra string) string {
	return withBudgets(refereeRoster(extra), "context_margin = 0.0")
}

const (
	itemOff     = "\n[tools.referee]\nearlier_inputs_max_bytes = 0\n"
	bigInput    = 6000
	refereeName = "local"
)

// A referee request that fits without the item and exceeds the referee
// model's context with it ends the turn budget:context:<referee identity>; no
// referee request reaches the adapter and the call has no effect.
func TestRefereeEarlierInputsExceedRefereeContext(t *testing.T) {
	earlier := []string{strings.Repeat("e", bigInput)}
	off := webRun(t, contextRoster(itemOff), earlier, "retry")
	wantEnd(t, off.h, off.turn, engine.StateSoloComplete, "solo_ok")
	without := refereeRequests(t, off.h, off.turn)[0]
	maxOut := *refereeAttempts(t, off.h, off.turn)[0].MaxOutputTokens
	with := webRun(t, contextRoster(""), earlier, "retry")
	wantEnd(t, with.h, with.turn, engine.StateSoloComplete, "solo_ok")
	if admissionOf(refereeRequests(t, with.h, with.turn)[0]) < admissionOf(without)+bigInput {
		t.Fatal("the item does not enlarge the request")
	}

	// The referee model's context holds the request without the item and not
	// the request with it.
	bound := admissionOf(without) + maxOut
	run := webRunOf(t, conversation{roster: contextRoster(""), earlier: earlier, last: "retry", opts: []enginetest.Option{enginetest.WithContextBound("", bound)}})
	wantEnd(t, run.h, run.turn, engine.StateIncomplete, reasonContext(refereeName))
	waitFor(t, "the referee outcome", func() bool {
		run.mu.Lock()
		defer run.mu.Unlock()
		return len(run.outs) >= 1
	})
	if !errors.Is(run.errs[0], engine.ErrToolAbandoned) || run.outs[0].Allow {
		t.Fatalf("outcome %+v, err %v", run.outs[0], run.errs[0])
	}
	if n := len(refereeAttempts(t, run.h, run.turn)); n != 0 {
		t.Fatalf("%d referee attempts begun for a request that did not fit", n)
	}
	if n := len(requestsOf(run.h, "author")); n != 1+len(earlier) {
		t.Fatalf("%d requests sent, want the earlier turn's and the author's step", n)
	}
	// The same bound admits the request once the item is off.
	ok := webRunOf(t, conversation{roster: contextRoster(itemOff), earlier: earlier, last: "retry", opts: []enginetest.Option{enginetest.WithContextBound("", bound)}})
	wantEnd(t, ok.h, ok.turn, engine.StateSoloComplete, "solo_ok")
}

func reasonContext(endpoint string) string {
	return "budget:context:" + manifest.RefereeLabel(endpoint, "refmodel")
}

// A command decision's later request that exceeds the referee model's context
// with the item is not dispatched; the first request and its read happened.
func TestCommandRefereeLaterRequestExceedsRefereeContext(t *testing.T) {
	earlier := []string{strings.Repeat("e", bigInput)}
	read := readStep(call("r1", tools.NameReadFile, `{"path":"a.txt"}`))
	probe := commandRunWith(t, conversation{roster: contextRoster(""), earlier: earlier, last: "retry"}, read, enginetest.Reply(commandAllow))
	wantEnd(t, probe.h, probe.turn, engine.StateSoloComplete, "solo_ok")
	reqs := refereeRequests(t, probe.h, probe.turn)
	if len(reqs) != 2 {
		t.Fatalf("%d referee requests, want 2", len(reqs))
	}
	attempts := refereeAttempts(t, probe.h, probe.turn)
	first, second := admissionOf(reqs[0])+*attempts[0].MaxOutputTokens, admissionOf(reqs[1])+*attempts[1].MaxOutputTokens
	if second <= first {
		t.Fatalf("the later request does not exceed the first: %d, %d", second, first)
	}

	run := commandRunWith(t, conversation{roster: contextRoster(""), earlier: earlier, last: "retry", opts: []enginetest.Option{enginetest.WithContextBound("", second-1)}}, read, enginetest.Reply(commandAllow))
	wantEnd(t, run.h, run.turn, engine.StateIncomplete, reasonContext(refereeName))
	waitFor(t, "the outcome", func() bool {
		run.mu.Lock()
		defer run.mu.Unlock()
		return len(run.outs) >= 1
	})
	if !errors.Is(run.errs[0], engine.ErrToolAbandoned) || run.outs[0].Allow {
		t.Fatalf("outcome %+v, err %v", run.outs[0], run.errs[0])
	}
	if n := len(refereeAttempts(t, run.h, run.turn)); n != 1 {
		t.Fatalf("%d referee attempts begun, want the first only", n)
	}
	if got := refereeMessageContents(t, run.h, run.turn); len(got) != 1 {
		t.Fatalf("%d referee requests reached the adapter, want 1", len(got))
	}
	// The failing request fits once the item is off.
	ok := commandRunWith(t, conversation{roster: contextRoster(itemOff), earlier: earlier, last: "retry", opts: []enginetest.Option{enginetest.WithContextBound("", second-1)}}, read, enginetest.Reply(commandAllow))
	wantEnd(t, ok.h, ok.turn, engine.StateSoloComplete, "solo_ok")
}

// mcpAfter runs prepare's earlier turns in the MCP roster, then a mcpsolo turn
// whose author makes one MCP call that the referee judges. The author's steps
// are the earlier turns' steps, then the call's.
func mcpAfter(t *testing.T, roster string, earlier []fake.Step, reviewer []fake.Step, prepare func(t *testing.T, h *enginetest.Harness, dir string) *string) (*enginetest.Harness, wire.SubmitReply) {
	t.Helper()
	author := append(earlier, mcpAuthorCalls([]fake.Step{allowReply()}, `mcp_0_alpha|{"q":"first"}`)["author"]...)
	scripts := map[string][]fake.Step{"author": author}
	if reviewer != nil {
		scripts["reviewer"] = reviewer
	}
	h, _ := mcpCallHarness{roster: roster, scripts: scripts}.start(t)
	dir := workspaceDir(t)
	conv := prepare(t, h, dir)
	preset := "mcpsolo"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "mlast", Input: "retry", Preset: &preset, Workspace: dir, ConversationID: conv})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	return h, reply
}

const stagePreset = `
[presets.stage]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "write"]
`

// The MCP referee carries nothing of a first turn but its input: not its
// answer, label, change lines, effect lines or results.
func TestMCPRefereeCarriesNoMoreThanInputOfEarlierTurn(t *testing.T) {
	const input = "stage a file about etcd"
	prepare := func(t *testing.T, h *enginetest.Harness, dir string) *string {
		preset := "stage"
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s0", Input: input, Preset: &preset, Workspace: dir})
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		stageEffect(t, h, reply.TurnID, `{"n":"EFFECT-ARGS-MARK"}`, journal.EffectDone, "EFFECT-RESULT-MARK")
		conv := reply.ConversationID
		return &conv
	}
	earlier := []fake.Step{toolStepWith(writeCall("w1", "CHANGE-PATH-MARK.txt", "CHANGE-BODY-MARK\n")), enginetest.Reply("ANSWER-MARK")}
	h, last := mcpAfter(t, mcpCallRoster+stagePreset, earlier, []fake.Step{approveStep()}, prepare)
	doc, err := h.Store.HistoryDocument(last.ContextHash)
	if err != nil {
		t.Fatal(err)
	}
	for _, mark := range []string{"ANSWER-MARK", "CHANGE-PATH-MARK", "EFFECT-ARGS-MARK", "EFFECT-RESULT-MARK"} {
		if !strings.Contains(string(doc), mark) {
			t.Fatalf("the history document lacks %s, so the test proves nothing:\n%s", mark, doc)
		}
	}
	p := firstPayload(t, h, last.TurnID)
	wantCarried(t, p, 1, "retry", map[int]string{1: input})
	for _, mark := range []string{"ANSWER-MARK", "CHANGE-PATH-MARK", "CHANGE-BODY-MARK", "EFFECT-ARGS-MARK", "EFFECT-RESULT-MARK", "not applied", "label ", "reviewed"} {
		if strings.Contains(p, mark) {
			t.Fatalf("MCP payload carries %q of the earlier turn:\n%s", mark, p)
		}
	}
}

// A turn's attachment content appears in no MCP referee request.
func TestMCPRefereeRequestsCarryNoAttachmentContent(t *testing.T) {
	const content = "ATTACHMENT-CONTENT-MARK"
	prepare := func(t *testing.T, h *enginetest.Harness, dir string) *string {
		if err := os.WriteFile(filepath.Join(dir, "data.txt"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		preset := "mcpsolo"
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "e0", Input: "first input", Preset: &preset, Workspace: dir, Attachments: []string{"data.txt"}})
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
		if atts := attachmentsOf(t, h, reply.TurnID); len(atts) != 1 || string(atts[0].Content) != content {
			t.Fatalf("attachment records = %+v", atts)
		}
		conv := reply.ConversationID
		return &conv
	}
	h, last := mcpAfter(t, mcpCallRoster, []fake.Step{enginetest.Reply("earlier answer")}, nil, prepare)
	reqs := refereeMessageContents(t, h, last.TurnID)
	if len(reqs) == 0 {
		t.Fatal("no referee request reached the adapter")
	}
	for _, msgs := range reqs {
		for _, m := range msgs {
			if strings.Contains(m, content) {
				t.Fatalf("MCP referee request carries attachment content:\n%s", m)
			}
		}
	}
	wantCarried(t, firstPayload(t, h, last.TurnID), 1, "retry", map[int]string{1: "first input"})
}

// A command decision's later request is the first request's messages, whole,
// followed by exactly the referee's read and its result.
func TestCommandRefereeLaterRequestIsFirstRequestPlusRead(t *testing.T) {
	const first = "the first input"
	readCall := call("r1", tools.NameReadFile, `{"path":"a.txt"}`)
	run := commandRunOf(t, refereeRoster(""), []string{first}, "retry", readStep(readCall), enginetest.Reply(commandAllow))
	wantEnd(t, run.h, run.turn, engine.StateSoloComplete, "solo_ok")
	reqs := refereeRequests(t, run.h, run.turn)
	if len(reqs) != 2 {
		t.Fatalf("%d referee requests, want 2", len(reqs))
	}
	a, b := reqs[0].Messages, reqs[1].Messages
	if len(b) != len(a)+2 {
		t.Fatalf("later request has %d messages, first has %d; want two more", len(b), len(a))
	}
	if !reflect.DeepEqual(b[:len(a)], a) {
		t.Fatalf("later request changed the first request's messages:\n%+v\n%+v", b[:len(a)], a)
	}
	if !reflect.DeepEqual(reqs[1].Tools, reqs[0].Tools) {
		t.Fatalf("later request changed the tools:\n%+v\n%+v", reqs[1].Tools, reqs[0].Tools)
	}
	asked, result := b[len(a)], b[len(a)+1]
	if asked.Role != "assistant" || len(asked.ToolCalls) != 1 || !reflect.DeepEqual(asked.ToolCalls[0], readCall) {
		t.Fatalf("first added message is not the referee's read: %+v", asked)
	}
	if result.Role != "tool" || result.ToolCallID != readCall.ID || !strings.Contains(result.Content, "hello from a") || len(result.ToolCalls) != 0 {
		t.Fatalf("second added message is not the read's result: %+v", result)
	}
}

// heldEarlierRun runs the kind's preset twice in one conversation, the first
// turn with a large input, then a second whose author makes one call of the
// kind. replies follow the step in the author's script: the referee's. extra
// is roster TOML after the held roster; bound, when above 0, is every model's
// context.
func heldEarlierRun(t *testing.T, k heldKind, extra string, bound int, replies ...fake.Step) (*heldHarness, string) {
	t.Helper()
	script := append([]fake.Step{enginetest.Reply("earlier answer"), toolStepWith(k.call(0))}, replies...)
	script = append(script, enginetest.Reply("final answer"))
	var opts []enginetest.Option
	if bound > 0 {
		opts = append(opts, enginetest.WithContextBound("", bound))
	}
	hh := startHeld(t, heldSetup{pools: "\n[budgets]\ncontext_margin = 0.0\n" + extra, scripts: map[string][]fake.Step{"author": script}, opts: opts})
	dir := workspaceDir(t)
	req := toolReq("h0", k.preset, dir)
	req.Input = strings.Repeat("e", bigInput)
	first, err := hh.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, hh.Harness, first.TurnID, engine.StateSoloComplete, "solo_ok")
	conv := first.ConversationID
	req = toolReq("h1", k.preset, dir)
	req.Input, req.ConversationID = "retry", &conv
	second, err := hh.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	return hh, second.TurnID
}

// A referee request that fits without the item and exceeds the referee
// model's context with it ends the turn budget:context:<referee identity>
// through the tool step: no referee request reaches the adapter and the call
// does not go out, for each kind of call that needs the referee.
func TestRefereeContextAdmissionStopsTheCall(t *testing.T) {
	for _, k := range heldKinds() {
		t.Run(k.name, func(t *testing.T) {
			probe, turn := heldEarlierRun(t, k, itemOff, 0, allowFor(k))
			wantEnd(t, probe.Harness, turn, engine.StateSoloComplete, "solo_ok")
			without := refereeRequests(t, probe.Harness, turn)[0]
			bound := admissionOf(without) + *refereeAttempts(t, probe.Harness, turn)[0].MaxOutputTokens

			run, turn := heldEarlierRun(t, k, "", bound)
			wantEnd(t, run.Harness, turn, engine.StateIncomplete, reasonContext(refereeName))
			if n := len(refereeAttempts(t, run.Harness, turn)); n != 0 {
				t.Fatalf("%d referee attempts begun for a request that did not fit", n)
			}
			if n := run.sent(k); n != 0 {
				t.Fatalf("%d calls went out after the referee request was refused", n)
			}
			for _, c := range toolCalls(t, run.Harness, turn) {
				if c.Status == journal.ToolCallExecuted {
					t.Fatalf("call %s executed", c.ID)
				}
			}

			// The same bound admits the request, and the call goes out, once the
			// item is off.
			ok, turn := heldEarlierRun(t, k, itemOff, bound, allowFor(k))
			wantEnd(t, ok.Harness, turn, engine.StateSoloComplete, "solo_ok")
			if n := ok.sent(k); n != 1 {
				t.Fatalf("%d calls went out with the item off, want 1", n)
			}
		})
	}
}

// A command decision's later request that exceeds the referee model's context
// is not dispatched, and the command does not run.
func TestCommandRefereeLaterRequestContextAdmissionStopsTheCommand(t *testing.T) {
	var k heldKind
	for _, c := range heldKinds() {
		if c.name == "bash" {
			k = c
		}
	}
	read := readStep(call("r1", tools.NameReadFile, `{"path":"a.txt"}`))
	probe, turn := heldEarlierRun(t, k, "", 0, read, enginetest.Reply(commandAllow))
	wantEnd(t, probe.Harness, turn, engine.StateSoloComplete, "solo_ok")
	reqs, attempts := refereeRequests(t, probe.Harness, turn), refereeAttempts(t, probe.Harness, turn)
	if len(reqs) != 2 {
		t.Fatalf("%d referee requests, want 2", len(reqs))
	}
	first, second := admissionOf(reqs[0])+*attempts[0].MaxOutputTokens, admissionOf(reqs[1])+*attempts[1].MaxOutputTokens
	if second <= first {
		t.Fatalf("the later request does not exceed the first: %d, %d", second, first)
	}

	run, turn := heldEarlierRun(t, k, "", second-1, read, enginetest.Reply(commandAllow))
	wantEnd(t, run.Harness, turn, engine.StateIncomplete, reasonContext(refereeName))
	if n := len(refereeAttempts(t, run.Harness, turn)); n != 1 {
		t.Fatalf("%d referee attempts begun, want the first only", n)
	}
	if got := refereeMessageContents(t, run.Harness, turn); len(got) != 1 {
		t.Fatalf("%d referee requests reached the adapter, want 1", len(got))
	}
	if n := run.sent(k); n != 0 {
		t.Fatalf("%d commands started after the later request was refused", n)
	}
}
