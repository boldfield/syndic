package engine_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of the lines of section 5 of docs/design/v28-delta-submit-tip.md that
// TP-05 owns: the tip test of a retry, its place against the engine's other
// states, and two submits at once.

func retryTipReq(id, of string, tip *string) wire.SubmitRequest {
	req := retryReq(id, of)
	req.RequireTip = tip
	return req
}

// Line 12: a retry is tested on its source turn's own conversation, whatever
// conversation_id it carries; a retry naming no turn is not tested; a retry
// whose member passes keeps v23's refusals in their order.
func TestSubmitTipOfARetry(t *testing.T) {
	h, _, src := retrySource(t)
	conv := src.ConversationID
	elsewhere := "some-other-conversation"

	refused := func(req wire.SubmitRequest, tip string) {
		t.Helper()
		counts := tableCounts(t, h)
		_, err := h.Engine.Submit(req)
		wantTipChanged(t, err, tip)
		wantUnchanged(t, h, counts)
		wantNoSubmission(t, h, req.SubmissionID)
	}
	// A stale member, and the empty one: the source's conversation has a tip.
	refused(retryTipReq("r1", src.TurnID, strRef("stale")), src.TurnID)
	refused(retryTipReq("r2", src.TurnID, strRef("")), src.TurnID)
	// The test comes before v23's refusals, which a passing member reaches.
	bad := retryTipReq("r3", src.TurnID, strRef("stale"))
	bad.Input = "words"
	refused(bad, src.TurnID)
	// Whatever conversation_id the retry carries, the source's is tested.
	other := retryTipReq("r4", src.TurnID, strRef("stale"))
	other.ConversationID = &elsewhere
	refused(other, src.TurnID)

	// A passing member leaves v23's refusals and their order as they are.
	member := retryTipReq("p1", src.TurnID, strRef(src.TurnID))
	member.Input = "words"
	_, err := h.Engine.Submit(member)
	_ = wantRefusalDetail(t, err, wire.ErrorCodeBadRequest, "retry_member:input")
	member = retryTipReq("p2", src.TurnID, strRef(src.TurnID))
	member.ConversationID = &elsewhere
	_, err = h.Engine.Submit(member)
	_ = wantRefusalDetail(t, err, wire.ErrorCodeBadRequest, "retry_member:conversation_id")

	// A retry that names no turn goes on to v23's refusals in their order,
	// with the member present.
	unknown := retryTipReq("v1", "no-such-turn", strRef("stale"))
	unknown.Input = "words"
	_, err = h.Engine.Submit(unknown)
	_ = wantRefusalDetail(t, err, wire.ErrorCodeBadRequest, "retry_member:input")
	unknown = retryTipReq("v2", "no-such-turn", strRef(""))
	unknown.Attachments = []string{"/abs/../bad"}
	_, err = h.Engine.Submit(unknown)
	_ = wantRefusalDetail(t, err, wire.ErrorCodeBadRequest, "retry_member:attachments")
	unknown = retryTipReq("v3", "no-such-turn", strRef("stale"))
	unknown.ConversationID = &elsewhere
	_, err = h.Engine.Submit(unknown)
	_ = wantRefusalDetail(t, err, wire.ErrorCodeNotFound, "retry_turn_unknown")

	// A passing member on a known source: attachments before the rest, and
	// not_retryable before a foreign conversation_id is looked at.
	member = retryTipReq("p3", src.TurnID, strRef(src.TurnID))
	member.Attachments = []string{"/abs/../bad"}
	_, err = h.Engine.Submit(member)
	_ = wantRefusalDetail(t, err, wire.ErrorCodeBadRequest, "retry_member:attachments")
	solo := submitSolo(t, h, wire.SubmitRequest{SubmissionID: "solo1", Input: "x", Preset: strRef("solo")})
	member = retryTipReq("p4", solo.TurnID, strRef(solo.TurnID))
	member.ConversationID = &elsewhere
	_, err = h.Engine.Submit(member)
	_ = wantRefusalDetail(t, err, wire.ErrorCodeNotRetryable, "state:solo_complete")

	// A retry that names no turn is not tested.
	_, err = h.Engine.Submit(retryTipReq("u1", "no-such-turn", strRef("stale")))
	_ = wantRefusalDetail(t, err, wire.ErrorCodeNotFound, "retry_turn_unknown")
	_, err = h.Engine.Submit(retryTipReq("u2", "no-such-turn", strRef("")))
	_ = wantRefusalDetail(t, err, wire.ErrorCodeNotFound, "retry_turn_unknown")
	// A retry_of that is a prefix of a turn id names no turn: it is resolved
	// as the retry's own tests resolve it, as a full id.
	prefix := src.TurnID[:len(src.TurnID)-1]
	_, err = h.Engine.Submit(retryTipReq("u3", prefix, strRef("stale")))
	_ = wantRefusalDetail(t, err, wire.ErrorCodeNotFound, "retry_turn_unknown")

	// A passing member is admitted, and names the new tip afterwards.
	ok, err := h.Engine.Submit(retryTipReq("ok", src.TurnID, strRef(src.TurnID)))
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, h, ok.TurnID)
	if id, _ := tipOfConversation(t, h, conv); id != ok.TurnID {
		t.Fatalf("tip = %s, want the retry %s", id, ok.TurnID)
	}
	// The same source retried again with the old tip is now stale.
	refused(retryTipReq("r5", src.TurnID, strRef(src.TurnID)), ok.TurnID)
	// A source older than the tip may be retried naming the actual tip.
	again, err := h.Engine.Submit(retryTipReq("again", src.TurnID, strRef(ok.TurnID)))
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, h, again.TurnID)
	if id, _ := tipOfConversation(t, h, conv); id != again.TurnID {
		t.Fatalf("tip = %s, want the second retry %s", id, again.TurnID)
	}
}

// Line 6, all of it: an open tip named is busy with detail turn; the turn
// before it named is tip_changed naming the open turn; the same for a tip that
// is selecting; a submit naming the open turn that a test before busy would
// refuse without the member is refused by that test.
func TestSubmitTipOpenTipIsBusyAndTestsBeforeBusyWin(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
	done := submitSolo(t, h, soloIn("s0", "q0", nil))
	conv := done.ConversationID
	release := h.Hold("author")
	open, err := h.Engine.Submit(soloIn("s1", "q1", &conv))
	if err != nil {
		t.Fatal(err)
	}

	_, err = h.Engine.Submit(tipReq("b1", "q", &conv, strRef(open.TurnID)))
	if we := wantRefusal(t, err, wire.ErrorCodeBusy); we.Detail == nil || *we.Detail != "turn" {
		t.Fatalf("busy detail = %v", we.Detail)
	}
	_, err = h.Engine.Submit(tipReq("b2", "q", &conv, strRef(done.TurnID)))
	wantTipChanged(t, err, open.TurnID)

	// A test before busy still refuses a submit that names the open turn.
	badAttachment := tipReq("b3", "q", &conv, strRef(open.TurnID))
	badAttachment.Attachments = []string{"../escape"}
	_, err = h.Engine.Submit(badAttachment)
	we := wantRefusal(t, err, wire.ErrorCodeAttachment)
	if we.Tip != nil {
		t.Fatalf("refusal carries tip %q", *we.Tip)
	}
	if _, err := h.Engine.CloseSubmission("b4"); err != nil {
		t.Fatal(err)
	}
	_, err = h.Engine.Submit(tipReq("b4", "q", &conv, strRef(open.TurnID)))
	_ = wantRefusal(t, err, wire.ErrorCodeSubmissionClosed)
	changed := tipReq("b5", "q", &conv, strRef(open.TurnID))
	changed.RequireManifestHash = strRef("sha256:other")
	_, err = h.Engine.Submit(changed)
	_ = wantRefusal(t, err, wire.ErrorCodeConfigChanged)

	// A retry naming the open tip is busy too.
	_, err = h.Engine.Submit(retryTipReq("b6", done.TurnID, strRef(open.TurnID)))
	_ = wantRefusal(t, err, wire.ErrorCodeBusy)
	release()
	waitEnded(t, h, open.TurnID)
}

// Line 6, for a tip that is selecting: the turn before it named is
// tip_changed naming the selecting turn; the selecting turn named is busy.
func TestSubmitTipSelectingTip(t *testing.T) {
	scripts := reviewedScripts()
	scripts["author"] = append([]fake.Step{enginetest.Reply("earlier")}, scripts["author"]...)
	h := enginetest.New(t, selectorRoster("", ""), scripts)
	earlier, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s0", Input: "first", Preset: sp("solo")})
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, h, earlier.TurnID)
	conv := earlier.ConversationID

	release := holdSelection(h)
	defer release()
	next := selectReq("s1", "what is the answer?")
	next.ConversationID = &conv
	reply, err := h.Engine.Submit(next)
	if err != nil {
		t.Fatal(err)
	}
	if reply.ConversationID != conv {
		t.Fatalf("conversation = %s, want %s", reply.ConversationID, conv)
	}

	named := selectReq("b1", "q")
	named.ConversationID, named.RequireTip = &conv, strRef(reply.TurnID)
	_, err = h.Engine.Submit(named)
	if we := wantRefusal(t, err, wire.ErrorCodeBusy); we.Detail == nil || *we.Detail != "turn" {
		t.Fatalf("busy detail = %v", we.Detail)
	}
	before := selectReq("b2", "q")
	before.ConversationID, before.RequireTip = &conv, strRef(earlier.TurnID)
	_, err = h.Engine.Submit(before)
	wantTipChanged(t, err, reply.TurnID)
	release()
}

// Line 8, the rest: a wrong member while an apply runs is tip_changed.
func TestSubmitTipWhileAnApplyRuns(t *testing.T) {
	entered, release := make(chan string), make(chan struct{})
	h, dir, reply := stagedTurn(t, approveStep(), enginetest.WithBeforeApply(func(turnID string) {
		entered <- turnID
		<-release
	}))
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	done := make(chan error, 1)
	go func() {
		_, err := h.Engine.Apply(reply.TurnID)
		done <- err
	}()
	<-entered

	req := func(id string, tip string) wire.SubmitRequest {
		return wire.SubmitRequest{SubmissionID: id, Input: "more", Preset: sp("readreview"), Workspace: dir, ConversationID: &reply.ConversationID, RequireTip: strRef(tip)}
	}
	_, err := h.Engine.Submit(req("w1", "stale"))
	wantTipChanged(t, err, reply.TurnID)
	_, err = h.Engine.Submit(req("w2", reply.TurnID))
	_ = wantRefusalDetail(t, err, wire.ErrorCodeBusy, "apply")
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Line 8, the rest: a wrong member to an engine that is stopping is
// tip_changed; a right one is stopping.
func TestSubmitTipWhileStopping(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1"))
	first := submitSolo(t, h, soloIn("s1", "q1", nil))
	conv := first.ConversationID
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := h.Engine.Submit(tipReq("t1", "q", &conv, strRef("stale")))
	wantTipChanged(t, err, first.TurnID)
	_, err = h.Engine.Submit(retryTipReq("t2", first.TurnID, strRef("stale")))
	wantTipChanged(t, err, first.TurnID)
	_, err = h.Engine.Submit(tipReq("t3", "q", &conv, strRef(first.TurnID)))
	_ = wantRefusal(t, err, wire.ErrorCodeStopping)
}

// Line 8, the rest: a submit during probing is probing, whatever its member.
func TestSubmitTipWhileProbingIsProbing(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	var turnID, convID string
	if err := env.store.Tx(func(tx *journal.Tx) error {
		runID, _, err := tx.CreateRun(json.RawMessage(`{}`))
		if err != nil {
			return err
		}
		turnID, err = tx.CreateTurn(runID, "review", nil)
		if err != nil {
			return err
		}
		row, err := tx.GetTurn(turnID)
		convID = row.ConversationID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	eng := env.newEngine(nil)
	var once sync.Once
	var errs []error
	env.spies["author"].onProbe = func(string) {
		once.Do(func() {
			_, err := eng.Submit(wire.SubmitRequest{SubmissionID: "p1", Input: "q", ConversationID: &convID, RequireTip: strRef("stale")})
			errs = append(errs, err)
			_, err = eng.Submit(wire.SubmitRequest{SubmissionID: "p2", RetryOf: turnID, RequireTip: strRef("stale")})
			errs = append(errs, err)
		})
	}
	if err := eng.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })
	if len(errs) != 2 {
		t.Fatal("the probe hook never ran")
	}
	for _, err := range errs {
		_ = wantRefusal(t, err, wire.ErrorCodeProbing)
	}
}

// Line 13: two submits to one conversation, each naming its tip, released
// together: exactly one is admitted and the other is tip_changed naming the
// turn the first created. Whichever goroutine wins, the outcome is the same.
func TestSubmitTipTwoSubmitsAtOnce(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2", "a3"))
	first := submitSolo(t, h, soloIn("s1", "q1", nil))
	conv := first.ConversationID
	release := h.Hold("author")

	start := make(chan struct{})
	type result struct {
		reply wire.SubmitReply
		err   error
	}
	results := make([]result, 2)
	var wg sync.WaitGroup
	for i, id := range []string{"c1", "c2"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i].reply, results[i].err = h.Engine.Submit(tipReq(id, "q", &conv, strRef(first.TurnID)))
		}()
	}
	close(start)
	wg.Wait()

	var admitted, refused []result
	for _, r := range results {
		if r.err == nil {
			admitted = append(admitted, r)
		} else {
			refused = append(refused, r)
		}
	}
	if len(admitted) != 1 || len(refused) != 1 {
		t.Fatalf("admitted %d, refused %d; want one each: %+v", len(admitted), len(refused), results)
	}
	wantTipChanged(t, refused[0].err, admitted[0].reply.TurnID)
	if n := turnCount(t, h, conv); n != 2 {
		t.Fatalf("conversation has %d turns, want 2", n)
	}
	release()
	waitEnded(t, h, admitted[0].reply.TurnID)
}

// Line 7, for the refusals this task makes: a refused retry writes nothing
// and dispatches nothing.
func TestSubmitTipRetryRefusalWritesNothing(t *testing.T) {
	h, _, src := retrySource(t)
	counts, calls := tableCounts(t, h), dispatchCount(h)
	_, err := h.Engine.Submit(retryTipReq("w1", src.TurnID, strRef("stale")))
	wantTipChanged(t, err, src.TurnID)
	wantUnchanged(t, h, counts)
	wantNoSubmission(t, h, "w1")
	if dispatchCount(h) != calls {
		t.Fatal("a refused retry dispatched")
	}
}
