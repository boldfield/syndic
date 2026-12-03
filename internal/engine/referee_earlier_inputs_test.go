package engine_test

import (
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const earlierHeaderPrefix = "earlier input "

// conversationRun is a conversation of plain solo turns followed by one turn
// whose author puts a call to a referee from inside its tool step.
type conversationRun struct {
	h    *enginetest.Harness
	turn string // the last turn
	outs []engine.RefereeOutcome
	errs []error
	mu   sync.Mutex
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

// runConversation runs one plain turn for each of earlier, then a last turn
// with input last whose author calls dispatch from the first tool effect. The
// referee's replies follow the tool step in the author's script.
func runConversation(t *testing.T, roster string, earlier []string, last string, step fake.Step, replies []fake.Step, dispatch func(run *conversationRun, turnID, attemptID string)) *conversationRun {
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
	var script []fake.Step
	for range earlier {
		script = append(script, enginetest.Reply("earlier answer"))
	}
	script = append(script, step)
	script = append(script, replies...)
	script = append(script, enginetest.Reply("final answer"))
	run.h = enginetest.New(t, roster, map[string][]fake.Step{"author": script},
		append(refereeOpts(), enginetest.WithBeforeToolEffect(hook))...)
	dir := workspaceDir(t)
	var conv *string
	for i, in := range earlier {
		reply := submitWebTurn(t, run.h, "e"+strconv.Itoa(i), in, dir, conv)
		wantEnd(t, run.h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
		c := reply.ConversationID
		conv = &c
	}
	armed.Store(true)
	reply := submitWebTurn(t, run.h, "last", last, dir, conv)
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
	run := runConversation(t, roster, earlier, last, toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`)),
		[]fake.Step{allowReply()}, webDispatch(t))
	return run
}

func commandRunOf(t *testing.T, roster string, earlier []string, last string, replies ...fake.Step) *conversationRun {
	t.Helper()
	return runConversation(t, roster, earlier, last, toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`)), replies, commandDispatch(t))
}

func earlierHeader(k, n, length int) string {
	return earlierHeaderPrefix + strconv.Itoa(k) + " of " + strconv.Itoa(n) + "[" + strconv.Itoa(length) + "]:\n"
}

func TestRefereeFirstTurnCarriesNoEarlierInputs(t *testing.T) {
	web := webRun(t, refereeRoster(""), nil, "current input")
	wantEnd(t, web.h, web.turn, engine.StateSoloComplete, "solo_ok")
	cmd := commandRunOf(t, refereeRoster(""), nil, "current input", enginetest.Reply(commandAllow))
	wantEnd(t, cmd.h, cmd.turn, engine.StateSoloComplete, "solo_ok")
	for name, p := range map[string]string{"web": firstPayload(t, web.h, web.turn), "command": firstPayload(t, cmd.h, cmd.turn)} {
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
	for name, r := range map[string]*conversationRun{"web": web, "command": cmd} {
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
