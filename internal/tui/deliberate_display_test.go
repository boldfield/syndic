package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// deliberateState is a turn t1 under preset "deliberate" whose roster is
// proposers, integrator proposers[0] and the given required reviewers.
func deliberateState(state string, proposers, reviewers []string) State {
	s := NewState()
	s.CurrentTurn = "t1"
	h := "abcdef1234567890"
	s.Turns["t1"] = TurnInfo{ID: "t1", State: state, Preset: "deliberate", Phase: "review", SubmittedAt: stripT0, CandidateHash: &h}
	parts := map[string][]string{}
	var order []string
	add := func(id, part string) {
		if _, ok := parts[id]; !ok {
			order = append(order, id)
		}
		parts[id] = append(parts[id], part)
	}
	for _, id := range proposers {
		add(id, "proposer")
	}
	add(proposers[0], "integrator")
	for _, id := range reviewers {
		add(id, "required_reviewer")
	}
	dp := wire.DeliberatePreset{Preset: "deliberate", OneNonAuthorReviewer: len(reviewers) == 1}
	for _, id := range proposers {
		if !slices.Contains(reviewers, id) {
			dp.CriticsWithoutVote = append(dp.CriticsWithoutVote, id)
		}
	}
	for _, id := range order {
		dp.Parts = append(dp.Parts, wire.DeliberatePart{Participant: id, Parts: parts[id]})
	}
	s.Status = &wire.StatusReply{Deliberate: []wire.DeliberatePreset{dp}}
	for _, id := range proposers {
		s.Attempts["p-"+id] = AttemptInfo{TurnID: "t1", Phase: "proposal", Participant: id, Status: "complete"}
	}
	s.Attempts["a1"] = AttemptInfo{TurnID: "t1", Phase: "review", Participant: reviewers[0], Status: "complete"}
	s.Verdicts["v1"] = VerdictInfo{ID: "v1", AttemptID: "a1", Class: "valid"}
	return s
}

func TestDeliberateOutcomeLine(t *testing.T) {
	cases := []struct {
		name               string
		proposers, reviews []string
		want               string
		one                bool
	}{
		{"two proposers, default reviewers", []string{"a", "b"}, []string{"b"}, "integrated by a from 2 proposals, one non-author reviewer", true},
		{"two proposers, two outside reviewers", []string{"a", "b"}, []string{"x", "y"}, "integrated by a from 2 proposals", false},
		{"three proposers, one reviewer", []string{"a", "b", "c"}, []string{"b"}, "integrated by a from 3 proposals, one non-author reviewer", true},
	}
	for _, c := range cases {
		s := deliberateState("approved", c.proposers, c.reviews)
		got := outcomeOf(s, answerInput{content: NewContentCache()})
		banner := "✓ approved by " + c.reviews[0] + " against abcdef123456"
		var at = -1
		for i, l := range got {
			if l == banner {
				at = i
			}
		}
		if at < 0 || at+1 >= len(got) || got[at+1] != contentPrefix+c.want {
			t.Errorf("%s: banner then %q expected in %q", c.name, c.want, got)
		}
		if strings.Contains(strings.Join(got, "\n"), oneNonAuthorReviewer) != c.one {
			t.Errorf("%s: one non-author reviewer present = %v, want %v", c.name, !c.one, c.one)
		}
	}
	// Review mode has no such line.
	if got := outcomeOf(outcomeState("approved", 0, true), answerInput{content: NewContentCache()}); strings.Contains(strings.Join(got, "\n"), "integrated by") {
		t.Errorf("review outcome carries an integration line: %q", got)
	}
}

func TestDeliberateParticipantsTab(t *testing.T) {
	s := deliberateState("approved", []string{"a", "b", "c"}, []string{"b"})
	got := strings.Join(deliberateLines(s), "\n")
	for _, want := range []string{
		"deliberate preset deliberate: one non-author reviewer",
		"a: proposer, integrator, critic without a vote",
		"b: proposer, required reviewer",
		"c: proposer, critic without a vote",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
	if n := strings.Count(got, "critic without a vote"); n != 2 {
		t.Errorf("%d critics without a vote, want 2 (the two proposers left out)", n)
	}
	two := strings.Join(deliberateLines(deliberateState("approved", []string{"a", "b"}, []string{"x", "y"})), "\n")
	if strings.Contains(two, oneNonAuthorReviewer) || !strings.Contains(two, "x: required reviewer") {
		t.Errorf("two outside reviewers: %q", two)
	}
	// The tab renders it too.
	if r := renderParticipants(s, 100, 0, "", stripT0); !strings.Contains(r, "c: proposer, critic without a vote") {
		t.Errorf("tab lacks the part: %q", r)
	}
}

func TestDeliberateProgressLine(t *testing.T) {
	now := stripT0.Add(5 * time.Second)
	s := deliberateState("proposals_dispatched", []string{"a", "b"}, []string{"b"})
	delete(s.Attempts, "p-a")
	delete(s.Attempts, "p-b")
	s.Participants["a"] = ParticipantInfo{ID: "a", State: "running"}
	s.Participants["b"] = ParticipantInfo{ID: "b", State: "idle"}
	body, _ := json.Marshal(wire.EvDeliberation{TurnID: "t1"})
	for kind, phase := range map[string]string{
		wire.EventKindProposalsDispatched:   "propose",
		wire.EventKindCritiquesDispatched:   "critique",
		wire.EventKindIntegrationDispatched: "integrate",
	} {
		s = apply(s, wire.Frame{Seq: 1, Kind: kind, Body: body})
		if got := s.Turns["t1"].Phase; got != phase {
			t.Errorf("%s: phase %q, want %q", kind, got, phase)
		}
	}
	s = apply(s, wire.Frame{Seq: 2, Kind: wire.EventKindProposalsDispatched, Body: body})
	line := progressLine(s, "t1", now, true)
	for _, want := range []string{"phase propose", oneNonAuthorReviewer, "running a", "- b"} {
		if !strings.Contains(line, want) {
			t.Errorf("no %q in %q", want, line)
		}
	}
}

func TestDeliberateIntegratedLineNeedsCandidate(t *testing.T) {
	s := deliberateState("cancelled", []string{"a", "b", "c"}, []string{"b"})
	ti := s.Turns["t1"]
	ti.CandidateHash = nil
	ti.Phase = "propose"
	s.Turns["t1"] = ti
	if got := integratedLine(s, ti); got != "" {
		t.Errorf("integration line without a candidate: %q", got)
	}
	// n counts proposals received, not the roster.
	s = deliberateState("approved", []string{"a", "b", "c"}, []string{"b"})
	delete(s.Attempts, "p-c")
	if got := integratedLine(s, s.Turns["t1"]); !strings.HasPrefix(got, "integrated by a from 2 proposals") {
		t.Errorf("got %q", got)
	}
}

func TestDeliberateStatusLine(t *testing.T) {
	one := deliberateState("running", []string{"a", "b"}, []string{"b"})
	if got := statusItemsOf(one, stripT0, false, false, "").preset; got != "deliberate, "+oneNonAuthorReviewer {
		t.Errorf("one reviewer: %q", got)
	}
	idle := deliberateState("running", []string{"a", "b"}, []string{"b"})
	idle.CurrentTurn = ""
	idle.Status.DefaultPreset = "deliberate"
	if got := statusItemsOf(idle, stripT0, false, false, "").preset; got != "deliberate, "+oneNonAuthorReviewer {
		t.Errorf("idle: %q", got)
	}
	two := deliberateState("running", []string{"a", "b"}, []string{"x", "y"})
	if got := statusItemsOf(two, stripT0, false, false, "").preset; got != "deliberate" {
		t.Errorf("two reviewers: %q", got)
	}
}

func TestDeliberateCommandOutputPresetName(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reviewers []string
		want      bool
	}{{"one", []string{"b"}, true}, {"two", []string{"x", "y"}, false}} {
		a := NewApp(context.Background(), "unused.sock")
		a.state = deliberateState("running", []string{"a", "b"}, tc.reviewers)
		a.state.Status.Presets = []string{"deliberate"}
		a.state.Status.DefaultPreset = "deliberate"
		cmdMode(a, []string{"deliberate"})
		outs := []string{a.refusal, a.roundsLine()}
		for _, o := range outs {
			if !strings.Contains(o, "deliberate") || strings.Contains(o, oneNonAuthorReviewer) != tc.want {
				t.Errorf("%s: %q", tc.name, o)
			}
		}
	}
}

// TestDeliberatePresetEveryDisplay covers the displays of a preset name that
// are not a turn's: the status line's next item, the palette's /mode value,
// the quick-profile approval prompt and the unknown-preset list.
func TestDeliberatePresetEveryDisplay(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reviewers []string
		want      bool
	}{{"one", []string{"b"}, true}, {"two", []string{"x", "y"}, false}} {
		app := func() *App {
			a := chatApp(t)
			a.width = 200
			st := deliberateState("running", []string{"a", "b"}, tc.reviewers)
			a.state.Status.Deliberate = st.Status.Deliberate
			a.state.Status.Presets = []string{"review", "deliberate"}
			a.state.Status.DefaultPreset = "deliberate"
			return a
		}
		check := func(what, got string) {
			t.Helper()
			if !strings.Contains(got, "deliberate") || strings.Contains(got, oneNonAuthorReviewer) != tc.want {
				t.Errorf("%s, %s: %q", tc.name, what, got)
			}
		}

		a := app()
		cmdMode(a, []string{"deliberate"})
		check("next item", statusItemsOf(a.state, chatNow, false, true, "").next)
		check("palette /mode", a.commandValue("mode"))
		a.refusal = ""
		check("view", a.View())

		a = app()
		a.quickSelection = &QuickSelection{ProjectFilePath: "/p/syndic.toml", ProjectProfile: "q"}
		a.requestApproval(wire.QuickProfile{Name: "q", Preset: "deliberate", DefinitionSHA256: "d"})
		check("approval prompt", strings.Join(a.panel, "\n"))
		check("approval view", a.View())

		a = app()
		cmdMode(a, []string{"nope"})
		check("unknown preset list", a.refusal)
		if tc.want && !strings.Contains(a.refusal, "deliberate ("+oneNonAuthorReviewer+"), review") {
			t.Errorf("unknown preset list: %q", a.refusal)
		}
	}
}

// A participant queued while proposing or critiquing is a proposer, not the
// author: the integrator is the one the progress line names from integration on.
func TestDeliberateQueuedProposerIsNotAuthor(t *testing.T) {
	now := stripT0.Add(5 * time.Second)
	for _, early := range []bool{false, true} {
		s := deliberateState("submitted", []string{"integrator", "critic"}, []string{"critic"})
		ti := s.Turns["t1"]
		ti.Phase, ti.CandidateHash = "", nil
		s.Turns["t1"] = ti
		for id := range s.Attempts {
			delete(s.Attempts, id)
		}
		s.Participants["integrator"] = ParticipantInfo{ID: "integrator", State: "idle"}
		s.Participants["critic"] = ParticipantInfo{ID: "critic", State: "idle"}
		deliberation, _ := json.Marshal(wire.EvDeliberation{TurnID: "t1"})
		queued, _ := json.Marshal(wire.EvParticipantState{Participant: "critic", State: "queued"})
		seq := int64(1)
		step := func(kind string, body []byte) {
			s = apply(s, wire.Frame{Seq: seq, Kind: kind, Body: body})
			seq++
		}
		if early {
			// Queued before the turn named its phase.
			step(wire.EventKindParticipantState, queued)
			step(wire.EventKindProposalsDispatched, deliberation)
		} else {
			step(wire.EventKindProposalsDispatched, deliberation)
			step(wire.EventKindParticipantState, queued)
		}
		step(wire.EventKindCritiquesDispatched, deliberation)
		step(wire.EventKindParticipantState, queued)
		step(wire.EventKindIntegrationDispatched, deliberation)
		begun, _ := json.Marshal(wire.EvAttemptBegun{AttemptID: "i1", Participant: "integrator", Phase: "author"})
		step(wire.EventKindAttemptBegun, begun)
		running, _ := json.Marshal(wire.EvParticipantState{Participant: "integrator", State: "running"})
		step(wire.EventKindParticipantState, running)
		if got := s.Turns["t1"].Author; got != "integrator" {
			t.Fatalf("early=%v: author %q, want integrator", early, got)
		}
		line := progressLine(s, "t1", now, true)
		if !strings.Contains(line, "phase integrate") || !strings.Contains(line, "running integrator") || strings.Contains(line, "critic") {
			t.Errorf("early=%v: integrate progress %q", early, line)
		}
		frozen, _ := json.Marshal(wire.EvCandidateFrozen{TurnID: "t1", CandidateHash: "abcdef1234567890"})
		step(wire.EventKindCandidateFrozen, frozen)
		state, _ := json.Marshal(wire.EvTurnState{TurnID: "t1", State: "candidate_frozen"})
		step(wire.EventKindTurnState, state)
		step(wire.EventKindParticipantState, queued)
		line = progressLine(s, "t1", now, true)
		if !strings.Contains(line, "phase review") || !strings.Contains(line, "integrator") || !strings.Contains(line, "- critic") {
			t.Errorf("early=%v: review progress %q", early, line)
		}
		if got := s.Turns["t1"].Author; got != "integrator" {
			t.Errorf("early=%v: review author %q, want integrator", early, got)
		}
	}
}

func deliberateDrawer(running bool) (*ReviewsDrawer, *ContentCache) {
	d := NewReviewsDrawer()
	d.SetTurns([]string{"t1"})
	d.SetRoster([]string{"a", "b"})
	d.SetDeliberate(map[string]bool{"t1": running})
	d.Open(0, true)
	cc := NewContentCache()
	cc.Store("r-pa", "proposal from a", nil)
	cc.Store("r-cb", "critique from b", nil)
	cc.Store("r-d1", "old disposition", nil)
	cc.Store("r-d2", "current disposition", nil)
	one, two := 1, 2
	d.UpdateDeliberation("t1", []wire.DeliberationItem{
		{Phase: "propose", Participant: "a", Content: wire.ContentReference{Ref: "r-pa"}},
		{Phase: "critique", Participant: "b", Content: wire.ContentReference{Ref: "r-cb"}},
		{Phase: "integrate", Participant: "a", Round: &one, Content: wire.ContentReference{Ref: "r-d1"}},
		{Phase: "integrate", Participant: "a", Round: &two, Content: wire.ContentReference{Ref: "r-d2"}},
	})
	return d, cc
}

func TestDrawerDeliberateSections(t *testing.T) {
	d, cc := deliberateDrawer(true)
	d.UpdateReviews("t1", []wire.ReviewItem{{Round: 0, Participant: "b", Kind: "approve"}})
	view := func() string { return ansi.Strip(d.render(80, cc, true)) }

	v := view()
	for _, want := range []string{"*proposals* critiques disposition 1", "UNREVIEWED PROPOSAL", "  a", "proposal from a"} {
		if !strings.Contains(v, want) {
			t.Errorf("proposals: %q missing from %q", want, v)
		}
	}
	d.SelectRoundRight()
	v = view()
	if !strings.Contains(v, "UNREVIEWED CRITIQUE") || !strings.Contains(v, "critique from b") || strings.Contains(v, "proposal from a") {
		t.Errorf("critiques: %q", v)
	}
	d.SelectRoundRight()
	v = view()
	if !strings.Contains(v, "current disposition") || strings.Contains(v, "old disposition") || strings.Contains(v, "UNREVIEWED") {
		t.Errorf("disposition: %q", v)
	}
	d.SelectRoundRight()
	if v = view(); !strings.Contains(v, "[proposals critiques disposition *1*]") {
		t.Errorf("round: %q", v)
	}
	d.SelectRoundRight()
	if d.selectedRound != 3 {
		t.Errorf("selected %d past the last entry", d.selectedRound)
	}
	for range 3 {
		d.SelectRoundLeft()
	}
	if d.selectedRound != 0 {
		t.Errorf("selected %d, want 0", d.selectedRound)
	}
}

func TestDrawerDeliberateReviewedHasNoUnreviewedLine(t *testing.T) {
	d, cc := deliberateDrawer(false)
	if v := ansi.Strip(d.render(80, cc, true)); strings.Contains(v, "UNREVIEWED") || !strings.Contains(v, "proposal from a") {
		t.Errorf("finished turn: %q", v)
	}
}

func TestChatShowsNoProposalOrCritique(t *testing.T) {
	for _, state := range []string{"running", "approved"} {
		s := deliberateState(state, []string{"a", "b"}, []string{"b"})
		s.Attempts["c-b"] = AttemptInfo{TurnID: "t1", Phase: "critique", Participant: "b", Status: "complete"}
		cc := NewContentCache()
		cc.Store("attempt:p-a", "proposal from a", nil)
		cc.Store("attempt:p-b", "proposal from b", nil)
		cc.Store("attempt:c-b", "critique from b", nil)
		got := renderChat(s, chatInput{content: cc, answer: func(string) answerInput { return answerInput{content: cc, drafts: true} }})
		for _, bad := range []string{"UNREVIEWED PROPOSAL", "UNREVIEWED CRITIQUE", "proposal from", "critique from"} {
			if strings.Contains(got, bad) {
				t.Errorf("%s: chat shows %q: %q", state, bad, got)
			}
		}
	}
}

// deliberationEngine answers hello, deliberation and content requests from
// items, and counts the deliberation requests.
type deliberationEngine struct {
	mu     sync.Mutex
	items  []wire.DeliberationItem
	bodies map[string]string
	calls  int
}

func (e *deliberationEngine) add(phase, who, body string, round *int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	sum := sha256.Sum256([]byte(body))
	ref := fmt.Sprintf("ref-%d", len(e.items))
	if e.bodies == nil {
		e.bodies = map[string]string{}
	}
	e.bodies[ref] = body
	e.items = append(e.items, wire.DeliberationItem{Phase: phase, Participant: who, Round: round,
		Content: wire.ContentReference{Ref: ref, SHA256: hex.EncodeToString(sum[:]), ByteLen: int64(len(body))}})
}

func (e *deliberationEngine) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls
}

func (e *deliberationEngine) serve(t *testing.T, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r, w := wire.NewReader(conn), wire.NewWriter(conn)
	for {
		f, err := r.Read()
		if err != nil {
			return
		}
		var body any = struct{}{}
		e.mu.Lock()
		switch f.Type {
		case wire.RequestHello:
			body = wire.HelloReply{Protocol: wire.ProtocolVersion, Features: []string{wire.FeatureTurns}, State: "running"}
		case wire.RequestDeliberation:
			e.calls++
			body = wire.DeliberationReply{Items: append([]wire.DeliberationItem(nil), e.items...)}
		case wire.RequestContent:
			var req wire.ContentRequest
			_ = json.Unmarshal(f.Body, &req)
			data := e.bodies[req.Ref]
			sum := sha256.Sum256([]byte(data))
			body = wire.ContentReply{Ref: req.Ref, Data: wire.EncodePage([]byte(data)), Total: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
		}
		e.mu.Unlock()
		out, err := wire.NewReply(f.ID, body)
		if err != nil {
			t.Error(err)
			return
		}
		if err := w.Write(out); err != nil {
			return
		}
	}
}

func dialDeliberationEngine(t *testing.T, e *deliberationEngine) *client.Client {
	t.Helper()
	dir, err := os.MkdirTemp("", "g20")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go e.serve(t, conn)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cl, err := client.Dial(ctx, filepath.Join(dir, "s"), "test", "0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}

// An item accepted while the drawer is open appears without reopening it: a
// proposal or critique under the unreviewed line, then the disposition when
// the candidate freezes and again when a revision records another.
func TestDrawerDeliberationRefreshesWhileOpen(t *testing.T) {
	e := &deliberationEngine{}
	a := chatApp(t)
	a.height = 40
	a.cl = dialDeliberationEngine(t, e)
	a.state = deliberateState("proposals_dispatched", []string{"a", "b"}, []string{"b"})
	delete(a.state.Attempts, "p-a")
	delete(a.state.Attempts, "p-b")
	a.state.Status.Revision = wire.Revision{Default: 2, Ceiling: 5}
	ti := a.state.Turns["t1"]
	ti.CandidateHash = nil
	a.state.Turns["t1"] = ti
	a.updateDrawerTurns()

	view := func() string {
		return ansi.Strip(strings.Join(a.reviewsDrawer.lines(80, a.content), "\n"))
	}
	step := func(what string, change func(), want ...string) {
		t.Helper()
		before := e.count()
		change()
		runCmd(t, a, a.syncDeliberation())
		if e.count() != before+1 {
			t.Fatalf("%s: %d deliberation requests, want %d", what, e.count(), before+1)
		}
		v := view()
		for _, w := range want {
			if !strings.Contains(v, w) {
				t.Errorf("%s: %q missing from %q", what, w, v)
			}
		}
	}

	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyCtrlO}))
	if !a.reviewsDrawer.IsOpen() || e.count() != 1 {
		t.Fatalf("open %v, %d deliberation requests; want one fetch on open", a.reviewsDrawer.IsOpen(), e.count())
	}
	if cmd := a.syncDeliberation(); cmd != nil {
		t.Fatal("a second fetch for the same data")
	}

	e.add("propose", "a", "proposal from a", nil)
	step("proposal", func() {
		a.state.Attempts["p-a"] = AttemptInfo{TurnID: "t1", Phase: "proposal", Participant: "a", Status: "complete"}
	}, "UNREVIEWED PROPOSAL", "proposal from a")

	e.add("critique", "b", "critique from b", nil)
	a.reviewsDrawer.SelectRoundRight()
	step("critique", func() {
		a.state.Attempts["c-b"] = AttemptInfo{TurnID: "t1", Phase: "critique", Participant: "b", Status: "complete"}
	}, "UNREVIEWED CRITIQUE", "critique from b")

	one, two := 1, 2
	e.add("integrate", "a", "first disposition", &one)
	a.reviewsDrawer.SelectRoundRight()
	step("candidate frozen", func() {
		h := "hash1"
		ti := a.state.Turns["t1"]
		ti.CandidateHash = &h
		a.state.Turns["t1"] = ti
	}, "first disposition")

	e.add("integrate", "a", "second disposition", &two)
	step("revision", func() {
		h := "hash2"
		ti := a.state.Turns["t1"]
		ti.CandidateHash, ti.Round = &h, 1
		a.state.Turns["t1"] = ti
	}, "second disposition")
	if v := view(); strings.Contains(v, "first disposition") {
		t.Errorf("revision: the earlier candidate's disposition shows: %q", v)
	}
}
