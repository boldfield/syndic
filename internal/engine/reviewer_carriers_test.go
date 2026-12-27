package engine

import (
	"crypto/rand"
	"encoding/json"
	"github.com/boldfield/syndic/internal/prompt"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/manifest"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// reviewerCarrierFixture is an engine and an open turn of an author and
// required reviewers r1, r2, with a journaled step of one call and a staged
// write.
type reviewerCarrierFixture struct {
	e       *Engine
	t       *openTurn
	store   *journal.Store
	turn    string
	attempt string
	calls   []journal.ToolCall
	req     transport.CompleteRequest
	res     transport.CompleteResult
	authPB  partBudget
}

const (
	rcAuthorMaxOut   = 500
	rcReviewerMaxOut = 100
	rcAuthorBPT      = 4.0
	rcReviewerBPT    = 1.0
)

// newReviewerCarrierFixture builds the fixture; reviewerTools are the
// preset's reviewer groups, reserve tools.reviewer_reserve_bytes.
func newReviewerCarrierFixture(t *testing.T, reviewerTools []string, reserve int) *reviewerCarrierFixture {
	t.Helper()
	db, err := journal.Open(filepath.Join(t.TempDir(), "j.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &reviewerCarrierFixture{store: journal.NewStore(db)}
	err = f.store.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun(json.RawMessage(`{}`))
		if err != nil {
			return err
		}
		if f.turn, err = tx.CreateTurn(run, "review", nil); err != nil {
			return err
		}
		turn, err := tx.GetTurn(f.turn)
		if err != nil {
			return err
		}
		if f.attempt, err = tx.BeginAttempt(f.turn, "author", phaseAuthor, turn.Epoch, nil, ""); err != nil {
			return err
		}
		if _, err = tx.RecordObservation(f.turn, f.attempt, "a.txt", journal.ObservationFile, []byte("one\ntwo\n")); err != nil {
			return err
		}
		if _, err = tx.StageWrite(f.turn, "a.txt", []byte("one\n2\n")); err != nil {
			return err
		}
		call, err := tx.RecordToolCall(f.attempt, 0, "prov_1", "read_file", "read", []byte(`{"path":"a.txt"}`))
		f.calls = append(f.calls, call)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	tpb, ctx := 1.0, 1000000
	authorBPT, reviewerBPT := rcAuthorBPT, rcReviewerBPT
	roster := &config.Roster{
		Participants: []config.Participant{{ID: "author", Endpoint: "ep"}, {ID: "r1", Endpoint: "ep"}, {ID: "r2", Endpoint: "ep"}},
		Endpoints:    []config.EndpointProfile{{Name: "ep", Dialect: config.DialectChatCompletionsV1, TokensPerByteMax: &tpb}},
		Tools:        &config.ToolsConfig{ReviewerReserveBytes: &reserve},
	}
	f.e = &Engine{
		roster: roster,
		rand:   rand.Reader,
		built: manifest.Built{Participants: map[string]manifest.Participant{
			"author": {ContextBound: &ctx, BytesPerToken: &authorBPT},
			"r1":     {ContextBound: &ctx, BytesPerToken: &reviewerBPT},
			"r2":     {ContextBound: &ctx, BytesPerToken: &reviewerBPT},
		}},
	}
	zero, three, margin, safety := 0, 3, 0.0, 1.0
	authorOut, reviewerOut := rcAuthorMaxOut, rcReviewerMaxOut
	f.t = &openTurn{
		id: f.turn, mode: "review", author: "author", required: []string{"r1", "r2"},
		input: "do it", workspace: "ws",
		eff: config.Effective{
			Preset: config.Preset{ReviewerTools: reviewerTools},
			Budgets: config.Budgets{
				MessageOverheadTokens: &zero, RequestOverheadTokens: &three, ContextMargin: &margin, CalibrationSafety: &safety,
				AuthorMaxOutputTokens: &authorOut, ReviewerMaxOutputTokens: &reviewerOut,
			},
		},
	}
	f.authPB, _ = f.e.budgetFor(f.t.eff, "author")
	f.req = transport.CompleteRequest{Messages: []transport.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "do it"}}}
	f.res = transport.CompleteResult{ToolCalls: []transport.ToolCall{{ID: "prov_1", Type: "function", Function: transport.ToolCallFunction{Name: "read_file", Arguments: `{"path":"a.txt"}`}}}}
	return f
}

func (f *reviewerCarrierFixture) carriers(t *testing.T) []allowanceCarrier {
	t.Helper()
	var out []allowanceCarrier
	err := f.store.Tx(func(tx *journal.Tx) error {
		var err error
		out, err = f.e.authorStepCarriers(tx, f.t, f.authPB, f.req, f.res, nil, rcAuthorMaxOut, f.calls)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func carrierNamed(t *testing.T, cs []allowanceCarrier, participant, name string) allowanceCarrier {
	t.Helper()
	for _, c := range cs {
		if c.participant == participant && c.name == name {
			return c
		}
	}
	t.Fatalf("no %s carrier of %s", name, participant)
	return allowanceCarrier{}
}

// shrinkTo sets a carrier's context bound so that its request with the
// step at its reservations has room spare tokens, before any reserve.
func shrinkTo(c allowanceCarrier, calls []journal.ToolCall, room int) allowanceCarrier {
	msgs, defs, err := c.render(stepSlots(calls, nil), nil)
	if err != nil {
		panic(err)
	}
	c.pb.contextBound = c.pb.admission(msgs, defs) + c.maxOut + room
	return c
}

func TestReviewerCarriersAreTheNextRequestAndTwoPerReviewer(t *testing.T) {
	f := newReviewerCarrierFixture(t, []string{tools.GroupRead}, 0)
	var got []string
	for _, c := range f.carriers(t) {
		got = append(got, c.participant+"/"+c.name)
	}
	want := "author/next r1/review r1/review_repair r2/review r2/review_repair"
	if strings.Join(got, " ") != want {
		t.Fatalf("carriers %v, want %s", got, want)
	}
}

// setContextBound gives participant id the context bound n in the manifest.
func (f *reviewerCarrierFixture) setContextBound(id string, n int) {
	p := f.e.built.Participants[id]
	p.ContextBound = &n
	f.e.built.Participants[id] = p
}

// setTokensPerByteMax sets the endpoint's tokens per byte, every
// participant's.
func (f *reviewerCarrierFixture) setTokensPerByteMax(rate float64) {
	f.e.roster.Endpoints[0].TokensPerByteMax = &rate
}

// need is the tokens a carrier's request takes with the step at its
// reservations, reserve and output bound included.
func need(t *testing.T, c allowanceCarrier, calls []journal.ToolCall) int {
	t.Helper()
	msgs, defs, err := c.render(stepSlots(calls, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	return c.admit(msgs, defs) + c.maxOut
}

// renderedPasses renders a carrier's request with the call's slot at l bytes
// and tests it with the reserve as content of its first user message, by the
// budget package's own admission.
func renderedPasses(t *testing.T, c allowanceCarrier, call journal.ToolCall, l int) bool {
	t.Helper()
	msgs, defs, err := c.render([]toolCallOutcome{reservedOutcome(call, max(l, resultReservation))}, nil)
	if err != nil {
		t.Fatal(err)
	}
	adm := budget.RequestAdmissionTokensPlusFor(c.pb.dialect, msgs, defs, c.reserve, c.pb.tokensPerByteMax, c.pb.overheads)
	return budget.Fits(adm, c.maxOut, c.pb.usable())
}

func TestReviewerAllowanceIsSetByTheSmallerReviewer(t *testing.T) {
	const reserve = 700
	f := newReviewerCarrierFixture(t, []string{tools.GroupRead}, reserve)
	// r1's context bound, in the manifest, leaves 5000 tokens beyond the
	// larger of its two requests with the step at its reservations.
	cs := f.carriers(t)
	bound := max(need(t, carrierNamed(t, cs, "r1", carrierReview), f.calls), need(t, carrierNamed(t, cs, "r1", carrierReviewRepair), f.calls)) + 5000
	f.setContextBound("r1", bound)
	cs = f.carriers(t)
	if r1, author := carrierNamed(t, cs, "r1", carrierReview).pb.contextBound, carrierNamed(t, cs, "author", carrierNext).pb.contextBound; r1 >= author {
		t.Fatalf("reviewer context bound %d is not below the author's %d", r1, author)
	}
	got, fits := allowance(cs, f.calls, nil, 0, 1<<30)
	if !fits || got <= resultReservation || got >= 1<<30 {
		t.Fatalf("allowance %d, %v", got, fits)
	}
	// The author's own request admits far more: the reviewer sets the figure.
	if own, _ := allowance(cs[:1], f.calls, nil, 0, 1<<30); own <= got {
		t.Fatalf("the author's own allowance %d is not above %d", own, got)
	}
	// Build the reviewer's real review request by hand with the result at L
	// and at L+1, as the reviewer's builder would, and test it.
	rc := carrierNamed(t, cs, "r1", carrierReview)
	built := func(l int) bool {
		_, defs, err := rc.render(stepSlots(f.calls, nil), nil)
		if err != nil || len(defs) == 0 {
			t.Fatalf("definitions %d, %v", len(defs), err)
		}
		rt := *f.t
		rt.candidateHash = standInHash
		rt.candidate = f.authPB.standIn(rcAuthorMaxOut)
		var diffs string
		if err := f.store.Tx(func(tx *journal.Tx) (err error) { diffs, err = stagingDiffs(tx, f.turn); return }); err != nil {
			t.Fatal(err)
		}
		rt.pkt.diffs = diffs
		if rt.account, err = f.e.standInAccount(f.t.eff); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		writeEvidenceCall(&b, 1, "read_file", f.calls[0].ID, []byte(`{"path":"a.txt"}`), slotEvidence(reservedOutcome(f.calls[0], l)))
		rt.pkt.evidence = b.String()
		msgs, err := rt.reviewerMessages(standInToken, standInDelimiter(nil, rt.input), nil)
		if err != nil {
			t.Fatal(err)
		}
		adm := budget.RequestAdmissionTokensPlusFor(rc.pb.dialect, msgs, defs, reserve, rc.pb.tokensPerByteMax, rc.pb.overheads)
		return budget.Fits(adm, rc.maxOut, rc.pb.usable())
	}
	repair := carrierNamed(t, cs, "r1", carrierReviewRepair)
	if !built(got) || !renderedPasses(t, repair, f.calls[0], got) {
		t.Errorf("the reviewer's requests with the result at %d do not pass", got)
	}
	if built(got+1) && renderedPasses(t, repair, f.calls[0], got+1) {
		t.Errorf("the reviewer's requests with the result at %d pass", got+1)
	}
}

// The reserve near the int limit: the request's sizes saturate as admission
// saturates them, and the allowance is still the largest passing L.
func TestReserveNearTheIntLimitGivesTheLargestPassingResult(t *testing.T) {
	const headroom = 4 << 20
	f := newReviewerCarrierFixture(t, []string{tools.GroupRead}, math.MaxInt-headroom)
	f.setTokensPerByteMax(0.000001)
	for _, id := range []string{"author", "r1", "r2"} {
		f.setContextBound(id, math.MaxInt)
	}
	// r1's bound is exactly its review request with the step at its
	// reservations, so the boundary is where the next token begins, short of
	// the content saturating.
	f.setContextBound("r1", need(t, carrierNamed(t, f.carriers(t), "r1", carrierReview), f.calls))
	rc := carrierNamed(t, f.carriers(t), "r1", carrierReview)
	got, fits := allowance([]allowanceCarrier{rc}, f.calls, nil, 0, 1<<30)
	if !fits || got <= resultReservation || got >= 1<<30 {
		t.Fatalf("allowance %d, %v", got, fits)
	}
	if !renderedPasses(t, rc, f.calls[0], got) {
		t.Errorf("request with the result at %d does not pass", got)
	}
	if renderedPasses(t, rc, f.calls[0], got+1) {
		t.Errorf("request with the result at %d passes", got+1)
	}
}

// A reserve that, with the request's own bytes, passes the int limit: the
// request's bytes saturate, every result admits as the first does, and the
// allowance is the result limit.
func TestReservePastTheIntLimitSaturates(t *testing.T) {
	const limit = 1 << 16
	f := newReviewerCarrierFixture(t, []string{tools.GroupRead}, math.MaxInt-1000)
	f.setTokensPerByteMax(0.000001)
	for _, id := range []string{"author", "r1", "r2"} {
		f.setContextBound(id, math.MaxInt)
	}
	cs := f.carriers(t)
	got, fits := allowance(cs, f.calls, nil, 0, limit)
	if !fits || got != limit {
		t.Fatalf("allowance %d, %v; want %d", got, fits, limit)
	}
	for _, c := range cs[1:] {
		for _, l := range []int{0, 1, got} {
			if !renderedPasses(t, c, f.calls[0], l) {
				t.Errorf("%s of %s with the result at %d does not pass", c.name, c.participant, l)
			}
		}
	}
}

func TestSpeculativeRequestHoldsStagingAndWritesNoCandidate(t *testing.T) {
	f := newReviewerCarrierFixture(t, []string{tools.GroupRead}, 0)
	f.t.effects = []stagedEffect{{ID: "e1", Server: "srv", Tool: "send", Arguments: []byte(`{"to":"zed"}`)}}
	f.t.mcp = &mcpTurn{offered: map[mcp.Tool]mcpOffered{
		{Server: "srv", Tool: "send"}: {server: "srv", tool: "send", bytes: []byte(`{"name":"send","pinned":"send-definition"}`)},
	}, names: map[string]*mcp.Mapping{}, namesUnrecorded: map[string]bool{}}
	rc := carrierNamed(t, f.carriers(t), "r1", carrierReview)
	msgs, defs, err := rc.render(stepSlots(f.calls, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) == 0 {
		t.Error("the reviewer's definitions are missing")
	}
	var all strings.Builder
	for _, m := range msgs {
		all.WriteString(m.Content)
	}
	for _, want := range []string{"+2", "-two", "a.txt", "call 1: read_file (id ", `{"path":"a.txt"}`, "result (", `{"to":"zed"}`, "e1", "send-definition"} {
		if !strings.Contains(all.String(), want) {
			t.Errorf("request lacks %q", want)
		}
	}
	err = f.store.Tx(func(tx *journal.Tx) error {
		if _, err := tx.ChangeSetForTurn(f.turn); err == nil {
			t.Error("a change set exists after building")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSecondRoundCarrierIsTheReReviewWithOpenBlocks(t *testing.T) {
	f := newReviewerCarrierFixture(t, nil, 0)
	err := f.store.Tx(func(tx *journal.Tx) error {
		turn, err := tx.GetTurn(f.turn)
		if err != nil {
			return err
		}
		attempt, err := tx.BeginAttempt(f.turn, "r1", "review", turn.Epoch, nil, "")
		if err != nil {
			return err
		}
		verdict, err := tx.RecordVerdict(attempt, "hash", "block", "reason", "valid")
		if err != nil {
			return err
		}
		_, err = tx.OpenBlockFor(verdict, "b1", "hash", "high", "the open evidence", "the open remedy")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	text := func(c allowanceCarrier) string {
		msgs, _, err := c.render(stepSlots(f.calls, nil), nil)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, m := range msgs {
			b.WriteString(m.Content)
		}
		return b.String()
	}
	first := text(carrierNamed(t, f.carriers(t), "r1", carrierReview))
	if strings.Contains(first, "the open evidence") {
		t.Error("the first round holds open blocks")
	}
	f.t.revising, f.t.round = true, 0
	second := carrierNamed(t, f.carriers(t), "r1", carrierReview)
	if s := text(second); !strings.Contains(s, "the open evidence") || !strings.Contains(s, "the open remedy") {
		t.Error("the re-review lacks the open block")
	}
	if s := text(carrierNamed(t, f.carriers(t), "r2", carrierReview)); strings.Contains(s, "the open evidence") {
		t.Error("another reviewer's request holds the block")
	}
	repair := text(carrierNamed(t, f.carriers(t), "r1", carrierReviewRepair))
	if !strings.Contains(repair, "the open evidence") {
		t.Error("the re-review's repair lacks the open block")
	}
}

func TestStandInCandidateIsSizedFromTheAuthor(t *testing.T) {
	f := newReviewerCarrierFixture(t, nil, 0)
	rc := carrierNamed(t, f.carriers(t), "r1", carrierReview)
	msgs, _, err := rc.render(stepSlots(f.calls, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	size := func(n int) int {
		rt := *f.t
		rt.candidateHash = standInHash
		rt.candidate = strings.Repeat("x", n)
		var diffs string
		if err := f.store.Tx(func(tx *journal.Tx) (err error) { diffs, err = stagingDiffs(tx, f.turn); return }); err != nil {
			t.Fatal(err)
		}
		rt.pkt.diffs = diffs
		m, err := rt.reviewerMessages(standInToken, standInDelimiter(nil, rt.input), nil)
		if err != nil {
			t.Fatal(err)
		}
		return len(m[len(m)-1].Content)
	}
	total := len(msgs[len(msgs)-1].Content)
	author := budget.StandInBytes(rcAuthorMaxOut, rcAuthorBPT)
	reviewer := budget.StandInBytes(rcReviewerMaxOut, rcReviewerBPT)
	if author == reviewer {
		t.Fatal("the fixture does not tell the bounds apart")
	}
	// The request differs from one with no evidence by the evidence alone, so
	// the candidate's share is what the author's size and the reviewer's size
	// change.
	if d := size(author) - size(reviewer); d != author-reviewer {
		t.Fatalf("size differs by %d, want %d", d, author-reviewer)
	}
	if !strings.Contains(msgs[len(msgs)-1].Content, strings.Repeat("x", author)) {
		t.Errorf("the request lacks a candidate of %d bytes (total %d)", author, total)
	}
	if strings.Contains(msgs[len(msgs)-1].Content, strings.Repeat("x", author+1)+"\n") {
		t.Error("the candidate is longer than the author's bound")
	}
}

func TestReviewerReserveIsOnceInEachOfTheReviewersOwnCarriers(t *testing.T) {
	const reserve = 4096
	with := newReviewerCarrierFixture(t, []string{tools.GroupRead}, reserve)
	without := newReviewerCarrierFixture(t, nil, reserve)
	for _, name := range []string{carrierReview, carrierReviewRepair} {
		for _, id := range []string{"r1", "r2"} {
			if got := carrierNamed(t, with.carriers(t), id, name).reserve; got != reserve {
				t.Errorf("%s of %s: reserve %d, want %d", name, id, got, reserve)
			}
			if got := carrierNamed(t, without.carriers(t), id, name).reserve; got != 0 {
				t.Errorf("%s of %s without tools: reserve %d", name, id, got)
			}
		}
	}
	if got := carrierNamed(t, with.carriers(t), "author", carrierNext).reserve; got != 0 {
		t.Errorf("the author's next request holds a reserve of %d", got)
	}
	// The author's allowance falls by exactly the reserve, with one reviewer's
	// request as the binding carrier, and not by twice that for two.
	room := 20000
	allow := func(f *reviewerCarrierFixture) int {
		cs := f.carriers(t)
		for i, c := range cs {
			if c.name == carrierReview && c.participant == "r1" {
				cs[i] = shrinkTo(c, f.calls, room)
			} else if c.participant != "author" {
				cs[i].pb.contextBound = 1 << 40
			}
		}
		got, fits := allowance(cs, f.calls, nil, 0, 1<<30)
		if !fits {
			t.Fatal("reservation does not fit")
		}
		return got
	}
	if d := allow(without) - allow(with); d != reserve {
		t.Errorf("the reserve reduces the allowance by %d, want %d", d, reserve)
	}
}

func TestRoundZeroReviewerRequestOffersExecAndHoldsTheReserve(t *testing.T) {
	const reserve = 4096
	f := newReviewerCarrierFixture(t, []string{tools.GroupExec}, reserve)
	bpt, ctx := 4.0, 1000
	for id, p := range f.e.built.Participants {
		p.ToolCalls = transport.TriYes
		f.e.built.Participants[id] = p
	}
	f.e.built.Referees = map[string]manifest.Referee{"ep": {
		RunEndpoint: "ep", Model: "ref",
		Participant: manifest.Participant{Usable: true, ContextBound: &ctx, BytesPerToken: &bpt, ToolCalls: transport.TriYes},
	}}
	f.e.adapters = map[string]transport.Adapter{manifest.RefereeLabel("ep", "ref"): fake.New(nil, fake.Options{})}
	f.e.execState = &execState{}
	cs := f.carriers(t)
	for _, name := range []string{carrierReview, carrierReviewRepair} {
		c := carrierNamed(t, cs, "r1", name)
		if c.reserve != reserve {
			t.Errorf("%s: reserve %d, want %d", name, c.reserve, reserve)
		}
	}
	_, defs, err := carrierNamed(t, cs, "r1", carrierReview).render(stepSlots(f.calls, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) == 0 {
		t.Error("the reviewer's bash definition is missing in round 0")
	}
}

func TestSpeculativeRequestRendersWhenStagingHoldsTheDelimiter(t *testing.T) {
	f := newReviewerCarrierFixture(t, nil, 0)
	err := f.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.StageWrite(f.turn, "a.txt", []byte(standInDelimiter(nil, f.t.input)))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{carrierReview, carrierReviewRepair} {
		if _, _, err := carrierNamed(t, f.carriers(t), "r1", name).render(stepSlots(f.calls, nil), nil); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestReserveIsRoundedWithTheRequestAtAFractionalRate(t *testing.T) {
	const reserve = 701
	f := newReviewerCarrierFixture(t, []string{tools.GroupRead}, reserve)
	var cs []allowanceCarrier
	for _, c := range f.carriers(t) {
		if c.participant == "r1" && c.name == carrierReview {
			c.pb.tokensPerByteMax = 0.5
			cs = append(cs, shrinkTo(c, f.calls, 3000))
		}
	}
	rc := cs[0]
	got, fits := allowance(cs, f.calls, nil, 0, 1<<30)
	if !fits || got <= resultReservation || got >= 1<<30 {
		t.Fatalf("allowance %d, %v", got, fits)
	}
	// The reserve bytes as content of the request itself, in its first user
	// message, rounded with it.
	padded := func(l int) bool {
		msgs, defs, err := rc.render([]toolCallOutcome{reservedOutcome(f.calls[0], l)}, nil)
		if err != nil {
			t.Fatal(err)
		}
		msgs = append([]transport.Message(nil), msgs...)
		for i := range msgs {
			if msgs[i].Role == "user" {
				msgs[i].Content += strings.Repeat("x", reserve)
				break
			}
		}
		return budget.Fits(rc.pb.admission(msgs, defs), rc.maxOut, rc.pb.usable())
	}
	if !padded(got) {
		t.Errorf("request with the result at %d does not pass", got)
	}
	if padded(got + 1) {
		t.Errorf("request with the result at %d passes", got+1)
	}
}

// The speculative review and its repair carry the account the candidate will
// have, at its longest: the block with the longer allowance value.
func TestSpeculativeRequestsCarryTheStandInAccount(t *testing.T) {
	f := newReviewerCarrierFixture(t, []string{tools.GroupRead}, 0)
	for _, name := range []string{carrierReview, carrierReviewRepair} {
		rc := carrierNamed(t, f.carriers(t), "r1", name)
		msgs, _, err := rc.render(stepSlots(f.calls, nil), nil)
		if err != nil {
			t.Fatal(err)
		}
		var all strings.Builder
		for _, m := range msgs {
			all.WriteString(m.Content)
		}
		for _, want := range []string{" BEGIN AUTHOR TOOLS =====", "limit not-reached\nallowance not-exhausted\n"} {
			if !strings.Contains(all.String(), want) {
				t.Errorf("%s request lacks %q", name, want)
			}
		}
	}
}

// With the round's account lists journaled, the speculative review and its
// repair carry those lists, not the longest placement of the granted set, and
// the figures not yet written at their longest: the block is the one rendered
// independently from the journaled row.
func TestSpeculativeRequestsCarryTheRoundsJournaledLists(t *testing.T) {
	f := newReviewerCarrierFixture(t, []string{tools.GroupRead}, 0)
	err := f.store.Tx(func(tx *journal.Tx) error {
		return tx.WriteAuthorToolAccount(journal.AuthorToolAccountInput{
			TurnID: f.turn, Round: 0, Participant: "author", Line: journal.AuthorToolsLineNone,
			Offered: []journal.AuthorToolOffered{{Name: tools.NameReadFile}, {Name: tools.NameListDir}, {Name: tools.NameSearchFiles}},
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	bound := f.e.maxCallsPerTurn()
	want, err := prompt.RenderAuthorTools(prompt.AuthorToolsAccount{
		Offered: []prompt.AccountTool{{Name: tools.NameReadFile}, {Name: tools.NameListDir}, {Name: tools.NameSearchFiles}},
		Calls:   bound, Bound: bound,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{carrierReview, carrierReviewRepair} {
		rc := carrierNamed(t, f.carriers(t), "r1", name)
		msgs, _, err := rc.render(stepSlots(f.calls, nil), nil)
		if err != nil {
			t.Fatal(err)
		}
		var all strings.Builder
		for _, m := range msgs {
			all.WriteString(m.Content)
		}
		if !strings.Contains(all.String(), want) {
			t.Errorf("%s request lacks the block rendered from the journaled row:\n%s", name, want)
		}
	}
}
